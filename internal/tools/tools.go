// Package tools registers the MCP tools: search_literature, get_work, bibtex_for_doi, verify_reference, check_bib, get_citations and get_references on the public server, and zotero_search, zotero_collections, zotero_bibtex, zotero_check and zotero_add_by_doi on the Zotero server. Inputs and outputs are small, flat and described for small models; tool errors come back as tool results with IsError, in plain words.
package tools

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pfisterer/literature-mcp/internal/metrics"
	"github.com/pfisterer/literature-mcp/internal/sources"
	"github.com/pfisterer/literature-mcp/internal/upstream"
	"github.com/pfisterer/literature-mcp/internal/verify"
	"github.com/pfisterer/literature-mcp/internal/zotero"
	"go.uber.org/zap"
)

// Deps are what the tools use. Arxiv and SemanticScholar may be nil (then source=arxiv/semantic_scholar reports them as unavailable).
type Deps struct {
	OpenAlex        *sources.OpenAlex
	Crossref        *sources.Crossref
	DOIOrg          *sources.DOIOrg
	Arxiv           *sources.Arxiv
	SemanticScholar *sources.SemanticScholar
	Verifier        *verify.Verifier
	// Zotero is used by the Zotero server (NewZoteroServer) only.
	Zotero *zotero.Client
	Bib    verify.BibOptions
	// MaxBibBytes bounds the BibTeX text of check_bib.
	MaxBibBytes int
	Metrics     *metrics.Metrics
	Log         *zap.SugaredLogger
	Version     string
}

const instructions = `Tools for academic writing: find literature, look up works, get BibTeX and check that references exist.
- search_literature: find works on a topic (OpenAlex; optionally arXiv or Semantic Scholar).
- get_work: details and abstract of one work by DOI, OpenAlex ID or arXiv ID.
- bibtex_for_doi: a BibTeX entry for a DOI.
- verify_reference: check one reference (title, authors, year, DOI, venue, pages, volume, issue); status exists, similar or not_found, with mismatches that give the given and the correct value.
- check_bib: check every entry of a BibTeX file the same way.
- get_citations / get_references: works citing a work / cited by a work.
Never present a reference as real unless a tool found it.`

// NewServer builds the MCP server with all tools.
func NewServer(d Deps) *mcp.Server {
	if d.Log == nil {
		d.Log = zap.NewNop().Sugar()
	}
	if d.Metrics == nil {
		d.Metrics = metrics.New()
	}
	if d.MaxBibBytes <= 0 {
		d.MaxBibBytes = 512 << 10
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "dhbw-literature-mcp", Title: "Literature search and reference check", Version: d.Version}, &mcp.ServerOptions{Instructions: instructions})
	t := &toolset{d: d}

	addTool(t, s, &mcp.Tool{
		Name:        "search_literature",
		Description: "Search scholarly literature by keywords or title. Returns up to `limit` works with title, authors, year, venue, DOI, citation count and an open-access link. Default source is OpenAlex (all disciplines); use source=arxiv for preprints, semantic_scholar or all to combine.",
		Annotations: readOnly("Search literature"),
	}, schema[searchIn](func(s *jsonschema.Schema) {
		s.Properties["type"].Enum = anySlice(sources.WorkTypes)
		s.Properties["source"].Enum = []any{"openalex", "arxiv", "semantic_scholar", "all"}
	}), t.search)
	addTool(t, s, &mcp.Tool{
		Name:        "get_work",
		Description: "Get one work's metadata: title, authors, year, venue, DOI, abstract (if available), citation count, open-access link and number of references. Accepts a DOI, a doi.org link, an OpenAlex ID (W…) or an arXiv ID.",
		Annotations: readOnly("Get work"),
	}, schema[idIn](nil), t.getWork)
	addTool(t, s, &mcp.Tool{
		Name:        "bibtex_for_doi",
		Description: "Get a BibTeX entry for a DOI from the DOI registry, with a normalized citation key like krizhevsky2017imagenet.",
		Annotations: readOnly("BibTeX for DOI"),
	}, schema[doiIn](nil), t.bibtex)
	addTool(t, s, &mcp.Tool{
		Name:        "verify_reference",
		Description: "Check whether a reference really exists and is cited correctly (Crossref and OpenAlex). Give the title and, if known, authors, year, DOI, venue (journal or booktitle), pages, volume and issue. Returns status exists, similar (details differ, see mismatches) or not_found (likely invented or not indexed), the best matching record and a confidence. Each mismatch names the field, the given value and the record's value (title, authors, year, venue, pages, volume, issue, DOI), so the reference can be corrected; a preprint cited instead of the published version is explained. Tolerates small typos and different spellings of the same venue; fields the record lacks are not compared.",
		Annotations: readOnly("Verify reference"),
	}, schema[verifyIn](nil), t.verifyRef)
	addTool(t, s, &mcp.Tool{
		Name:        "check_bib",
		Description: fmt.Sprintf("Check every entry of a BibTeX text (e.g. a .bib file): each entry gets status exists, similar, not_found, unverifiable or skipped, with mismatches and the matching record (title, year, venue, volume, issue, pages, DOI). Title, authors, year, DOI, journal/booktitle, pages, volume and number are compared with the record; each mismatch gives the entry's and the record's value, so the entry can be corrected. At most %d entries per call; split longer files.", d.Bib.MaxEntries),
		Annotations: readOnly("Check BibTeX"),
	}, schema[bibIn](nil), t.checkBib)
	addTool(t, s, &mcp.Tool{
		Name:        "get_citations",
		Description: "List works that cite the given work (most cited first), from OpenAlex. Accepts a DOI or OpenAlex ID.",
		Annotations: readOnly("Citing works"),
	}, schema[citeIn](nil), t.citations)
	addTool(t, s, &mcp.Tool{
		Name:        "get_references",
		Description: "List works that the given work cites (its reference list, most cited first), from OpenAlex. Accepts a DOI or OpenAlex ID.",
		Annotations: readOnly("Referenced works"),
	}, schema[citeIn](nil), t.references)
	return s
}

