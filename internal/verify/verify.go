// Package verify checks whether a reference exists: by DOI if it has one, otherwise by a bibliographic search in Crossref (free) and, only if that finds no convincing match, OpenAlex. Titles are compared tolerantly (case, accents, punctuation, small typos, a missing subtitle), authors by family name, years with a tolerance of one (preprint and print). Once a record matches, venue, pages, volume, issue and DOI are compared with the reference where both have them.
package verify

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/pfisterer/literature-mcp/internal/sources"
	"github.com/pfisterer/literature-mcp/internal/textmatch"
)

// Status values.
const (
	Exists   = "exists"
	Similar  = "similar"
	NotFound = "not_found"
)

// Reference is what the user cites.
type Reference struct {
	Title   string
	Authors []string
	Year    int
	DOI     string
	// Venue is the journal, proceedings (booktitle) or conference; Pages, Volume and Issue as cited. Optional: they are compared only when the record has them too.
	Venue  string
	Pages  string
	Volume string
	Issue  string
}

// Result is the verdict on one reference.
type Result struct {
	Status     string        `json:"status" jsonschema:"exists (a matching record was found), similar (a record resembles the reference but details differ, see mismatches) or not_found (no matching record: possibly invented, or not indexed)"`
	Confidence float64       `json:"confidence" jsonschema:"0..1, how well the best record matches the reference"`
	Match      *sources.Work `json:"best_match,omitempty" jsonschema:"the record that matches best"`
	Mismatches []string      `json:"mismatches,omitempty" jsonschema:"what differs between the reference and the record"`
	Note       string        `json:"note,omitempty"`
}

// Verifier needs Crossref; OpenAlex is optional.
type Verifier struct {
	Crossref *sources.Crossref
	OpenAlex *sources.OpenAlex
}

// ErrNothingToCheck is returned for a reference without title and DOI.
var ErrNothingToCheck = errors.New("give at least a title or a DOI")

type scored struct {
	w          sources.Work
	title      float64
	authors    float64
	missing    []string
	yearDiff   int // -1: unknown
	confidence float64
	status     string
}

func yearScore(d int) float64 {
	switch d {
	case 0:
		return 1
	case 1:
		return 0.7
	case 2:
		return 0.3
	}
	return 0
}

