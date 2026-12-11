package textmatch

import "testing"

func TestFold(t *testing.T) {
	cases := map[string]string{
		"Über-Ansätze: A {Study}":     "uber ansatze a study",
		"  Straße  ":                  "strasse",
		"Ørsted & Łódź":               "orsted lodz",
		"BERT: Pre-training of Deep…": "bert pre training of deep",
		"":                            "",
	}
	for in, want := range cases {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTitleSimilarity(t *testing.T) {
	cases := []struct {
		a, b     string
		min, max float64
	}{
		{"Attention Is All You Need", "attention is all you need.", 1, 1},
		{"Attention Is All You Need", "Atention is all you ned", 0.9, 0.99},
		{"Deep Residual Learning for Image Recognition", "Deep Residual Learning", 0.9, 0.95},
		{"Image Recognition with Deep Residual Learning", "Deep Residual Learning for Image Recognition", 0.8, 0.95},
		{"Attention Is All You Need", "Quantum chromodynamics on a lattice", 0, 0.4},
		{"", "x", 0, 0},
	}
	for _, tc := range cases {
		got := TitleSimilarity(tc.a, tc.b)
		if got < tc.min || got > tc.max {
			t.Errorf("TitleSimilarity(%q, %q) = %.3f, want %.2f..%.2f", tc.a, tc.b, got, tc.min, tc.max)
		}
	}
}

func TestLevenshtein(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		d    int
	}{{"kitten", "sitting", 3}, {"", "abc", 3}, {"abc", "", 3}, {"äöü", "aöü", 1}, {"same", "same", 0}} {
		if got := Levenshtein(tc.a, tc.b); got != tc.d {
			t.Errorf("Levenshtein(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.d)
		}
	}
}

func TestFamilyName(t *testing.T) {
	cases := map[string]string{
		"Vaswani, Ashish": "vaswani", "Ashish Vaswani": "vaswani", "A. Vaswani": "vaswani", "Vaswani": "vaswani",
		"et al.": "", "others": "", "José Martínez": "martinez", "": "",
	}
	for in, want := range cases {
		if got := FamilyName(in); got != want {
			t.Errorf("FamilyName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAuthorOverlap(t *testing.T) {
	cand := []string{"vaswani", "shazeer", "van der berg", "polosukhin"}
	share, missing := AuthorOverlap([]string{"vaswani", "shazer", "berg", "smith"}, cand)
	if share != 0.75 || len(missing) != 1 || missing[0] != "smith" {
		t.Errorf("AuthorOverlap = %.2f %v, want 0.75 [smith]", share, missing)
	}
	if share, _ := AuthorOverlap(nil, cand); share != 1 {
		t.Errorf("no names given = %.2f, want 1", share)
	}
	if share, _ := AuthorOverlap([]string{"li"}, []string{"lin"}); share != 0 {
		t.Errorf("short names must match exactly, got %.2f", share)
	}
}
