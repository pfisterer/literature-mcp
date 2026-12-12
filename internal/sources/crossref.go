package sources

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/upstream"
)

// Crossref reads api.crossref.org (free, the registry of most journal and conference DOIs).
type Crossref struct {
	C      *upstream.Client
	Base   string // default https://api.crossref.org
	Mailto string
}

type crDate struct {
	DateParts [][]int `json:"date-parts"`
}

func (d *crDate) year() int {
	if d == nil || len(d.DateParts) == 0 || len(d.DateParts[0]) == 0 {
		return 0
	}
	return d.DateParts[0][0]
}

type crWork struct {
	DOI      string   `json:"DOI"`
	Title    []string `json:"title"`
	Subtitle []string `json:"subtitle"`
	Author   []struct {
		Given  string `json:"given"`
		Family string `json:"family"`
		Name   string `json:"name"`
	} `json:"author"`
	Issued          *crDate  `json:"issued"`
	PublishedPrint  *crDate  `json:"published-print"`
	PublishedOnline *crDate  `json:"published-online"`
	ContainerTitle  []string `json:"container-title"`
	ShortContainer  []string `json:"short-container-title"`
	Event           *struct {
		Name    string `json:"name"`
		Acronym string `json:"acronym"`
	} `json:"event"`
	Volume       string `json:"volume"`
	Issue        string `json:"issue"`
	Page         string `json:"page"`
	Type         string `json:"type"`
	ReferencedBy int    `json:"is-referenced-by-count"`
	Abstract     string `json:"abstract"`
	URL          string `json:"URL"`
}

const crSelect = "DOI,title,subtitle,author,issued,published-print,published-online,container-title,short-container-title,event,volume,issue,page,type,is-referenced-by-count,URL"

func (w crWork) work() Work {
	out := Work{DOI: NormalizeDOI(w.DOI), Type: w.Type, CitedBy: intp(w.ReferencedBy), Source: "crossref"}
	if len(w.Title) > 0 {
		out.Title = cleanText(w.Title[0])
	}
	if len(w.Subtitle) > 0 && w.Subtitle[0] != "" && !strings.Contains(strings.ToLower(out.Title), strings.ToLower(cleanText(w.Subtitle[0]))) {
		out.Title += ": " + cleanText(w.Subtitle[0])
	}
	for _, a := range w.Author {
		if p := (Person{Given: cleanText(a.Given), Family: cleanText(a.Family), Name: cleanText(a.Name)}); p != (Person{}) {
			out.People = append(out.People, p)
		}
		switch {
		case a.Family != "" && a.Given != "":
			out.Authors = append(out.Authors, a.Given+" "+a.Family)
			out.Families = append(out.Families, foldFamily(a.Family))
		case a.Family != "":
			out.Authors = append(out.Authors, a.Family)
			out.Families = append(out.Families, foldFamily(a.Family))
		case a.Name != "":
			out.Authors = append(out.Authors, a.Name)
			out.Families = append(out.Families, foldFamily(a.Name))
		}
	}
	out.Year = w.Issued.year()
	for _, y := range []int{w.PublishedPrint.year(), w.PublishedOnline.year()} {
		if y != 0 && y != out.Year {
			out.Years = append(out.Years, y)
		}
	}
	if out.Year == 0 && len(out.Years) > 0 {
		out.Year = out.Years[0]
	}
	if len(w.ContainerTitle) > 0 {
		out.Venue = cleanText(w.ContainerTitle[0])
		for _, t := range w.ContainerTitle[1:] {
			out.VenueNames = append(out.VenueNames, cleanText(t))
		}
	}
	for _, t := range w.ShortContainer {
		out.VenueNames = append(out.VenueNames, cleanText(t))
	}
	if e := w.Event; e != nil {
		for _, t := range []string{e.Name, e.Acronym} {
			if t = cleanText(t); t != "" && t != out.Venue {
				out.VenueNames = append(out.VenueNames, t)
			}
		}
	}
	out.Volume, out.Issue, out.Pages = cleanText(w.Volume), cleanText(w.Issue), cleanText(w.Page)
	if w.Abstract != "" {
		out.Abstract = truncate(strings.TrimPrefix(cleanText(w.Abstract), "Abstract "), 3000)
	}
	if out.DOI != "" {
		out.URL = "https://doi.org/" + out.DOI
	}
	return out
}

