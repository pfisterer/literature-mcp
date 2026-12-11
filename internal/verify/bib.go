package verify

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pfisterer/literature-mcp/internal/bibtex"
	"github.com/pfisterer/literature-mcp/internal/sources"
)

// More statuses of check_bib.
const (
	Unverifiable = "unverifiable"
	Skipped      = "skipped"
	Failed       = "error"
)

// BibOptions bound one check_bib call.
type BibOptions struct {
	// MaxEntries are checked, the rest is counted as not checked.
	MaxEntries int
	// Timeout is the time for all entries; what is not done by then is skipped.
	Timeout time.Duration
	// Concurrency is how many entries are checked at once.
	Concurrency int
}

// EntryMatch is the short form of the matching record.
type EntryMatch struct {
	Title  string `json:"title"`
	Year   int    `json:"year,omitempty"`
	Venue  string `json:"venue,omitempty"`
	Volume string `json:"volume,omitempty"`
	Issue  string `json:"issue,omitempty"`
	Pages  string `json:"pages,omitempty"`
	DOI    string `json:"doi,omitempty"`
}

// EntryResult is the verdict on one entry.
type EntryResult struct {
	Key        string      `json:"key"`
	Status     string      `json:"status" jsonschema:"exists, similar, not_found, unverifiable (no title or DOI), skipped (time limit) or error"`
	Confidence float64     `json:"confidence,omitempty"`
	Mismatches []string    `json:"mismatches,omitempty"`
	Match      *EntryMatch `json:"best_match,omitempty"`
	Note       string      `json:"note,omitempty"`
}

// BibReport is the result of check_bib.
type BibReport struct {
	Summary     map[string]int `json:"summary" jsonschema:"number of entries per status"`
	Entries     []EntryResult  `json:"entries"`
	ParseErrors []string       `json:"parse_errors,omitempty" jsonschema:"entries that could not be parsed, with their line"`
	NotChecked  int            `json:"not_checked_over_limit,omitempty" jsonschema:"entries beyond the per-call limit, not checked"`
}

// nonScholarly are entry types that are often not in bibliographic databases.
var nonScholarly = map[string]bool{"online": true, "www": true, "electronic": true, "webpage": true, "software": true, "misc": true, "manual": true, "unpublished": true, "techreport": true, "dataset": true}

// ReferenceOf reads title, authors, year, DOI, venue (journal or booktitle), pages, volume and number from an entry (an arXiv eprint gives its DOI).
func ReferenceOf(e bibtex.Entry) Reference {
	ref := Reference{Title: bibtex.Plain(e.Get("title"))}
	for _, a := range bibtex.Authors(e.Get("author")) {
		if strings.EqualFold(strings.TrimSpace(a), "others") {
			continue
		}
		if f := bibtex.FamilyName(a); f != "" {
			ref.Authors = append(ref.Authors, f)
		}
	}
	year := e.Get("year")
	if year == "" {
		year = e.Get("date")
	}
	if len(year) >= 4 {
		ref.Year, _ = strconv.Atoi(year[:4])
	}
	for _, f := range []string{"journal", "journaltitle", "booktitle"} {
		if v := bibtex.Plain(e.Get(f)); v != "" {
			ref.Venue = v
			break
		}
	}
	// As written in the entry ("1123--1134"), so a mismatch quotes the entry.
	raw := func(f string) string {
		return strings.TrimSpace(strings.NewReplacer("{", "", "}", "").Replace(e.Get(f)))
	}
	ref.Pages, ref.Volume, ref.Issue = raw("pages"), raw("volume"), raw("number")
	if ref.Issue == "" {
		ref.Issue = raw("issue")
	}
	ref.DOI = sources.NormalizeDOI(e.Get("doi"))
	if ref.DOI == "" {
		ref.DOI = sources.NormalizeDOI(e.Get("url"))
	}
	if ref.DOI == "" && strings.EqualFold(e.Get("archiveprefix"), "arxiv") && e.Get("eprint") != "" {
		ref.DOI = "10.48550/arxiv." + strings.ToLower(strings.TrimSpace(e.Get("eprint")))
	}
	return ref
}

// CheckBib parses src and verifies each entry.
func (v *Verifier) CheckBib(ctx context.Context, src string, o BibOptions) BibReport {
	entries, perrs := bibtex.Parse(src)
	rep := BibReport{Summary: map[string]int{}}
	for _, e := range perrs {
		rep.ParseErrors = append(rep.ParseErrors, e.Error())
	}
	if o.MaxEntries > 0 && len(entries) > o.MaxEntries {
		rep.NotChecked = len(entries) - o.MaxEntries
		entries = entries[:o.MaxEntries]
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 4
	}
	if o.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	rep.Entries = make([]EntryResult, len(entries))
	sem := make(chan struct{}, o.Concurrency)
	var wg sync.WaitGroup
	for i, e := range entries {
		rep.Entries[i] = EntryResult{Key: e.Key}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			rep.Entries[i].Status, rep.Entries[i].Note = Skipped, "time limit of this call reached; check it on its own"
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			rep.Entries[i] = v.checkEntry(ctx, e)
		}()
	}
	wg.Wait()
	markDuplicates(entries, rep.Entries)
	for _, r := range rep.Entries {
		rep.Summary[r.Status]++
	}
	return rep
}

func (v *Verifier) checkEntry(ctx context.Context, e bibtex.Entry) EntryResult {
	out := EntryResult{Key: e.Key}
	ref := ReferenceOf(e)
	if ref.Title == "" && ref.DOI == "" {
		out.Status, out.Note = Unverifiable, "the entry has neither a title nor a DOI"
		return out
	}
	res, err := v.Verify(ctx, ref)
	if err != nil {
		if ctx.Err() != nil {
			out.Status, out.Note = Skipped, "time limit of this call reached; check it on its own"
		} else {
			out.Status, out.Note = Failed, err.Error()
		}
		return out
	}
	out.Status, out.Confidence, out.Mismatches, out.Note = res.Status, res.Confidence, res.Mismatches, res.Note
	if res.Match != nil {
		m := res.Match
		out.Match = &EntryMatch{Title: m.Title, Year: m.Year, Venue: m.Venue, Volume: m.Volume, Issue: m.Issue, Pages: m.Pages, DOI: m.DOI}
	}
	if out.Status == NotFound && nonScholarly[e.Type] {
		out.Note = "@" + e.Type + " entries (web pages, software, reports) are often not indexed; not_found here does not mean invented."
	}
	if out.Status == Exists && ref.DOI == "" && out.Match != nil && out.Match.DOI != "" {
		out.Note = strings.TrimSpace(out.Note + " The entry has no DOI; the record's DOI is " + out.Match.DOI + ".")
	}
	return out
}

// markDuplicates notes entries that are the same work (same DOI, given or found) under different keys.
func markDuplicates(entries []bibtex.Entry, res []EntryResult) {
	first := map[string]string{}
	for i, e := range entries {
		doi := ReferenceOf(e).DOI
		if doi == "" && res[i].Status == Exists && res[i].Match != nil {
			doi = res[i].Match.DOI
		}
		if doi == "" {
			continue
		}
		if k, ok := first[doi]; ok && k != e.Key {
			res[i].Mismatches = append(res[i].Mismatches, "duplicate: same work as entry "+k)
			continue
		}
		first[doi] = e.Key
	}
}
