package bibtex

import (
	"strings"
	"unicode"

	"github.com/pfisterer/literature-mcp/internal/textmatch"
	"golang.org/x/text/unicode/norm"
)

// accent commands and the combining mark they stand for.
var accents = map[byte]rune{
	'"': '̈', '\'': '́', '`': '̀', '^': '̂', '~': '̃', '=': '̄', '.': '̇',
	'u': '̆', 'v': '̌', 'H': '̋', 'c': '̧', 'k': '̨', 'r': '̊',
}

// letter commands without an argument.
var letters = map[string]string{
	"ss": "ß", "o": "ø", "O": "Ø", "ae": "æ", "AE": "Æ", "oe": "œ", "OE": "Œ", "aa": "å", "AA": "Å", "l": "ł", "L": "Ł", "i": "ı", "j": "ȷ",
	"textendash": "–", "textemdash": "—", "ldots": "…", "dots": "…", "textquoteright": "’", "textquoteleft": "‘", "LaTeX": "LaTeX", "TeX": "TeX", "copyright": "©", "S": "§",
}

// Plain turns a BibTeX value into readable text: accents (\"{o}, {\"o}, \'e) become letters, \&, \%, \_ and friends their character, -- and --- dashes, ~ a space; other commands (\emph, \textit) are dropped with their braces kept as plain text; math $ are removed.
func Plain(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '{', '}', '$':
			continue
		case '~':
			b.WriteByte(' ')
			continue
		case '-':
			if strings.HasPrefix(s[i:], "---") {
				b.WriteString("—")
				i += 2
				continue
			}
			if strings.HasPrefix(s[i:], "--") {
				b.WriteString("–")
				i++
				continue
			}
			b.WriteByte('-')
			continue
		case '\\':
		default:
			b.WriteByte(c)
			continue
		}
		// a command
		if i+1 >= len(s) {
			break
		}
		n := s[i+1]
		if mark, ok := accents[n]; ok && (!isLetter(n) || i+2 < len(s) && !isLetter(s[i+2])) {
			// \"o, \"{o}, \" o, \c{c}, \v{s}
			j := i + 2
			for j < len(s) && s[j] == ' ' {
				j++
			}
			braced := j < len(s) && s[j] == '{'
			if braced {
				j++
			}
			if j < len(s) && s[j] == '\\' && j+1 < len(s) && (s[j+1] == 'i' || s[j+1] == 'j') {
				// \'{\i}
				b.WriteByte(s[j+1])
				b.WriteRune(mark)
				j += 2
			} else if j < len(s) {
				r := []rune(s[j:])[0]
				b.WriteRune(r)
				b.WriteRune(mark)
				j += len(string(r))
			}
			if braced && j < len(s) && s[j] == '}' {
				j++
			}
			i = j - 1
			continue
		}
		if !isLetter(n) {
			// \& \% \_ \# \$ \{ \} \\ and \, (thin space)
			switch n {
			case ',', ';', ' ':
				b.WriteByte(' ')
			case '\\':
				b.WriteByte(' ')
			default:
				b.WriteByte(n)
			}
			i++
			continue
		}
		j := i + 1
		for j < len(s) && isLetter(s[j]) {
			j++
		}
		name := s[i+1 : j]
		if l, ok := letters[name]; ok {
			b.WriteString(l)
		}
		// \emph{x}, \textbf{x}: the braces are dropped by the loop, the text stays. A space after a command word ends it.
		if j < len(s) && s[j] == ' ' {
			j++
		}
		i = j - 1
	}
	out := norm.NFC.String(b.String())
	out = strings.ReplaceAll(out, "ı́", "í")
	return strings.Join(strings.Fields(out), " ")
}

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// Authors splits an author (or editor) field into names: on "and" at brace level 0, in any case, surrounded by white space.
func Authors(field string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(field); i++ {
		switch field[i] {
		case '{':
			depth++
		case '}':
			depth--
		default:
			if depth == 0 && i > 0 && unicode.IsSpace(rune(field[i-1])) && i+4 <= len(field) && strings.EqualFold(field[i:i+3], "and") && unicode.IsSpace(rune(field[i+3])) {
				out = appendName(out, field[start:i])
				start = i + 3
				i += 2
			}
		}
	}
	return appendName(out, field[start:])
}

func appendName(out []string, name string) []string {
	if name = strings.TrimSpace(name); name != "" {
		out = append(out, name)
	}
	return out
}

// FamilyName is the family name of one BibTeX name, folded: "Last, First" and "von Last, Jr, First" by the comma, "First von Last" by the last word, a braced corporate name ({World Health Organization}) whole; "others" gives "".
func FamilyName(name string) string {
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, "{") && strings.HasSuffix(name, "}") && braceDepthZeroOnlyAtEnds(name) {
		return textmatch.Fold(Plain(name))
	}
	if depthZeroIndex(name, ',') >= 0 {
		return textmatch.Fold(Plain(name[:depthZeroIndex(name, ',')]))
	}
	return textmatch.FamilyName(Plain(name))
}

func depthZeroIndex(s string, c byte) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
		case c:
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func braceDepthZeroOnlyAtEnds(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 && i != len(s)-1 {
				return false
			}
		}
	}
	return true
}

var stopwords = map[string]bool{
	"a": true, "an": true, "the": true, "on": true, "of": true, "in": true, "for": true, "and": true, "to": true, "with": true, "towards": true, "toward": true, "from": true, "by": true, "at": true, "is": true, "are": true, "via": true, "using": true,
	"der": true, "die": true, "das": true, "ein": true, "eine": true, "zur": true, "zum": true, "uber": true, "und": true, "fur": true, "im": true, "mit": true, "von": true,
}

// CiteKey is the key Google Scholar would choose: first author's family name, year, first word of the title that is not a stop word, all lowercase ASCII (krizhevsky2017imagenet). Missing parts are left out; with nothing at all it is "ref".
func CiteKey(e Entry) string {
	var b strings.Builder
	authors := Authors(e.Get("author"))
	if len(authors) == 0 {
		authors = Authors(e.Get("editor"))
	}
	if len(authors) > 0 {
		b.WriteString(textmatch.ASCII(FamilyName(authors[0])))
	}
	year := e.Get("year")
	if year == "" && len(e.Get("date")) >= 4 {
		year = e.Get("date")[:4]
	}
	if len(year) == 4 && isNumber(year) {
		b.WriteString(year)
	}
	for _, w := range strings.Fields(textmatch.Fold(Plain(e.Get("title")))) {
		if !stopwords[w] {
			b.WriteString(textmatch.ASCII(w))
			break
		}
	}
	if b.Len() == 0 {
		return "ref"
	}
	return b.String()
}
