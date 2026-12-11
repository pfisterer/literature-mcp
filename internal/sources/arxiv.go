package sources

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/upstream"
)

// Arxiv reads the arXiv API (export.arxiv.org), which asks for no more than one request every three seconds; the client paces it.
type Arxiv struct {
	C    *upstream.Client
	Base string // default https://export.arxiv.org/api/query
}

type atomFeed struct {
	Entries []struct {
		ID        string `xml:"http://www.w3.org/2005/Atom id"`
		Title     string `xml:"http://www.w3.org/2005/Atom title"`
		Summary   string `xml:"http://www.w3.org/2005/Atom summary"`
		Published string `xml:"http://www.w3.org/2005/Atom published"`
		Authors   []struct {
			Name string `xml:"http://www.w3.org/2005/Atom name"`
		} `xml:"http://www.w3.org/2005/Atom author"`
		Links []struct {
			Href  string `xml:"href,attr"`
			Title string `xml:"title,attr"`
			Type  string `xml:"type,attr"`
		} `xml:"http://www.w3.org/2005/Atom link"`
		DOI        string `xml:"http://arxiv.org/schemas/atom doi"`
		JournalRef string `xml:"http://arxiv.org/schemas/atom journal_ref"`
	} `xml:"http://www.w3.org/2005/Atom entry"`
}

var arxivVersion = regexp.MustCompile(`v\d+$`)

// queryTerms turns free text into arXiv's syntax: every word must appear (all:a AND all:b).
func queryTerms(q string) string {
	var terms []string
	for _, w := range strings.FieldsFunc(q, func(r rune) bool {
		return !(r == '-' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 127)
	}) {
		switch strings.ToUpper(w) {
		case "AND", "OR", "ANDNOT":
			continue
		}
		terms = append(terms, "all:"+w)
		if len(terms) == 12 {
			break
		}
	}
	return strings.Join(terms, " AND ")
}

// Search finds preprints by relevance; YearFrom/YearTo filter the submission date, Type and OpenAccessOnly do not apply (arXiv is open).
func (a *Arxiv) Search(ctx context.Context, sq SearchQuery) ([]Work, error) {
	terms := queryTerms(sq.Query)
	if terms == "" {
		return nil, nil
	}
	if sq.YearFrom > 0 || sq.YearTo > 0 {
		from, to := sq.YearFrom, sq.YearTo
		if from == 0 {
			from = 1991
		}
		if to == 0 {
			to = 9999
		}
		terms += fmt.Sprintf(" AND submittedDate:[%d01010000 TO %d12312359]", from, to)
	}
	base := "https://export.arxiv.org/api/query"
	if a.Base != "" {
		base = a.Base
	}
	q := url.Values{}
	q.Set("search_query", terms)
	q.Set("max_results", strconv.Itoa(max(1, sq.Limit)))
	q.Set("sortBy", "relevance")
	res, err := a.C.Get(ctx, upstream.Request{Upstream: "arxiv", URL: base + "?" + q.Encode(), Accept: "application/atom+xml"})
	if err != nil {
		return nil, err
	}
	if res.Status != http.StatusOK {
		return nil, &upstream.Error{Upstream: "arxiv", Status: res.Status, Msg: "unexpected answer"}
	}
	return parseArxiv(res.Body)
}

func parseArxiv(body []byte) ([]Work, error) {
	var feed atomFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, &upstream.Error{Upstream: "arxiv", Msg: "unreadable answer: " + err.Error()}
	}
	out := make([]Work, 0, len(feed.Entries))
	for _, e := range feed.Entries {
		id := e.ID
		for _, p := range []string{"http://arxiv.org/abs/", "https://arxiv.org/abs/"} {
			id = strings.TrimPrefix(id, p)
		}
		if id == "" || strings.Contains(id, "api/errors") {
			continue
		}
		id = arxivVersion.ReplaceAllString(id, "")
		w := Work{
			Title:    cleanText(e.Title),
			ArxivID:  id,
			Type:     "preprint",
			Venue:    "arXiv",
			URL:      "https://arxiv.org/abs/" + id,
			OAURL:    "https://arxiv.org/pdf/" + id,
			Abstract: truncate(cleanText(e.Summary), 3000),
			Source:   "arxiv",
			DOI:      NormalizeDOI(e.DOI),
		}
		if w.DOI == "" {
			// arXiv registers a DataCite DOI for every paper.
			w.DOI = "10.48550/arxiv." + strings.ToLower(id)
		}
		if e.JournalRef != "" {
			w.Venue = "arXiv (" + cleanText(e.JournalRef) + ")"
		}
		if len(e.Published) >= 4 {
			w.Year, _ = strconv.Atoi(e.Published[:4])
		}
		for _, au := range e.Authors {
			if n := strings.TrimSpace(au.Name); n != "" {
				w.Authors = append(w.Authors, n)
			}
		}
		w.Families = families(w.Authors)
		out = append(out, w)
	}
	return out, nil
}