// score compares a reference with a record.
func score(ref Reference, given []string, w sources.Work) scored {
	s := scored{w: w, yearDiff: -1, authors: 1}
	s.title = 1
	if ref.Title != "" {
		s.title = textmatch.TitleSimilarity(ref.Title, w.Title)
	}
	wsum, sum := 0.7, 0.7*s.title
	if len(given) > 0 {
		if len(w.Families) == 0 {
			s.authors = 0.5 // the record has no authors: no evidence either way
		} else {
			s.authors, s.missing = textmatch.AuthorOverlap(given, w.Families)
		}
		wsum += 0.2
		sum += 0.2 * s.authors
	}
	if ref.Year > 0 && w.Year > 0 {
		s.yearDiff = abs(ref.Year - w.Year)
		for _, y := range w.Years {
			s.yearDiff = min(s.yearDiff, abs(ref.Year-y))
		}
		wsum += 0.1
		sum += 0.1 * yearScore(s.yearDiff)
	}
	s.confidence = math.Round(sum/wsum*100) / 100
	authorsOK := len(given) == 0 || s.authors >= 0.5
	yearOK := s.yearDiff <= 1
	switch {
	case s.title >= 0.9 && authorsOK && yearOK:
		s.status = Exists
	case s.title >= 0.75 || (s.title >= 0.5 && len(given) > 0 && s.authors >= 0.5):
		s.status = Similar
	default:
		s.status = NotFound
	}
	return s
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// mismatches explains what differs, for the record of s; serious is true when a detail (venue, pages, volume, issue) is wrong, beyond what identifies the work.
func (s scored) mismatches(ref Reference) (out []string, serious bool) {
	if ref.Title != "" && s.title < 0.98 {
		if s.title >= 0.9 {
			out = append(out, fmt.Sprintf("title: spelled slightly differently (similarity %.2f); the record says %q", s.title, s.w.Title))
		} else {
			out = append(out, fmt.Sprintf("title: differs (similarity %.2f); the record says %q", s.title, s.w.Title))
		}
	}
	if len(s.missing) > 0 {
		out = append(out, "authors: not among the record's authors: "+strings.Join(s.missing, ", "))
	}
	if s.yearDiff > 0 {
		out = append(out, yearMismatch(ref, s.w))
	}
	if s.status != NotFound {
		d, ser := detailMismatches(ref, s.w)
		out = append(out, d...)
		serious = ser
	}
	if s.w.Retracted {
		out = append(out, "retracted: the work was retracted")
	}
	return out, serious
}

func (s scored) result(ref Reference) Result {
	w := s.w.Compact(5)
	res := Result{Status: s.status, Confidence: s.confidence, Match: &w}
	var serious bool
	res.Mismatches, serious = s.mismatches(ref)
	if serious && res.Status == Exists {
		res.Status = Similar
		res.Note = "The work exists, but the reference's details differ from the record; correct them as the mismatches say."
	}
	return res
}

func familiesOf(authors []string) []string {
	var out []string
	for _, a := range authors {
		if f := textmatch.FamilyName(a); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// byDOI looks a DOI up in Crossref, then OpenAlex (which also knows DataCite DOIs such as arXiv's).
func (v *Verifier) byDOI(ctx context.Context, doi string) (*sources.Work, error) {
	w, err := v.Crossref.Work(ctx, doi)
	if w != nil {
		return w, nil
	}
	if v.OpenAlex == nil {
		return nil, err
	}
	w2, err2 := v.OpenAlex.Work(ctx, doi)
	if w2 != nil {
		return w2, nil
	}
	if err != nil && err2 != nil {
		return nil, err
	}
	if err2 != nil && err == nil {
		// Crossref said 404; DataCite DOIs are only in OpenAlex, which failed.
		return nil, err2
	}
	return nil, nil
}

// Verify checks one reference.
func (v *Verifier) Verify(ctx context.Context, ref Reference) (Result, error) {
	ref.Title = strings.TrimSpace(ref.Title)
	given := familiesOf(ref.Authors)
	var doiProblems []string
	if raw := strings.TrimSpace(ref.DOI); raw != "" {
		doi := sources.NormalizeDOI(raw)
		if doi == "" {
			doiProblems = append(doiProblems, fmt.Sprintf("doi: %q is not a valid DOI", raw))
		} else {
			w, err := v.byDOI(ctx, doi)
			switch {
			case err != nil && ref.Title == "":
				return Result{}, err
			case w != nil:
				s := score(ref, given, *w)
				if ref.Title == "" || s.title >= 0.75 {
					return s.result(ref), nil
				}
				doiProblems = append(doiProblems, fmt.Sprintf("doi: %s belongs to a different work: %q", doi, w.Title))
			case err == nil:
				doiProblems = append(doiProblems, fmt.Sprintf("doi: %s is not registered (unknown to Crossref and OpenAlex)", doi))
			}
		}
		if ref.Title == "" {
			return Result{Status: NotFound, Mismatches: doiProblems, Note: "Without a title the reference cannot be searched otherwise."}, nil
		}
	}
	if ref.Title == "" {
		return Result{}, ErrNothingToCheck
	}

	var cands []scored
	var errs []error
	q := ref.Title
	if len(given) > 0 {
		q += " " + strings.Join(given, " ")
	}
	if ref.Year > 0 {
		q += " " + strconv.Itoa(ref.Year)
	}
	if ws, err := v.Crossref.Search(ctx, q, 5); err != nil {
		errs = append(errs, err)
	} else {
		for _, w := range ws {
			cands = append(cands, score(ref, given, w))
		}
	}
	best := pick(cands)
	if (best == nil || best.status != Exists) && v.OpenAlex != nil {
		if ws, err := v.OpenAlex.SearchTitle(ctx, ref.Title, 8); err != nil {
			errs = append(errs, err)
		} else {
			for _, w := range ws {
				cands = append(cands, score(ref, given, w))
			}
		}
		best = pick(cands)
	}
	if best == nil && len(errs) > 0 {
		return Result{}, errors.Join(errs...)
	}

	var res Result
	switch {
	case best == nil || best.title < 0.65:
		res = Result{Status: NotFound, Note: "No record with a similar title was found in Crossref or OpenAlex. The reference may be invented, or it is not indexed (web pages, software, some books and theses)."}
		if best != nil {
			res.Confidence = best.confidence
		}
	default:
		res = best.result(ref)
		if res.Status == NotFound {
			res.Note = "The closest record differs too much to be the same work."
		}
	}
	found := res.Match != nil && res.Match.DOI != "" && res.Status != NotFound
	if len(doiProblems) > 0 && found {
		doiProblems[len(doiProblems)-1] += "; the matching record's DOI is " + res.Match.DOI
	}
	if refDOI := sources.NormalizeDOI(ref.DOI); refDOI != "" && len(doiProblems) == 0 && found && res.Match.DOI != refDOI {
		// The DOI could not be looked up (a source failed), and the title search found the work under another DOI.
		doiProblems = append(doiProblems, fmt.Sprintf("doi: given %s, the record says %s", refDOI, res.Match.DOI))
	}
	if len(doiProblems) > 0 {
		res.Mismatches = append(doiProblems, res.Mismatches...)
		if res.Status == Exists {
			res.Status = Similar
			res.Note = "A record with this title exists, but the given DOI is wrong; use the DOI of the record."
		}
	}
	if len(errs) > 0 {
		res.Note = strings.TrimSpace(res.Note + " Not every source could be asked: " + errors.Join(errs...).Error())
	}
	return res, nil
}

// pick is the best candidate: highest confidence, then the most cited.
func pick(cands []scored) *scored {
	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].confidence != cands[j].confidence {
			return cands[i].confidence > cands[j].confidence
		}
		return cited(cands[i].w) > cited(cands[j].w)
	})
	return &cands[0]
}

func cited(w sources.Work) int {
	if w.CitedBy == nil {
		return 0
	}
	return *w.CitedBy
}
