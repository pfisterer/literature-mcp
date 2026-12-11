package bibtex

import (
	"errors"
	"strings"
	"testing"
)

func TestParse_Basic(t *testing.T) {
	src := `
Some text before the entries is a comment.
@Article{vaswani2017,
  Title     = {Attention Is {All} You Need},
  author    = "Vaswani, Ashish and Shazeer, Noam and others",
  year      = 2017,
  month     = jun,
  pages     = {5998--6008},
}

@inproceedings( he2016deep ,
  title = {Deep Residual Learning for Image Recognition},
  booktitle = {CVPR}
)
`
	entries, errs := Parse(src)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}
	e := entries[0]
	if e.Type != "article" || e.Key != "vaswani2017" || e.Line != 3 {
		t.Errorf("entry head = %q %q line %d", e.Type, e.Key, e.Line)
	}
	for name, want := range map[string]string{
		"title":  "Attention Is {All} You Need",
		"author": "Vaswani, Ashish and Shazeer, Noam and others",
		"year":   "2017",
		"month":  "June",
		"pages":  "5998--6008",
	} {
		if got := e.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if f := e.Fields[3]; !f.Bare || f.Raw != "jun" {
		t.Errorf("month field = %+v, want bare jun", f)
	}
	if entries[1].Type != "inproceedings" || entries[1].Key != "he2016deep" || entries[1].Get("booktitle") != "CVPR" {
		t.Errorf("parenthesised entry = %+v", entries[1])
	}
}

func TestParse_StringsConcatenationAndComments(t *testing.T) {
	src := `@string{ieee = "IEEE Transactions on"}
@STRING(pami = ieee # " Pattern Analysis")
@comment{ this is @article{ignored, title={no}} }
@preamble{ "\newcommand{\noop}[1]{}" }
@article{k1,
  journal = pami # { and Machine Intelligence},
  title = "Nested {braces {inside}} quotes",
  note = {A "quoted" word, and a comma},
  url = {https://example.org/a%20b},
}`
	entries, errs := Parse(src)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1: %+v", len(entries), entries)
	}
	e := entries[0]
	if got := e.Get("journal"); got != "IEEE Transactions on Pattern Analysis and Machine Intelligence" {
		t.Errorf("journal = %q", got)
	}
	if got := e.Get("title"); got != "Nested {braces {inside}} quotes" {
		t.Errorf("title = %q", got)
	}
	if got := e.Get("note"); got != `A "quoted" word, and a comma` {
		t.Errorf("note = %q", got)
	}
	if got := e.Get("url"); got != "https://example.org/a%20b" {
		t.Errorf("url = %q", got)
	}
	if e.Fields[0].Bare {
		t.Errorf("a concatenation is not bare")
	}
}

func TestParse_MultilineValueIsCollapsed(t *testing.T) {
	entries, _ := Parse("@book{k,\n  title = {A long\n      title\tacross lines},\n}")
	if got := entries[0].Get("title"); got != "A long title across lines" {
		t.Errorf("title = %q", got)
	}
}

func TestParse_RecoversAfterBrokenEntry(t *testing.T) {
	src := `@article{broken,
  title = {Unbalanced {brace},
  year = 2020,

@article{ok1, title = {Fine}}
@misc{bad2 title = {missing comma}}
@book{ok2, title={Also fine},}
@article{noeq, title {x}}
`
	entries, errs := Parse(src)
	var keys []string
	for _, e := range entries {
		keys = append(keys, e.Key)
	}
	if strings.Join(keys, ",") != "ok1,ok2" {
		t.Errorf("keys = %v, want ok1,ok2", keys)
	}
	if len(errs) != 3 {
		t.Fatalf("got %d errors, want 3: %v", len(errs), errs)
	}
	var pe *Error
	if !errors.As(errs[0], &pe) || pe.Line != 2 {
		t.Errorf("first error = %v, want line 2 (the unclosed brace)", errs[0])
	}
}

func TestParse_EdgeCases(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		entries  int
		errs     int
		checkKey string
	}{
		{"empty", "", 0, 0, ""},
		{"only text", "no entries here, an email a@b.c is not one either", 0, 1, ""},
		{"no fields", "@misc{lonely}", 1, 0, "lonely"},
		{"empty key", "@misc{, title={x}}", 1, 0, ""},
		{"at in field", "@misc{k, author={x@y.org}}\n", 1, 0, "k"},
		{"unterminated quote", `@misc{k, title="open}`, 0, 1, ""},
		{"truncated", "@article{k, title={x}", 0, 1, ""},
		{"empty value", "@article{k, title=,}", 0, 1, ""},
		{"undefined macro", "@article{k, journal=jacm}", 1, 0, "k"},
		{"whitespace after at", "@ article {k, title={x}}", 1, 0, "k"},
		{"key with colon", "@article{doe:2020:x, title={x}}", 1, 0, "doe:2020:x"},
		{"bare comment", "@comment this line\n@misc{k}", 1, 0, "k"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries, errs := Parse(tc.src)
			if len(entries) != tc.entries || len(errs) != tc.errs {
				t.Fatalf("got %d entries %d errors (%v), want %d %d", len(entries), len(errs), errs, tc.entries, tc.errs)
			}
			if tc.entries > 0 && entries[0].Key != tc.checkKey {
				t.Errorf("key = %q, want %q", entries[0].Key, tc.checkKey)
			}
		})
	}
}

