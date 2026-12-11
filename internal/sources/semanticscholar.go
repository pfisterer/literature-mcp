package sources

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/upstream"
)

// SemanticScholar reads the Semantic Scholar Graph API. Without an API key all anonymous users share one small rate limit and 429s are common; with a key (x-api-key header) it is one request per second.
type SemanticScholar struct {
	C      *upstream.Client
	Base   string // default https://api.semanticscholar.org/graph/v1
	APIKey string
}

type s2Paper struct {
	PaperID     string `json:"paperId"`
	Title       string `json:"title"`
	Year        int    `json:"year"`
	Venue       string `json:"venue"`
	URL         string `json:"url"`
	ExternalIDs struct {
		DOI   string `json:"DOI"`
		ArXiv string `json:"ArXiv"`
	} `json:"externalIds"`
	CitationCount *int `json:"citationCount"`
	OpenAccessPDF *struct {
		URL string `json:"url"`
	} `json:"openAccessPdf"`
	Authors []struct {
		Name string `json:"name"`
	} `json:"authors"`
	PublicationTypes []string `json:"publicationTypes"`
}

const s2Fields = "title,authors,year,venue,externalIds,citationCount,openAccessPdf,url,publicationTypes"

// Search finds papers by relevance; Type does not apply.
func (s *SemanticScholar) Search(ctx context.Context, sq SearchQuery) ([]Work, error) {
	base := "https://api.semanticscholar.org/graph/v1"
	if s.Base != "" {
		base = strings.TrimRight(s.Base, "/")
	}
	q := url.Values{}
	q.Set("query", sq.Query)
	q.Set("limit", strconv.Itoa(max(1, sq.Limit)))
	q.Set("fields", s2Fields)
	switch {
	case sq.YearFrom > 0 && sq.YearTo > 0:
		q.Set("year", fmt.Sprintf("%d-%d", sq.YearFrom, sq.YearTo))
	case sq.YearFrom > 0:
		q.Set("year", fmt.Sprintf("%d-", sq.YearFrom))
	case sq.YearTo > 0:
		q.Set("year", fmt.Sprintf("-%d", sq.YearTo))
	}
	if sq.OpenAccessOnly {
		q.Set("openAccessPdf", "")
	}
	req := upstream.Request{Upstream: "semanticscholar", URL: base + "/paper/search?" + q.Encode(), Accept: "application/json"}
	if s.APIKey != "" {
		req.Header = http.Header{"X-Api-Key": {s.APIKey}}
	}
	res, err := s.C.Get(ctx, req)
	if err != nil {
		return nil, err
	}
	v, err := decode[struct {
		Data []s2Paper `json:"data"`
	}]("semanticscholar", res)
	if err != nil {
		return nil, err
	}
	out := make([]Work, 0, len(v.Data))
	for _, p := range v.Data {
		w := Work{
			Title:   cleanText(p.Title),
			Year:    p.Year,
			Venue:   p.Venue,
			DOI:     NormalizeDOI(p.ExternalIDs.DOI),
			ArxivID: p.ExternalIDs.ArXiv,
			CitedBy: p.CitationCount,
			URL:     p.URL,
			Source:  "semantic_scholar",
		}
		if len(p.PublicationTypes) > 0 {
			w.Type = strings.ToLower(p.PublicationTypes[0])
		}
		if p.OpenAccessPDF != nil {
			w.OAURL = p.OpenAccessPDF.URL
		}
		for _, a := range p.Authors {
			w.Authors = append(w.Authors, a.Name)
		}
		w.Families = families(w.Authors)
		out = append(out, w)
	}
	return out, nil
}
