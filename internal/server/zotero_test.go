package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// Test keys of the hand-written fixtures in testdata/upstream/zotero: A (user 111111) may write and read groups, B (user 222222) is read-only.
const (
	keyA = "AAAAAAAAAAAAAAAAAAAAAAA1"
	keyB = "BBBBBBBBBBBBBBBBBBBBBBB2"
)

type zItem struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	Authors     []string `json:"authors"`
	Year        int      `json:"year"`
	ItemType    string   `json:"item_type"`
	Venue       string   `json:"venue"`
	DOI         string   `json:"doi"`
	CitationKey string   `json:"citation_key"`
	Tags        []string `json:"tags"`
	Collections []string `json:"collections"`
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func listNames(t *testing.T, s *mcp.ClientSession) string {
	t.Helper()
	res, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Description == "" || tool.InputSchema == nil || tool.OutputSchema == nil {
			t.Errorf("%s: description or schema missing", tool.Name)
		}
	}
	return strings.Join(names, ",")
}

func TestZotero_EndpointsAndTools(t *testing.T) {
	e := newEnv(t, 0, nil)
	if got := listNames(t, e.connect(t, "/mcp", nil)); got != "bibtex_for_doi,check_bib,get_citations,get_references,get_work,search_literature,verify_reference" {
		t.Errorf("/mcp tools = %s", got)
	}
	zs := e.connect(t, "/mcp/zotero", nil)
	if got := listNames(t, zs); got != "zotero_add_by_doi,zotero_bibtex,zotero_check,zotero_collections,zotero_search" {
		t.Errorf("/mcp/zotero tools = %s", got)
	}
	res, err := zs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if ro := tool.Annotations.ReadOnlyHint; ro != (tool.Name != "zotero_add_by_doi") {
			t.Errorf("%s: read-only hint %v", tool.Name, ro)
		}
	}
	for _, tok := range []string{"", "wrong-token-0123456789abcdef"} {
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/mcp/zotero", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Zotero-API-Key", keyA)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Errorf("/mcp/zotero with token %q: %d, want 401", tok, r.StatusCode)
		}
	}
}

func TestZotero_MissingOrPlaceholderKey(t *testing.T) {
	e := newEnv(t, 0, nil)
	for _, h := range []http.Header{nil, {"Zotero-Api-Key": {"{{ZOTERO_API_KEY}}"}}, {"Zotero-Api-Key": {"  "}}} {
		s := e.connect(t, "/mcp/zotero", h)
		res := call(t, s, "zotero_search", map[string]any{"query": "attention"}, nil)
		if !res.IsError || !strings.HasPrefix(text(res), "No Zotero API key: create one at https://www.zotero.org/settings/keys") {
			t.Errorf("header %v: %+v", h, text(res))
		}
	}
	if n := len(e.fx.Calls("zotero")); n != 0 {
		t.Errorf("%d requests to Zotero without a key", n)
	}
}

func TestZotero_SearchAndCollections(t *testing.T) {
	e := newEnv(t, 0, nil)
	s := e.connect(t, "/mcp/zotero", http.Header{"Zotero-Api-Key": {keyA}})
	var out struct {
		Library string
		Total   int
		Results []zItem
	}
	call(t, s, "zotero_search", map[string]any{"query": "attention"}, &out)
	if out.Total != 1 || len(out.Results) != 1 || out.Library != "user library" {
		t.Fatalf("search = %+v", out)
	}
	it := out.Results[0]
	if it.Key != "AAAA2345" || it.CitationKey != "vaswani2017attention" || it.ItemType != "conferencePaper" || it.Venue != "Advances in Neural Information Processing Systems" || it.Year != 2017 || len(it.Authors) != 6 || it.Authors[5] != "et al. (8 authors)" || strings.Join(it.Collections, ",") != "Thesis,Chapter 2" || strings.Join(it.Tags, ",") != "transformer" {
		t.Errorf("item = %+v", it)
	}
	call(t, s, "zotero_search", map[string]any{"collection": "THESIS"}, &out)
	if out.Total != 3 || len(out.Results) != 3 || out.Results[1].CitationKey != "krizhevsky2017imagenet" || out.Results[1].DOI != "10.1145/3065386" || out.Results[2].CitationKey != "" {
		t.Errorf("search in collection = %+v", out)
	}
	res := call(t, s, "zotero_search", map[string]any{"collection": "Nope"}, nil)
	if !res.IsError || !strings.Contains(text(res), `no collection "Nope"`) {
		t.Errorf("unknown collection: %s", text(res))
	}
	var cols struct {
		Collections []struct {
			Key, Name, Parent string
			Items             int
		}
		Groups []struct {
			ID       int64
			Name     string
			Readable bool
		}
	}
	call(t, s, "zotero_collections", map[string]any{}, &cols)
	if len(cols.Collections) != 2 || cols.Collections[0].Name != "Chapter 2" || cols.Collections[0].Parent != "Thesis" || cols.Collections[1].Items != 3 || len(cols.Groups) != 1 || cols.Groups[0].Name != "DHBW Lab" || !cols.Groups[0].Readable {
		t.Errorf("collections = %+v", cols)
	}
}

