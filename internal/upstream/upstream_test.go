package upstream

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pfisterer/literature-mcp/internal/metrics"
)

func newClient(m *metrics.Metrics) *Client {
	return New(Options{UserAgent: "test-agent/1 (mailto:x@example.org)", BaseBackoff: time.Millisecond, CacheSize: 10, CacheTTL: time.Minute, Metrics: m})
}

func TestGet_RetriesServerErrorsAndCaches(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "test-agent/1 (mailto:x@example.org)" || r.Header.Get("Accept") != "application/json" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("headers: %v", r.Header)
		}
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	m := metrics.New()
	c := newClient(m)
	req := Request{Upstream: "test", URL: srv.URL + "/x?q=secret+query", Accept: "application/json", Header: http.Header{"Authorization": {"Bearer k"}}}
	res, err := c.Get(context.Background(), req)
	if err != nil || res.Status != 200 || string(res.Body) != `{"ok":true}` {
		t.Fatalf("Get = %+v, %v", res, err)
	}
	if _, err := c.Get(context.Background(), req); err != nil || calls.Load() != 3 {
		t.Fatalf("second Get not from cache: calls %d, %v", calls.Load(), err)
	}
	if m.Retries.Value("test") != 2 || m.Cache.Value("test", "hit") != 1 || m.Upstream.Value("test", "ok") != 1 {
		t.Errorf("metrics: retries %v hits %v ok %v", m.Retries.Value("test"), m.Cache.Value("test", "hit"), m.Upstream.Value("test", "ok"))
	}
}

func TestGet_GivesUpAndHidesURL(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := newClient(nil)
	_, err := c.Get(context.Background(), Request{Upstream: "test", URL: srv.URL + "/?q=my+secret+thesis"})
	if err == nil || calls.Load() != 3 {
		t.Fatalf("err %v after %d calls, want error after 3", err, calls.Load())
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("error leaks the URL: %v", err)
	}
}

func TestGet_LongRetryAfterFailsAtOnce(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	m := metrics.New()
	_, err := newClient(m).Get(context.Background(), Request{Upstream: "test", URL: srv.URL})
	if !RateLimited(err) || calls.Load() != 1 {
		t.Fatalf("err %v after %d calls, want rate limited after 1", err, calls.Load())
	}
	if m.Upstream.Value("test", "rate_limited") != 1 {
		t.Error("rate_limited not counted")
	}
}

func TestGet_NotFoundIsAnAnswerAndCached(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	c := newClient(nil)
	for range 2 {
		res, err := c.Get(context.Background(), Request{Upstream: "test", URL: srv.URL})
		if err != nil || res.Status != 404 {
			t.Fatalf("Get = %+v %v", res, err)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("404 not cached: %d calls", calls.Load())
	}
}

func TestGet_NetworkErrorAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	defer srv.Close()
	c := New(Options{Timeout: 20 * time.Millisecond, Attempts: 2, BaseBackoff: time.Millisecond})
	_, err := c.Get(context.Background(), Request{Upstream: "slow", URL: srv.URL + "/?q=private"})
	if err == nil || !strings.Contains(err.Error(), "network error") || strings.Contains(err.Error(), "private") {
		t.Errorf("err = %v", err)
	}
}

func TestPacer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	c := New(Options{MinInterval: map[string]time.Duration{"arxiv": 50 * time.Millisecond}})
	start := time.Now()
	for i := range 3 {
		if _, err := c.Get(context.Background(), Request{Upstream: "arxiv", URL: srv.URL + "/" + string(rune('a'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Errorf("three paced requests took %v, want >= 100ms", d)
	}
}

func TestRetryAfter(t *testing.T) {
	if retryAfter("2") != 2*time.Second || retryAfter("") != 0 || retryAfter("x") != 0 {
		t.Error("retryAfter")
	}
}

func TestGet_NoCacheAndPost(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			if string(b) != `[{"x":1}]` || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("POST body %q, content type %q", b, r.Header.Get("Content-Type"))
			}
		}
		_, _ = w.Write([]byte(`{"user":"` + r.Header.Get("Zotero-API-Key") + `"}`))
	}))
	defer srv.Close()
	m := metrics.New()
	c := newClient(m)
	for _, k := range []string{"key-one", "key-two", "key-one"} {
		res, err := c.Get(context.Background(), Request{Upstream: "zotero", URL: srv.URL + "/keys/current", Header: http.Header{"Zotero-API-Key": {k}}, NoCache: true})
		if err != nil || string(res.Body) != `{"user":"`+k+`"}` {
			t.Errorf("%s: %s, %v", k, res.Body, err)
		}
	}
	for range 2 {
		if _, err := c.Get(context.Background(), Request{Upstream: "zotero", Method: http.MethodPost, URL: srv.URL + "/items", Body: []byte(`[{"x":1}]`), ContentType: "application/json"}); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 5 || m.Cache.Value("zotero", "hit")+m.Cache.Value("zotero", "miss") != 0 {
		t.Errorf("calls %d, cache lookups %v: NoCache and POST must bypass the cache", calls.Load(), m.Cache.Value("zotero", "miss"))
	}
}

func TestGet_Backoff(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Backoff", "60")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	c := newClient(nil)
	if _, err := c.Get(context.Background(), Request{Upstream: "zotero", URL: srv.URL, NoCache: true}); err != nil {
		t.Fatal(err)
	}
	_, err := c.Get(context.Background(), Request{Upstream: "zotero", URL: srv.URL, NoCache: true})
	if err == nil || !strings.Contains(err.Error(), "pause") || calls.Load() != 1 {
		t.Errorf("during Backoff: %v after %d calls, want an error without a request", err, calls.Load())
	}
	if _, err := c.Get(context.Background(), Request{Upstream: "other", URL: srv.URL, NoCache: true}); err != nil {
		t.Errorf("Backoff of one upstream holds another: %v", err)
	}
}
