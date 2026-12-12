package tools

import (
	"strings"
	"testing"
)

func TestEmojiWarnings(t *testing.T) {
	bib := "@inproceedings{bender_dangers_2021,\n\ttitle = {On the {Dangers} of {Stochastic} {Parrots}: {Can} {Language} {Models} {Be} {Too} {Big}? 🦜},\n}\n\n@article{lecun2015,\n\ttitle = {Deep learning — Übersicht},\n}\n"
	w := emojiWarnings(bib)
	if len(w) != 1 || !strings.HasPrefix(w[0], "bender_dangers_2021 contains") {
		t.Errorf("warnings = %q", w)
	}
}