func TestZotero_BibTeXPaginationAndKeys(t *testing.T) {
	e := newEnv(t, 0, nil)
	s := e.connect(t, "/mcp/zotero", http.Header{"Zotero-Api-Key": {keyA}})
	var out struct {
		BibTeX  string `json:"bibtex"`
		Count   int    `json:"count"`
		Entries []struct {
			ItemKey string `json:"item_key"`
			Key     string `json:"key"`
		} `json:"entries"`
		LeftOut int `json:"left_out"`
	}
	call(t, s, "zotero_bibtex", map[string]any{"collection": "Thesis", "include_subcollections": true}, &out)
	if out.Count != 3 || out.LeftOut != 0 || len(out.Entries) != 3 {
		t.Fatalf("bibtex = %+v", out)
	}
	for i, want := range []string{"AAAA2345=vaswani2017attention", "BBBB2345=krizhevsky2017imagenet", "CCCC2345=goodfellow_deep_2016"} {
		if got := out.Entries[i].ItemKey + "=" + out.Entries[i].Key; got != want {
			t.Errorf("entry %d = %s, want %s", i, got, want)
		}
	}
	for _, want := range []string{"@inproceedings{vaswani2017attention,", "@article{krizhevsky2017imagenet,", "@book{goodfellow_deep_2016,"} {
		if !strings.Contains(out.BibTeX, want) {
			t.Errorf("bibtex lacks %q:\n%s", want, out.BibTeX)
		}
	}
	if strings.Contains(out.BibTeX, "vaswani_attention_2017") {
		t.Errorf("Zotero's own key left in:\n%s", out.BibTeX)
	}
	// Collection Thesis in two pages of 2 (the note on page 2 is skipped), then Chapter 2 (its item is a duplicate).
	pages := 0
	for _, c := range e.fx.Calls("zotero") {
		if strings.Contains(c.Query, "include=data%2Cbibtex") {
			pages++
		}
	}
	if pages != 3 {
		t.Errorf("%d export requests, want 3", pages)
	}
	res := call(t, s, "zotero_bibtex", map[string]any{"item_keys": []string{"not a key"}}, nil)
	if !res.IsError {
		t.Errorf("bad item key accepted")
	}
}

func TestZotero_Check(t *testing.T) {
	e := newEnv(t, 0, nil)
	s := e.connect(t, "/mcp/zotero", http.Header{"X-Zotero-Api-Key": {keyA}})
	var out struct {
		Summary map[string]int
		Entries []struct {
			ItemKey string `json:"item_key"`
			Key     string `json:"key"`
			Status  string `json:"status"`
		}
	}
	call(t, s, "zotero_check", map[string]any{"item_keys": []string{"bbbb2345"}}, &out)
	if len(out.Entries) != 1 || out.Entries[0].ItemKey != "BBBB2345" || out.Entries[0].Key != "krizhevsky2017imagenet" || out.Entries[0].Status != "exists" || out.Summary["exists"] != 1 {
		t.Errorf("check = %+v", out)
	}
}