func readOnly(title string) *mcp.ToolAnnotations {
	f := false
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &f}
}

func anySlice(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// schema infers the input schema of T and lets edit add enums.
func schema[T any](edit func(*jsonschema.Schema)) *jsonschema.Schema {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	if edit != nil {
		edit(s)
	}
	return s
}

type toolset struct {
	d Deps
}

// addTool registers a handler with metrics and a log line that has no inputs (privacy: queries and titles are not logged).
func addTool[In, Out any](t *toolset, s *mcp.Server, tool *mcp.Tool, in *jsonschema.Schema, h func(context.Context, In) (Out, error)) {
	tool.InputSchema = in
	name := tool.Name
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, Out, error) {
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

// --- search_literature

type searchIn struct {
	Query          string `json:"query" jsonschema:"keywords or a title, e.g. 'retrieval augmented generation evaluation'"`
	YearFrom       int    `json:"year_from,omitempty" jsonschema:"earliest publication year"`
	YearTo         int    `json:"year_to,omitempty" jsonschema:"latest publication year"`
	Type           string `json:"type,omitempty" jsonschema:"only this kind of work (OpenAlex only)"`
	OpenAccessOnly bool   `json:"open_access_only,omitempty" jsonschema:"only works that are freely readable"`
	Limit          int    `json:"limit,omitempty" jsonschema:"number of results, 1 to 20, default 10"`
	Source         string `json:"source,omitempty" jsonschema:"openalex (default), arxiv, semantic_scholar, or all"`
}

type searchOut struct {
	Results  []sources.Work `json:"results"`
	Total    int            `json:"total,omitempty" jsonschema:"number of hits in OpenAlex"`
	Sources  []string       `json:"sources" jsonschema:"sources that answered"`
	Warnings []string       `json:"warnings,omitempty"`
}

func clamp(n, lo, hi, def int) int {
	if n <= 0 {
		return def
	}
	return min(max(n, lo), hi)
}

func (t *toolset) search(ctx context.Context, in searchIn) (searchOut, error) {
	in.Query = strings.TrimSpace(in.Query)
	if in.Query == "" {
		return searchOut{}, errors.New("query is empty")
	}
	if len(in.Query) > 500 {
		return searchOut{}, errors.New("query is too long (at most 500 characters)")
	}
	sq := sources.SearchQuery{Query: in.Query, YearFrom: in.YearFrom, YearTo: in.YearTo, Type: in.Type, OpenAccessOnly: in.OpenAccessOnly, Limit: clamp(in.Limit, 1, 20, 10)}
	src := in.Source
	if src == "" {
		src = "openalex"
	}
	type part struct {
		name  string
		works []sources.Work
		total int
		err   error
	}
	var run []string
	switch src {
	case "openalex", "arxiv", "semantic_scholar":
		run = []string{src}
	case "all":
		run = []string{"openalex", "arxiv", "semantic_scholar"}
	default:
		return searchOut{}, fmt.Errorf("unknown source %q: use openalex, arxiv, semantic_scholar or all", src)
	}
	parts := make([]part, len(run))
	var wg sync.WaitGroup
	for i, name := range run {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := part{name: name}
			switch name {
			case "openalex":
				p.works, p.total, p.err = t.d.OpenAlex.Search(ctx, sq)
				if p.err != nil && upstream.RateLimited(p.err) && t.d.Crossref != nil {
					// OpenAlex' daily budget is spent: Crossref is free and covers most DOIs.
					ws, total, err := t.d.Crossref.Find(ctx, sq)
					if err == nil {
						p = part{name: "crossref", works: ws, total: total, err: errors.New("openalex: rate limit or daily budget reached, results come from Crossref (no open-access filter)")}
					}
				}
			case "arxiv":
				if t.d.Arxiv == nil {
					p.err = errors.New("arxiv: not configured")
					break
				}
				p.works, p.err = t.d.Arxiv.Search(ctx, sq)
			case "semantic_scholar":
				if t.d.SemanticScholar == nil {
					p.err = errors.New("semantic_scholar: not configured")
					break
				}
				p.works, p.err = t.d.SemanticScholar.Search(ctx, sq)
			}
			parts[i] = p
		}()
	}
	wg.Wait()
	out := searchOut{Results: []sources.Work{}, Sources: []string{}}
	var lists [][]sources.Work
	for _, p := range parts {
		if p.err != nil {
			out.Warnings = append(out.Warnings, p.err.Error())
		}
		if p.works != nil {
			out.Sources = append(out.Sources, p.name)
			lists = append(lists, p.works)
		}
		if p.name == "openalex" || p.name == "crossref" {
			out.Total = p.total
		}
	}
	if len(lists) == 0 {
		return searchOut{}, fmt.Errorf("no source could be searched: %s", strings.Join(out.Warnings, "; "))
	}
	for _, w := range interleave(lists, sq.Limit) {
		out.Results = append(out.Results, w.Compact(5))
	}
	return out, nil
}

// interleave merges result lists round-robin, dropping works seen before (same DOI, arXiv ID or folded title), up to limit.
func interleave(lists [][]sources.Work, limit int) []sources.Work {
	seen := map[string]bool{}
	var out []sources.Work
	for i := 0; len(out) < limit; i++ {
		any := false
		for _, l := range lists {
			if i >= len(l) || len(out) >= limit {
				continue
			}
			any = true
			w := l[i]
			keys := []string{"t:" + strings.ToLower(strings.Join(strings.Fields(w.Title), " "))}
			if w.DOI != "" {
				keys = append(keys, "d:"+w.DOI)
			}
			if w.ArxivID != "" {
				keys = append(keys, "a:"+w.ArxivID, "d:10.48550/arxiv."+strings.ToLower(w.ArxivID))
			}
			dup := false
			for _, k := range keys {
				dup = dup || seen[k]
			}
			if dup {
				continue
			}
			for _, k := range keys {
				seen[k] = true
			}
			out = append(out, w)
		}
		if !any {
			break
		}
	}
	return out
}

// --- get_work

type idIn struct {
	ID string `json:"id" jsonschema:"DOI (10.1145/3065386), doi.org link, OpenAlex ID (W2626778328) or arXiv ID (1706.03762)"`
}

type workOut struct {
	sources.Work
	ReferencesCount int `json:"references_count,omitempty" jsonschema:"number of works in its reference list"`
}

var (
	arxivNew = regexp.MustCompile(`^(?i:arxiv:)?(\d{4}\.\d{4,5})(v\d+)?$`)
	arxivOld = regexp.MustCompile(`^(?i:arxiv:)?([a-z\-]+(\.[A-Z]{2})?/\d{7})(v\d+)?$`)
	oaID     = regexp.MustCompile(`^(?i:https://openalex\.org/)?([Ww]\d+)$`)
)

// resolveID turns what the user gave into a DOI or an OpenAlex ID.
func resolveID(id string) (doi, openalex string, err error) {
	id = strings.TrimSpace(id)
	if d := sources.NormalizeDOI(id); d != "" {
		return d, "", nil
	}
	if m := oaID.FindStringSubmatch(id); m != nil {
		return "", strings.ToUpper(m[1]), nil
	}
	low := strings.TrimPrefix(strings.TrimPrefix(id, "https://arxiv.org/abs/"), "http://arxiv.org/abs/")
	if m := arxivNew.FindStringSubmatch(low); m != nil {
		return "10.48550/arxiv." + m[1], "", nil
	}
	if m := arxivOld.FindStringSubmatch(low); m != nil {
		return "10.48550/arxiv." + strings.ToLower(m[1]), "", nil
	}
	return "", "", fmt.Errorf("%q is not a DOI, OpenAlex ID or arXiv ID", id)
}

func (t *toolset) lookup(ctx context.Context, id string) (*sources.Work, error) {
	doi, oa, err := resolveID(id)
	if err != nil {
		return nil, err
	}
	key := oa
	if doi != "" {
		key = doi
	}
	w, err := t.d.OpenAlex.Work(ctx, key)
	if w == nil && doi != "" && t.d.Crossref != nil {
		cw, cerr := t.d.Crossref.Work(ctx, doi)
		if cw != nil {
			return cw, nil
		}
		if err == nil {
			err = cerr
		}
	}
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, fmt.Errorf("no work found for %q", id)
	}
	return w, nil
}

