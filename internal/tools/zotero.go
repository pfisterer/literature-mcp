package tools

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pfisterer/literature-mcp/internal/metrics"
	"github.com/pfisterer/literature-mcp/internal/sources"
	"github.com/pfisterer/literature-mcp/internal/textmatch"
	"github.com/pfisterer/literature-mcp/internal/verify"
	"github.com/pfisterer/literature-mcp/internal/zotero"
	"go.uber.org/zap"
)

const zoteroInstructions = `Tools for the user's own Zotero library (the user's Zotero API key comes with each request; never ask for it in the chat).
- zotero_search: find items in the library (by words, collection, tag or type); gives item keys and citation keys.
- zotero_collections: the collections of the library and the group libraries the key can read.
- zotero_bibtex: BibTeX (or BibLaTeX) of items or of a whole collection, with the citation keys set in Zotero.
- zotero_check: check items or a collection against Crossref and OpenAlex like check_bib (exists, similar, not_found).
- zotero_add_by_doi: add a work by DOI to the user's library (not twice), optionally into a collection and with tags.
If a tool says there is no Zotero API key, tell the user to create one at https://www.zotero.org/settings/keys and enter it in the chat's MCP settings for the Zotero server.`

// zoteroExportCap bounds the items of one zotero_bibtex call.
const zoteroExportCap = 500

// NewZoteroServer builds the MCP server with the Zotero tools only; d.Zotero must be set.
func NewZoteroServer(d Deps) *mcp.Server {
	if d.Log == nil {
		d.Log = zap.NewNop().Sugar()
	}
	if d.Metrics == nil {
		d.Metrics = metrics.New()
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "dhbw-literature-mcp-zotero", Title: "Zotero library", Version: d.Version}, &mcp.ServerOptions{Instructions: zoteroInstructions})
	t := &toolset{d: d}
	addZoteroTool(t, s, &mcp.Tool{
		Name:        "zotero_search",
		Description: "Search the user's own Zotero library. Give words of the title, an author or a year in `query` (or leave it empty to list items), and optionally a `collection` (name or key), a `tag` or an `item_type`. Returns items with Zotero item key, title, authors, year, type, venue, volume, issue, pages, DOI, URL, citation key, tags and collection names, plus the total number of matches.",
		Annotations: readOnly("Search Zotero library"),
	}, schema[zSearchIn](nil), t.zSearch)
	addZoteroTool(t, s, &mcp.Tool{
		Name:        "zotero_collections",
		Description: "List the collections of the user's Zotero library (key, name, parent collection, number of items) and the group libraries the API key can see (id, name, whether it may read them). Use a collection's name or key in the other Zotero tools, a group's id or name as `library`.",
		Annotations: readOnly("Zotero collections"),
	}, schema[zLibIn](nil), t.zCollections)
	addZoteroTool(t, s, &mcp.Tool{
		Name:        "zotero_bibtex",
		Description: fmt.Sprintf("Export BibTeX (or BibLaTeX with format=biblatex) from the user's Zotero library: for the given `item_keys`, or for all items of a `collection` (name or key; with include_subcollections also the items of its subcollections). Entries use the citation keys set in Zotero or Better BibTeX. At most %d items per call; the answer says how many were left out.", zoteroExportCap),
		Annotations: readOnly("Zotero BibTeX"),
	}, schema[zBibIn](func(s *jsonschema.Schema) {
		s.Properties["format"].Enum = []any{"bibtex", "biblatex"}
	}), t.zBibTeX)
	addZoteroTool(t, s, &mcp.Tool{
		Name:        "zotero_check",
		Description: fmt.Sprintf("Check items of the user's Zotero library against Crossref and OpenAlex, like check_bib: for the given `item_keys` or a whole `collection` (name or key). Each entry gets status exists, similar, not_found, unverifiable or skipped, with mismatches (given and correct value), the matching record and the Zotero item key, so the item can be corrected in Zotero. At most %d items per call.", d.Bib.MaxEntries),
		Annotations: readOnly("Check Zotero items"),
	}, schema[zCheckIn](nil), t.zCheck)
	f := false
	addZoteroTool(t, s, &mcp.Tool{
		Name:        "zotero_add_by_doi",
		Description: "Add a work to the user's own Zotero library by its DOI (metadata from Crossref or OpenAlex), optionally into a `collection` (name or key) and with `tags`. If the work is already in the library, no second item is created: it is put into the given collection if it is not there yet, else returned unchanged. Needs an API key with write access.",
		Annotations: &mcp.ToolAnnotations{Title: "Add to Zotero by DOI", ReadOnlyHint: false, DestructiveHint: &f, IdempotentHint: true, OpenWorldHint: &f},
	}, schema[zAddIn](nil), t.zAdd)
	return s
}

