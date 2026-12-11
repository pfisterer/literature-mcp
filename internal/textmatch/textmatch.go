// Package textmatch compares titles and author names the way a person would: case, accents, punctuation and small typos do not matter, a missing subtitle matters little.
package textmatch

import (
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// letters that do not decompose into a base letter and a mark.
var special = strings.NewReplacer("ß", "ss", "ø", "o", "Ø", "O", "æ", "ae", "Æ", "AE", "œ", "oe", "Œ", "OE", "ł", "l", "Ł", "L", "đ", "d", "Đ", "D", "ı", "i", "þ", "th", "Þ", "Th")

// Fold lowercases s, removes accents, replaces every run of characters that are neither letters nor digits by one space and trims it: "Über-Ansätze: A {Study}" becomes "uber ansatze a study".
func Fold(s string) string {
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	if r, _, err := transform.String(t, s); err == nil {
		s = r
	}
	s = special.Replace(s)
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		space = true
	}
	return b.String()
}

// ASCII is Fold without the spaces and without anything outside a-z and 0-9, for citation keys.
func ASCII(s string) string {
	var b strings.Builder
	for _, r := range Fold(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Levenshtein is the edit distance between a and b in runes.
func Levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// Ratio is 1 - distance / longer length, on strings already folded: 1 for equal strings, 0 for nothing in common.
func Ratio(a, b string) float64 {
	la, lb := len([]rune(a)), len([]rune(b))
	if la == 0 && lb == 0 {
		return 1
	}
	return 1 - float64(Levenshtein(a, b))/float64(max(la, lb))
}

// maxTitleRunes bounds the edit distance's work; titles are rarely longer.
const maxTitleRunes = 300

func clip(s string) string {
	if r := []rune(s); len(r) > maxTitleRunes {
		return string(r[:maxTitleRunes])
	}
	return s
}

// TitleSimilarity is how alike two titles are, 0..1: the better of the character ratio (typos) and the word overlap (word order, a dropped word); a title that is the other's beginning (a subtitle left out) counts at least 0.9 when the shorter one has three words or more.
func TitleSimilarity(a, b string) float64 {
	fa, fb := clip(Fold(a)), clip(Fold(b))
	if fa == "" || fb == "" {
		return 0
	}
	if fa == fb {
		return 1
	}
	best := max(Ratio(fa, fb), dice(strings.Fields(fa), strings.Fields(fb)))
	short, long := fa, fb
	if len(short) > len(long) {
		short, long = long, short
	}
	if len(strings.Fields(short)) >= 3 && strings.HasPrefix(long, short+" ") {
		best = max(best, 0.9)
	}
	return best
}

// dice is the Sørensen–Dice coefficient of two word lists (as multisets).
func dice(a, b []string) float64 {
	if len(a)+len(b) == 0 {
		return 0
	}
	count := map[string]int{}
	for _, w := range a {
		count[w]++
	}
	common := 0
	for _, w := range b {
		if count[w] > 0 {
			count[w]--
			common++
		}
	}
	return 2 * float64(common) / float64(len(a)+len(b))
}

// FamilyName picks the family name from one author as people write it: "Vaswani, Ashish", "Ashish Vaswani", "A. Vaswani", "Vaswani" and "van der Berg, Hans" (all of "van der Berg"); folded. "et al." and "others" give "".
func FamilyName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if i := strings.IndexByte(name, ','); i >= 0 {
		return Fold(name[:i])
	}
	f := Fold(name)
	if f == "et al" || f == "others" || f == "al" {
		return ""
	}
	words := strings.Fields(f)
	if len(words) == 0 {
		return ""
	}
	return words[len(words)-1]
}

// nameMatches says whether two folded family names are the same person's, allowing a typo and a name the other is part of ("berg" in "van der berg").
func nameMatches(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	for _, w := range strings.Fields(b) {
		if w == a && len(a) >= 3 {
			return true
		}
	}
	for _, w := range strings.Fields(a) {
		if w == b && len(b) >= 3 {
			return true
		}
	}
	return len(a) >= 5 && len(b) >= 5 && Ratio(a, b) >= 0.8
}

// AuthorOverlap is the share of the given family names (folded, see FamilyName) found among the candidate's, 0..1, and the given names that were not found. No given names: 1.
func AuthorOverlap(given, candidate []string) (float64, []string) {
	var want []string
	for _, g := range given {
		if g != "" {
			want = append(want, g)
		}
	}
	if len(want) == 0 {
		return 1, nil
	}
	var missing []string
	found := 0
	for _, g := range want {
		ok := false
		for _, c := range candidate {
			if nameMatches(g, c) {
				ok = true
				break
			}
		}
		if ok {
			found++
		} else {
			missing = append(missing, g)
		}
	}
	return float64(found) / float64(len(want)), missing
}
