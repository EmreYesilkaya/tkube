package cmd

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBannerRowsAlign(t *testing.T) {
	for i, letter := range tkubeLetters {
		width := utf8.RuneCountInString(letter[0])
		for r, line := range letter {
			if n := utf8.RuneCountInString(line); n != width {
				t.Errorf("letter %d row %d width %d, want %d", i, r, n, width)
			}
		}
	}
	lines := strings.Split(strings.Trim(bannerArt(), "\n"), "\n")
	width := utf8.RuneCountInString(lines[0])
	for i, line := range lines {
		if n := utf8.RuneCountInString(line); n != width {
			t.Errorf("banner row %d width %d, want %d", i, n, width)
		}
	}
}
