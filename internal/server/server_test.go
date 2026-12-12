package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pfisterer/literature-mcp/internal/metrics"
	"github.com/pfisterer/literature-mcp/internal/server"
	"github.com/pfisterer/literature-mcp/internal/sources"
	"github.com/pfisterer/literature-mcp/internal/testutil"
	"github.com/pfisterer/literature-mcp/internal/tools"
	"github.com/pfisterer/literature-mcp/internal/upstream"
	"github.com/pfisterer/literature-mcp/internal/verify"
	"github.com/pfisterer/literature-mcp/internal/zotero"
	"go.uber.org/zap"
)

const token = "test-token-0123456789abcdef"

type bearer struct {
	tok    string
	header http.Header
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	for k, v := range b.header {
		r.Header[k] = v
	}
	return http.DefaultTransport.RoundTrip(r)
}

// env is the real handler on the recorded upstream answers.
type env struct {
	fx  *testutil.Server
	srv *httptest.Server
	m   *metrics.Metrics
}

// newEnv builds the handler with both MCP servers; log may be nil.
func newEnv(t *testing.T, perMinute int, log *zap.SugaredLogger) *env {
	t.Helper()
	fx := testutil.NewServer(t, "../../testdata/upstream")
	m := metrics.New()
	// One client with a cache for all upstreams, Zotero included, so the tests show that Zotero answers bypass the cache.
	c := upstream.New(upstream.Options{UserAgent: "test", Attempts: 1, CacheSize: 100, CacheTTL: time.Minute, Metrics: m, Log: log})
	oa := &sources.OpenAlex{C: c, Base: fx.Base("openalex"), Mailto: "literature-mcp@example.org"}
	cr := &sources.Crossref{C: c, Base: fx.Base("crossref"), Mailto: "literature-mcp@example.org"}
	z := zotero.New(c, fx.Base("zotero"), time.Minute)
	z.PageSize = 2
	deps := tools.Deps{
		OpenAlex: oa, Crossref: cr, DOIOrg: &sources.DOIOrg{C: c, Base: fx.Base("doi")},
		Arxiv:           &sources.Arxiv{C: c, Base: fx.Base("arxiv")},
		SemanticScholar: &sources.SemanticScholar{C: c, Base: fx.Base("s2")},
		Verifier:        &verify.Verifier{Crossref: cr, OpenAlex: oa},
		Bib:             verify.BibOptions{MaxEntries: 10, Timeout: 20 * time.Second},
		Zotero:          z,
		Metrics:         m, Log: log, Version: "test",
	}
	h := server.Handler(tools.NewServer(deps), server.Options{Tokens: []server.Token{{Name: "test", Value: token}}, PerMinute: perMinute, Burst: 5, Metrics: m, Log: log, Zotero: tools.NewZoteroServer(deps)})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &env{fx: fx, srv: srv, m: m}
}

// connect opens an SDK client session on path with the bearer token and the extra headers.
func (e *env) connect(t *testing.T, path string, header http.Header) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	transport := &mcp.StreamableClientTransport{Endpoint: e.srv.URL + path, HTTPClient: &http.Client{Transport: bearer{token, header}}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil).Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// setup runs the real MCP server on the recorded upstream answers and connects an SDK client to /mcp over Streamable HTTP.
func setup(t *testing.T, perMinute int) (*mcp.ClientSession, *httptest.Server, *metrics.Metrics) {
	t.Helper()
	e := newEnv(t, perMinute, nil)
	return e.connect(t, "/mcp", nil), e.srv, e.m
}

