package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/textmatch"
	"github.com/pfisterer/literature-mcp/internal/upstream"
)

// WorkTypes are the OpenAlex work types the search accepts.
var WorkTypes = []string{"article", "conference-paper", "review", "book", "book-chapter", "preprint", "dissertation", "report", "dataset", "software"}

// OpenAlex reads api.openalex.org. Single works by ID or DOI are free there; a search costs from the daily budget (see the README).
type OpenAlex struct {
	C    *upstream.Client
	Base string // default https://api.openalex.org
	// Mailto is the contact address for the polite pool (CONTACT_EMAIL); APIKey is sent as a bearer token, never in the URL.
	Mailto string
	APIKey string
	// OnBudget sees the remaining daily budget in USD from each fresh answer.
	OnBudget func(usd float64)
}

// SearchQuery is a literature search.
type SearchQuery struct {
	Query          string
	YearFrom       int
	YearTo         int
	Type           string
	OpenAccessOnly bool
	Limit          int
}

const oaSelect = "id,doi,display_name,publication_year,type,authorships,primary_location,cited_by_count,open_access,best_oa_location,ids,is_retracted,biblio"

type oaWork struct {
	ID              string  `json:"id"`
	DOI             *string `json:"doi"`
	DisplayName     *string `json:"display_name"`
	PublicationYear int     `json:"publication_year"`
	Type            string  `json:"type"`
	Authorships     []struct {
		Author struct {
			DisplayName string `json:"display_name"`
		} `json:"author"`
		RawAuthorName string `json:"raw_author_name"`
	} `json:"authorships"`
	PrimaryLocation *oaLocation `json:"primary_location"`
	BestOALocation  *oaLocation `json:"best_oa_location"`
	CitedByCount    int         `json:"cited_by_count"`
	OpenAccess      struct {
		IsOA  bool    `json:"is_oa"`
		OAURL *string `json:"oa_url"`
	} `json:"open_access"`
	IDs struct {
		Arxiv string `json:"arxiv"`
	} `json:"ids"`
	IsRetracted bool `json:"is_retracted"`
	Biblio      struct {
		Volume    *string `json:"volume"`
		Issue     *string `json:"issue"`
		FirstPage *string `json:"first_page"`
		LastPage  *string `json:"last_page"`
	} `json:"biblio"`
	AbstractInvertedIndex map[string][]int `json:"abstract_inverted_index"`
	ReferencedWorks       []string         `json:"referenced_works"`
	ReferencedWorksCount  int              `json:"referenced_works_count"`
}

type oaLocation struct {
	LandingPageURL *string `json:"landing_page_url"`
	PDFURL         *string `json:"pdf_url"`
	RawSourceName  *string `json:"raw_source_name"`
	Source         *struct {
		DisplayName string `json:"display_name"`
	} `json:"source"`
}