func TestZotero_AddByDOI(t *testing.T) {
	e := newEnv(t, 0, nil)
	b := e.connect(t, "/mcp/zotero", http.Header{"Zotero-Api-Key": {keyB}})
	res := call(t, b, "zotero_add_by_doi", map[string]any{"doi": "10.1145/3065386"}, nil)
	if !res.IsError || !strings.Contains(text(res), "read-only") {
		t.Errorf("read-only key: %s", text(res))
	}
	a := e.connect(t, "/mcp/zotero", http.Header{"Zotero-Api-Key": {keyA}})
	var out struct {
		Status string
		Item   zItem
		Note   string
	}
	call(t, a, "zotero_add_by_doi", map[string]any{"doi": "https://doi.org/10.1145/3065386"}, &out)
	if out.Status != "already_in_library" || out.Item.Key != "BBBB2345" {
		t.Errorf("duplicate = %+v", out)
	}
	for _, c := range e.fx.Calls("zotero") {
		if c.Method != http.MethodGet {
			t.Errorf("duplicate DOI was written: %s %s", c.Method, c.Path)
		}
	}
	// Already in the library but not in the collection: put into it with a PATCH (keeping its other collections, guarded by its version), no second item.
	call(t, a, "zotero_add_by_doi", map[string]any{"doi": "10.1145/3065386", "collection": "chapter 2"}, &out)
	if out.Status != "added_to_collection" || out.Item.Key != "BBBB2345" || !slices.Contains(out.Item.Collections, "Chapter 2") {
		t.Errorf("added to collection = %+v", out)
	}
	var patched bool
	for _, c := range e.fx.Calls("zotero") {
		switch c.Method {
		case http.MethodPost:
			t.Errorf("an item was created for a work already in the library: %s", c.Path)
		case http.MethodPatch:
			patched = true
			var body struct{ Collections []string }
			if err := json.Unmarshal(c.Body, &body); err != nil || !slices.Contains(body.Collections, "COLL0002") || c.Header.Get("If-Unmodified-Since-Version") != "120" {
				t.Errorf("patch %s %s (version %q): %v", c.Path, c.Body, c.Header.Get("If-Unmodified-Since-Version"), err)
			}
		}
	}
	if !patched {
		t.Error("no PATCH")
	}
	call(t, a, "zotero_add_by_doi", map[string]any{"doi": "10.48550/arXiv.1706.03762", "collection": "chapter 2", "tags": []string{"transformer"}}, &out)
	if out.Status != "added" || out.Item.Key != "NEWK2345" || out.Item.ItemType != "preprint" || out.Item.Venue != "arXiv" || strings.Join(out.Item.Collections, ",") != "Chapter 2" {
		t.Errorf("added = %+v", out)
	}
	var post *struct {
		body  []byte
		token string
	}
	for _, c := range e.fx.Calls("zotero") {
		if c.Method == http.MethodPost {
			post = &struct {
				body  []byte
				token string
			}{c.Body, c.Header.Get("Zotero-Write-Token")}
		}
	}
	if post == nil {
		t.Fatal("no POST")
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(post.token) {
		t.Errorf("write token %q", post.token)
	}
	var items []map[string]any
	if err := json.Unmarshal(post.body, &items); err != nil || len(items) != 1 {
		t.Fatalf("body %s: %v", post.body, err)
	}
	it := items[0]
	cr, _ := json.Marshal(it["creators"])
	if it["itemType"] != "preprint" || it["repository"] != "arXiv" || it["archiveID"] != "arXiv:1706.03762" || it["url"] != "https://arxiv.org/abs/1706.03762" || it["pages"] != nil || it["title"] != "Attention Is All You Need" || it["DOI"] != "10.48550/arxiv.1706.03762" || fmt.Sprint(it["collections"]) != "[COLL0002]" || !strings.Contains(string(cr), `"lastName":"Vaswani"`) || it["libraryCatalog"] != "OpenAlex" {
		t.Errorf("posted item = %v", it)
	}
}

// TestZotero_KeysIsolatedAndNeverLogged runs two people's keys against the same server with a shared upstream cache: each sees only their own library, and neither key shows up in any log line (debug included), error, tool output or metric.
func TestZotero_KeysIsolatedAndNeverLogged(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	e := newEnv(t, 0, zap.New(core).Sugar())
	a := e.connect(t, "/mcp/zotero", http.Header{"Zotero-Api-Key": {keyA}})
	b := e.connect(t, "/mcp/zotero", http.Header{"Zotero-Api-Key": {keyB}})
	var outputs []string
	search := func(s *mcp.ClientSession) string {
		res := call(t, s, "zotero_search", map[string]any{"query": "attention"}, nil)
		outputs = append(outputs, text(res))
		var out struct{ Results []zItem }
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &out)
		var keys []string
		for _, it := range out.Results {
			keys = append(keys, it.Key)
		}
		return strings.Join(keys, ",")
	}
	if got := search(a); got != "AAAA2345" {
		t.Errorf("A sees %s", got)
	}
	if got := search(b); got != "DDDD2345" {
		t.Errorf("B sees %s, want only B's item", got)
	}
	if got := search(a); got != "AAAA2345" {
		t.Errorf("A again sees %s", got)
	}
	// Errors: a read-only key, a Zotero 403 and an unknown collection.
	for _, r := range []*mcp.CallToolResult{
		call(t, b, "zotero_add_by_doi", map[string]any{"doi": "10.1145/3065386"}, nil),
		call(t, b, "zotero_search", map[string]any{"library": "999999"}, nil),
		call(t, a, "zotero_bibtex", map[string]any{"collection": "Nope"}, nil),
	} {
		if !r.IsError {
			t.Errorf("expected an error: %s", text(r))
		}
		outputs = append(outputs, text(r))
	}
	if n := e.m.Cache.Value("zotero", "hit") + e.m.Cache.Value("zotero", "miss"); n != 0 {
		t.Errorf("Zotero answers went through the cache (%v lookups)", n)
	}
	keyCalls := 0
	for _, c := range e.fx.Calls("zotero") {
		if c.Path == "/keys/current" {
			keyCalls++
		}
	}
	if keyCalls != 2 {
		t.Errorf("%d key checks, want one per key (then remembered)", keyCalls)
	}
	res, err := http.Get(e.srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	outputs = append(outputs, string(m))
	if logs.Len() == 0 {
		t.Fatal("nothing logged")
	}
	for _, l := range logs.All() {
		outputs = append(outputs, l.Message+" "+fmt.Sprint(l.ContextMap()))
	}
	for _, o := range outputs {
		for _, k := range []string{keyA, keyB} {
			if strings.Contains(o, k) {
				t.Errorf("key leaked: %s", o)
			}
		}
	}
}
