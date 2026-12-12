package config

import (
	"strings"
	"testing"
)

func TestParseTokens(t *testing.T) {
	toks, err := parseTokens(" litellm = aaaaaaaaaaaaaaaaaaaaaaaaaaaa , bbbbbbbbbbbbbbbbbbbbbbbbbbbb,")
	if err != nil || len(toks) != 2 || toks[0].Name != "litellm" || toks[0].Value != "aaaaaaaaaaaaaaaaaaaaaaaaaaaa" || toks[1].Name != "client2" {
		t.Errorf("parseTokens = %+v, %v", toks, err)
	}
	for _, bad := range []string{"", "x=short", "a=aaaaaaaaaaaaaaaaaaaaaaaaaaaa,a=bbbbbbbbbbbbbbbbbbbbbbbbbbbb"} {
		if _, err := parseTokens(bad); err == nil {
			t.Errorf("parseTokens(%q) accepted", bad)
		}
	}
}

func TestLoad(t *testing.T) {
	t.Setenv("MCP_TOKENS", "librechat=cccccccccccccccccccccccccccc")
	t.Setenv("CONTACT_EMAIL", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CONTACT_EMAIL is required") {
		t.Errorf("missing CONTACT_EMAIL: %v", err)
	}
	t.Setenv("CONTACT_EMAIL", "literature-mcp@example.org")
	t.Setenv("CACHE_TTL", "1h")
	c, err := Load()
	if err != nil || c.CacheTTL.Hours() != 1 || c.ListenAddr != ":8080" || c.BibMaxEntries != 50 || !c.EnableZotero || c.ZoteroConcurrency != 4 || c.ZoteroTimeout.Seconds() != 30 {
		t.Fatalf("Load = %+v, %v", c, err)
	}
	for _, f := range c.LogFields() {
		if s, ok := f.(string); ok && strings.Contains(s, "cccc") {
			t.Errorf("a token is in the log fields")
		}
	}
	t.Setenv("CACHE_TTL", "soon")
	if _, err := Load(); err == nil {
		t.Error("bad duration accepted")
	}
}
