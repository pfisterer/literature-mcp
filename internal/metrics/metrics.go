// Package metrics keeps the service's Prometheus counters in memory and writes them on /metrics. Labels carry tool and upstream names only, never queries, titles or tokens.
package metrics

import (
	"math"
	"net/http"
	"sync/atomic"

	"github.com/pfisterer/cloud-self-service-golib/promtext"
)

// Metrics is the set of counters of one process.
type Metrics struct {
	// ToolCalls counts MCP tool calls by tool and outcome (ok, error).
	ToolCalls *promtext.CounterVec
	// ToolDuration is the time of a tool call in seconds, by tool.
	ToolDuration *promtext.HistogramVec
	// Upstream counts requests to an upstream API by upstream and outcome (ok, not_found, rate_limited, server_error, client_error, network_error) after retries; Retries counts the retries.
	Upstream *promtext.CounterVec
	Retries  *promtext.CounterVec
	// UpstreamDuration is the time of one upstream request in seconds (retries included), by upstream.
	UpstreamDuration *promtext.HistogramVec
	// Cache counts cache lookups by upstream and result (hit, miss).
	Cache *promtext.CounterVec
	// Rejected counts HTTP requests to /mcp turned away, by reason (unauthorized, rate_limited).
	Rejected *promtext.CounterVec
	// OpenAlexBudget is the remaining daily OpenAlex budget in USD as the last response said (NaN until one did).
	openAlexBudget atomic.Uint64
}

// New makes the counters.
func New() *Metrics {
	m := &Metrics{
		ToolCalls:        promtext.NewCounterVec("literature_mcp_tool_calls_total", "MCP tool calls by tool and outcome.", "tool", "outcome"),
		ToolDuration:     promtext.NewHistogramVec("literature_mcp_tool_duration_seconds", "Duration of MCP tool calls.", []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}, "tool"),
		Upstream:         promtext.NewCounterVec("literature_mcp_upstream_requests_total", "Requests to upstream APIs by upstream and outcome (after retries).", "upstream", "outcome"),
		Retries:          promtext.NewCounterVec("literature_mcp_upstream_retries_total", "Retries of upstream requests (429, 5xx, network errors).", "upstream"),
		UpstreamDuration: promtext.NewHistogramVec("literature_mcp_upstream_duration_seconds", "Duration of upstream requests including retries.", []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20}, "upstream"),
		Cache:            promtext.NewCounterVec("literature_mcp_cache_requests_total", "Cache lookups of upstream responses by upstream and result.", "upstream", "result"),
		Rejected:         promtext.NewCounterVec("literature_mcp_rejected_requests_total", "HTTP requests to the MCP endpoint that were turned away, by reason.", "reason"),
	}
	m.openAlexBudget.Store(math.Float64bits(math.NaN()))
	for _, r := range []string{"unauthorized", "rate_limited"} {
		m.Rejected.Init(r)
	}
	return m
}

// SetOpenAlexBudget records the remaining daily OpenAlex budget in USD.
func (m *Metrics) SetOpenAlexBudget(usd float64) { m.openAlexBudget.Store(math.Float64bits(usd)) }

// ServeHTTP writes the Prometheus text page.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	var p promtext.Writer
	m.ToolCalls.WriteTo(&p)
	m.ToolDuration.WriteTo(&p)
	m.Upstream.WriteTo(&p)
	m.Retries.WriteTo(&p)
	m.UpstreamDuration.WriteTo(&p)
	m.Cache.WriteTo(&p)
	m.Rejected.WriteTo(&p)
	if v := math.Float64frombits(m.openAlexBudget.Load()); !math.IsNaN(v) {
		p.Header("literature_mcp_openalex_budget_remaining_usd", "gauge", "Remaining daily OpenAlex API budget in USD, as the last OpenAlex response reported it.")
		p.Sample("literature_mcp_openalex_budget_remaining_usd", v)
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write(p.Bytes())
}