func (t *toolset) getWork(ctx context.Context, in idIn) (workOut, error) {
	w, err := t.lookup(ctx, in.ID)
	if err != nil {
		return workOut{}, err
	}
	out := workOut{Work: *w, ReferencesCount: w.ReferencesCount}
	out.Authors = sources.ShortAuthors(out.Authors, 20)
	return out, nil
}

// --- bibtex_for_doi

type doiIn struct {
	DOI string `json:"doi" jsonschema:"the DOI, e.g. 10.1145/3065386 or https://doi.org/10.1145/3065386"`
}

type bibtexOut struct {
	Key    string `json:"key" jsonschema:"citation key"`
	BibTeX string `json:"bibtex"`
}

func (t *toolset) bibtex(ctx context.Context, in doiIn) (bibtexOut, error) {
	doi := sources.NormalizeDOI(in.DOI)
	if doi == "" {
		if d, _, err := resolveID(in.DOI); err == nil && d != "" {
			doi = d
		} else {
			return bibtexOut{}, fmt.Errorf("%q is not a DOI", in.DOI)
		}
	}
	entry, key, found, err := t.d.DOIOrg.BibTeX(ctx, doi)
	if err != nil {
		return bibtexOut{}, err
	}
	if !found {
		return bibtexOut{}, fmt.Errorf("DOI %s is not registered", doi)
	}
	return bibtexOut{Key: key, BibTeX: entry}, nil
}

