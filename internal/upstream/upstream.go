// Package upstream is the one HTTP client for all literature APIs: it sends the service's User-Agent, keeps successful answers (and 404s) in an LRU cache, limits how many requests run at once and how often one API is asked, and retries 429, 5xx and network errors with exponential backoff. Its errors never contain the URL, which carries the user's query.
package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/pfisterer/literature-mcp/internal/cache"
	"github.com/pfisterer/literature-mcp/internal/metrics"
	"go.uber.org/zap"
)

// maxBody bounds what is read of one answer.
const maxBody = 4 << 20

// Response is an answer that was not an error: 2xx, or a 4xx other than 429 (404 above all).
type Response struct {
	Status int
	Body   []byte
}

// Request is one GET.
type Request struct {
	// Upstream names the API for metrics, pacing and errors (openalex, crossref, doi, arxiv, semanticscholar).
	Upstream string
	URL      string
	Accept   string
	// Header is sent but not part of the cache key (API keys).
	Header http.Header
	// OnHeader sees the headers of a fresh (not cached) answer.
	OnHeader func(http.Header)
}

// Error is a failed request, after retries.
type Error struct {
	Upstream string
	// Status is the last HTTP status, 0 for a network error.
	Status int
	Msg    string
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("%s: %s (HTTP %d)", e.Upstream, e.Msg, e.Status)
	}
	return fmt.Sprintf("%s: %s", e.Upstream, e.Msg)
}

// RateLimited says whether err is an upstream's 429.
func RateLimited(err error) bool {
	var ue *Error
	return errors.As(err, &ue) && ue.Status == http.StatusTooManyRequests
}

// Options configure a Client.
type Options struct {
	UserAgent string
	// Timeout bounds one attempt.
	Timeout time.Duration
	// Concurrency is the most requests in flight at once, over all upstreams.
	Concurrency int
	// Attempts is the most tries per request (first included); BaseBackoff the first pause, doubled each time; MaxRetryAfter the longest Retry-After that is waited for, a longer one fails at once.
	Attempts      int
	BaseBackoff   time.Duration
	MaxRetryAfter time.Duration
	// CacheSize entries for CacheTTL each; 0 disables the cache.
	CacheSize int
	CacheTTL  time.Duration
	// MinInterval is the least time between two requests to one upstream (arXiv asks for 3 s).
	MinInterval map[string]time.Duration
	Metrics     *metrics.Metrics
	Log         *zap.SugaredLogger
	// Transport replaces http.DefaultTransport (tests).
	Transport http.RoundTripper
}

// Client sends requests; safe for concurrent use.
type Client struct {
	opts   Options
	http   *http.Client
	cache  *cache.LRU[Response]
	sem    chan struct{}
	pacers map[string]*pacer
}

// New makes a client with defaults for unset options (15 s, 8 at once, 3 attempts, 500 ms, 5 s).
func New(o Options) *Client {
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 8
	}
	if o.Attempts <= 0 {
		o.Attempts = 3
	}
	if o.BaseBackoff <= 0 {
		o.BaseBackoff = 500 * time.Millisecond
	}
	if o.MaxRetryAfter <= 0 {
		o.MaxRetryAfter = 5 * time.Second
	}
	if o.Metrics == nil {
		o.Metrics = metrics.New()
	}
	if o.Log == nil {
		o.Log = zap.NewNop().Sugar()
	}
	tr := o.Transport
	if tr == nil {
		tr = http.DefaultTransport
	}
	c := &Client{
		opts:   o,
		http:   &http.Client{Transport: tr, Timeout: o.Timeout},
		cache:  cache.New[Response](o.CacheSize, o.CacheTTL),
		sem:    make(chan struct{}, o.Concurrency),
		pacers: map[string]*pacer{},
	}
	for name, d := range o.MinInterval {
		c.pacers[name] = &pacer{interval: d}
	}
	return c
}

