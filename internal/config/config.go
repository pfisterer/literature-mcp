// Package config reads the service's configuration from the environment (and a .env file in development).
package config

import (
	"errors"
	"fmt"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/pfisterer/cloud-self-service-golib/envconf"
	"github.com/pfisterer/literature-mcp/internal/server"
)

// Config is everything the service is told.
type Config struct {
	DevMode bool
	// ListenAddr serves /mcp, /healthz and /metrics (LISTEN_ADDR, default :8080).
	ListenAddr string
	// ContactEmail goes into the User-Agent and OpenAlex' and Crossref's mailto (CONTACT_EMAIL, required): a functional address of the service's operators, never a person's.
	ContactEmail string
	// Tokens are the accepted bearer tokens (MCP_TOKENS: comma-separated, each name=token or a bare token; at least 24 characters each).
	Tokens []server.Token
	// RatePerMinute and RateBurst limit the requests per token (RATE_LIMIT_PER_MINUTE, default 120; RATE_LIMIT_BURST, default 30; 0 = no limit).
	RatePerMinute int
	RateBurst     int
	// OpenAlexAPIKey raises OpenAlex' daily budget (OPENALEX_API_KEY, optional, strongly recommended). SemanticScholarAPIKey likewise (SEMANTIC_SCHOLAR_API_KEY).
	OpenAlexAPIKey        string
	SemanticScholarAPIKey string
	// EnableArxiv and EnableSemanticScholar offer these sources in search_literature (ENABLE_ARXIV, ENABLE_SEMANTIC_SCHOLAR, default true).
	EnableArxiv           bool
	EnableSemanticScholar bool
	// EnableZotero serves the Zotero tools on /mcp/zotero (ENABLE_ZOTERO, default true); ZoteroTimeout (ZOTERO_TIMEOUT, 30s) and ZoteroConcurrency (ZOTERO_CONCURRENCY, 4: Zotero asks for at most 4 concurrent requests) configure its own upstream client, which has no cache.
	EnableZotero      bool
	ZoteroTimeout     time.Duration
	ZoteroConcurrency int
	// Upstream requests: UPSTREAM_TIMEOUT per attempt (15s), UPSTREAM_CONCURRENCY at once (8), UPSTREAM_ATTEMPTS (3).
	UpstreamTimeout     time.Duration
	UpstreamConcurrency int
	UpstreamAttempts    int
	// CacheSize answers are kept for CacheTTL (CACHE_SIZE, default 10000; CACHE_TTL, default 24h; CACHE_SIZE=0 disables).
	CacheSize int
	CacheTTL  time.Duration
	// check_bib: CHECK_BIB_MAX_ENTRIES (50), CHECK_BIB_TIMEOUT for all entries of a call (50s), CHECK_BIB_CONCURRENCY (4).
	BibMaxEntries  int
	BibTimeout     time.Duration
	BibConcurrency int
}

