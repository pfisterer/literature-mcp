// Package sources reads bibliographic records from OpenAlex, Crossref, doi.org, arXiv and Semantic Scholar into one Work type.
package sources

import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/textmatch"
)

// Work is one publication as the tools show it. Empty fields are left out of the JSON.
type Work struct {
	Title      string   `json:"title" jsonschema:"title of the work"`
	Authors    []string `json:"authors,omitempty" jsonschema:"author names; the last entry is 'et al. (N authors)' when the list was shortened"`
	Year       int      `json:"year,omitempty" jsonschema:"publication year"`
	Venue      string   `json:"venue,omitempty" jsonschema:"journal, conference or repository"`
	Volume     string   `json:"volume,omitempty" jsonschema:"volume of the journal or series"`
	Issue      string   `json:"issue,omitempty" jsonschema:"issue (number) of the journal"`
	Pages      string   `json:"pages,omitempty" jsonschema:"page range such as 4171-4186, or the first page"`
	Type       string   `json:"type,omitempty" jsonschema:"kind of work, e.g. article, preprint, book-chapter"`
	DOI        string   `json:"doi,omitempty" jsonschema:"DOI without https://doi.org/"`
	OpenAlexID string   `json:"openalex_id,omitempty" jsonschema:"OpenAlex work ID such as W2626778328"`
	ArxivID    string   `json:"arxiv_id,omitempty" jsonschema:"arXiv identifier such as 1706.03762"`
	CitedBy    *int     `json:"cited_by,omitempty" jsonschema:"number of citations known to the source"`
	OAURL      string   `json:"oa_url,omitempty" jsonschema:"link to a freely readable version, if there is one"`
	URL        string   `json:"url,omitempty" jsonschema:"landing page"`
	Abstract   string   `json:"abstract,omitempty" jsonschema:"abstract, if the source has one"`
	Retracted  bool     `json:"retracted,omitempty" jsonschema:"true if the work was retracted"`
	Source     string   `json:"source" jsonschema:"where the record came from: openalex, crossref, arxiv or semantic_scholar"`

	// People are the authors with given and family name apart, where the source has them (Crossref), for adding the work to a reference manager.
	People []Person `json:"-"`
	// Families are the authors' family names, folded, for matching.
	Families []string `json:"-"`
	// VenueNames are other names of the venue (abbreviation, conference name and acronym, the name as printed), for matching.
	VenueNames []string `json:"-"`
	// Years are other years the record gives (print and online publication), for matching.
	Years []int `json:"-"`
	// References are the OpenAlex IDs of the works this one cites (OpenAlex only), ReferencesCount their number.
	References      []string `json:"-"`
	ReferencesCount int      `json:"-"`
}

// Person is an author's name in parts; Name is set when the source has only one string (an organization).
type Person struct {
	Given, Family, Name string
}

// Compact returns a copy for lists: at most maxAuthors authors (with an "et al." marker) and no abstract.
func (w Work) Compact(maxAuthors int) Work {
	w.Abstract = ""
	w.Authors = ShortAuthors(w.Authors, maxAuthors)
	return w
}

// ShortAuthors keeps the first max names and adds "et al. (N authors)" if there were more.
func ShortAuthors(a []string, max int) []string {
	if max <= 0 || len(a) <= max {
		return a
	}
	out := append([]string(nil), a[:max]...)
	return append(out, "et al. ("+strconv.Itoa(len(a))+" authors)")
}

func intp(n int) *int { return &n }

// pageRange joins a first and a last page as "first-last"; either may be empty.
func pageRange(first, last string) string {
	first, last = strings.TrimSpace(first), strings.TrimSpace(last)
	switch {
	case first == "":
		return last
	case last == "" || last == first:
		return first
	}
	return first + "-" + last
}

// NormalizeDOI returns the DOI in s in lowercase without resolver prefix ("https://doi.org/10.1145/X" and "doi:10.1145/X" give "10.1145/x"), "" if s holds none.
func NormalizeDOI(s string) string {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	for _, p := range []string{"https://doi.org/", "http://doi.org/", "https://dx.doi.org/", "http://dx.doi.org/", "doi.org/", "doi:", "doi "} {
		if strings.HasPrefix(low, p) {
			low = strings.TrimSpace(low[len(p):])
			break
		}
	}
	low = strings.TrimRight(low, ".,; ")
	if !strings.HasPrefix(low, "10.") || !strings.Contains(low, "/") || strings.ContainsAny(low, " \t\n") {
		return ""
	}
	return low
}

// escapeDOI escapes a DOI for a URL path, keeping its slashes.
func escapeDOI(doi string) string {
	parts := strings.Split(doi, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

var tagRE = regexp.MustCompile(`<[^>]+>`)

// cleanText removes markup (Crossref's JATS, <i>) and HTML entities and collapses white space.
func cleanText(s string) string {
	s = tagRE.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

func families(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if f := textmatch.FamilyName(n); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// truncate cuts s at n runes, at a word boundary, with an ellipsis.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n])
	if i := strings.LastIndexByte(cut, ' '); i > n/2 {
		cut = cut[:i]
	}
	return cut + " …"
}
