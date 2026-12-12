package zotero

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pfisterer/literature-mcp/internal/sources"
	"github.com/pfisterer/literature-mcp/internal/testutil"
	"github.com/pfisterer/literature-mcp/internal/upstream"
)

// Test keys of the hand-written fixtures in testdata/upstream/zotero: A may write, B is read-only.
const (
	keyA = "AAAAAAAAAAAAAAAAAAAAAAA1"
	keyB = "BBBBBBBBBBBBBBBBBBBBBBB2"
)

func TestKeyFrom(t *testing.T) {
	for _, k := range []string{"", "   ", "{{ZOTERO_API_KEY}}", "${ZOTERO_API_KEY}", "{{ZOTERO_API_KEY"} {
		if _, err := keyFrom(WithKey(context.Background(), k)); !errors.Is(err, ErrNoKey) {
			t.Errorf("%q: %v, want ErrNoKey", k, err)
		}
	}
	if _, err := keyFrom(context.Background()); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
	_, err := keyFrom(WithKey(context.Background(), "has spaces and-dashes"))
	if err == nil || errors.Is(err, ErrNoKey) || strings.Contains(err.Error(), "spaces") {
		t.Errorf("bad format: %v", err)
	}
	if k, err := keyFrom(WithKey(context.Background(), " "+keyA+" ")); err != nil || k != keyA {
		t.Errorf("good key: %q, %v", k, err)
	}
	// The context value does not print the key.
	if s := (apiKey(keyA)).String(); strings.Contains(s, keyA) {
		t.Errorf("apiKey prints the key")
	}
}

func TestItemMapping(t *testing.T) {
	var r apiItem
	if err := json.Unmarshal([]byte(`{"key":"AAAA2345","meta":{"parsedDate":"2017"},"data":{"itemType":"conferencePaper","title":"Attention Is All You Need","creators":[{"creatorType":"author","firstName":"Ashish","lastName":"Vaswani"},{"creatorType":"author","firstName":"Noam","lastName":"Shazeer"},{"creatorType":"author","firstName":"Niki","lastName":"Parmar"},{"creatorType":"author","firstName":"Jakob","lastName":"Uszkoreit"},{"creatorType":"author","firstName":"Llion","lastName":"Jones"},{"creatorType":"author","name":"Google Brain"},{"creatorType":"editor","firstName":"I.","lastName":"Guyon"}],"proceedingsTitle":"Advances in Neural Information Processing Systems","volume":"30","pages":"5998–6008","extra":"arXiv: 1706.03762\nCitation Key: vaswani2017attention\nDOI: 10.48550/arXiv.1706.03762","tags":[{"tag":"transformer"}],"collections":["COLL0001"]}}`), &r); err != nil {
		t.Fatal(err)
	}
	it := r.item()
	if it.CitationKey != "vaswani2017attention" || it.Venue != "Advances in Neural Information Processing Systems" || it.Year != 2017 || it.DOI != "10.48550/arxiv.1706.03762" {
		t.Errorf("item = %+v", it)
	}
	if len(it.Authors) != 6 || it.Authors[5] != "et al. (6 authors)" || it.Authors[0] != "Ashish Vaswani" {
		t.Errorf("authors = %v", it.Authors)
	}
	// The native field wins over Extra.
	if k := citationKey(itemData{CitationKey: "native2020", Extra: "Citation Key: extra2020"}); k != "native2020" {
		t.Errorf("citation key = %q", k)
	}
	if k := citationKey(itemData{Extra: "bibtex: legacy2019key"}); k != "legacy2019key" {
		t.Errorf("legacy citation key = %q", k)
	}
	if k := citationKey(itemData{CitationKey: "bad key,"}); k != "" {
		t.Errorf("invalid key used: %q", k)
	}
}

func TestWithCitationKey(t *testing.T) {
	entry := "\n@inproceedings{vaswani_attention_2017,\n\ttitle = {Attention {Is} {All} {You} {Need}},\n\tbooktitle = {Advances in {Neural} {Information} {Processing} {Systems}},\n\tauthor = {Vaswani, Ashish},\n\tyear = {2017},\n}\n"
	got, key := withCitationKey(entry, "vaswani2017attention")
	if key != "vaswani2017attention" || !strings.Contains(got, "@inproceedings{vaswani2017attention,\n\ttitle = {Attention {Is} {All} {You} {Need}},") || strings.Contains(got, "vaswani_attention_2017") {
		t.Errorf("rewritten = %q (%s)", got, key)
	}
	got, key = withCitationKey(entry, "")
	if got != entry || key != "vaswani_attention_2017" {
		t.Errorf("no citation key: %q %s", got, key)
	}
}

