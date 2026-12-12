package zotero

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/sources"
)

// apiItem is an item as GET .../items returns it (format=json), with the export format if include asked for it.
type apiItem struct {
	Key     string `json:"key"`
	Version int    `json:"version"`
	Meta    struct {
		ParsedDate string `json:"parsedDate"`
	} `json:"meta"`
	Data     itemData `json:"data"`
	BibTeX   string   `json:"bibtex"`
	BibLaTeX string   `json:"biblatex"`
}

type itemData struct {
	ItemType         string    `json:"itemType"`
	Title            string    `json:"title"`
	Creators         []creator `json:"creators"`
	Date             string    `json:"date"`
	PublicationTitle string    `json:"publicationTitle"`
	ProceedingsTitle string    `json:"proceedingsTitle"`
	BookTitle        string    `json:"bookTitle"`
	WebsiteTitle     string    `json:"websiteTitle"`
	BlogTitle        string    `json:"blogTitle"`
	ForumTitle       string    `json:"forumTitle"`
	Repository       string    `json:"repository"`
	University       string    `json:"university"`
	Institution      string    `json:"institution"`
	ConferenceName   string    `json:"conferenceName"`
	Volume           string    `json:"volume"`
	Issue            string    `json:"issue"`
	Pages            string    `json:"pages"`
	DOI              string    `json:"DOI"`
	URL              string    `json:"url"`
	Extra            string    `json:"extra"`
	CitationKey      string    `json:"citationKey"`
	Tags             []struct {
		Tag string `json:"tag"`
	} `json:"tags"`
	Collections []string `json:"collections"`
}

type creator struct {
	CreatorType string `json:"creatorType"`
	FirstName   string `json:"firstName,omitempty"`
	LastName    string `json:"lastName,omitempty"`
	Name        string `json:"name,omitempty"`
}

// Item is one library item as the tools show it.
type Item struct {
	Key         string   `json:"key" jsonschema:"Zotero item key, e.g. ABCD2345"`
	Title       string   `json:"title"`
	Authors     []string `json:"authors,omitempty" jsonschema:"author names; the last entry is 'et al. (N authors)' when the list was shortened"`
	Year        int      `json:"year,omitempty"`
	ItemType    string   `json:"item_type" jsonschema:"Zotero item type, e.g. journalArticle, conferencePaper, book"`
	Venue       string   `json:"venue,omitempty" jsonschema:"journal, proceedings, book or website"`
	Volume      string   `json:"volume,omitempty"`
	Issue       string   `json:"issue,omitempty"`
	Pages       string   `json:"pages,omitempty"`
	DOI         string   `json:"doi,omitempty"`
	URL         string   `json:"url,omitempty"`
	CitationKey string   `json:"citation_key,omitempty" jsonschema:"citation key set in Zotero (or by Better BibTeX), for \\cite{}"`
	Tags        []string `json:"tags,omitempty"`
	Collections []string `json:"collections,omitempty" jsonschema:"names of the collections the item is in"`

	// CollectionKeys are the keys behind Collections; Export is the item's BibTeX or BibLaTeX if asked for.
	CollectionKeys []string `json:"-"`
	// Version is the item's library version, needed to change it (If-Unmodified-Since-Version).
	Version int    `json:"-"`
	Export  string `json:"-"`
}

var (
	citeKeyRE  = regexp.MustCompile(`(?mi)^\s*(?:citation key|bibtex)\s*:\s*(\S+)\s*$`)
	extraDOIRE = regexp.MustCompile(`(?mi)^\s*DOI\s*:\s*(\S+)\s*$`)
	yearRE     = regexp.MustCompile(`\b(1[5-9]\d\d|2\d\d\d)\b`)
	// validKey is what BibTeX accepts as a key without trouble.
	validKey = regexp.MustCompile(`^[^\s,{}()"'#%~\\=]+$`)
)

// citationKey is the native citationKey field, else a "Citation Key: …" line in Extra as Better BibTeX writes it (or its older "bibtex: …").
func citationKey(d itemData) string {
	if k := strings.TrimSpace(d.CitationKey); k != "" && validKey.MatchString(k) {
		return k
	}
	if m := citeKeyRE.FindStringSubmatch(d.Extra); m != nil && validKey.MatchString(m[1]) {
		return m[1]
	}
	return ""
}

func (r apiItem) item() Item {
	d := r.Data
	it := Item{
		Key: r.Key, Title: strings.TrimSpace(d.Title), ItemType: d.ItemType,
		Volume: d.Volume, Issue: d.Issue, Pages: d.Pages, URL: d.URL,
		CitationKey: citationKey(d), CollectionKeys: d.Collections, Version: r.Version,
	}
	for _, v := range []string{d.PublicationTitle, d.ProceedingsTitle, d.BookTitle, d.WebsiteTitle, d.BlogTitle, d.ForumTitle, d.Repository, d.University, d.Institution, d.ConferenceName} {
		if v = strings.TrimSpace(v); v != "" {
			it.Venue = v
			break
		}
	}
	it.DOI = sources.NormalizeDOI(d.DOI)
	if it.DOI == "" {
		if m := extraDOIRE.FindStringSubmatch(d.Extra); m != nil {
			it.DOI = sources.NormalizeDOI(m[1])
		}
	}
	if m := yearRE.FindString(r.Meta.ParsedDate); m != "" {
		it.Year, _ = strconv.Atoi(m)
	} else if m := yearRE.FindString(d.Date); m != "" {
		it.Year, _ = strconv.Atoi(m)
	}
	var authors, others []string
	for _, c := range d.Creators {
		n := strings.TrimSpace(c.Name)
		if n == "" {
			n = strings.TrimSpace(c.FirstName + " " + c.LastName)
		}
		if n == "" {
			continue
		}
		if c.CreatorType == "author" {
			authors = append(authors, n)
		} else {
			others = append(others, n)
		}
	}
	if len(authors) == 0 {
		authors = others
	}
	it.Authors = sources.ShortAuthors(authors, 5)
	for _, t := range d.Tags {
		it.Tags = append(it.Tags, t.Tag)
	}
	it.Export = r.BibTeX
	if it.Export == "" {
		it.Export = r.BibLaTeX
	}
	return it
}