type oaList struct {
	Meta struct {
		Count int `json:"count"`
	} `json:"meta"`
	Results []oaWork `json:"results"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (w oaWork) work() Work {
	out := Work{
		Title:           cleanText(str(w.DisplayName)),
		Year:            w.PublicationYear,
		Type:            w.Type,
		DOI:             NormalizeDOI(str(w.DOI)),
		OpenAlexID:      strings.TrimPrefix(w.ID, "https://openalex.org/"),
		CitedBy:         intp(w.CitedByCount),
		Retracted:       w.IsRetracted,
		Source:          "openalex",
		References:      w.ReferencedWorks,
		ReferencesCount: w.ReferencedWorksCount,
	}
	for _, a := range w.Authorships {
		name := a.Author.DisplayName
		if name == "" {
			name = a.RawAuthorName
		}
		if name != "" {
			out.Authors = append(out.Authors, name)
		}
	}
	out.Families = families(out.Authors)
	out.Volume, out.Issue = cleanText(str(w.Biblio.Volume)), cleanText(str(w.Biblio.Issue))
	out.Pages = pageRange(cleanText(str(w.Biblio.FirstPage)), cleanText(str(w.Biblio.LastPage)))
	if l := w.PrimaryLocation; l != nil {
		if l.Source != nil {
			out.Venue = l.Source.DisplayName
		}
		if raw := cleanText(str(l.RawSourceName)); raw != "" && raw != out.Venue {
			if out.Venue == "" {
				out.Venue = raw
			} else {
				out.VenueNames = append(out.VenueNames, raw)
			}
		}
		out.URL = str(l.LandingPageURL)
	}
	if l := w.BestOALocation; l != nil {
		out.OAURL = str(l.PDFURL)
		if out.OAURL == "" {
			out.OAURL = str(l.LandingPageURL)
		}
	}
	if out.OAURL == "" && w.OpenAccess.IsOA {
		out.OAURL = str(w.OpenAccess.OAURL)
	}
	if a := w.IDs.Arxiv; a != "" {
		out.ArxivID = strings.TrimPrefix(strings.TrimPrefix(a, "https://arxiv.org/abs/"), "http://arxiv.org/abs/")
	}
	if out.DOI != "" && out.URL == "" {
		out.URL = "https://doi.org/" + out.DOI
	}
	if len(w.AbstractInvertedIndex) > 0 {
		out.Abstract = truncate(abstractFromIndex(w.AbstractInvertedIndex), 3000)
	}
	return out
}

// abstractFromIndex rebuilds the text from OpenAlex's inverted index (word -> positions).
func abstractFromIndex(idx map[string][]int) string {
	type pos struct {
		at   int
		word string
	}
	var all []pos
	for w, ps := range idx {
		for _, p := range ps {
			all = append(all, pos{p, w})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at < all[j].at })
	words := make([]string, len(all))
	for i, p := range all {
		words[i] = p.word
	}
	return strings.Join(words, " ")
}

func (o *OpenAlex) base() string {
	if o.Base != "" {
		return strings.TrimRight(o.Base, "/")
	}
	return "https://api.openalex.org"
}

func (o *OpenAlex) get(ctx context.Context, path string, q url.Values) (upstream.Response, error) {
	if o.Mailto != "" {
		q.Set("mailto", o.Mailto)
	}
	req := upstream.Request{Upstream: "openalex", URL: o.base() + path + "?" + q.Encode(), Accept: "application/json"}
	if o.APIKey != "" {
		req.Header = http.Header{"Authorization": {"Bearer " + o.APIKey}}
	}
	if o.OnBudget != nil {
		req.OnHeader = func(h http.Header) {
			if v, err := strconv.ParseFloat(h.Get("X-RateLimit-Remaining-USD"), 64); err == nil {
				o.OnBudget(v)
			}
		}
	}
	return o.C.Get(ctx, req)
}

func decode[T any](up string, res upstream.Response) (T, error) {
	var v T
	if res.Status != http.StatusOK {
		return v, &upstream.Error{Upstream: up, Status: res.Status, Msg: "unexpected answer"}
	}
	if err := json.Unmarshal(res.Body, &v); err != nil {
		return v, &upstream.Error{Upstream: up, Msg: "unreadable answer: " + err.Error()}
	}
	return v, nil
}

// Search finds works by relevance; total is the number of hits.
func (o *OpenAlex) Search(ctx context.Context, sq SearchQuery) ([]Work, int, error) {
	q := url.Values{}
	q.Set("search", sq.Query)
	q.Set("per_page", strconv.Itoa(max(1, sq.Limit)))
	q.Set("select", oaSelect)
	if f := oaFilter(sq); f != "" {
		q.Set("filter", f)
	}
	res, err := o.get(ctx, "/works", q)
	if err != nil {
		return nil, 0, err
	}
	list, err := decode[oaList]("openalex", res)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Work, 0, len(list.Results))
	for _, w := range list.Results {
		out = append(out, w.work())
	}
	return out, list.Meta.Count, nil
}

func oaFilter(sq SearchQuery) string {
	var f []string
	switch {
	case sq.YearFrom > 0 && sq.YearTo > 0:
		f = append(f, fmt.Sprintf("publication_year:%d-%d", sq.YearFrom, sq.YearTo))
	case sq.YearFrom > 0:
		f = append(f, fmt.Sprintf("publication_year:>%d", sq.YearFrom-1))
	case sq.YearTo > 0:
		f = append(f, fmt.Sprintf("publication_year:<%d", sq.YearTo+1))
	}
	if sq.Type != "" {
		f = append(f, "type:"+sq.Type)
	}
	if sq.OpenAccessOnly {
		f = append(f, "is_oa:true")
	}
	return strings.Join(f, ",")
}

// Work fetches one work by OpenAlex ID (W…) or DOI, with abstract and references; nil if OpenAlex does not know it.
func (o *OpenAlex) Work(ctx context.Context, id string) (*Work, error) {
	path := "/works/" + url.PathEscape(id)
	if doi := NormalizeDOI(id); doi != "" {
		path = "/works/doi:" + escapeDOI(doi)
	}
	q := url.Values{}
	q.Set("select", oaSelect+",abstract_inverted_index,referenced_works,referenced_works_count")
	res, err := o.get(ctx, path, q)
	if err != nil {
		return nil, err
	}
	if res.Status == http.StatusNotFound {
		return nil, nil
	}
	w, err := decode[oaWork]("openalex", res)
	if err != nil {
		return nil, err
	}
	out := w.work()
	return &out, nil
}

// Citing lists works that cite the work with this OpenAlex ID, most cited first; total is their number.
func (o *OpenAlex) Citing(ctx context.Context, openalexID string, limit int) ([]Work, int, error) {
	q := url.Values{}
	q.Set("filter", "cites:"+openalexID)
	q.Set("sort", "cited_by_count:desc")
	q.Set("per_page", strconv.Itoa(max(1, limit)))
	q.Set("select", oaSelect)
	res, err := o.get(ctx, "/works", q)
	if err != nil {
		return nil, 0, err
	}
	list, err := decode[oaList]("openalex", res)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Work, 0, len(list.Results))
	for _, w := range list.Results {
		out = append(out, w.work())
	}
	return out, list.Meta.Count, nil
}

// ByIDs fetches up to 100 works by OpenAlex ID in one request, most cited first.
func (o *OpenAlex) ByIDs(ctx context.Context, ids []string) ([]Work, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 100 {
		ids = ids[:100]
	}
	short := make([]string, len(ids))
	for i, id := range ids {
		short[i] = strings.TrimPrefix(id, "https://openalex.org/")
	}
	q := url.Values{}
	q.Set("filter", "openalex:"+strings.Join(short, "|"))
	q.Set("sort", "cited_by_count:desc")
	q.Set("per_page", strconv.Itoa(len(short)))
	q.Set("select", oaSelect)
	res, err := o.get(ctx, "/works", q)
	if err != nil {
		return nil, err
	}
	list, err := decode[oaList]("openalex", res)
	if err != nil {
		return nil, err
	}
	out := make([]Work, 0, len(list.Results))
	for _, w := range list.Results {
		out = append(out, w.work())
	}
	return out, nil
}

// titleStopwords are left out of a title search; they match nearly every title.
var titleStopwords = map[string]bool{"a": true, "an": true, "the": true, "of": true, "in": true, "on": true, "for": true, "and": true, "or": true, "not": true, "to": true, "with": true, "is": true, "are": true, "by": true, "from": true, "at": true, "as": true, "its": true, "der": true, "die": true, "das": true, "und": true, "von": true, "fur": true, "mit": true, "im": true}

// TitleQuery turns a title into an OR of its significant words, so that a misspelt word does not make the search fail (OpenAlex joins words with AND and has no fuzzy matching); relevance still ranks titles with all words first.
func TitleQuery(title string) string {
	var words []string
	seen := map[string]bool{}
	for _, w := range strings.Fields(textmatch.Fold(title)) {
		if titleStopwords[w] || seen[w] || len([]rune(w)) < 2 {
			continue
		}
		seen[w] = true
		words = append(words, w)
		if len(words) == 15 {
			break
		}
	}
	return strings.Join(words, " OR ")
}

// SearchTitle finds works whose title shares words with title, best matches first (for verifying references).
func (o *OpenAlex) SearchTitle(ctx context.Context, title string, limit int) ([]Work, error) {
	tq := TitleQuery(title)
	if tq == "" {
		return nil, nil
	}
	q := url.Values{}
	q.Set("search.title", tq)
	q.Set("per_page", strconv.Itoa(max(1, limit)))
	q.Set("select", oaSelect)
	res, err := o.get(ctx, "/works", q)
	if err != nil {
		return nil, err
	}
	list, err := decode[oaList]("openalex", res)
	if err != nil {
		return nil, err
	}
	out := make([]Work, 0, len(list.Results))
	for _, w := range list.Results {
		out = append(out, w.work())
	}
	return out, nil
}