func TestItemFromWork(t *testing.T) {
	w := sources.Work{Title: "BERT", Type: "proceedings-article", Year: 2019, Venue: "Proceedings of NAACL", Pages: "4171-4186", DOI: "10.18653/v1/n19-1423", Source: "crossref", People: []sources.Person{{Given: "Jacob", Family: "Devlin"}, {Name: "Google AI"}}}
	it := ItemFromWork(w, []string{"COLL0002"}, []string{"nlp", " "})
	b, _ := json.Marshal(it)
	s := string(b)
	for _, want := range []string{`"itemType":"conferencePaper"`, `"proceedingsTitle":"Proceedings of NAACL"`, `"creators":[{"creatorType":"author","firstName":"Jacob","lastName":"Devlin"},{"creatorType":"author","name":"Google AI"}]`, `"DOI":"10.18653/v1/n19-1423"`, `"date":"2019"`, `"collections":["COLL0002"]`, `"tags":[{"tag":"nlp"}]`, `"url":"https://doi.org/10.18653/v1/n19-1423"`} {
		if !strings.Contains(s, want) {
			t.Errorf("item lacks %s: %s", want, s)
		}
	}
	cases := map[string][2]string{
		"journal-article": {"journalArticle", "publicationTitle"},
		"book-chapter":    {"bookSection", "bookTitle"},
		"posted-content":  {"preprint", "repository"},
		"report":          {"report", "institution"},
		"dataset":         {"document", "publisher"},
	}
	for typ, want := range cases {
		it := ItemFromWork(sources.Work{Title: "T", Type: typ, Venue: "V", Authors: []string{"Ada Lovelace"}}, nil, nil)
		if it["itemType"] != want[0] || it[want[1]] != "V" {
			t.Errorf("%s: %v", typ, it)
		}
		if c := it["creators"].([]creator); len(c) != 1 || c[0].LastName != "Lovelace" || c[0].FirstName != "Ada" {
			t.Errorf("%s creators: %v", typ, c)
		}
	}
	it = ItemFromWork(sources.Work{Title: "T", Type: "preprint", ArxivID: "1706.03762"}, nil, nil)
	if it["archiveID"] != "arXiv:1706.03762" || it["repository"] != "arXiv" {
		t.Errorf("preprint: %v", it)
	}
}

func TestFindCollection(t *testing.T) {
	cols := []Collection{{Key: "COLL0001", Name: "Thesis"}, {Key: "COLL0002", Name: "Chapter 2", ParentKey: "COLL0001", Parent: "Thesis"}, {Key: "COLL0003", Name: "Chapter 2"}, {Key: "COLL0004", Name: "Sub", ParentKey: "COLL0002"}}
	if c, err := FindCollection(cols, "thesis"); err != nil || c.Key != "COLL0001" {
		t.Errorf("by name: %v %v", c, err)
	}
	if c, err := FindCollection(cols, "coll0003"); err != nil || c.Key != "COLL0003" {
		t.Errorf("by key: %v %v", c, err)
	}
	if _, err := FindCollection(cols, "chapter 2"); err == nil || !strings.Contains(err.Error(), "COLL0002 (in Thesis)") {
		t.Errorf("ambiguous: %v", err)
	}
	if got := strings.Join(Subcollections(cols, "COLL0001"), ","); got != "COLL0001,COLL0002,COLL0004" {
		t.Errorf("subcollections = %s", got)
	}
}

func TestExport_CapAndLeftOut(t *testing.T) {
	fx := testutil.NewServer(t, "../../testdata/upstream")
	c := upstream.New(upstream.Options{UserAgent: "test", Attempts: 1, CacheSize: 100, CacheTTL: time.Minute})
	z := New(c, fx.Base("zotero"), time.Minute)
	z.PageSize = 2
	ctx := WithKey(context.Background(), keyA)
	a, err := z.Key(ctx)
	if err != nil || a.UserID != 111111 || !a.Write || !a.CanReadGroup(333333) {
		t.Fatalf("key = %+v, %v", a, err)
	}
	lib, err := z.Library(ctx, a, "")
	if err != nil {
		t.Fatal(err)
	}
	ex, err := z.Export(ctx, lib, Selection{Collections: []string{"COLL0001"}}, "bibtex", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(ex.Entries) != 2 || ex.LeftOut != 2 || ex.Entries[0].Key != "vaswani2017attention" {
		t.Errorf("export = %+v", ex)
	}
	g, err := z.Library(ctx, a, "dhbw lab")
	if err != nil || g.Prefix != "/groups/333333" {
		t.Errorf("group library = %+v, %v", g, err)
	}
	for _, call := range fx.Calls("zotero") {
		if call.Header.Get("Zotero-API-Key") != keyA || call.Header.Get("Zotero-API-Version") != "3" {
			t.Errorf("headers of %s: %v", call.Path, call.Header)
		}
	}
}
