package api

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type cardPalette struct {
	background    string
	surface       string
	border        string
	surfaceBorder string
	track         string
	ink           string
	muted         string
	accent        string
	accentInk     string
	badgeLeftBg   string
	badgeLeftInk  string
	scale         [5]string
	series        [6]string
	composition   [4]string // input, output, cache_read, cache_write
}

type skinTheme struct {
	light   cardPalette
	dark    cardPalette
	pageBgL string
	pageBgD string
}

var profileSkins = map[string]skinTheme{
	"default": {
		pageBgL: "#f6f8f8",
		pageBgD: "#0b0c0e",
		light: cardPalette{
			background:    "#ffffff",
			surface:       "#f8fafc",
			border:        "#dfe3e8",
			surfaceBorder: "#e5e9ef",
			track:         "#eef2f6",
			ink:           "#18181b",
			muted:         "#596473",
			accent:        "#047857",
			accentInk:     "#ffffff",
			badgeLeftBg:   "#f4f4f5",
			badgeLeftInk:  "#18181b",
			scale:         [5]string{"#ebedf0", "#a7f3d0", "#42d9a0", "#10a873", "#047857"},
			series:        [6]string{"#059669", "#2563eb", "#d97706", "#7c3aed", "#db2777", "#94a3b8"},
			composition:   [4]string{"#2563eb", "#059669", "#7c3aed", "#d97706"},
		},
		dark: cardPalette{
			background:    "#111113",
			surface:       "#18181b",
			border:        "#303037",
			surfaceBorder: "#27272e",
			track:         "#232329",
			ink:           "#fafafa",
			muted:         "#a1a1aa",
			accent:        "#34d399",
			accentInk:     "#052e16",
			badgeLeftBg:   "#202024",
			badgeLeftInk:  "#f4f4f5",
			scale:         [5]string{"#27272a", "#064e3b", "#047857", "#10b981", "#6ee7b7"},
			series:        [6]string{"#34d399", "#60a5fa", "#fbbf24", "#a78bfa", "#f472b6", "#71717a"},
			composition:   [4]string{"#60a5fa", "#34d399", "#a78bfa", "#fbbf24"},
		},
	},
	"github": {
		pageBgL: "#f6f8fa",
		pageBgD: "#010409",
		light: cardPalette{
			background:    "#ffffff",
			surface:       "#f6f8fa",
			border:        "#d0d7de",
			surfaceBorder: "#d8dee4",
			track:         "#eaeef2",
			ink:           "#1f2328",
			muted:         "#59636e",
			accent:        "#1a7f37",
			accentInk:     "#ffffff",
			badgeLeftBg:   "#f6f8fa",
			badgeLeftInk:  "#1f2328",
			scale:         [5]string{"#ebedf0", "#9be9a8", "#40c463", "#30a14e", "#216e39"},
			series:        [6]string{"#1f883d", "#0969da", "#9a6700", "#8250df", "#bf3989", "#6e7781"},
			composition:   [4]string{"#0969da", "#1a7f37", "#8250df", "#9a6700"},
		},
		dark: cardPalette{
			background:    "#0d1117",
			surface:       "#161b22",
			border:        "#30363d",
			surfaceBorder: "#21262d",
			track:         "#21262d",
			ink:           "#e6edf3",
			muted:         "#8b949e",
			accent:        "#3fb950",
			accentInk:     "#041f0b",
			badgeLeftBg:   "#161b22",
			badgeLeftInk:  "#e6edf3",
			scale:         [5]string{"#161b22", "#0e4429", "#006d32", "#26a641", "#39d353"},
			series:        [6]string{"#3fb950", "#58a6ff", "#d29922", "#bc8cff", "#f778ba", "#8b949e"},
			composition:   [4]string{"#58a6ff", "#3fb950", "#bc8cff", "#d29922"},
		},
	},
	"tokyo": {
		pageBgL: "#d5d6db",
		pageBgD: "#16161e",
		light: cardPalette{
			background:    "#e1e2e7",
			surface:       "#d5d6db",
			border:        "#b4b5b9",
			surfaceBorder: "#c4c6cd",
			track:         "#cbccd1",
			ink:           "#3760bf",
			muted:         "#6172b0",
			accent:        "#2e7de9",
			accentInk:     "#ffffff",
			badgeLeftBg:   "#d5d6db",
			badgeLeftInk:  "#3760bf",
			scale:         [5]string{"#cbccd1", "#a8c5f0", "#76a7ee", "#4b8ceb", "#2e7de9"},
			series:        [6]string{"#2e7de9", "#587539", "#8c6c3e", "#9854f1", "#f52a65", "#6172b0"},
			composition:   [4]string{"#2e7de9", "#587539", "#9854f1", "#8c6c3e"},
		},
		dark: cardPalette{
			background:    "#1a1b26",
			surface:       "#24283b",
			border:        "#3b4261",
			surfaceBorder: "#2f3549",
			track:         "#292e42",
			ink:           "#c0caf5",
			muted:         "#7aa2f7",
			accent:        "#7dcfff",
			accentInk:     "#15161e",
			badgeLeftBg:   "#24283b",
			badgeLeftInk:  "#c0caf5",
			scale:         [5]string{"#292e42", "#283b5c", "#3d59a1", "#5da3e8", "#7dcfff"},
			series:        [6]string{"#7aa2f7", "#9ece6a", "#e0af68", "#bb9af7", "#f7768e", "#565f89"},
			composition:   [4]string{"#7aa2f7", "#9ece6a", "#bb9af7", "#e0af68"},
		},
	},
	"dracula": {
		pageBgL: "#f1f0ea",
		pageBgD: "#1e1f29",
		light: cardPalette{
			background:    "#f8f8f2",
			surface:       "#efefea",
			border:        "#d5d3dc",
			surfaceBorder: "#dfdde6",
			track:         "#e6e4ed",
			ink:           "#282a36",
			muted:         "#6272a4",
			accent:        "#7c3aed",
			accentInk:     "#ffffff",
			badgeLeftBg:   "#eceaf2",
			badgeLeftInk:  "#282a36",
			scale:         [5]string{"#e6e4ed", "#ddd6fe", "#c4b5fd", "#a78bfa", "#7c3aed"},
			series:        [6]string{"#7c3aed", "#db2777", "#059669", "#d97706", "#0284c7", "#6272a4"},
			composition:   [4]string{"#0284c7", "#059669", "#7c3aed", "#d97706"},
		},
		dark: cardPalette{
			background:    "#282a36",
			surface:       "#313444",
			border:        "#44475a",
			surfaceBorder: "#3b3e50",
			track:         "#3a3d4e",
			ink:           "#f8f8f2",
			muted:         "#9ea8c9",
			accent:        "#bd93f9",
			accentInk:     "#1e1f29",
			badgeLeftBg:   "#343746",
			badgeLeftInk:  "#f8f8f2",
			scale:         [5]string{"#3a3d4e", "#4e3f72", "#6e56a4", "#9575d6", "#bd93f9"},
			series:        [6]string{"#bd93f9", "#ff79c6", "#50fa7b", "#ffb86c", "#8be9fd", "#6272a4"},
			composition:   [4]string{"#8be9fd", "#50fa7b", "#bd93f9", "#ffb86c"},
		},
	},
	"nord": {
		pageBgL: "#e5e9f0",
		pageBgD: "#242933",
		light: cardPalette{
			background:    "#eceff4",
			surface:       "#e5e9f0",
			border:        "#d8dee9",
			surfaceBorder: "#cfd6e4",
			track:         "#d8dee9",
			ink:           "#2e3440",
			muted:         "#4c566a",
			accent:        "#5e81ac",
			accentInk:     "#ffffff",
			badgeLeftBg:   "#e5e9f0",
			badgeLeftInk:  "#2e3440",
			scale:         [5]string{"#d8dee9", "#bdd1e2", "#9bb8d3", "#7b9dc0", "#5e81ac"},
			series:        [6]string{"#5e81ac", "#81a1c1", "#a3be8c", "#b48ead", "#d08770", "#4c566a"},
			composition:   [4]string{"#5e81ac", "#6f9660", "#9c6f95", "#c4795d"},
		},
		dark: cardPalette{
			background:    "#2e3440",
			surface:       "#3b4252",
			border:        "#4c566a",
			surfaceBorder: "#434c5e",
			track:         "#434c5e",
			ink:           "#eceff4",
			muted:         "#a5b1c2",
			accent:        "#88c0d0",
			accentInk:     "#242933",
			badgeLeftBg:   "#3b4252",
			badgeLeftInk:  "#eceff4",
			scale:         [5]string{"#3b4252", "#3b5668", "#4f7a90", "#6ba0b4", "#88c0d0"},
			series:        [6]string{"#88c0d0", "#81a1c1", "#a3be8c", "#b48ead", "#ebcb8b", "#7b88a1"},
			composition:   [4]string{"#81a1c1", "#a3be8c", "#b48ead", "#ebcb8b"},
		},
	},
	"catppuccin": {
		pageBgL: "#e6e9ef",
		pageBgD: "#181825",
		light: cardPalette{
			background:    "#eff1f5",
			surface:       "#e6e9ef",
			border:        "#ccd0da",
			surfaceBorder: "#d6dae4",
			track:         "#dce0e8",
			ink:           "#4c4f69",
			muted:         "#6c6f85",
			accent:        "#179299",
			accentInk:     "#ffffff",
			badgeLeftBg:   "#e6e9ef",
			badgeLeftInk:  "#4c4f69",
			scale:         [5]string{"#dce0e8", "#a4d8d8", "#6cc2c2", "#3ca9ae", "#179299"},
			series:        [6]string{"#179299", "#1e66f5", "#df8e1d", "#8839ef", "#ea76cb", "#8c8fa1"},
			composition:   [4]string{"#1e66f5", "#40a02b", "#8839ef", "#df8e1d"},
		},
		dark: cardPalette{
			background:    "#1e1e2e",
			surface:       "#262637",
			border:        "#45475a",
			surfaceBorder: "#313244",
			track:         "#313244",
			ink:           "#cdd6f4",
			muted:         "#a6adc8",
			accent:        "#94e2d5",
			accentInk:     "#11111b",
			badgeLeftBg:   "#262637",
			badgeLeftInk:  "#cdd6f4",
			scale:         [5]string{"#313244", "#2b5058", "#417f84", "#64b2ae", "#94e2d5"},
			series:        [6]string{"#94e2d5", "#89b4fa", "#f9e2af", "#cba6f7", "#f5c2e7", "#7f849c"},
			composition:   [4]string{"#89b4fa", "#a6e3a1", "#cba6f7", "#f9e2af"},
		},
	},
}

