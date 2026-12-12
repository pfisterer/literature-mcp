// Package server puts the MCP endpoints (/mcp and, if configured, /mcp/zotero) behind bearer tokens with a rate limit per token shared by both, and serves /healthz and /metrics next to them.
package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pfisterer/literature-mcp/internal/metrics"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

// Token is one accepted bearer token; Name is what logs and limits know it by (never the token itself).
type Token struct {
	Name  string
	Value string
}

// Options configure the handler.
type Options struct {
	Tokens []Token
	// PerMinute requests per token and minute, with bursts up to Burst; 0 = no limit.
	PerMinute int
	Burst     int
	// MaxBody bounds the size of one request to /mcp.
	MaxBody int64
	// Zotero, if set, is served on /mcp/zotero with the same tokens and limits.
	Zotero  *mcp.Server
	Metrics *metrics.Metrics
	Log     *zap.SugaredLogger
}

type client struct {
	name    string
	hash    [32]byte
	limiter *rate.Limiter
}

// auth checks tokens and limits.
type auth struct {
	clients []*client
	opts    Options
}

// guarded is one endpoint behind auth.
type guarded struct {
	a    *auth
	next http.Handler
}

func (g guarded) ServeHTTP(w http.ResponseWriter, r *http.Request) { g.a.serve(w, r, g.next) }

// Handler is the whole HTTP surface: POST/GET/DELETE /mcp and /mcp/zotero (token required), GET /healthz and GET /metrics (no token; keep /metrics off the Ingress).
func Handler(srv *mcp.Server, o Options) http.Handler {
	if o.Metrics == nil {
		o.Metrics = metrics.New()
	}
	if o.Log == nil {
		o.Log = zap.NewNop().Sugar()
	}
	if o.MaxBody <= 0 {
		o.MaxBody = 1 << 20
	}
	streamable := func(s *mcp.Server) http.Handler {
		return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	}
	a := &auth{opts: o}
	for _, t := range o.Tokens {
		c := &client{name: t.Name, hash: sha256.Sum256([]byte(t.Value))}
		if o.PerMinute > 0 {
			c.limiter = rate.NewLimiter(rate.Limit(float64(o.PerMinute)/60), max(o.Burst, 1))
		}
		a.clients = append(a.clients, c)
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", guarded{a, streamable(srv)})
	if o.Zotero != nil {
		mux.Handle("/mcp/zotero", guarded{a, streamable(o.Zotero)})
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.Handle("GET /metrics", o.Metrics)
	return mux
}

func (a *auth) find(token string) *client {
	h := sha256.Sum256([]byte(token))
	var found *client
	for _, c := range a.clients {
		// Compare every token in constant time, so timing says nothing about which one nearly matched.
		if subtle.ConstantTimeCompare(h[:], c.hash[:]) == 1 {
			found = c
		}
	}
	return found
}

func jsonError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "code": code})
}

func (a *auth) serve(w http.ResponseWriter, r *http.Request, next http.Handler) {
	h := r.Header.Get("Authorization")
	token, ok := strings.CutPrefix(h, "Bearer ")
	if !ok {
		token, ok = strings.CutPrefix(h, "bearer ")
	}
	var c *client
	if ok && token != "" {
		c = a.find(strings.TrimSpace(token))
	}
	if c == nil {
		a.opts.Metrics.Rejected.Inc("unauthorized")
		w.Header().Set("WWW-Authenticate", `Bearer realm="literature-mcp"`)
		jsonError(w, http.StatusUnauthorized, "unauthenticated", "missing or invalid bearer token")
		return
	}
	if c.limiter != nil {
		res := c.limiter.Reserve()
		if d := res.Delay(); d > 0 {
			res.Cancel()
			a.opts.Metrics.Rejected.Inc("rate_limited")
			a.opts.Log.Infow("rate limited", "client", c.name)
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(d.Seconds()))))
			jsonError(w, http.StatusTooManyRequests, "rate_limited", "too many requests, retry after "+d.Round(time.Second).String())
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, a.opts.MaxBody)
	next.ServeHTTP(w, r)
}
