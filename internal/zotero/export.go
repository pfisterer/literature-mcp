package zotero

import (
	"context"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/bibtex"
)

// Selection is what to export: ItemKeys, or else all top-level items of Collections.
type Selection struct {
	ItemKeys    []string
	Collections []string
}

// ExportEntry ties an exported entry to its item.
type ExportEntry struct {
	ItemKey string `json:"item_key"`
	Key     string `json:"key" jsonschema:"citation key of the entry"`
}

// Export is BibTeX (or BibLaTeX) of several items.
type Export struct {
	Text    string
	Entries []ExportEntry
	// LeftOut items were not exported because of the cap; Missing are item keys the library does not have; NoExport items Zotero gave no entry for.
	LeftOut  int
	Missing  []string
	NoExport int
}

// Export fetches the items with their export (format bibtex or biblatex, 100 per request, at most limit items) and makes each entry use the item's citation key if it has one.
func (z *Client) Export(ctx context.Context, lib Library, sel Selection, format string, limit int) (Export, error) {
	var out Export
	seen := map[string]bool{}
	add := func(items []Item) {
		for _, it := range items {
			if seen[it.Key] {
				continue
			}
			seen[it.Key] = true
			if strings.TrimSpace(it.Export) == "" {
				out.NoExport++
				continue
			}
			text, key := withCitationKey(it.Export, it.CitationKey)
			out.Text += strings.TrimSpace(text) + "\n\n"
			out.Entries = append(out.Entries, ExportEntry{ItemKey: it.Key, Key: key})
		}
	}
	if len(sel.ItemKeys) > 0 {
		keys := sel.ItemKeys
		if len(keys) > limit {
			out.LeftOut = len(keys) - limit
			keys = keys[:limit]
		}
		for i := 0; i < len(keys); i += 50 {
			batch := keys[i:min(i+50, len(keys))]
			items, _, err := z.Items(ctx, lib, Query{ItemKeys: batch, Limit: 50, Export: format})
			if err != nil {
				return Export{}, err
			}
			add(items)
		}
		for _, k := range keys {
			if !seen[k] {
				out.Missing = append(out.Missing, k)
			}
		}
		return out, nil
	}
	// processed counts the items Zotero returned (notes included), as its start parameter does.
	processed := 0
	for ci, col := range sel.Collections {
		start := 0
		for {
			if processed >= limit {
				// Count what the rest of this collection and the remaining collections hold.
				for ri, c := range sel.Collections[ci:] {
					_, _, total, err := z.items(ctx, lib, Query{Collection: c, Limit: 1})
					if err != nil {
						return Export{}, err
					}
					if ri == 0 {
						total -= start
					}
					out.LeftOut += max(total, 0)
				}
				return out, nil
			}
			page := z.PageSize
			if page <= 0 || page > 100 {
				page = 100
			}
			n := min(page, limit-processed)
			items, raw, total, err := z.items(ctx, lib, Query{Collection: col, Limit: n, Start: start, Export: format})
			if err != nil {
				return Export{}, err
			}
			add(items)
			processed += raw
			start += raw
			if raw == 0 || start >= total {
				break
			}
		}
	}
	return out, nil
}

// withCitationKey returns the entry with ck as its key (Zotero's export may build its own key) and the key it ends up with; the rest of the entry stays as Zotero wrote it.
func withCitationKey(entry, ck string) (string, string) {
	es, _ := bibtex.Parse(entry)
	if len(es) != 1 {
		return entry, ck
	}
	e := es[0]
	if ck == "" || e.Key == ck {
		return entry, e.Key
	}
	old := "{" + e.Key + ","
	if i := strings.Index(entry, old); i >= 0 && e.Key != "" {
		return entry[:i] + "{" + ck + "," + entry[i+len(old):], ck
	}
	e.Key = ck
	return bibtex.Format(e), ck
}
