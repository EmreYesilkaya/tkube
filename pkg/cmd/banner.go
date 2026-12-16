package cmd

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Block letters with a beveled face and a dropped shadow.
var tkubeLetters = [][]string{
	{
		"████████╗",
		"╚══██╔══╝",
		"   ██║   ",
		"   ██║   ",
		"   ██║   ",
		"   ╚═╝   ",
	},
	{
		"██╗  ██╗",
		"██║ ██╔╝",
		"█████╔╝ ",
		"██╔═██╗ ",
		"██║  ██╗",
		"╚═╝  ╚═╝",
	},
	{
		"██╗   ██╗",
		"██║   ██║",
		"██║   ██║",
		"██║   ██║",
		"╚██████╔╝",
		" ╚═════╝ ",
	},
	{
		"██████╗ ",
		"██╔══██╗",
		"██████╔╝",
		"██╔══██╗",
		"██████╔╝",
		"╚═════╝ ",
	},
	{
		"███████╗",
		"██╔════╝",
		"█████╗  ",
		"██╔══╝  ",
		"███████╗",
		"╚══════╝",
	},
}

func bannerArt() string {
	rows := make([]string, len(tkubeLetters[0]))
	for i, letter := range tkubeLetters {
		for r, line := range letter {
			if i > 0 {
				rows[r] += " "
			}
			rows[r] += line
		}
	}
	shadow := " " + strings.Repeat("░", utf8.RuneCountInString(rows[0])-1)
	return "\n" + strings.Join(rows, "\n") + "\n" + shadow + "\n"
}

// PrintBanner writes the tkube name before a command starts.
func PrintBanner() {
	fmt.Print(bannerArt())
}
