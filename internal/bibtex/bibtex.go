// Package bibtex parses BibTeX the way BibTeX reads it, closely enough for checking references: entries with braces or parentheses, values in braces (nested), in quotes or bare (numbers and macros), concatenation with #, @string macros (and the month macros), @comment and @preamble skipped, text outside entries ignored. A broken entry is reported with its line and skipped; parsing goes on with the next entry.
package bibtex

import (
	"fmt"
	"strings"
)

// Entry is one reference.
type Entry struct {
	// Type is lowercased (article, inproceedings, ...).
	Type string
	Key  string
	// Fields in the order of the source; names lowercased.
	Fields []Field
	// Line is where the entry starts (1-based).
	Line int
}

// Field is one name = value pair. Value is the concatenated value with macros expanded and the outer delimiters removed, still LaTeX. Bare marks a value that was a single bare token (a number or a macro such as jan), so that Format writes it bare again.
type Field struct {
	Name  string
	Value string
	Bare  bool
	// Raw is the bare token as written (for Bare fields).
	Raw string
}

// Get returns the value of a field, "" if it is missing.
func (e Entry) Get(name string) string {
	name = strings.ToLower(name)
	for _, f := range e.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// Set replaces a field's value or appends the field.
func (e *Entry) Set(name, value string) {
	name = strings.ToLower(name)
	for i := range e.Fields {
		if e.Fields[i].Name == name {
			e.Fields[i] = Field{Name: name, Value: value}
			return
		}
	}
	e.Fields = append(e.Fields, Field{Name: name, Value: value})
}

// Error is a problem in the source, with the line where it was found.
type Error struct {
	Line int
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Msg) }

var monthMacros = map[string]string{
	"jan": "January", "feb": "February", "mar": "March", "apr": "April", "may": "May", "jun": "June",
	"jul": "July", "aug": "August", "sep": "September", "oct": "October", "nov": "November", "dec": "December",
}

type parser struct {
	src    string
	pos    int
	macros map[string]string
}

// Parse reads all entries of src. An error does not stop it: each broken entry is skipped with an *Error, and parsing goes on at the next line that starts with @.
func Parse(src string) ([]Entry, []error) {
	p := &parser{src: src, macros: map[string]string{}}
	for k, v := range monthMacros {
		p.macros[k] = v
	}
	var entries []Entry
	var errs []error
	for {
		at := strings.IndexByte(p.src[p.pos:], '@')
		if at < 0 {
			break
		}
		p.pos += at
		start := p.pos
		e, kind, err := p.entry()
		if err != nil {
			errs = append(errs, err)
			p.pos = nextEntryStart(p.src, start+1)
			continue
		}
		if kind == kindEntry {
			entries = append(entries, e)
		}
	}
	return entries, errs
}

// nextEntryStart is the position of the next @ that is the first non-blank character of its line, len(src) if there is none.
func nextEntryStart(src string, from int) int {
	for i := from; i < len(src); i++ {
		if src[i] != '@' {
			continue
		}
		j := i - 1
		for j >= 0 && (src[j] == ' ' || src[j] == '\t') {
			j--
		}
		if j < 0 || src[j] == '\n' || src[j] == '\r' {
			return i
		}
	}
	return len(src)
}

type entryKind int

const (
	kindEntry entryKind = iota
	kindSkipped
)

func (p *parser) line(pos int) int { return strings.Count(p.src[:pos], "\n") + 1 }

func (p *parser) errorf(format string, args ...any) error {
	return &Error{Line: p.line(min(p.pos, len(p.src))), Msg: fmt.Sprintf(format, args...)}
}

func (p *parser) skipSpace() {
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\n', '\r', '\f', '\v':
			p.pos++
		default:
			return
		}
	}
}

func isIdentChar(c byte) bool {
	return c > ' ' && !strings.ContainsRune("{}()=,#\"%'@", rune(c))
}

func (p *parser) ident() string {
	start := p.pos
	for p.pos < len(p.src) && isIdentChar(p.src[p.pos]) {
		p.pos++
	}
	return p.src[start:p.pos]
}