// Get sends req, from the cache when it can.
func (c *Client) Get(ctx context.Context, req Request) (Response, error) {
	key := req.Accept + " " + req.URL
	if res, ok := c.cache.Get(key); ok {
		c.opts.Metrics.Cache.Inc(req.Upstream, "hit")
		return res, nil
	}
	c.opts.Metrics.Cache.Inc(req.Upstream, "miss")
	start := time.Now()
	res, err := c.do(ctx, req)
	c.opts.Metrics.UpstreamDuration.Observe(time.Since(start).Seconds(), req.Upstream)
	c.opts.Metrics.Upstream.Inc(req.Upstream, outcome(res, err))
	if err != nil {
		c.opts.Log.Debugw("upstream request failed", "upstream", req.Upstream, "error", err, "ms", time.Since(start).Milliseconds())
		return Response{}, err
	}
	if res.Status == http.StatusOK || res.Status == http.StatusNotFound {
		c.cache.Put(key, res)
	}
	return res, nil
}

func outcome(res Response, err error) string {
	var ue *Error
	switch {
	case errors.As(err, &ue) && ue.Status == http.StatusTooManyRequests:
		return "rate_limited"
	case errors.As(err, &ue) && ue.Status >= 500:
		return "server_error"
	case err != nil:
		return "network_error"
	case res.Status == http.StatusNotFound:
		return "not_found"
	case res.Status >= 400:
		return "client_error"
	}
	return "ok"
}

func (c *Client) do(ctx context.Context, req Request) (Response, error) {
	var last error
	for attempt := 1; ; attempt++ {
		res, retryAfter, err := c.once(ctx, req)
		if err == nil {
			return res, nil
		}
		last = err
		var ue *Error
		retryable := errors.As(err, &ue) && (ue.Status == 0 || ue.Status == http.StatusTooManyRequests || ue.Status >= 500)
		if !retryable || attempt >= c.opts.Attempts || ctx.Err() != nil {
			return Response{}, last
		}
		wait := c.opts.BaseBackoff << (attempt - 1)
		wait += time.Duration(rand.Int64N(int64(wait)/4 + 1))
		if retryAfter > 0 {
			if retryAfter > c.opts.MaxRetryAfter {
				// A daily budget that ran out (OpenAlex) or a long block: waiting does not help this request.
				return Response{}, last
			}
			wait = max(wait, retryAfter)
		}
		c.opts.Metrics.Retries.Inc(req.Upstream)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return Response{}, last
		case <-t.C:
		}
	}
}

// once is one attempt; retryAfter is the server's Retry-After (0 if none).
func (c *Client) once(ctx context.Context, req Request) (Response, time.Duration, error) {
	if p := c.pacers[req.Upstream]; p != nil {
		if err := p.wait(ctx); err != nil {
			return Response{}, 0, &Error{Upstream: req.Upstream, Msg: "cancelled: " + err.Error()}
		}
	}
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return Response{}, 0, &Error{Upstream: req.Upstream, Msg: "cancelled: " + ctx.Err().Error()}
	}
	defer func() { <-c.sem }()
	hr, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return Response{}, 0, &Error{Upstream: req.Upstream, Msg: "invalid request"}
	}
	hr.Header.Set("User-Agent", c.opts.UserAgent)
	if req.Accept != "" {
		hr.Header.Set("Accept", req.Accept)
	}
	for k, v := range req.Header {
		hr.Header[k] = v
	}
	resp, err := c.http.Do(hr)
	if err != nil {
		return Response{}, 0, &Error{Upstream: req.Upstream, Msg: "network error: " + bareError(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return Response{}, 0, &Error{Upstream: req.Upstream, Msg: "network error while reading: " + bareError(err)}
	}
	if req.OnHeader != nil {
		req.OnHeader(resp.Header)
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return Response{}, retryAfter(resp.Header.Get("Retry-After")), &Error{Upstream: req.Upstream, Status: resp.StatusCode, Msg: "rate limited"}
	case resp.StatusCode >= 500:
		return Response{}, retryAfter(resp.Header.Get("Retry-After")), &Error{Upstream: req.Upstream, Status: resp.StatusCode, Msg: "server error"}
	}
	return Response{Status: resp.StatusCode, Body: body}, 0, nil
}

// bareError is the error without the URL that net/http puts in front of it.
func bareError(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return err.Error()
}

func retryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0)
	}
	return 0
}

// pacer spaces the requests to one upstream.
type pacer struct {
	interval time.Duration
	mu       sync.Mutex
	next     time.Time
}

func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	now := time.Now()
	at := now
	if p.next.After(now) {
		at = p.next
	}
	p.next = at.Add(p.interval)
	p.mu.Unlock()
	if d := time.Until(at); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}
