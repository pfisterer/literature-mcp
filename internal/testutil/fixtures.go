// Package testutil replays recorded answers of the public literature APIs for tests. A request to the fixture server under /<upstream>/... is answered from testdata/<upstream>/<hash>.http (first line the status, then optional response header lines starting with "> ", then the body); the hash covers the Accept header, the path and the query without mailto, and in addition the method if it is not GET and the Zotero-API-Key header if there is one (Zotero answers depend on the key). With RECORD=1 in the environment a missing file is fetched once from the real API and written, so the fixtures are real public metadata; Zotero is never recorded (personal libraries need a personal key), its fixtures are hand-written in the documented format.
package testutil

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Upstreams are the real base URLs by name.
var Upstreams = map[string]string{
	"openalex": "https://api.openalex.org",
	"crossref": "https://api.crossref.org",
	"doi":      "https://doi.org",
	"arxiv":    "https://export.arxiv.org/api/query",
	"s2":       "https://api.semanticscholar.org/graph/v1",
}

// Server is a fixture server.
type Server struct {
	*httptest.Server
	dir    string
	mu     sync.Mutex
	misses []string
	calls  []Call
	// Requests counts the requests per upstream.
	Requests map[string]int
}

// Call is one request the fixture server saw.
type Call struct {
	Upstream string
	Method   string
	// Path is the path below the upstream, Query the raw query.
	Path   string
	Query  string
	Header http.Header
	Body   []byte
}

// Calls returns the requests to upstream so far.
func (s *Server) Calls(upstream string) []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Call
	for _, c := range s.calls {
		if c.Upstream == upstream {
			out = append(out, c)
		}
	}
	return out
}

// Base is the URL to configure for an upstream.
func (s *Server) Base(upstream string) string { return s.URL + "/" + upstream }

func key(r *http.Request, rest string) string {
	q := r.URL.Query()
	q.Del("mailto")
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	if r.Method != http.MethodGet {
		b.WriteString(r.Method + " ")
	}
	if k := r.Header.Get("Zotero-API-Key"); k != "" {
		b.WriteString("key=" + k + " ")
	}
	b.WriteString(r.Header.Get("Accept"))
	b.WriteString(" ")
	b.WriteString(rest)
	for _, k := range keys {
		b.WriteString("&" + k + "=" + strings.Join(q[k], ","))
	}
	h := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(h[:8])
}

// NewServer serves the fixtures in dir (testdata/upstream, relative to the test's package).
func NewServer(t *testing.T, dir string) *Server {
	t.Helper()
	s := &Server{dir: dir, Requests: map[string]int{}}
	record := os.Getenv("RECORD") == "1"
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)
		up := parts[0]
		rest := ""
		if len(parts) == 2 {
			rest = "/" + parts[1]
		}
		reqBody, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.Requests[up]++
		s.calls = append(s.calls, Call{Upstream: up, Method: r.Method, Path: rest, Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: reqBody})
		s.mu.Unlock()
		file := filepath.Join(dir, up, key(r, rest)+".http")
		status, header, body, err := read(file)
		if err != nil && record {
			status, body, err = fetch(up, rest, r)
			header = nil
			if err == nil && (status == http.StatusTooManyRequests || status >= 500) {
				err = fmt.Errorf("upstream answered %d, not recorded", status)
			}
			if err == nil {
				_ = os.MkdirAll(filepath.Dir(file), 0o755)
				err = os.WriteFile(file, []byte(fmt.Sprintf("%d %s\n", status, describe(up, rest, r))+string(body)), 0o644)
			}
		}
		if err != nil {
			s.mu.Lock()
			s.misses = append(s.misses, r.Method+" "+up+rest+"?"+r.URL.RawQuery+" ("+file+")")
			s.mu.Unlock()
			http.Error(w, "no fixture", http.StatusTeapot)
			return
		}
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(func() {
		s.Close()
		for _, m := range s.misses {
			t.Errorf("no fixture for %s (run with RECORD=1 to record it)", m)
		}
	})
	return s
}

// describe is a readable note on the request after the status (the path and query without mailto), so a fixture says what it answers.
func describe(up, rest string, r *http.Request) string {
	q := r.URL.Query()
	q.Del("mailto")
	return up + rest + "?" + q.Encode()
}

func read(file string) (int, http.Header, []byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReader(f)
	line, err := br.ReadString('\n')
	if err != nil {
		return 0, nil, nil, err
	}
	status, err := strconv.Atoi(strings.Fields(line)[0])
	if err != nil {
		return 0, nil, nil, err
	}
	header := http.Header{}
	for {
		peek, _ := br.Peek(2)
		if string(peek) != "> " {
			break
		}
		line, err := br.ReadString('\n')
		if err != nil {
			return 0, nil, nil, err
		}
		name, value, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "> ")), ":")
		if !ok {
			return 0, nil, nil, fmt.Errorf("%s: bad header line %q", file, line)
		}
		header.Add(strings.TrimSpace(name), strings.TrimSpace(value))
	}
	body, err := io.ReadAll(br)
	return status, header, body, err
}

func fetch(up, rest string, r *http.Request) (int, []byte, error) {
	base, ok := Upstreams[up]
	if !ok || r.Method != http.MethodGet {
		return 0, nil, fmt.Errorf("upstream %q is not recorded (hand-written fixtures only)", up)
	}
	q := r.URL.Query()
	if up == "openalex" || up == "crossref" {
		q.Set("mailto", "literature-mcp@example.org")
	}
	u := base + rest
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	if _, err := url.Parse(u); err != nil {
		return 0, nil, err
	}
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "dhbw-literature-mcp/test-recording (mailto:literature-mcp@example.org)")
	if a := r.Header.Get("Accept"); a != "" {
		req.Header.Set("Accept", a)
	}
	if up == "arxiv" {
		time.Sleep(3 * time.Second)
	}
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	return res.StatusCode, body, err
}
