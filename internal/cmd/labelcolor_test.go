package cmd

import (
	"strings"
	"testing"
)

func inPalette(c string) bool {
	for _, p := range labelPalette {
		if p == c {
			return true
		}
	}
	return false
}

func TestNewLabelColorUsesPalette(t *testing.T) {
	for i := 0; i < 200; i++ {
		if c := newLabelColor(nil); !inPalette(c) {
			t.Fatalf("颜色 %q 不在调色板内", c)
		}
	}
}

func TestNewLabelColorAvoidsColorsInUse(t *testing.T) {
	// Every palette color except one is taken: the only legal answer is that one,
	// which makes this deterministic despite the randomness.
	used := make([]string, 0, len(labelPalette))
	free := labelPalette[3]
	for _, c := range labelPalette {
		if c != free {
			used = append(used, c)
		}
	}
	for i := 0; i < 50; i++ {
		if got := newLabelColor(used); got != free {
			t.Fatalf("应选未被占用的 %q，得到 %q", free, got)
		}
	}
}

func TestNewLabelColorNormalizesHex(t *testing.T) {
	// The API returns colors with a leading "#" and sometimes upper case.
	used := make([]string, 0, len(labelPalette))
	used = append(used, "#"+strings.ToUpper(labelPalette[0]), "#"+labelPalette[1])
	got := newLabelColor(used)
	if got == labelPalette[0] || got == labelPalette[1] {
		t.Fatalf("已占用的颜色被复用: %q", got)
	}
}

func TestNewLabelColorFallsBackWhenPaletteExhausted(t *testing.T) {
	got := newLabelColor(append([]string{}, labelPalette...))
	if !inPalette(got) {
		t.Fatalf("调色板用尽后仍应返回合法颜色，得到 %q", got)
	}
}