// Load reads the configuration and checks it.
func Load() (Config, error) {
	if _, err := os.Stat(".env"); err == nil {
		if err := godotenv.Overload(".env"); err != nil {
			return Config{}, fmt.Errorf("failed to load .env: %w", err)
		}
	}
	c := Config{
		DevMode:               envconf.Bool("DEV_MODE", false),
		ListenAddr:            envconf.String("LISTEN_ADDR", ":8080"),
		ContactEmail:          envconf.String("CONTACT_EMAIL", ""),
		RatePerMinute:         envconf.Int("RATE_LIMIT_PER_MINUTE", 120),
		RateBurst:             envconf.Int("RATE_LIMIT_BURST", 30),
		OpenAlexAPIKey:        envconf.String("OPENALEX_API_KEY", ""),
		SemanticScholarAPIKey: envconf.String("SEMANTIC_SCHOLAR_API_KEY", ""),
		EnableArxiv:           envconf.Bool("ENABLE_ARXIV", true),
		EnableSemanticScholar: envconf.Bool("ENABLE_SEMANTIC_SCHOLAR", true),
		EnableZotero:          envconf.Bool("ENABLE_ZOTERO", true),
		ZoteroConcurrency:     envconf.Int("ZOTERO_CONCURRENCY", 4),
		UpstreamConcurrency:   envconf.Int("UPSTREAM_CONCURRENCY", 8),
		UpstreamAttempts:      envconf.Int("UPSTREAM_ATTEMPTS", 3),
		CacheSize:             envconf.Int("CACHE_SIZE", 10000),
		BibMaxEntries:         envconf.Int("CHECK_BIB_MAX_ENTRIES", 50),
		BibConcurrency:        envconf.Int("CHECK_BIB_CONCURRENCY", 4),
	}
	var errs []error
	var err error
	if c.UpstreamTimeout, err = duration("UPSTREAM_TIMEOUT", 15*time.Second); err != nil {
		errs = append(errs, err)
	}
	if c.ZoteroTimeout, err = duration("ZOTERO_TIMEOUT", 30*time.Second); err != nil {
		errs = append(errs, err)
	}
	if c.CacheTTL, err = duration("CACHE_TTL", 24*time.Hour); err != nil {
		errs = append(errs, err)
	}
	if c.BibTimeout, err = duration("CHECK_BIB_TIMEOUT", 50*time.Second); err != nil {
		errs = append(errs, err)
	}
	if c.Tokens, err = parseTokens(envconf.String("MCP_TOKENS", "")); err != nil {
		errs = append(errs, err)
	}
	if c.ContactEmail == "" {
		errs = append(errs, errors.New("CONTACT_EMAIL is required (a functional contact address for the APIs' polite pools, not a person's)"))
	} else if a, err := mail.ParseAddress(c.ContactEmail); err != nil || a.Address != c.ContactEmail {
		errs = append(errs, fmt.Errorf("CONTACT_EMAIL is not a plain e-mail address"))
	}
	if c.BibMaxEntries < 1 || c.BibConcurrency < 1 || c.UpstreamConcurrency < 1 || c.UpstreamAttempts < 1 || c.ZoteroConcurrency < 1 {
		errs = append(errs, errors.New("CHECK_BIB_MAX_ENTRIES, CHECK_BIB_CONCURRENCY, UPSTREAM_CONCURRENCY, UPSTREAM_ATTEMPTS and ZOTERO_CONCURRENCY must be at least 1"))
	}
	return c, errors.Join(errs...)
}

func duration(key string, def time.Duration) (time.Duration, error) {
	v := envconf.String(key, "")
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return def, fmt.Errorf("%s: %q is not a positive Go duration", key, v)
	}
	return d, nil
}

// parseTokens reads "name=token,token2": a bare token is named client<n>.
func parseTokens(v string) ([]server.Token, error) {
	var out []server.Token
	seen := map[string]bool{}
	for i, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, tok, ok := strings.Cut(part, "=")
		if !ok {
			name, tok = fmt.Sprintf("client%d", i+1), part
		}
		name, tok = strings.TrimSpace(name), strings.TrimSpace(tok)
		if len(tok) < 24 {
			return nil, fmt.Errorf("MCP_TOKENS: the token of %q is shorter than 24 characters", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("MCP_TOKENS: name %q appears twice", name)
		}
		seen[name] = true
		out = append(out, server.Token{Name: name, Value: tok})
	}
	if len(out) == 0 {
		return nil, errors.New("MCP_TOKENS is required: at least one bearer token (name=token, comma-separated)")
	}
	return out, nil
}

// LogFields are the settings for the start log line, without secrets.
func (c Config) LogFields() []any {
	names := make([]string, len(c.Tokens))
	for i, t := range c.Tokens {
		names[i] = t.Name
	}
	return []any{
		"listen", c.ListenAddr, "clients", names, "rate_per_minute", c.RatePerMinute, "rate_burst", c.RateBurst,
		"openalex_key", c.OpenAlexAPIKey != "", "semantic_scholar_key", c.SemanticScholarAPIKey != "",
		"arxiv", c.EnableArxiv, "semantic_scholar", c.EnableSemanticScholar, "zotero", c.EnableZotero,
		"upstream_timeout", c.UpstreamTimeout.String(), "upstream_concurrency", c.UpstreamConcurrency, "cache_size", c.CacheSize, "cache_ttl", c.CacheTTL.String(),
		"check_bib_max_entries", c.BibMaxEntries, "check_bib_timeout", c.BibTimeout.String(),
	}
}