// --- verify_reference

type verifyIn struct {
	Title   string   `json:"title,omitempty" jsonschema:"title of the cited work"`
	Authors []string `json:"authors,omitempty" jsonschema:"author names, one per item, e.g. ['Vaswani', 'Noam Shazeer']"`
	Year    int      `json:"year,omitempty" jsonschema:"publication year"`
	DOI     string   `json:"doi,omitempty" jsonschema:"DOI, if the reference has one"`
	Venue   string   `json:"venue,omitempty" jsonschema:"journal or proceedings (BibTeX journal or booktitle), if cited; compared with the record's venue"`
	Pages   string   `json:"pages,omitempty" jsonschema:"page range as cited, e.g. '4171--4186'; compared with the record's pages"`
	Volume  string   `json:"volume,omitempty" jsonschema:"volume as cited; compared with the record's volume"`
	Issue   string   `json:"issue,omitempty" jsonschema:"issue (BibTeX number) as cited; compared with the record's issue"`
}

func (t *toolset) verifyRef(ctx context.Context, in verifyIn) (verify.Result, error) {
	if len(in.Title) > 1000 || len(in.Authors) > 100 || len(in.Venue) > 1000 || len(in.Pages) > 100 || len(in.Volume) > 100 || len(in.Issue) > 100 {
		return verify.Result{}, errors.New("reference too long")
	}
	return t.d.Verifier.Verify(ctx, verify.Reference{Title: in.Title, Authors: in.Authors, Year: in.Year, DOI: in.DOI, Venue: in.Venue, Pages: in.Pages, Volume: in.Volume, Issue: in.Issue})
}