func call(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, out any) *mcp.CallToolResult {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if out != nil && !res.IsError {
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	return res
}

func TestTools_List(t *testing.T) {
	s, _, _ := setup(t, 0)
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
	if got := strings.Join(names, ","); got != "bibtex_for_doi,check_bib,get_citations,get_references,get_work,search_literature,verify_reference" {
		t.Errorf("tools = %s", got)
	}
	b, _ := json.Marshal(res.Tools[5].InputSchema)
	if !strings.Contains(string(b), `"enum":["openalex","arxiv","semantic_scholar","all"]`) || !strings.Contains(string(b), `"required":["query"]`) {
		t.Errorf("search_literature schema: %s", b)
	}
}

func TestTools_VerifyReference(t *testing.T) {
	s, _, m := setup(t, 0)
	var out verify.Result
	call(t, s, "verify_reference", map[string]any{"title": "Imagenet clasification with deep convolutonal neural netwroks", "authors": []string{"Krizhevsky"}, "year": 2017}, &out)
	if out.Status != "exists" || out.Match == nil || out.Match.DOI != "10.1145/3065386" || len(out.Mismatches) != 1 {
		t.Errorf("verify_reference = %+v", out)
	}
	call(t, s, "verify_reference", map[string]any{"title": "Quantum blockchain synergies for sustainable llama herding in the Swabian Alps", "authors": []string{"Hubertus Zwiebelmann"}, "year": 2021}, &out)
	if out.Status != "not_found" {
		t.Errorf("invented = %+v", out)
	}
	if m.ToolCalls.Value("verify_reference", "ok") != 2 {
		t.Errorf("tool calls not counted")
	}
}

func TestTools_BibTeXAndWork(t *testing.T) {
	s, _, _ := setup(t, 0)
	var bib struct{ Key, BibTeX string }
	call(t, s, "bibtex_for_doi", map[string]any{"doi": "https://doi.org/10.1145/3065386"}, &bib)
	if bib.Key != "krizhevsky2017imagenet" || !strings.Contains(bib.BibTeX, "journal = {Communications of the ACM}") {
		t.Errorf("bibtex_for_doi = %+v", bib)
	}
	var w struct {
		sources.Work
		ReferencesCount int `json:"references_count"`
	}
	call(t, s, "get_work", map[string]any{"id": "arXiv:1706.03762v5"}, &w)
	if w.Title != "Attention Is All You Need" || w.Abstract == "" || w.ReferencesCount == 0 || w.OpenAlexID != "W2626778328" {
		t.Errorf("get_work = %+v", w)
	}
	res := call(t, s, "get_work", map[string]any{"id": "not an id"}, nil)
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "is not a DOI, OpenAlex ID or arXiv ID") {
		t.Errorf("bad id: %+v", res)
	}
	res = call(t, s, "bibtex_for_doi", map[string]any{"doi": "10.9999/does.not.exist.4711"}, nil)
	if !res.IsError {
		t.Errorf("unknown DOI should be a tool error")
	}
}

func TestTools_Search(t *testing.T) {
	s, _, _ := setup(t, 0)
	var out struct {
		Results  []sources.Work
		Total    int
		Sources  []string
		Warnings []string
	}
	call(t, s, "search_literature", map[string]any{"query": "retrieval augmented generation", "year_from": 2020, "year_to": 2024, "type": "article", "open_access_only": true, "limit": 3}, &out)
	if len(out.Results) != 3 || out.Total == 0 || strings.Join(out.Sources, ",") != "openalex" || out.Results[0].Abstract != "" {
		t.Errorf("search = %+v", out)
	}
	res := call(t, s, "search_literature", map[string]any{"query": "x", "type": "poem"}, nil)
	if !res.IsError {
		t.Errorf("enum not enforced: %+v", res)
	}
}

func TestTools_CitationsAndReferences(t *testing.T) {
	s, _, _ := setup(t, 0)
	var out struct {
		Work    struct{ Title, OpenAlexID string }
		Total   int
		Results []sources.Work
	}
	call(t, s, "get_citations", map[string]any{"id": "10.48550/arXiv.1706.03762", "limit": 2}, &out)
	if len(out.Results) != 2 || out.Total < 1000 || out.Work.Title != "Attention Is All You Need" {
		t.Errorf("get_citations = %+v", out)
	}
	call(t, s, "get_references", map[string]any{"id": "W2626778328", "limit": 3}, &out)
	if len(out.Results) != 3 || out.Total == 0 || *out.Results[0].CitedBy < *out.Results[2].CitedBy {
		t.Errorf("get_references = %+v", out)
	}
}

func TestTools_CheckBib(t *testing.T) {
	s, _, _ := setup(t, 0)
	var rep verify.BibReport
	call(t, s, "check_bib", map[string]any{"bibtex": `@article{krizhevsky2017imagenet, title={ImageNet classification with deep convolutional neural networks}, author={Krizhevsky, Alex and Sutskever, Ilya and Hinton, Geoffrey E.}, journal={Communications of the ACM}, year={2017}, doi={10.1145/3065386}}
@misc{nothing, note={x}}`}, &rep)
	if rep.Summary["exists"] != 1 || rep.Summary["unverifiable"] != 1 {
		t.Errorf("check_bib = %+v", rep)
	}
}

func TestHTTP_AuthRateLimitHealthMetrics(t *testing.T) {
	_, srv, _ := setup(t, 60)
	post := func(tok string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res
	}
	for _, tok := range []string{"", "wrong-token-0123456789abcdef"} {
		if res := post(tok); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("token %q: %d, want 401", tok, res.StatusCode)
		}
	}
	// setup's connect used one request of the burst of 5 (stateless: initialize, initialized notification).
	limited := false
	for range 10 {
		if res := post(token); res.StatusCode == http.StatusTooManyRequests {
			limited = res.Header.Get("Retry-After") != ""
			break
		}
	}
	if !limited {
		t.Error("no 429 with Retry-After after the burst")
	}
	res, err := http.Get(srv.URL + "/healthz")
	if err != nil || res.StatusCode != 200 {
		t.Errorf("healthz: %v %v", res, err)
	}
	res, err = http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := res.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	for _, want := range []string{`literature_mcp_rejected_requests_total{reason="unauthorized"} 2`, `literature_mcp_rejected_requests_total{reason="rate_limited"} 1`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("metrics lack %q:\n%s", want, b.String())
		}
	}
}