// addZoteroTool is addTool with the request's Zotero API key moved from the HTTP header into the context.
func addZoteroTool[In, Out any](t *toolset, s *mcp.Server, tool *mcp.Tool, in *jsonschema.Schema, h func(context.Context, In) (Out, error)) {
	tool.InputSchema = in
	name := tool.Name
	mcp.AddTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, input In) (*mcp.CallToolResult, Out, error) {
		key := ""
		if req != nil && req.Extra != nil {
			key = zotero.KeyFromHeader(req.Extra.Header)
		}
		ctx = zotero.WithKey(ctx, key)
		start := time.Now()
		out, err := h(ctx, input)
		outcome := "ok"
		if err != nil {
			outcome = "error"
		}
		d := time.Since(start)
		t.d.Metrics.ToolCalls.Inc(name, outcome)
		t.d.Metrics.ToolDuration.Observe(d.Seconds(), name)
		t.d.Log.Infow("tool call", "tool", name, "outcome", outcome, "ms", d.Milliseconds())
		if err != nil {
			t.d.Log.Debugw("tool error", "tool", name, "error", err)
		}
		return nil, out, err
	})
}

// zLib checks the key and resolves the library.
func (t *toolset) zLib(ctx context.Context, which string) (zotero.Access, zotero.Library, error) {
	a, err := t.d.Zotero.Key(ctx)
	if err != nil {
		return zotero.Access{}, zotero.Library{}, err
	}
	lib, err := t.d.Zotero.Library(ctx, a, which)
	return a, lib, err
}

// --- zotero_search

type zSearchIn struct {
	Query      string `json:"query,omitempty" jsonschema:"words from the title, an author's name or a year; empty lists the items (newest changes first)"`
	Fulltext   bool   `json:"fulltext,omitempty" jsonschema:"also search all fields and the full text of PDFs, not only title, creators and year"`
	Collection string `json:"collection,omitempty" jsonschema:"only items in this collection: its name (case-insensitive) or key"`
	Tag        string `json:"tag,omitempty" jsonschema:"only items with this tag"`
	ItemType   string `json:"item_type,omitempty" jsonschema:"only this Zotero item type, e.g. journalArticle, conferencePaper, book, bookSection, thesis, report, preprint, webpage"`
	Limit      int    `json:"limit,omitempty" jsonschema:"number of results, 1 to 50, default 20"`
	Library    string `json:"library,omitempty" jsonschema:"empty for the user's own library, or a group library's id or name"`
}

type zSearchOut struct {
	Library string        `json:"library" jsonschema:"the library searched"`
	Total   int           `json:"total" jsonschema:"number of matching items in the library"`
	Results []zotero.Item `json:"results"`
}