// --- check_bib

type bibIn struct {
	BibTeX string `json:"bibtex" jsonschema:"the BibTeX text with one or more entries"`
}

func (t *toolset) checkBib(ctx context.Context, in bibIn) (verify.BibReport, error) {
	if strings.TrimSpace(in.BibTeX) == "" {
		return verify.BibReport{}, errors.New("bibtex is empty")
	}
	if len(in.BibTeX) > t.d.MaxBibBytes {
		return verify.BibReport{}, fmt.Errorf("bibtex is too long (%d bytes, at most %d); split it", len(in.BibTeX), t.d.MaxBibBytes)
	}
	rep := t.d.Verifier.CheckBib(ctx, in.BibTeX, t.d.Bib)
	if len(rep.Entries) == 0 && len(rep.ParseErrors) == 0 {
		return rep, errors.New("no BibTeX entries found")
	}
	return rep, nil
}

// --- get_citations / get_references

type citeIn struct {
	ID    string `json:"id" jsonschema:"DOI or OpenAlex ID of the work"`
	Limit int    `json:"limit,omitempty" jsonschema:"number of works, 1 to 50, default 10"`
}

type workRef struct {
	Title      string `json:"title"`
	DOI        string `json:"doi,omitempty"`
	OpenAlexID string `json:"openalex_id,omitempty"`
	Year       int    `json:"year,omitempty"`
}

type citeOut struct {
	Work    workRef        `json:"work" jsonschema:"the work asked about"`
	Total   int            `json:"total" jsonschema:"number of citing (or referenced) works in OpenAlex"`
	Results []sources.Work `json:"results"`
}

func (t *toolset) citeBase(ctx context.Context, id string) (*sources.Work, workRef, error) {
	w, err := t.lookup(ctx, id)
	if err != nil {
		return nil, workRef{}, err
	}
	if w.OpenAlexID == "" {
		return nil, workRef{}, fmt.Errorf("%q is not in OpenAlex, so its citations are unknown", id)
	}
	return w, workRef{Title: w.Title, DOI: w.DOI, OpenAlexID: w.OpenAlexID, Year: w.Year}, nil
}

func (t *toolset) citations(ctx context.Context, in citeIn) (citeOut, error) {
	w, ref, err := t.citeBase(ctx, in.ID)
	if err != nil {
		return citeOut{}, err
	}
	ws, total, err := t.d.OpenAlex.Citing(ctx, w.OpenAlexID, clamp(in.Limit, 1, 50, 10))
	if err != nil {
		return citeOut{}, err
	}
	return citeOut{Work: ref, Total: total, Results: compact(ws)}, nil
}

func (t *toolset) references(ctx context.Context, in citeIn) (citeOut, error) {
	w, ref, err := t.citeBase(ctx, in.ID)
	if err != nil {
		return citeOut{}, err
	}
	out := citeOut{Work: ref, Total: max(w.ReferencesCount, len(w.References)), Results: []sources.Work{}}
	if len(w.References) == 0 {
		return out, nil
	}
	ws, err := t.d.OpenAlex.ByIDs(ctx, w.References)
	if err != nil {
		return citeOut{}, err
	}
	if n := clamp(in.Limit, 1, 50, 10); len(ws) > n {
		ws = ws[:n]
	}
	out.Results = compact(ws)
	return out, nil
}

func compact(ws []sources.Work) []sources.Work {
	out := make([]sources.Work, len(ws))
	for i, w := range ws {
		out[i] = w.Compact(3)
	}
	return out
}
