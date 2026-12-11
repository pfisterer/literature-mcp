package textmatch

import (
	"regexp"
	"strings"
	"unicode"
)

// Words that say nothing about which venue it is. functionWords and filler (the parts of proceedings titles that name a volume of them, ordinals) give no initial for an acronym; genericVenue words do ("International Conference on Machine Learning": ICML).
var (
	functionWords = set("a", "an", "the", "of", "on", "in", "and", "for", "at", "to", "de", "der", "die", "das", "und", "fur", "zur", "et", "du", "la", "le")
	genericVenue  = set("conference", "conf", "international", "intl", "int", "annual", "symposium", "symp", "workshop", "workshops", "meeting", "joint", "congress", "forum", "journal", "j", "transactions", "trans", "letters", "lett", "magazine", "mag", "review", "reviews", "rev")
	filler        = set("proceedings", "proc", "volume", "vol", "part", "papers", "paper", "long", "short", "main", "track", "preprint", "edition", "ed", "series", "companion", "first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "tenth")
)

func set(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// acronymStop are publishers and series that appear in many venue names; they never identify a venue on their own.
var acronymStop = map[string]bool{"ieee": true, "acm": true, "cvf": true, "ifip": true, "siam": true, "lncs": true, "ccis": true, "pmlr": true, "ceur": true, "spie": true, "aip": true, "iop": true, "usa": true, "ii": true, "iii": true, "iv": true}

// acronymAlias maps acronyms that a venue changed to the one its full name abbreviates to.
var acronymAlias = map[string]string{"neurips": "nips"}

var (
	parenRE   = regexp.MustCompile(`\(([^()]*)\)`)
	ordinalRE = regexp.MustCompile(`^\d+(st|nd|rd|th|e|er|te|ten)?$`)
	romanRE   = regexp.MustCompile(`^[ivxlc]+$`)
)

type venue struct {
	words    []string // significant words, folded
	all      []string // all words, folded, for finding an acronym in the name
	initials string   // first letters of the words that are not function words or numbers
	acronyms []string // abbreviations given in parentheses or written in capitals, folded
}

func isNumberish(w string) bool { return ordinalRE.MatchString(w) }

func parseVenue(s string) venue {
	var v venue
	addAcronym := func(tok string) {
		f := strings.ReplaceAll(Fold(tok), " ", "")
		if len(f) < 2 || acronymStop[f] || isNumberish(f) || functionWords[f] || filler[f] || genericVenue[f] {
			return
		}
		if a, ok := acronymAlias[f]; ok {
			f = a
		}
		v.acronyms = append(v.acronyms, f)
	}
	// "(ICML)", "(NAACL-HLT)": an abbreviation; "(Long and Short Papers)": dropped with the rest of the parentheses.
	for _, m := range parenRE.FindAllStringSubmatch(s, -1) {
		inner := strings.TrimSpace(m[1])
		if inner != "" && !strings.ContainsAny(inner, " ,;") {
			addAcronym(inner)
			for _, part := range strings.FieldsFunc(inner, func(r rune) bool { return r == '-' || r == '/' }) {
				addAcronym(part)
			}
		}
	}
	s = parenRE.ReplaceAllString(s, " ")
	raw := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == ':' || r == ';' || r == '/' || r == '-' || r == '–'
	})
	for _, tok := range raw {
		upper := 0
		for _, r := range tok {
			if unicode.IsUpper(r) {
				upper++
			}
		}
		if upper >= 2 || len(raw) == 1 {
			addAcronym(tok)
		}
	}
	for _, w := range strings.Fields(Fold(s)) {
		v.all = append(v.all, w)
		number := isNumberish(w) || romanRE.MatchString(w) && len(w) <= 3
		if !number && !functionWords[w] && !filler[w] && !acronymStop[w] {
			v.initials += w[:1]
		}
		if !number && !functionWords[w] && !filler[w] && !genericVenue[w] {
			v.words = append(v.words, w)
		}
	}
	return v
}

// wordMatches allows abbreviated words: "comput" for "computational", "netw" for "networks".
func wordMatches(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return len(a) >= 3 && strings.HasPrefix(b, a)
}

// coveredBy says whether every word of a has a match in b.
func coveredBy(a, b []string) bool {
	for _, w := range a {
		ok := false
		for _, x := range b {
			if wordMatches(w, x) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func acronymIn(acr string, v venue) bool {
	for _, w := range v.all {
		if w == acr {
			return true
		}
	}
	for _, a := range v.acronyms {
		if a == acr {
			return true
		}
	}
	return len(acr) >= 3 && strings.Contains(v.initials, acr)
}

// VenueMatches says whether two venue names (journal, proceedings or conference) can be the same venue, written differently: case, punctuation, "Proceedings of the", ordinals, years, abbreviated words ("Commun. ACM") and an acronym ("ICML" for "International Conference on Machine Learning") do not matter. It is lenient: it is true when the significant words of one name are all found in the other. Names without any significant word ("Proceedings") match anything.
func VenueMatches(a, b string) bool {
	va, vb := parseVenue(a), parseVenue(b)
	if len(va.words) == 0 && len(va.acronyms) == 0 || len(vb.words) == 0 && len(vb.acronyms) == 0 {
		return true
	}
	if len(va.words) > 0 && len(vb.words) > 0 && (coveredBy(va.words, vb.words) || coveredBy(vb.words, va.words)) {
		return true
	}
	for _, acr := range va.acronyms {
		if acronymIn(acr, vb) {
			return true
		}
	}
	for _, acr := range vb.acronyms {
		if acronymIn(acr, va) {
			return true
		}
	}
	return TitleSimilarity(a, b) >= 0.85
}