func isValidProfileSkin(skin string) bool {
	if skin == "" {
		return true
	}
	_, ok := profileSkins[skin]
	return ok
}

func resolveProfileSkin(skin string) skinTheme {
	if resolved, ok := profileSkins[skin]; ok {
		return resolved
	}
	return profileSkins["default"]
}

func normalizeProfileAccent(raw string) (string, bool) {
	if len(raw) != 6 {
		return "", false
	}
	for _, r := range raw {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return "", false
		}
	}
	return strings.ToLower(raw), true
}

func parseHexRGB(hexColor string) (int, int, int, bool) {
	clean := strings.TrimPrefix(hexColor, "#")
	if len(clean) != 6 {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(clean, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int((v >> 16) & 0xff), int((v >> 8) & 0xff), int(v & 0xff), true
}

func blendHex(fromHex, toHex string, t float64) string {
	r1, g1, b1, ok1 := parseHexRGB(fromHex)
	r2, g2, b2, ok2 := parseHexRGB(toHex)
	if !ok1 || !ok2 {
		return toHex
	}
	lerp := func(a, b int) int {
		v := int(math.Round(float64(a) + (float64(b)-float64(a))*t))
		return max(0, min(255, v))
	}
	return fmt.Sprintf("#%02x%02x%02x", lerp(r1, r2), lerp(g1, g2), lerp(b1, b2))
}

func contrastInkForHex(hexColor string) string {
	r, g, b, ok := parseHexRGB(hexColor)
	if !ok {
		return "#ffffff"
	}
	luminance := 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
	if luminance >= 160 {
		return "#111113"
	}
	return "#ffffff"
}

func applyAccentToPalette(p cardPalette, accentHex string, isDark bool) cardPalette {
	if accentHex == "" {
		return p
	}
	color := "#" + accentHex
	p.accent = color
	p.accentInk = contrastInkForHex(color)
	p.series[0] = color
	base := p.scale[0]
	if isDark {
		p.scale[1] = blendHex(base, color, 0.30)
		p.scale[2] = blendHex(base, color, 0.55)
		p.scale[3] = blendHex(base, color, 0.80)
		p.scale[4] = color
	} else {
		p.scale[1] = blendHex(p.background, color, 0.24)
		p.scale[2] = blendHex(p.background, color, 0.48)
		p.scale[3] = blendHex(p.background, color, 0.74)
		p.scale[4] = color
	}
	return p
}

func resolveCardPalettes(skin, accent string) (light, dark cardPalette) {
	resolved := resolveProfileSkin(skin)
	light = applyAccentToPalette(resolved.light, accent, false)
	dark = applyAccentToPalette(resolved.dark, accent, true)
	return light, dark
}