func (c *Crossref) base() string {
	if c.Base != "" {
		return strings.TrimRight(c.Base, "/")
	}
	return "https://api.crossref.org"
}

func (c *Crossref) get(ctx context.Context, path string, q url.Values) (upstream.Response, error) {
	if c.Mailto != "" {
		q.Set("mailto", c.Mailto)
	}
	u := c.base() + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return c.C.Get(ctx, upstream.Request{Upstream: "crossref", URL: u, Accept: "application/json"})
}

// Work fetches one DOI; nil if Crossref does not know it (DataCite DOIs such as arXiv's are not in Crossref).
func (c *Crossref) Work(ctx context.Context, doi string) (*Work, error) {
	res, err := c.get(ctx, "/works/"+escapeDOI(doi), url.Values{})
	if err != nil {
		return nil, err
	}
	if res.Status == http.StatusNotFound {
		return nil, nil
	}
	v, err := decode[struct {
		Message crWork `json:"message"`
	}]("crossref", res)
	if err != nil {
		return nil, err
	}
	w := v.Message.work()
	return &w, nil
}

// Search is a bibliographic search: a free-text reference (title, authors, year) matched against all metadata.
func (c *Crossref) Search(ctx context.Context, bibliographic string, rows int) ([]Work, error) {
	q := url.Values{}
	q.Set("query.bibliographic", bibliographic)
	q.Set("rows", strconv.Itoa(max(1, rows)))
	q.Set("select", crSelect)
	res, err := c.get(ctx, "/works", q)
	if err != nil {
		return nil, err
	}
	v, err := decode[struct {
		Message struct {
			Items []crWork `json:"items"`
		} `json:"message"`
	}]("crossref", res)
	if err != nil {
		return nil, err
	}
	out := make([]Work, 0, len(v.Message.Items))
	for _, it := range v.Message.Items {
		out = append(out, it.work())
	}
	return out, nil
}

var crTypes = map[string]string{
	"article": "journal-article", "conference-paper": "proceedings-article", "review": "journal-article", "book": "book", "book-chapter": "book-chapter",
	"preprint": "posted-content", "dissertation": "dissertation", "report": "report", "dataset": "dataset",
}

// Find is a keyword search with the year and type filters of a SearchQuery (OpenAccessOnly does not apply); the fallback when OpenAlex is out of budget.
func (c *Crossref) Find(ctx context.Context, sq SearchQuery) ([]Work, int, error) {
	q := url.Values{}
	q.Set("query", sq.Query)
	q.Set("rows", strconv.Itoa(max(1, sq.Limit)))
	q.Set("select", crSelect)
	var f []string
	if sq.YearFrom > 0 {
		f = append(f, "from-pub-date:"+strconv.Itoa(sq.YearFrom))
	}
	if sq.YearTo > 0 {
		f = append(f, "until-pub-date:"+strconv.Itoa(sq.YearTo))
	}
	if t := crTypes[sq.Type]; t != "" {
		f = append(f, "type:"+t)
	}
	if len(f) > 0 {
		q.Set("filter", strings.Join(f, ","))
	}
	res, err := c.get(ctx, "/works", q)
	if err != nil {
		return nil, 0, err
	}
	v, err := decode[struct {
		Message struct {
			Total int      `json:"total-results"`
			Items []crWork `json:"items"`
		} `json:"message"`
	}]("crossref", res)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Work, 0, len(v.Message.Items))
	for _, it := range v.Message.Items {
		out = append(out, it.work())
	}
	return out, v.Message.Total, nil
}