func (t *toolset) zSearch(ctx context.Context, in zSearchIn) (zSearchOut, error) {
	in.Query = strings.TrimSpace(in.Query)
	if len(in.Query) > 500 || len(in.Tag) > 500 || len(in.Collection) > 500 || len(in.ItemType) > 100 {
		return zSearchOut{}, errors.New("an argument is too long (at most 500 characters)")
	}
	_, lib, err := t.zLib(ctx, in.Library)
	if err != nil {
		return zSearchOut{}, err
	}
	var cols []zotero.Collection
	q := zotero.Query{Q: in.Query, Everything: in.Fulltext, Tag: strings.TrimSpace(in.Tag), ItemType: strings.TrimSpace(in.ItemType), Limit: clamp(in.Limit, 1, 50, 20)}
	if in.Collection != "" {
		if cols, err = t.d.Zotero.Collections(ctx, lib); err != nil {
			return zSearchOut{}, err
		}
		c, err := zotero.FindCollection(cols, in.Collection)
		if err != nil {
			return zSearchOut{}, err
		}
		q.Collection = c.Key
	}
	items, total, err := t.d.Zotero.Items(ctx, lib, q)
	if err != nil {
		return zSearchOut{}, err
	}
	if cols == nil && hasCollections(items) {
		if cols, err = t.d.Zotero.Collections(ctx, lib); err != nil {
			return zSearchOut{}, err
		}
	}
	zotero.NameCollections(items, cols)
	return zSearchOut{Library: lib.Name, Total: total, Results: items}, nil
}

func hasCollections(items []zotero.Item) bool {
	for _, it := range items {
		if len(it.CollectionKeys) > 0 {
			return true
		}
	}
	return false
}

// --- zotero_collections

type zLibIn struct {
	Library string `json:"library,omitempty" jsonschema:"empty for the user's own library, or a group library's id or name"`
}

type zCollectionsOut struct {
	Library     string              `json:"library"`
	Collections []zotero.Collection `json:"collections"`
	Groups      []zotero.Group      `json:"groups,omitempty" jsonschema:"group libraries the API key can see"`
}

func (t *toolset) zCollections(ctx context.Context, in zLibIn) (zCollectionsOut, error) {
	a, lib, err := t.zLib(ctx, in.Library)
	if err != nil {
		return zCollectionsOut{}, err
	}
	cols, err := t.d.Zotero.Collections(ctx, lib)
	if err != nil {
		return zCollectionsOut{}, err
	}
	groups, err := t.d.Zotero.Groups(ctx, a)
	if err != nil {
		return zCollectionsOut{}, err
	}
	if cols == nil {
		cols = []zotero.Collection{}
	}
	return zCollectionsOut{Library: lib.Name, Collections: cols, Groups: groups}, nil
}

// --- zotero_bibtex

type zSelect struct {
	ItemKeys              []string `json:"item_keys,omitempty" jsonschema:"Zotero item keys (from zotero_search), e.g. ['ABCD2345']"`
	Collection            string   `json:"collection,omitempty" jsonschema:"a collection's name (case-insensitive) or key, instead of item_keys"`
	IncludeSubcollections bool     `json:"include_subcollections,omitempty" jsonschema:"with collection: also the items of its subcollections"`
	Library               string   `json:"library,omitempty" jsonschema:"empty for the user's own library, or a group library's id or name"`
}

type zBibIn struct {
	zSelect
	Format string `json:"format,omitempty" jsonschema:"bibtex (default) or biblatex"`
}

type zBibOut struct {
	BibTeX   string               `json:"bibtex"`
	Count    int                  `json:"count" jsonschema:"number of entries"`
	Entries  []zotero.ExportEntry `json:"entries" jsonschema:"citation key per Zotero item"`
	LeftOut  int                  `json:"left_out,omitempty" jsonschema:"items not exported because of the per-call limit"`
	Missing  []string             `json:"missing,omitempty" jsonschema:"item keys that are not in the library"`
	NoExport int                  `json:"no_export,omitempty" jsonschema:"items Zotero gave no entry for"`
	Warnings []string             `json:"warnings,omitempty" jsonschema:"problems to fix before compiling, e.g. emoji that pdfLaTeX cannot typeset"`
}