// NameCollections fills Collections from the keys.
func NameCollections(items []Item, cols []Collection) {
	names := map[string]string{}
	for _, c := range cols {
		names[c.Key] = c.Name
	}
	for i := range items {
		items[i].Collections = nil
		for _, k := range items[i].CollectionKeys {
			if n := names[k]; n != "" {
				items[i].Collections = append(items[i].Collections, n)
			}
		}
	}
}

// itemTypes maps Crossref and OpenAlex work types to Zotero item types.
var itemTypes = map[string]string{
	"journal-article": "journalArticle", "article": "journalArticle", "review": "journalArticle", "letter": "journalArticle", "editorial": "journalArticle",
	"proceedings-article": "conferencePaper", "conference-paper": "conferencePaper",
	"posted-content": "preprint", "preprint": "preprint",
	"book": "book", "monograph": "book", "edited-book": "book", "reference-book": "book",
	"book-chapter": "bookSection", "book-section": "bookSection", "book-part": "bookSection", "reference-entry": "bookSection",
	"dissertation": "thesis", "report": "report", "report-component": "report",
}

// ItemFromWork builds a Zotero item (JSON fields as in the item templates of GET /items/new?itemType=…, checked against https://api.zotero.org/schema) from a record of Crossref or OpenAlex.
func ItemFromWork(w sources.Work, collections, tags []string) map[string]any {
	typ := itemTypes[w.Type]
	if typ == "" {
		typ = "document"
		if w.ArxivID != "" {
			typ = "preprint"
		}
	}
	// An arXiv DOI (DataCite, 10.48550/arXiv.<id>) names the preprint: OpenAlex merges it with the published version and reports that version's venue, volume and pages, which do not belong to the arXiv DOI. So it becomes a preprint in the repository arXiv, without them.
	if id, ok := strings.CutPrefix(strings.ToLower(w.DOI), "10.48550/arxiv."); ok && id != "" {
		typ = "preprint"
		if w.ArxivID == "" {
			w.ArxivID = id
		}
		w.Venue, w.Volume, w.Issue, w.Pages, w.URL = "arXiv", "", "", "", "https://arxiv.org/abs/"+w.ArxivID
	}
	it := map[string]any{"itemType": typ, "title": w.Title}
	set := func(k, v string) {
		if v = strings.TrimSpace(v); v != "" {
			it[k] = v
		}
	}
	var creators []creator
	if len(w.People) > 0 {
		for _, p := range w.People {
			if p.Family != "" {
				creators = append(creators, creator{CreatorType: "author", FirstName: p.Given, LastName: p.Family})
			} else if n := strings.TrimSpace(p.Name + " " + p.Given); n != "" {
				creators = append(creators, creator{CreatorType: "author", Name: n})
			}
		}
	} else {
		for _, a := range w.Authors {
			first, last := splitName(a)
			if first == "" {
				creators = append(creators, creator{CreatorType: "author", Name: last})
			} else {
				creators = append(creators, creator{CreatorType: "author", FirstName: first, LastName: last})
			}
		}
	}
	if creators == nil {
		creators = []creator{}
	}
	it["creators"] = creators
	if w.Year > 0 {
		it["date"] = strconv.Itoa(w.Year)
	}
	switch typ {
	case "journalArticle":
		set("publicationTitle", w.Venue)
		set("volume", w.Volume)
		set("issue", w.Issue)
		set("pages", w.Pages)
	case "conferencePaper":
		set("proceedingsTitle", w.Venue)
		set("volume", w.Volume)
		set("pages", w.Pages)
	case "preprint":
		set("repository", w.Venue)
		if w.ArxivID != "" {
			it["archiveID"] = "arXiv:" + w.ArxivID
			if _, ok := it["repository"]; !ok {
				it["repository"] = "arXiv"
			}
		}
	case "book":
		set("volume", w.Volume)
	case "bookSection":
		set("bookTitle", w.Venue)
		set("volume", w.Volume)
		set("pages", w.Pages)
	case "thesis":
		// university is not in the records.
	case "report":
		set("institution", w.Venue)
		set("pages", w.Pages)
	case "document":
		set("publisher", w.Venue)
	}
	set("DOI", w.DOI)
	if w.URL != "" && !strings.Contains(w.URL, "doi.org/") {
		set("url", w.URL)
	} else if w.DOI != "" {
		it["url"] = "https://doi.org/" + w.DOI
	}
	if w.Abstract != "" {
		it["abstractNote"] = w.Abstract
	}
	switch w.Source {
	case "crossref":
		it["libraryCatalog"] = "Crossref"
	case "openalex":
		it["libraryCatalog"] = "OpenAlex"
	}
	ts := make([]map[string]string, 0, len(tags))
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			ts = append(ts, map[string]string{"tag": t})
		}
	}
	it["tags"] = ts
	if collections == nil {
		collections = []string{}
	}
	it["collections"] = collections
	it["relations"] = map[string]any{}
	return it
}

// splitName splits "Given Family" at the last space; particles such as "van der" stay with the given name (OpenAlex has no structured names).
func splitName(n string) (first, last string) {
	n = strings.TrimSpace(n)
	if i := strings.LastIndexByte(n, ' '); i > 0 {
		return strings.TrimSpace(n[:i]), n[i+1:]
	}
	return "", n
}