func TestParse_UndefinedMacroKeepsName(t *testing.T) {
	entries, _ := Parse("@article{k, journal=jacm}")
	if got := entries[0].Get("journal"); got != "jacm" {
		t.Errorf("journal = %q", got)
	}
}

func TestFormat_RoundTrip(t *testing.T) {
	src := `@article{Krizhevsky_2017, title={ImageNet classification with deep convolutional neural networks}, volume={60}, DOI={10.1145/3065386}, number={6}, journal={Communications of the ACM}, author={Krizhevsky, Alex and Sutskever, Ilya and Hinton, Geoffrey E.}, year={2017}, month=May, pages={84–90} }`
	entries, errs := Parse(src)
	if len(errs) != 0 || len(entries) != 1 {
		t.Fatalf("parse: %v %v", entries, errs)
	}
	out := Format(entries[0])
	if !strings.Contains(out, "  month = may,\n") || !strings.Contains(out, "  doi = {10.1145/3065386},\n") || !strings.HasPrefix(out, "@article{Krizhevsky_2017,\n") {
		t.Errorf("format:\n%s", out)
	}
	again, errs := Parse(out)
	if len(errs) != 0 || len(again) != 1 || again[0].Get("author") != entries[0].Get("author") || again[0].Get("month") != "May" {
		t.Errorf("round trip: %+v %v", again, errs)
	}
}

func TestPlain(t *testing.T) {
	cases := map[string]string{
		`M{\"u}ller`:                           "Müller",
		`M\"{u}ller`:                           "Müller",
		`M\"uller`:                             "Müller",
		`Jos\'e and Fran\c{c}ois`:              "José and François",
		`Ga\ss{}e \& Sohn`:                     "Gaße & Sohn",
		`\v{S}koda`:                            "Škoda",
		`Mart\'{\i}nez`:                        "Martínez",
		`{The {RNA} World}`:                    "The RNA World",
		`\emph{Deep} learning -- a survey`:     "Deep learning – a survey",
		`50~\% of $\alpha$-cells`:              "50 % of -cells",
		`Bj{\o}rn`:                             "Bjørn",
		`\url{x}`:                              "x",
		"A  \n  title":                         "A title",
		`Ergebnisse \"uber \textit{Ans\"atze}`: "Ergebnisse über Ansätze",
	}
	for in, want := range cases {
		if got := Plain(in); got != want {
			t.Errorf("Plain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAuthors(t *testing.T) {
	got := Authors("Vaswani, Ashish and {Barnes and Noble} AND Jane Doe and\nothers")
	want := []string{"Vaswani, Ashish", "{Barnes and Noble}", "Jane Doe", "others"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("Authors = %q, want %q", got, want)
	}
	if got := Authors("Alexander Anderson"); len(got) != 1 {
		t.Errorf("'and' inside a name split it: %q", got)
	}
}

func TestFamilyName(t *testing.T) {
	cases := map[string]string{
		"Vaswani, Ashish":             "vaswani",
		"Ashish Vaswani":              "vaswani",
		"van der Berg, Hans":          "van der berg",
		"{World Health Organization}": "world health organization",
		`M{\"u}ller, Thomas`:          "muller",
		"Hinton, Geoffrey E.":         "hinton",
		"Geoffrey E. Hinton":          "hinton",
		"others":                      "",
		`{\O}stergaard, Jens`:         "ostergaard",
	}
	for in, want := range cases {
		if got := FamilyName(in); got != want {
			t.Errorf("FamilyName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCiteKey(t *testing.T) {
	cases := []struct {
		src, want string
	}{
		{`@article{x, author={Krizhevsky, Alex and Sutskever, Ilya}, year={2017}, title={ImageNet classification with deep convolutional neural networks}}`, "krizhevsky2017imagenet"},
		{`@misc{x, author={Vaswani, Ashish}, year={2017}, title={Attention Is All You Need}}`, "vaswani2017attention"},
		{`@book{x, editor={M{\"u}ller, Thomas}, date={2021-03-01}, title={{\"U}ber die Theorie}}`, "muller2021theorie"},
		{`@misc{x, title={The A of}}`, "ref"},
		{`@misc{x, author={{World Health Organization}}, year=2020, title={The World Report}}`, "worldhealthorganization2020world"},
	}
	for _, tc := range cases {
		entries, errs := Parse(tc.src)
		if len(errs) != 0 {
			t.Fatalf("parse %q: %v", tc.src, errs)
		}
		if got := CiteKey(entries[0]); got != tc.want {
			t.Errorf("CiteKey = %q, want %q", got, tc.want)
		}
	}
}