// zExport resolves the selection and exports it.
func (t *toolset) zExport(ctx context.Context, in zSelect, format string, limit int) (zotero.Export, error) {
	if len(in.ItemKeys) == 0 && strings.TrimSpace(in.Collection) == "" {
		return zotero.Export{}, errors.New("give item_keys or a collection")
	}
	if len(in.ItemKeys) > 0 && strings.TrimSpace(in.Collection) != "" {
		return zotero.Export{}, errors.New("give either item_keys or a collection, not both")
	}
	var sel zotero.Selection
	seen := map[string]bool{}
	for _, k := range in.ItemKeys {
		k = strings.ToUpper(strings.TrimSpace(k))
		if !zotero.IsItemKey(k) {
			return zotero.Export{}, fmt.Errorf("%q is not a Zotero item key (8 letters and digits, from zotero_search)", k)
		}
		if !seen[k] {
			seen[k] = true
			sel.ItemKeys = append(sel.ItemKeys, k)
		}
	}
	_, lib, err := t.zLib(ctx, in.Library)
	if err != nil {
		return zotero.Export{}, err
	}
	if in.Collection != "" {
		cols, err := t.d.Zotero.Collections(ctx, lib)
		if err != nil {
			return zotero.Export{}, err
		}
		c, err := zotero.FindCollection(cols, in.Collection)
		if err != nil {
			return zotero.Export{}, err
		}
		sel.Collections = []string{c.Key}
		if in.IncludeSubcollections {
			sel.Collections = zotero.Subcollections(cols, c.Key)
		}
	}
	return t.d.Zotero.Export(ctx, lib, sel, format, limit)
}

func (t *toolset) zBibTeX(ctx context.Context, in zBibIn) (zBibOut, error) {
	format := in.Format
	switch format {
	case "":
		format = "bibtex"
	case "bibtex", "biblatex":
	default:
		return zBibOut{}, fmt.Errorf("unknown format %q: use bibtex or biblatex", format)
	}
	ex, err := t.zExport(ctx, in.zSelect, format, zoteroExportCap)
	if err != nil {
		return zBibOut{}, err
	}
	entries := ex.Entries
	if entries == nil {
		entries = []zotero.ExportEntry{}
	}
	return zBibOut{BibTeX: ex.Text, Count: len(ex.Entries), Entries: entries, LeftOut: ex.LeftOut, Missing: ex.Missing, NoExport: ex.NoExport, Warnings: emojiWarnings(ex.Text)}, nil
}

// --- zotero_check

type zCheckIn struct {
	zSelect
}

type zCheckEntry struct {
	ItemKey string `json:"item_key,omitempty" jsonschema:"Zotero item key of the entry"`
	verify.EntryResult
}

type zCheckOut struct {
	Summary     map[string]int `json:"summary" jsonschema:"number of entries per status"`
	Entries     []zCheckEntry  `json:"entries"`
	ParseErrors []string       `json:"parse_errors,omitempty" jsonschema:"entries that could not be parsed, with their line"`
	NotChecked  int            `json:"not_checked_over_limit,omitempty" jsonschema:"items beyond the per-call limit, not checked"`
	Missing     []string       `json:"missing,omitempty" jsonschema:"item keys that are not in the library"`
}

func (t *toolset) zCheck(ctx context.Context, in zCheckIn) (zCheckOut, error) {
	limit := t.d.Bib.MaxEntries
	if limit <= 0 {
		limit = 50
	}
	ex, err := t.zExport(ctx, in.zSelect, "bibtex", limit)
	if err != nil {
		return zCheckOut{}, err
	}
	out := zCheckOut{Summary: map[string]int{}, Entries: []zCheckEntry{}, NotChecked: ex.LeftOut, Missing: ex.Missing}
	if len(ex.Entries) == 0 {
		return out, nil
	}
	rep := t.d.Verifier.CheckBib(ctx, ex.Text, t.d.Bib)
	byKey := map[string]string{}
	for _, e := range ex.Entries {
		if _, dup := byKey[e.Key]; !dup {
			byKey[e.Key] = e.ItemKey
		}
	}
	for i, r := range rep.Entries {
		item := byKey[r.Key]
		// Entries come back in export order, which also tells apart items that share a citation key.
		if i < len(ex.Entries) && ex.Entries[i].Key == r.Key {
			item = ex.Entries[i].ItemKey
		}
		out.Entries = append(out.Entries, zCheckEntry{ItemKey: item, EntryResult: r})
	}
	out.Summary, out.ParseErrors = rep.Summary, rep.ParseErrors
	out.NotChecked += rep.NotChecked
	return out, nil
}

