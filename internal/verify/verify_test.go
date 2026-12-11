package verify

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pfisterer/literature-mcp/internal/bibtex"
	"github.com/pfisterer/literature-mcp/internal/sources"
	"github.com/pfisterer/literature-mcp/internal/testutil"
	"github.com/pfisterer/literature-mcp/internal/upstream"
)

// newVerifier replays the recorded answers in ../../testdata/upstream.
func newVerifier(t *testing.T) (*Verifier, *testutil.Server) {
	t.Helper()
	srv := testutil.NewServer(t, "../../testdata/upstream")
	c := upstream.New(upstream.Options{UserAgent: "test", Attempts: 1, CacheSize: 100, CacheTTL: time.Minute})
	return &Verifier{
		Crossref: &sources.Crossref{C: c, Base: srv.Base("crossref"), Mailto: "literature-mcp@example.org"},
		OpenAlex: &sources.OpenAlex{C: c, Base: srv.Base("openalex"), Mailto: "literature-mcp@example.org"},
	}, srv
}

func TestVerify_RealPaper(t *testing.T) {
	v, srv := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{
		Title:   "ImageNet classification with deep convolutional neural networks",
		Authors: []string{"Alex Krizhevsky", "Sutskever, Ilya", "G. Hinton"},
		Year:    2017,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Exists || res.Confidence < 0.95 || res.Match == nil || res.Match.DOI != "10.1145/3065386" {
		t.Errorf("got %+v, match %+v", res, res.Match)
	}
	if len(res.Mismatches) != 0 {
		t.Errorf("mismatches: %v", res.Mismatches)
	}
	if srv.Requests["openalex"] != 0 {
		t.Errorf("OpenAlex asked although Crossref was convincing (it costs budget): %d", srv.Requests["openalex"])
	}
}

func TestVerify_MisspelledTitle(t *testing.T) {
	v, _ := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{
		Title:   "Imagenet clasification with deep convolutonal neural netwroks",
		Authors: []string{"Krizhevsky"},
		Year:    2017,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Exists || res.Match == nil || res.Match.DOI != "10.1145/3065386" {
		t.Fatalf("got %+v, match %+v", res, res.Match)
	}
	if len(res.Mismatches) != 1 || !strings.HasPrefix(res.Mismatches[0], "title: spelled slightly differently") {
		t.Errorf("mismatches: %v", res.Mismatches)
	}
}

func TestVerify_WrongYearAndAuthor(t *testing.T) {
	v, _ := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{
		Title:   "ImageNet classification with deep convolutional neural networks",
		Authors: []string{"Krizhevsky", "LeCun"},
		Year:    2012,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status == NotFound || res.Match == nil {
		t.Fatalf("got %+v", res)
	}
	joined := strings.Join(res.Mismatches, "\n")
	if !strings.Contains(joined, "lecun") {
		t.Errorf("missing author not reported: %v", res.Mismatches)
	}
	// The 2012 NeurIPS version exists too; either it is found (no year mismatch) or the 2017 CACM version is reported with the year difference.
	if res.Match.Year != 2012 && !strings.Contains(joined, "year: given 2012") {
		t.Errorf("year mismatch not reported: %+v %v", res.Match, res.Mismatches)
	}
}

func TestVerify_InventedReference(t *testing.T) {
	v, srv := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{
		Title:   "Quantum blockchain synergies for sustainable llama herding in the Swabian Alps",
		Authors: []string{"Hubertus Zwiebelmann"},
		Year:    2021,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != NotFound {
		t.Errorf("got %+v, match %+v", res, res.Match)
	}
	if srv.Requests["openalex"] != 1 {
		t.Errorf("OpenAlex should be asked once when Crossref has nothing: %d", srv.Requests["openalex"])
	}
}

func TestVerify_ByDOI(t *testing.T) {
	v, _ := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{DOI: "https://doi.org/10.1145/3065386", Year: 2017})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Exists || res.Match.Title != "ImageNet classification with deep convolutional neural networks" || res.Confidence != 1 {
		t.Errorf("got %+v %+v", res, res.Match)
	}
}

func TestVerify_ArxivDOIOnlyInOpenAlex(t *testing.T) {
	v, _ := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{DOI: "10.48550/arXiv.1706.03762", Title: "Attention is all you need", Authors: []string{"Vaswani"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Exists || res.Match.Source != "openalex" {
		t.Errorf("got %+v %+v", res, res.Match)
	}
}

func TestVerify_WrongDOI(t *testing.T) {
	v, _ := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{
		DOI:     "10.1145/3065386",
		Title:   "Deep Residual Learning for Image Recognition",
		Authors: []string{"He", "Zhang"},
		Year:    2016,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Similar || !strings.HasPrefix(res.Mismatches[0], "doi: 10.1145/3065386 belongs to a different work") {
		t.Errorf("got %+v", res)
	}
	if res.Match == nil || res.Match.DOI == "10.1145/3065386" {
		t.Errorf("should point to the record matching the title: %+v", res.Match)
	}
}

func TestVerify_UnregisteredDOIWithoutTitle(t *testing.T) {
	v, _ := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{DOI: "10.9999/does.not.exist.4711"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != NotFound || len(res.Mismatches) != 1 || !strings.Contains(res.Mismatches[0], "not registered") {
		t.Errorf("got %+v", res)
	}
}

func TestVerify_NothingToCheck(t *testing.T) {
	v, _ := newVerifier(t)
	if _, err := v.Verify(context.Background(), Reference{Authors: []string{"x"}}); err != ErrNothingToCheck {
		t.Errorf("err = %v", err)
	}
}

func TestScore(t *testing.T) {
	w := sources.Work{Title: "Attention Is All You Need", Year: 2017, Families: []string{"vaswani", "shazeer"}}
	if s := score(Reference{Title: "Attention is all you need", Year: 2017, Authors: []string{"Vaswani"}}, []string{"vaswani"}, w); s.status != Exists || s.confidence != 1 {
		t.Errorf("exact: %+v", s)
	}
	if s := score(Reference{Title: "Attention is all you need", Year: 2018}, nil, w); s.status != Exists || s.yearDiff != 1 {
		t.Errorf("year off by one (preprint): %+v", s)
	}
	if s := score(Reference{Title: "Attention is all you need", Year: 2010}, nil, w); s.status != Similar {
		t.Errorf("year far off: %+v", s)
	}
	if s := score(Reference{Title: "Attention is all you need"}, []string{"smith", "jones"}, w); s.status != Similar {
		t.Errorf("wrong authors: %+v", s)
	}
}

func TestCheckBib(t *testing.T) {
	v, _ := newVerifier(t)
	src := `
@article{krizhevsky2017imagenet,
  title={ImageNet classification with deep convolutional neural networks},
  author={Krizhevsky, Alex and Sutskever, Ilya and Hinton, Geoffrey E.},
  journal={Communications of the ACM}, year={2017}, doi={10.1145/3065386}
}
@inproceedings{typo,
  title={Imagenet clasification with deep convolutonal neural netwroks},
  author={Krizhevsky, Alex and others},
  year=2017
}
@article{invented,
  title={Quantum blockchain synergies for sustainable llama herding in the Swabian Alps},
  author={Zwiebelmann, Hubertus},
  year={2021}
}
@misc{nothing, note={just a note}}
@article{broken, title={unbalanced
`
	rep := v.CheckBib(context.Background(), src, BibOptions{MaxEntries: 3, Timeout: 30 * time.Second})
	if len(rep.Entries) != 3 || rep.NotChecked != 1 || len(rep.ParseErrors) != 1 {
		t.Fatalf("report: %+v", rep)
	}
	want := map[string]string{"krizhevsky2017imagenet": Exists, "typo": Exists, "invented": NotFound}
	for _, e := range rep.Entries {
		if e.Status != want[e.Key] {
			t.Errorf("%s: %s, want %s (%+v)", e.Key, e.Status, want[e.Key], e)
		}
	}
	if rep.Summary[Exists] != 2 || rep.Summary[NotFound] != 1 {
		t.Errorf("summary %v", rep.Summary)
	}
	typo := rep.Entries[1]
	if !strings.Contains(strings.Join(typo.Mismatches, " "), "duplicate: same work as entry krizhevsky2017imagenet") || !strings.Contains(typo.Note, "10.1145/3065386") {
		t.Errorf("typo entry: %+v", typo)
	}
}

func TestCheckBib_UnverifiableAndTimeout(t *testing.T) {
	v, _ := newVerifier(t)
	rep := v.CheckBib(context.Background(), "@misc{a, note={x}}\n@misc{b, howpublished={y}}", BibOptions{})
	if rep.Summary[Unverifiable] != 2 {
		t.Errorf("summary %v", rep.Summary)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rep = v.CheckBib(ctx, "@article{a, title={ImageNet classification with deep convolutional neural networks}}", BibOptions{Concurrency: 1})
	if rep.Entries[0].Status != Skipped {
		t.Errorf("cancelled: %+v", rep.Entries[0])
	}
}

func TestReferenceOf(t *testing.T) {
	src := `@article{x, title={{BERT}: Pre-training of Deep {B}idirectional Transformers}, author={Devlin, Jacob and Chang, Ming-Wei and others}, date={2019-06-01}, archiveprefix={arXiv}, eprint={1810.04805}}`
	es, _ := parse(src)
	ref := ReferenceOf(es[0])
	if ref.Title != "BERT: Pre-training of Deep Bidirectional Transformers" || ref.Year != 2019 || ref.DOI != "10.48550/arxiv.1810.04805" || strings.Join(ref.Authors, ",") != "devlin,chang" {
		t.Errorf("ReferenceOf = %+v", ref)
	}
}

func parse(src string) ([]bibtex.Entry, []error) { return bibtex.Parse(src) }

// The GPT-3 paper is not in Crossref (NeurIPS, arXiv's DataCite DOI); with a typo, OpenAlex' AND search would find nothing, the title OR search finds it.
func TestVerify_TypoOnlyInOpenAlex(t *testing.T) {
	v, srv := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{Title: "Language Models are Few-Shot Lerners", Authors: []string{"Brown", "Mann"}, Year: 2020})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Exists || res.Match == nil || res.Match.Title != "Language Models are Few-Shot Learners" || srv.Requests["openalex"] != 1 {
		t.Errorf("got %+v %+v", res, res.Match)
	}
}

const devlinWrong = `@inproceedings{devlin2018,
  author    = {Jacob Devlin and Ming-Wei Chang and Kenton Lee and Kristina Toutanova},
  title     = {{BERT}: Pre-training of Deep Bidirectional Transformers for Language Understanding},
  booktitle = {Proceedings of the 35th International Conference on Machine Learning (ICML)},
  year      = {2018},
  pages     = {1123--1134}
}`

// BERT appeared at NAACL-HLT 2019, pages 4171-4186; the entry has the arXiv year, a wrong venue and wrong pages.
func TestCheckBib_WrongVenueAndPages(t *testing.T) {
	v, _ := newVerifier(t)
	rep := v.CheckBib(context.Background(), devlinWrong, BibOptions{Timeout: 30 * time.Second})
	if len(rep.Entries) != 1 {
		t.Fatalf("report: %+v", rep)
	}
	e := rep.Entries[0]
	if e.Status != Similar || e.Match == nil || e.Match.DOI != "10.18653/v1/n19-1423" || e.Match.Pages != "4171-4186" || !strings.Contains(e.Match.Venue, "North American Chapter") {
		t.Fatalf("entry: %+v %+v", e, e.Match)
	}
	joined := strings.Join(e.Mismatches, "\n")
	for _, want := range []string{
		"year: given 2018, the record says 2019; if 2018 is the year of a preprint",
		`venue: given "Proceedings of the 35th International Conference on Machine Learning (ICML)", the record says "Proceedings of the 2019 Conference of the North American Chapter`,
		`pages: given "1123--1134", the record says "4171-4186"`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in\n%s", want, joined)
		}
	}
	if len(e.Mismatches) != 3 {
		t.Errorf("mismatches: %v", e.Mismatches)
	}
}

func TestVerify_CorrectVenueAndPages(t *testing.T) {
	v, _ := newVerifier(t)
	res, err := v.Verify(context.Background(), Reference{
		Title:   "BERT: Pre-training of Deep Bidirectional Transformers for Language Understanding",
		Authors: []string{"Devlin", "Chang", "Lee", "Toutanova"},
		Year:    2019,
		Venue:   "Proceedings of NAACL-HLT 2019",
		Pages:   "4171–86",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Exists || len(res.Mismatches) != 0 || res.Match == nil || res.Match.DOI != "10.18653/v1/n19-1423" {
		t.Errorf("got %+v %+v", res, res.Match)
	}
}

func TestDetailMismatches(t *testing.T) {
	journal := sources.Work{Title: "Deep learning", Year: 2015, Venue: "Nature", Volume: "521", Issue: "7553", Pages: "436-444", Type: "journal-article"}
	cases := []struct {
		name    string
		ref     Reference
		w       sources.Work
		want    []string
		serious bool
	}{
		{"all agree", Reference{Venue: "Nature", Volume: "521", Issue: "7553", Pages: "436--444"}, journal, nil, false},
		{"abbreviated last page", Reference{Pages: "436–44"}, journal, nil, false},
		{"first page only", Reference{Pages: "436"}, journal, nil, false},
		{"wrong volume and issue", Reference{Volume: "520", Issue: "7552"}, journal, []string{`volume: given "520", the record says "521"`, `issue (number): given "7552", the record says "7553"`}, true},
		{"wrong pages", Reference{Pages: "pp. 1-9"}, journal, []string{`pages: given "pp. 1-9", the record says "436-444"`}, true},
		{"wrong venue", Reference{Venue: "Science"}, journal, []string{`venue: given "Science", the record says "Nature"`}, true},
		{"record lacks the fields", Reference{Venue: "Science", Pages: "1-9", Volume: "3"}, sources.Work{Title: "x"}, nil, false},
		{"article number", Reference{Pages: "Article 12"}, journal, nil, false},
		{"record is the preprint", Reference{Venue: "ICML", Pages: "1-9"}, sources.Work{Venue: "arXiv (Cornell University)", Type: "preprint", DOI: "10.48550/arxiv.1810.04805"}, nil, false},
		{"reference cites the preprint", Reference{Venue: "arXiv preprint arXiv:1810.04805"}, sources.Work{Venue: "NAACL", Pages: "4171-4186", Type: "proceedings-article"}, []string{`venue: the reference cites a preprint ("arXiv preprint arXiv:1810.04805"), the record is the published version in "NAACL", pages 4171-4186; cite the published version if possible`}, false},
		{"other name of the venue", Reference{Venue: "Commun. ACM"}, sources.Work{Venue: "Communications of the ACM", VenueNames: []string{"Commun. ACM"}}, nil, false},
	}
	for _, c := range cases {
		got, serious := detailMismatches(c.ref, c.w)
		if strings.Join(got, "|") != strings.Join(c.want, "|") || serious != c.serious {
			t.Errorf("%s: got %q (serious %v), want %q (%v)", c.name, got, serious, c.want, c.serious)
		}
	}
}

func TestYearMismatch(t *testing.T) {
	pub := sources.Work{Year: 2019, Type: "proceedings-article"}
	if m := yearMismatch(Reference{Year: 2018}, pub); !strings.Contains(m, "if 2018 is the year of a preprint") {
		t.Errorf("published, earlier year: %s", m)
	}
	pub.ArxivID = "1810.04805"
	if m := yearMismatch(Reference{Year: 2018}, pub); !strings.Contains(m, "arXiv preprint 1810.04805") {
		t.Errorf("published with arXiv ID: %s", m)
	}
	if m := yearMismatch(Reference{Year: 2019}, sources.Work{Year: 2018, Type: "preprint"}); !strings.Contains(m, "the record is the preprint") {
		t.Errorf("preprint, later year: %s", m)
	}
	if m := yearMismatch(Reference{Year: 2010}, pub); m != "year: given 2010, the record says 2019" {
		t.Errorf("far off: %s", m)
	}
}

func TestReferenceOf_Details(t *testing.T) {
	es, _ := parse(`@article{x, title={Deep learning}, journal={Nature}, volume={521}, number={7553}, pages={436--444}, year=2015}` + devlinWrong)
	if r := ReferenceOf(es[0]); r.Venue != "Nature" || r.Volume != "521" || r.Issue != "7553" || r.Pages != "436--444" {
		t.Errorf("article: %+v", r)
	}
	if r := ReferenceOf(es[1]); r.Venue != "Proceedings of the 35th International Conference on Machine Learning (ICML)" || r.Pages != "1123--1134" {
		t.Errorf("inproceedings: %+v", r)
	}
}
