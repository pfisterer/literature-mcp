package sources

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pfisterer/literature-mcp/internal/testutil"
	"github.com/pfisterer/literature-mcp/internal/upstream"
)

func setup(t *testing.T) (*upstream.Client, *testutil.Server) {
	t.Helper()
	srv := testutil.NewServer(t, "../../testdata/upstream")
	return upstream.New(upstream.Options{UserAgent: "test", Attempts: 1, MinInterval: map[string]time.Duration{"arxiv": 3 * time.Second}}), srv
}

func TestNormalizeDOI(t *testing.T) {
	cases := map[string]string{
		"10.1145/3065386":                    "10.1145/3065386",
		"https://doi.org/10.1145/3065386":    "10.1145/3065386",
		"http://dx.doi.org/10.1145/3065386.": "10.1145/3065386",
		"doi:10.48550/arXiv.1706.03762":      "10.48550/arxiv.1706.03762",
		"DOI: 10.1000/ABC":                   "10.1000/abc",
		"not a doi":                          "",
		"10.1145":                            "",
		"":                                   "",
	}
	for in, want := range cases {
		if got := NormalizeDOI(in); got != want {
			t.Errorf("NormalizeDOI(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOpenAlex_WorkWithAbstract(t *testing.T) {
	c, srv := setup(t)
	var budget float64 = -1
	oa := &OpenAlex{C: c, Base: srv.Base("openalex"), Mailto: "literature-mcp@example.org", OnBudget: func(v float64) { budget = v }}
	w, err := oa.Work(context.Background(), "10.48550/arXiv.1706.03762")
	if err != nil || w == nil {
		t.Fatalf("Work = %v, %v", w, err)
	}
	if w.Title != "Attention Is All You Need" || w.Year != 2017 || w.OpenAlexID != "W2626778328" || w.ArxivID != "1706.03762" || len(w.Authors) < 8 || w.Authors[0] != "Ashish Vaswani" {
		t.Errorf("work = %+v", w)
	}
	if !strings.HasPrefix(w.Abstract, "The dominant sequence transduction models") {
		t.Errorf("abstract = %.80q", w.Abstract)
	}
	if w.ReferencesCount == 0 || len(w.References) == 0 || w.CitedBy == nil || *w.CitedBy < 1000 {
		t.Errorf("references %d/%d, cited %v", w.ReferencesCount, len(w.References), w.CitedBy)
	}
	_ = budget // headers are not recorded; the hook is exercised live
	missing, err := oa.Work(context.Background(), "10.9999/does.not.exist.4711")
	if err != nil || missing != nil {
		t.Errorf("unknown DOI = %v, %v", missing, err)
	}
}

func TestOpenAlex_SearchCitingByIDs(t *testing.T) {
	c, srv := setup(t)
	oa := &OpenAlex{C: c, Base: srv.Base("openalex")}
	ws, total, err := oa.Search(context.Background(), SearchQuery{Query: "retrieval augmented generation", YearFrom: 2020, YearTo: 2024, Type: "article", OpenAccessOnly: true, Limit: 3})
	if err != nil || len(ws) != 3 || total < 10 {
		t.Fatalf("Search = %d results, total %d, %v", len(ws), total, err)
	}
	for _, w := range ws {
		if w.Year < 2020 || w.Year > 2024 || w.Type != "article" || w.OAURL == "" {
			t.Errorf("filter not applied: %+v", w)
		}
	}
	citing, total, err := oa.Citing(context.Background(), "W2626778328", 2)
	if err != nil || len(citing) != 2 || total < 1000 || *citing[0].CitedBy < *citing[1].CitedBy {
		t.Errorf("Citing = %d, total %d, %v", len(citing), total, err)
	}
	refs, err := oa.ByIDs(context.Background(), []string{"https://openalex.org/W2963341956", "W2194775991"})
	if err != nil || len(refs) != 2 {
		t.Errorf("ByIDs = %+v, %v", refs, err)
	}
}

func TestOAFilter(t *testing.T) {
	for _, tc := range []struct {
		q    SearchQuery
		want string
	}{
		{SearchQuery{YearFrom: 2020}, "publication_year:>2019"},
		{SearchQuery{YearTo: 2020}, "publication_year:<2021"},
		{SearchQuery{YearFrom: 2018, YearTo: 2020, Type: "review", OpenAccessOnly: true}, "publication_year:2018-2020,type:review,is_oa:true"},
		{SearchQuery{}, ""},
	} {
		if got := oaFilter(tc.q); got != tc.want {
			t.Errorf("oaFilter(%+v) = %q, want %q", tc.q, got, tc.want)
		}
	}
}

func TestAbstractFromIndex(t *testing.T) {
	got := abstractFromIndex(map[string][]int{"world": {1}, "hello": {0, 2}})
	if got != "hello world hello" {
		t.Errorf("got %q", got)
	}
}

func TestCrossref(t *testing.T) {
	c, srv := setup(t)
	cr := &Crossref{C: c, Base: srv.Base("crossref"), Mailto: "literature-mcp@example.org"}
	w, err := cr.Work(context.Background(), "10.1145/3065386")
	if err != nil || w == nil {
		t.Fatalf("Work = %v %v", w, err)
	}
	if w.Year != 2017 || w.Venue != "Communications of the ACM" || strings.Join(w.Families, ",") != "krizhevsky,sutskever,hinton" {
		t.Errorf("work = %+v", w)
	}
	ws, total, err := cr.Find(context.Background(), SearchQuery{Query: "retrieval augmented generation", YearFrom: 2021, Type: "article", Limit: 2})
	if err != nil || len(ws) != 2 || total == 0 {
		t.Errorf("Find = %d %d %v", len(ws), total, err)
	}
}

func TestDOIOrg_BibTeX(t *testing.T) {
	c, srv := setup(t)
	d := &DOIOrg{C: c, Base: srv.Base("doi")}
	entry, key, found, err := d.BibTeX(context.Background(), "10.1145/3065386")
	if err != nil || !found {
		t.Fatalf("BibTeX: %v %v", found, err)
	}
	if key != "krizhevsky2017imagenet" || !strings.HasPrefix(entry, "@article{krizhevsky2017imagenet,\n") || !strings.Contains(entry, "pages = {84--90}") || strings.Contains(entry, "url = ") || !strings.Contains(entry, "month = may,") {
		t.Errorf("entry:\n%s", entry)
	}
	entry, key, found, err = d.BibTeX(context.Background(), "10.48550/arxiv.1706.03762")
	if err != nil || !found || key != "vaswani2017attention" || !strings.Contains(entry, "doi = {10.48550/arxiv.1706.03762}") {
		t.Errorf("arXiv (DataCite): %q %v %v\n%s", key, found, err, entry)
	}
	_, _, found, err = d.BibTeX(context.Background(), "10.9999/does.not.exist.4711")
	if err != nil || found {
		t.Errorf("unknown DOI: %v %v", found, err)
	}
}

func TestArxiv(t *testing.T) {
	c, srv := setup(t)
	a := &Arxiv{C: c, Base: srv.Base("arxiv")}
	ws, err := a.Search(context.Background(), SearchQuery{Query: "retrieval-augmented generation knowledge-intensive NLP", YearFrom: 2020, YearTo: 2021, Limit: 2})
	if err != nil || len(ws) == 0 {
		t.Fatalf("Search = %v %v", ws, err)
	}
	w := ws[0]
	if w.ArxivID == "" || strings.Contains(w.ArxivID, "v") || w.Year < 2020 || w.Year > 2021 || len(w.Authors) == 0 || !strings.HasPrefix(w.DOI, "10.48550/arxiv.") || w.Source != "arxiv" {
		t.Errorf("work = %+v", w)
	}
	if got := queryTerms(`"deep learning" AND (x)`); got != "all:deep AND all:learning AND all:x" {
		t.Errorf("queryTerms = %q", got)
	}
}

func TestSemanticScholar(t *testing.T) {
	c, srv := setup(t)
	s := &SemanticScholar{C: c, Base: srv.Base("s2")}
	ws, err := s.Search(context.Background(), SearchQuery{Query: "attention is all you need", YearFrom: 2017, YearTo: 2017, Limit: 1})
	if err != nil || len(ws) != 1 {
		t.Fatalf("Search = %v %v", ws, err)
	}
	if !strings.EqualFold(ws[0].Title, "Attention is All you Need") || ws[0].Year != 2017 || ws[0].Source != "semantic_scholar" || len(ws[0].Families) == 0 {
		t.Errorf("work = %+v", ws[0])
	}
}

func TestShortAuthors(t *testing.T) {
	got := ShortAuthors([]string{"a", "b", "c", "d"}, 2)
	if strings.Join(got, "|") != "a|b|et al. (4 authors)" {
		t.Errorf("got %q", got)
	}
}

func TestTitleQuery(t *testing.T) {
	if got := TitleQuery("Language Models are Few-Shot Lerners: a Study of the Models"); got != "language OR models OR few OR shot OR lerners OR study" {
		t.Errorf("TitleQuery = %q", got)
	}
}