// --- zotero_add_by_doi

type zAddIn struct {
	DOI        string   `json:"doi" jsonschema:"the DOI, e.g. 10.1145/3065386 or https://doi.org/10.1145/3065386 (an arXiv ID also works)"`
	Collection string   `json:"collection,omitempty" jsonschema:"add it to this collection of the user's library (name or key)"`
	Tags       []string `json:"tags,omitempty" jsonschema:"tags to give the new item"`
}

type zAddOut struct {
	Status string      `json:"status" jsonschema:"added, added_to_collection (it was already in the library and was put into the collection) or already_in_library (nothing was changed)"`
	Item   zotero.Item `json:"item"`
	Note   string      `json:"note,omitempty"`
}

func (t *toolset) zAdd(ctx context.Context, in zAddIn) (zAddOut, error) {
	if len(in.Tags) > 50 || len(in.Collection) > 500 {
		return zAddOut{}, errors.New("too many tags or collection name too long")
	}
	doi := sources.NormalizeDOI(in.DOI)
	if doi == "" {
		if d, _, err := resolveID(in.DOI); err == nil && d != "" {
			doi = d
		} else {
			return zAddOut{}, fmt.Errorf("%q is not a DOI", in.DOI)
		}
	}
	a, err := t.d.Zotero.Key(ctx)
	if err != nil {
		return zAddOut{}, err
	}
	if !a.Write {
		return zAddOut{}, errors.New("The Zotero API key is read-only: to add items, allow write access for it at https://www.zotero.org/settings/keys (or create a new key with write access) and enter it in the chat's MCP settings.")
	}
	lib, err := t.d.Zotero.Library(ctx, a, "")
	if err != nil {
		return zAddOut{}, err
	}
	var cols []zotero.Collection
	var col zotero.Collection
	if strings.TrimSpace(in.Collection) != "" {
		if cols, err = t.d.Zotero.Collections(ctx, lib); err != nil {
			return zAddOut{}, err
		}
		if col, err = zotero.FindCollection(cols, in.Collection); err != nil {
			return zAddOut{}, err
		}
	}
	var w *sources.Work
	if t.d.Crossref != nil {
		if w, err = t.d.Crossref.Work(ctx, doi); err != nil {
			w = nil
		}
	}
	if w == nil && t.d.OpenAlex != nil {
		if w, err = t.d.OpenAlex.Work(ctx, doi); err != nil {
			return zAddOut{}, err
		}
	}
	if w == nil || w.Title == "" {
		return zAddOut{}, fmt.Errorf("DOI %s was found neither in Crossref nor in OpenAlex, so there is no metadata to add", doi)
	}
	// Zotero's quick search does not look into the DOI field, so the library is searched by the work's title and the hits are compared by DOI (or, for an item without DOI, by title and year).
	found, _, err := t.d.Zotero.Items(ctx, lib, zotero.Query{Q: titleQuery(w.Title), Limit: 50})
	if err != nil {
		return zAddOut{}, err
	}
	for _, it := range found {
		if sameWork(it, doi, w) {
			if cols == nil && len(it.CollectionKeys) > 0 {
				if cols, err = t.d.Zotero.Collections(ctx, lib); err != nil {
					return zAddOut{}, err
				}
			}
			items := []zotero.Item{it}
			zotero.NameCollections(items, cols)
			if col.Key != "" && !slices.Contains(it.CollectionKeys, col.Key) {
				if err := t.d.Zotero.AddToCollection(ctx, lib, it, col.Key); err != nil {
					return zAddOut{}, err
				}
				items[0].Collections = append(items[0].Collections, col.Name)
				return zAddOut{Status: "added_to_collection", Item: items[0], Note: "This work was already in the library; it is now also in the collection " + col.Name + " (no second item was created)."}, nil
			}
			return zAddOut{Status: "already_in_library", Item: items[0], Note: "This work is already in the library; nothing was added."}, nil
		}
	}
	var colKeys []string
	if col.Key != "" {
		colKeys = []string{col.Key}
	}
	item := zotero.ItemFromWork(*w, colKeys, in.Tags)
	key, err := t.d.Zotero.CreateItem(ctx, lib, item)
	if err != nil {
		return zAddOut{}, err
	}
	field := func(names ...string) string {
		for _, n := range names {
			if v, ok := item[n].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	out := zAddOut{Status: "added", Item: zotero.Item{Key: key, Title: w.Title, Authors: sources.ShortAuthors(w.Authors, 5), Year: w.Year, ItemType: item["itemType"].(string), Venue: field("publicationTitle", "proceedingsTitle", "bookTitle", "repository", "university", "institution"), Volume: field("volume"), Issue: field("issue"), Pages: field("pages"), DOI: doi}}
	for _, tg := range in.Tags {
		if tg = strings.TrimSpace(tg); tg != "" {
			out.Item.Tags = append(out.Item.Tags, tg)
		}
	}
	if col.Key != "" {
		out.Item.Collections = []string{col.Name}
	}
	out.Note = "Added to the user library with metadata from " + w.Source + "; check it in Zotero (e.g. full first names, publisher)."
	return out, nil
}

// titleQuery is the start of a title for Zotero's quick search, which joins words with AND: at most eight words, without punctuation that could keep a word from matching.
func titleQuery(title string) string {
	words := strings.FieldsFunc(title, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) > 8 {
		words = words[:8]
	}
	return strings.Join(words, " ")
}

// sameWork tells whether a library item is the work being added: the same DOI, or, when the item has no DOI, the same title (folded) and a year at most one off.
func sameWork(it zotero.Item, doi string, w *sources.Work) bool {
	if d := sources.NormalizeDOI(it.DOI); d != "" {
		return strings.EqualFold(d, doi)
	}
	if textmatch.Fold(it.Title) != textmatch.Fold(w.Title) {
		return false
	}
	return it.Year == 0 || w.Year == 0 || (it.Year-w.Year <= 1 && w.Year-it.Year <= 1)
}

var entryKeyRE = regexp.MustCompile(`^@\w+\s*[{(]\s*([^,\s]+)`)

// emojiWarnings names the entries with emoji or other symbols outside the Basic Multilingual Plane (e.g. the parrot in "Stochastic Parrots"): pdfLaTeX stops at them, LuaLaTeX and XeLaTeX need a font that has them.
func emojiWarnings(bib string) []string {
	var out []string
	for _, entry := range strings.Split("\n"+bib, "\n@")[1:] {
		bad := ""
		for _, r := range entry {
			if r > 0xFFFF || (r >= 0x2600 && r <= 0x27BF) || r == 0xFE0F {
				bad = string(r)
				break
			}
		}
		if bad == "" {
			continue
		}
		key := "?"
		if m := entryKeyRE.FindStringSubmatch("@" + entry); m != nil {
			key = m[1]
		}
		out = append(out, fmt.Sprintf("%s contains %q (emoji or symbol): pdfLaTeX stops at it; remove it from the entry (e.g. in Zotero) or compile with LuaLaTeX or XeLaTeX and a font that has it", key, bad))
	}
	return out
}