// entry reads from an @ to the end of its entry.
func (p *parser) entry() (Entry, entryKind, error) {
	line := p.line(p.pos)
	p.pos++ // @
	p.skipSpace()
	typ := strings.ToLower(p.ident())
	if typ == "" {
		return Entry{}, 0, p.errorf("missing entry type after @")
	}
	p.skipSpace()
	if p.pos >= len(p.src) {
		return Entry{}, 0, p.errorf("unexpected end after @%s", typ)
	}
	var closer byte
	switch p.src[p.pos] {
	case '{':
		closer = '}'
	case '(':
		closer = ')'
	default:
		if typ == "comment" {
			// "@comment" without delimiters comments out nothing but itself.
			return Entry{}, kindSkipped, nil
		}
		return Entry{}, 0, p.errorf("expected { or ( after @%s", typ)
	}
	open := p.pos
	p.pos++
	switch typ {
	case "comment", "preamble":
		if err := p.skipBalanced(open, closer); err != nil {
			return Entry{}, 0, err
		}
		return Entry{}, kindSkipped, nil
	case "string":
		fields, err := p.fields(closer)
		if err != nil {
			return Entry{}, 0, err
		}
		for _, f := range fields {
			p.macros[f.Name] = f.Value
		}
		return Entry{}, kindSkipped, nil
	}
	p.skipSpace()
	keyStart := p.pos
	for p.pos < len(p.src) && p.src[p.pos] != ',' && p.src[p.pos] != closer && !isSpace(p.src[p.pos]) {
		if p.src[p.pos] == '{' || p.src[p.pos] == '}' || p.src[p.pos] == '\n' {
			return Entry{}, 0, p.errorf("invalid character %q in key", p.src[p.pos])
		}
		p.pos++
	}
	key := p.src[keyStart:p.pos]
	p.skipSpace()
	if p.pos >= len(p.src) {
		return Entry{}, 0, p.errorf("unexpected end in @%s{%s", typ, key)
	}
	e := Entry{Type: typ, Key: key, Line: line}
	if p.src[p.pos] == closer {
		p.pos++
		return e, kindEntry, nil
	}
	if p.src[p.pos] != ',' {
		return Entry{}, 0, p.errorf("expected , after key %q", key)
	}
	p.pos++
	fields, err := p.fields(closer)
	if err != nil {
		return Entry{}, 0, err
	}
	e.Fields = fields
	return e, kindEntry, nil
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// fields reads name = value pairs separated by commas up to closer (a trailing comma is fine).
func (p *parser) fields(closer byte) ([]Field, error) {
	var out []Field
	for {
		p.skipSpace()
		if p.pos >= len(p.src) {
			return nil, p.errorf("unexpected end of input, missing %q", closer)
		}
		if p.src[p.pos] == closer {
			p.pos++
			return out, nil
		}
		name := strings.ToLower(p.ident())
		if name == "" {
			return nil, p.errorf("expected a field name, found %q", p.src[p.pos])
		}
		p.skipSpace()
		if p.pos >= len(p.src) || p.src[p.pos] != '=' {
			return nil, p.errorf("expected = after field %q", name)
		}
		p.pos++
		f, err := p.value(name, closer)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
		p.skipSpace()
		if p.pos >= len(p.src) {
			return nil, p.errorf("unexpected end of input, missing %q", closer)
		}
		switch p.src[p.pos] {
		case ',':
			p.pos++
		case closer:
			// handled at the top of the loop
		default:
			return nil, p.errorf("expected , or %q after field %q", closer, name)
		}
	}
}

// value reads one value: parts joined by #.
func (p *parser) value(name string, closer byte) (Field, error) {
	var b strings.Builder
	parts := 0
	bare, raw := false, ""
	for {
		p.skipSpace()
		if p.pos >= len(p.src) {
			return Field{}, p.errorf("unexpected end of input in field %q", name)
		}
		parts++
		switch c := p.src[p.pos]; {
		case c == '{':
			open := p.pos
			p.pos++
			if err := p.skipBalanced(open, '}'); err != nil {
				return Field{}, err
			}
			b.WriteString(p.src[open+1 : p.pos-1])
		case c == '"':
			open := p.pos
			p.pos++
			depth := 0
			for {
				if p.pos >= len(p.src) {
					p.pos = open
					return Field{}, p.errorf("unterminated quoted value in field %q", name)
				}
				ch := p.src[p.pos]
				if ch == '{' {
					depth++
				} else if ch == '}' {
					depth--
					if depth < 0 {
						return Field{}, p.errorf("unbalanced } in field %q", name)
					}
				} else if ch == '"' && depth == 0 {
					break
				}
				p.pos++
			}
			b.WriteString(p.src[open+1 : p.pos])
			p.pos++
		case c == closer || c == ',' || c == '#':
			return Field{}, p.errorf("empty value in field %q", name)
		default:
			tok := p.ident()
			if tok == "" {
				return Field{}, p.errorf("unexpected %q in field %q", c, name)
			}
			if isNumber(tok) {
				b.WriteString(tok)
			} else if v, ok := p.macros[strings.ToLower(tok)]; ok {
				b.WriteString(v)
			} else {
				// An undefined macro; BibTeX warns and uses nothing, the name is more useful for checking.
				b.WriteString(tok)
			}
			bare, raw = true, tok
		}
		p.skipSpace()
		if p.pos < len(p.src) && p.src[p.pos] == '#' {
			p.pos++
			continue
		}
		break
	}
	f := Field{Name: name, Value: strings.TrimSpace(collapseSpace(b.String()))}
	if parts == 1 && bare {
		f.Bare, f.Raw = true, raw
	}
	return f, nil
}

func isNumber(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// skipBalanced moves past the delimiter matching the one at open (p.pos is just after it); braces nest, a closing parenthesis counts only at brace depth 0.
func (p *parser) skipBalanced(open int, closer byte) error {
	depth := 0
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		p.pos++
		switch {
		case c == '{':
			depth++
		case c == '}' && closer == '}' && depth == 0:
			return nil
		case c == '}':
			depth--
			if depth < 0 {
				return p.errorf("unbalanced }")
			}
		case c == closer && depth == 0:
			return nil
		}
	}
	p.pos = open
	return p.errorf("unbalanced braces: no closing %q for the %q opened here", closer, p.src[open])
}

func collapseSpace(s string) string {
	if !strings.ContainsAny(s, "\n\r\t") && !strings.Contains(s, "  ") {
		return s
	}
	return strings.Join(strings.Fields(s), " ")
}

// Format writes one entry, a field per line, values in braces (bare values bare).
func Format(e Entry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "@%s{%s,\n", e.Type, e.Key)
	for _, f := range e.Fields {
		if f.Bare {
			raw := f.Raw
			if raw == "" {
				raw = f.Value
			}
			if _, ok := monthMacros[strings.ToLower(raw)]; ok {
				raw = strings.ToLower(raw)
			}
			fmt.Fprintf(&b, "  %s = %s,\n", f.Name, raw)
			continue
		}
		fmt.Fprintf(&b, "  %s = {%s},\n", f.Name, f.Value)
	}
	b.WriteString("}\n")
	return b.String()
}
