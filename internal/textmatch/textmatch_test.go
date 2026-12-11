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

func TestVenueMatches(t *testing.T) {
	naacl := "Proceedings of the 2019 Conference of the North American Chapter of the Association for Computational Linguistics: Human Language Technologies, Volume 1 (Long and Short Papers)"
	same := [][2]string{
		{"Proceedings of the 35th International Conference on Machine Learning (ICML)", "International Conference on Machine Learning"},
		{"ICML", "Proceedings of the 35th International Conference on Machine Learning"},
		{"Proc. ICML 2018", "International Conference on Machine Learning"},
		{"NAACL-HLT", naacl},
		{"Proceedings of NAACL-HLT 2019", "Conference of the North American Chapter of the Association for Computational Linguistics: Human Language Technologies (NAACL-HLT)"},
		{"Proceedings of the 2019 Conference of the North American Chapter of the Association for Computational Linguistics", naacl},
		{"Commun. ACM", "Communications of the ACM"},
		{"J. Mach. Learn. Res.", "Journal of Machine Learning Research"},
		{"IEEE Trans. Neural Netw.", "IEEE Transactions on Neural Networks"},
		{"CVPR", "2016 IEEE Conference on Computer Vision and Pattern Recognition (CVPR)"},
		{"Proceedings of the IEEE/CVF Conference on Computer Vision and Pattern Recognition", "2016 IEEE Conference on Computer Vision and Pattern Recognition (CVPR)"},
		{"NeurIPS", "Advances in Neural Information Processing Systems 30"},
		{"arXiv preprint arXiv:1810.04805", "arXiv"},
		{"Nature", "Nature"},
		{"Proceedings", "Anything at all"},
	}
	for _, c := range same {
		if !VenueMatches(c[0], c[1]) || !VenueMatches(c[1], c[0]) {
			t.Errorf("should match: %q / %q", c[0], c[1])
		}
	}
	differ := [][2]string{
		{"Proceedings of the 35th International Conference on Machine Learning (ICML)", naacl},
		{"ICML", naacl},
		{"Nature", "Science"},
		{"IEEE Transactions on Neural Networks", "IEEE Access"},
		{"Communications of the ACM", "ACM Computing Surveys"},
		{"CVPR", "International Conference on Machine Learning"},
	}
	for _, c := range differ {
		if VenueMatches(c[0], c[1]) || VenueMatches(c[1], c[0]) {
			t.Errorf("should differ: %q / %q", c[0], c[1])
		}
	}
}
