// Command literature-mcp is a stateless MCP server (Streamable HTTP on /mcp) for academic writing: literature search (OpenAlex, optionally arXiv and Semantic Scholar), work details, BibTeX for a DOI, reference verification against Crossref and OpenAlex, checking a whole .bib file, and citations and references of a work. On /mcp/zotero it offers tools for a person's own Zotero library, with the person's Zotero API key sent per request. Clients authenticate with a bearer token from MCP_TOKENS and are rate limited per token; /healthz and /metrics are served on the same port.
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/pfisterer/cloud-self-service-golib/logging"
	"github.com/pfisterer/literature-mcp/internal/config"
	"github.com/pfisterer/literature-mcp/internal/metrics"
	"github.com/pfisterer/literature-mcp/internal/server"
	"github.com/pfisterer/literature-mcp/internal/sources"
	"github.com/pfisterer/literature-mcp/internal/tools"
	"github.com/pfisterer/literature-mcp/internal/upstream"
	"github.com/pfisterer/literature-mcp/internal/verify"
	"github.com/pfisterer/literature-mcp/internal/zotero"
)

// version is set at build time (-ldflags "-X main.version=…").
var version = "dev"

func main() {
	cfg, cfgErr := config.Load()
	logger, log := logging.Init(cfg.DevMode)
	defer func() { _ = logger.Sync() }()
	if cfgErr != nil {
		log.Fatalw("invalid configuration", "error", cfgErr)
	}
	log.Infow("literature-mcp starting", append([]any{"version", version}, cfg.LogFields()...)...)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	m := metrics.New()
	c := upstream.New(upstream.Options{
		UserAgent:   "dhbw-literature-mcp/" + version + " (mailto:" + cfg.ContactEmail + ")",
		Timeout:     cfg.UpstreamTimeout,
		Concurrency: cfg.UpstreamConcurrency,
		Attempts:    cfg.UpstreamAttempts,
		CacheSize:   cfg.CacheSize,
		CacheTTL:    cfg.CacheTTL,
		// arXiv asks for one request every 3 s; Semantic Scholar allows one per second with a key.
		MinInterval: map[string]time.Duration{"arxiv": 3 * time.Second, "semanticscholar": time.Second},
		Metrics:     m,
		Log:         log,
	})
	oa := &sources.OpenAlex{C: c, Mailto: cfg.ContactEmail, APIKey: cfg.OpenAlexAPIKey, OnBudget: m.SetOpenAlexBudget}
	cr := &sources.Crossref{C: c, Mailto: cfg.ContactEmail}
	deps := tools.Deps{
		OpenAlex: oa,
		Crossref: cr,
		DOIOrg:   &sources.DOIOrg{C: c},
		Verifier: &verify.Verifier{Crossref: cr, OpenAlex: oa},
		Bib:      verify.BibOptions{MaxEntries: cfg.BibMaxEntries, Timeout: cfg.BibTimeout, Concurrency: cfg.BibConcurrency},
		Metrics:  m,
		Log:      log,
		Version:  version,
	}
	if cfg.EnableArxiv {
		deps.Arxiv = &sources.Arxiv{C: c}
	}
	if cfg.EnableSemanticScholar {
		deps.SemanticScholar = &sources.SemanticScholar{C: c, APIKey: cfg.SemanticScholarAPIKey}
	}
	if cfg.OpenAlexAPIKey == "" {
		log.Warn("OPENALEX_API_KEY not set: OpenAlex searches share the small keyless daily budget of this IP address")
	}

	opts := server.Options{Tokens: cfg.Tokens, PerMinute: cfg.RatePerMinute, Burst: cfg.RateBurst, Metrics: m, Log: log}
	if cfg.EnableZotero {
		// A client of its own without a cache: Zotero answers are personal data and must never be served from the shared cache (every Zotero request also sets NoCache).
		zc := upstream.New(upstream.Options{
			UserAgent:   "dhbw-literature-mcp/" + version + " (mailto:" + cfg.ContactEmail + ")",
			Timeout:     cfg.ZoteroTimeout,
			Concurrency: cfg.ZoteroConcurrency,
			Attempts:    cfg.UpstreamAttempts,
			Metrics:     m,
			Log:         log,
		})
		deps.Zotero = zotero.New(zc, "", 10*time.Minute)
		opts.Zotero = tools.NewZoteroServer(deps)
	}
	h := server.Handler(tools.NewServer(deps), opts)
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      cfg.BibTimeout + 30*time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Infow("listening", "addr", cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalw("server", "error", err)
	}
	log.Info("stopped")
}
