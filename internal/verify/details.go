package verify

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/sources"
	"github.com/pfisterer/literature-mcp/internal/textmatch"
)

// preprintWords in a venue name mean a preprint server.
var preprintWords = map[string]bool{"arxiv": true, "corr": true, "biorxiv": true, "medrxiv": true, "chemrxiv": true, "ssrn": true, "preprint": true, "preprints": true, "techrxiv": true, "psyarxiv": true, "osf": true}

func hasPreprintWord(venue string) bool {
	for _, w := range strings.Fields(textmatch.Fold(venue)) {
		if preprintWords[w] {
			return true
		}
	}
	return false
}

// isPreprint says whether the record is a preprint rather than the published version.
func isPreprint(w sources.Work) bool {
	switch w.Type {
	case "preprint", "posted-content":
		return true
	}
	return w.Source == "arxiv" || strings.HasPrefix(w.DOI, "10.48550/") || hasPreprintWord(w.Venue)
}

// citesPreprint says whether the reference cites a preprint (its venue is arXiv or similar, or its DOI is arXiv's).
func citesPreprint(ref Reference) bool {
	return hasPreprintWord(ref.Venue) || strings.HasPrefix(sources.NormalizeDOI(ref.DOI), "10.48550/")
}

// yearMismatch explains a year difference, with the likely reason when one version is a preprint.
func yearMismatch(ref Reference, w sources.Work) string {
	out := fmt.Sprintf("year: given %d, the record says %d", ref.Year, w.Year)
	d := w.Year - ref.Year
	switch {
	case isPreprint(w) && d < 0 && d >= -2:
		out += fmt.Sprintf("; the record is the preprint, the published version may be from %d: check which version is cited and give its year", ref.Year)
	case !isPreprint(w) && d > 0 && d <= 2:
		switch {
		case w.ArxivID != "":
			out += fmt.Sprintf("; %d is probably the year of the arXiv preprint %s, the published version is from %d: cite the published version with %d (and its venue and pages) or the preprint as such", ref.Year, w.ArxivID, w.Year, w.Year)
		case citesPreprint(ref):
			out += fmt.Sprintf("; %d is the preprint's year, the published version is from %d", ref.Year, w.Year)
		default:
			out += fmt.Sprintf("; if %d is the year of a preprint or an online-first version, the published version is from %d: cite it with %d (and its venue and pages) or the preprint as such", ref.Year, w.Year, w.Year)
		}
	}
	return out
}

// detailMismatches compares venue, pages, volume and issue where both the reference and the record have them; missing data in the record is no mismatch. serious is true for a plain error; a preprint cited where the record is the published version is only explained.
func detailMismatches(ref Reference, w sources.Work) (out []string, serious bool) {
	refPre, recPre := citesPreprint(ref), isPreprint(w)
	switch {
	case recPre && !refPre:
		// The record is the preprint: it cannot confirm (or refute) the venue and pages of the published version.
		return nil, false
	case refPre && !recPre:
		if w.Venue != "" {
			where := fmt.Sprintf("%q", w.Venue)
			if w.Pages != "" {
				where += ", pages " + w.Pages
			}
			out = append(out, fmt.Sprintf("venue: the reference cites a preprint (%q), the record is the published version in %s; cite the published version if possible", ref.Venue, where))
		}
		return out, false
	}
	if ref.Venue != "" && w.Venue != "" && !venueMatches(ref.Venue, w) {
		out = append(out, fmt.Sprintf("venue: given %q, the record says %q", ref.Venue, w.Venue))
		serious = true
	}
	if ref.Pages != "" && w.Pages != "" && !pagesMatch(ref.Pages, w.Pages) {
		out = append(out, fmt.Sprintf("pages: given %q, the record says %q", ref.Pages, w.Pages))
		serious = true
	}
	if ref.Volume != "" && w.Volume != "" && !numberMatches(ref.Volume, w.Volume) {
		out = append(out, fmt.Sprintf("volume: given %q, the record says %q", ref.Volume, w.Volume))
		serious = true
	}
	if ref.Issue != "" && w.Issue != "" && !numberMatches(ref.Issue, w.Issue) {
		out = append(out, fmt.Sprintf("issue (number): given %q, the record says %q", ref.Issue, w.Issue))
		serious = true
	}
	return out, serious
}

func venueMatches(given string, w sources.Work) bool {
	if textmatch.VenueMatches(given, w.Venue) {
		return true
	}
	for _, n := range w.VenueNames {
		if textmatch.VenueMatches(given, n) {
			return true
		}
	}
	return false
}

var pageRE = regexp.MustCompile(`^[a-z]{0,2}\d+$`)

// splitPages reads "4171--4186", "4171–86", "pp. 12-20" or "e1234" into the first and last page, lowercase; last is "" for a single page.
func splitPages(s string) (first, last string) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, p := range []string{"pages", "pp.", "pp", "p."} {
		if strings.HasPrefix(s, p) {
			s = strings.TrimSpace(s[len(p):])
			break
		}
	}
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == '–' || r == '—' || r == '‐' || r == '‑' || r == '−'
	})
	if len(parts) == 0 {
		return "", ""
	}
	first = strings.Trim(strings.TrimSpace(parts[0]), "+")
	if len(parts) > 1 {
		last = strings.TrimSpace(parts[len(parts)-1])
	}
	// "4171-86" abbreviates the last page.
	if isDigits(first) && isDigits(last) && len(last) < len(first) {
		last = first[:len(first)-len(last)] + last
	}
	return first, last
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// pagesMatch compares first pages and, when both give one, last pages; page specifications that are not plain page numbers (article numbers, "Article 12") are not compared.
func pagesMatch(a, b string) bool {
	fa, la := splitPages(a)
	fb, lb := splitPages(b)
	if !pageRE.MatchString(fa) || !pageRE.MatchString(fb) {
		return true
	}
	if strings.TrimLeft(fa, "0") != strings.TrimLeft(fb, "0") {
		return false
	}
	if pageRE.MatchString(la) && pageRE.MatchString(lb) && strings.TrimLeft(la, "0") != strings.TrimLeft(lb, "0") {
		return false
	}
	return true
}

// numberMatches compares volumes or issues: "07" is "7", and a combined issue "3-4" or "3/4" matches "3".
func numberMatches(a, b string) bool {
	parts := func(s string) []string {
		var out []string
		for _, p := range strings.FieldsFunc(textmatch.Fold(s), func(r rune) bool { return r == ' ' }) {
			p = strings.TrimLeft(p, "0")
			if p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	pa, pb := parts(a), parts(b)
	if len(pa) == 0 || len(pb) == 0 {
		return true
	}
	if strings.Join(pa, " ") == strings.Join(pb, " ") {
		return true
	}
	if len(pa) == 1 || len(pb) == 1 {
		one, many := pa, pb
		if len(pb) == 1 {
			one, many = pb, pa
		}
		for _, p := range many {
			if p == one[0] {
				return true
			}
		}
	}
	return false
}
