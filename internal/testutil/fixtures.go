// Package testutil replays recorded answers of the public literature APIs for tests. A request to the fixture server under /<upstream>/... is answered from testdata/<upstream>/<hash>.http (first line the status, then the body); the hash covers the path and the query without mailto. With RECORD=1 in the environment a missing file is fetched once from the real API and written, so the fixtures are real public metadata.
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
	// Requests counts the requests per upstream.
	Requests map[string]int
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
		s.mu.Lock()
		s.Requests[up]++
		s.mu.Unlock()
		file := filepath.Join(dir, up, key(r, rest)+".http")
		status, body, err := read(file)
		if err != nil && record {
			status, body, err = fetch(up, rest, r)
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
			s.misses = append(s.misses, up+rest+"?"+r.URL.RawQuery+" ("+file+")")
			s.mu.Unlock()
			http.Error(w, "no fixture", http.StatusTeapot)
			return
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

func read(file string) (int, []byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReader(f)
	line, err := br.ReadString('\n')
	if err != nil {
		return 0, nil, err
	}
	status, err := strconv.Atoi(strings.Fields(line)[0])
	if err != nil {
		return 0, nil, err
	}
	body, err := io.ReadAll(br)
	return status, body, err
}

func fetch(up, rest string, r *http.Request) (int, []byte, error) {
	base, ok := Upstreams[up]
	if !ok {
		return 0, nil, fmt.Errorf("unknown upstream %q", up)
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
