package cmd

import (
	"math/rand/v2"
	"strings"
)

// labelPalette is a fixed set of hues with enough contrast for GitHub's
// automatic black/white label text. A closed palette beats a random RGB triple:
// every value here is known to render legibly, and labels created on different
// days still share one visual language.
var labelPalette = []string{
	"0e8a16", // 绿
	"1d76db", // 蓝
	"5319e7", // 紫
	"b60205", // 红
	"d93f0b", // 橙
	"fbca04", // 黄
	"006b75", // 青
	"e99695", // 粉
	"bfd4f2", // 浅蓝
	"d4c5f9", // 浅紫
	"c2e0c6", // 浅绿
	"f9d0c4", // 浅杏
}

// newLabelColor picks a color for a label that is about to be created. Random
// because nobody wants to choose colors while writing, but it never repeats a
// color already in use: otherwise the second and third auto-created label end
// up indistinguishable from the first. When the palette is exhausted it starts
// reusing colors rather than failing to create the label.
func newLabelColor(used []string) string {
	taken := make(map[string]bool, len(used))
	for _, c := range used {
		taken[normalizeHex(c)] = true
	}
	free := make([]string, 0, len(labelPalette))
	for _, c := range labelPalette {
		if !taken[c] {
			free = append(free, c)
		}
	}
	if len(free) == 0 {
		free = labelPalette
	}
	return free[rand.IntN(len(free))]
}

// normalizeHex accepts both "ededed" and "#EDEDED" so colors read back from the
// API compare equal to the palette entries.
func normalizeHex(c string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(c), "#"))
}
