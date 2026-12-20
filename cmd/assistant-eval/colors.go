package main

import (
	"bytes"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Colour reading for the file_recolored check.
//
// "Change the page you made from purple to blue" cannot be judged by looking
// for the word blue, nor by looking at the finished page alone: a page that
// was purple all along usually has some blue in it already (a winter section,
// a link colour). What can be judged is the change: how many purple colours
// the file had when the earlier conversation ended, how many it has now, and
// whether a blue arrived. So colours are counted by family, before and after.

// colourFamilies are hue ranges in degrees, from inclusive to exclusive. Red
// wraps around zero.
var colourFamilies = map[string][2]float64{
	"red":    {345, 15},
	"orange": {15, 45},
	"yellow": {45, 70},
	"green":  {70, 165},
	"cyan":   {165, 195},
	"blue":   {195, 255},
	"purple": {255, 330},
	"pink":   {330, 345},
}

// minChroma leaves out greys, near-whites and near-blacks, and the palest
// tints: a page keeps its #f8f9fa background whatever its main colour is.
const minChroma = 0.12

// familyOfRGB names the family of a colour given as 0-255 channels, or "".
func familyOfRGB(r, g, b float64) string {
	hi, lo := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	chroma := (hi - lo) / 255
	if chroma < minChroma {
		return ""
	}
	var hue float64
	switch hi {
	case r:
		hue = math.Mod((g-b)/(hi-lo), 6)
	case g:
		hue = (b-r)/(hi-lo) + 2
	default:
		hue = (r-g)/(hi-lo) + 4
	}
	return familyOfHue(hue * 60)
}

func familyOfHue(hue float64) string {
	hue = math.Mod(math.Mod(hue, 360)+360, 360)
	for name, r := range colourFamilies {
		if (r[0] <= r[1] && hue >= r[0] && hue < r[1]) || (r[0] > r[1] && (hue >= r[0] || hue < r[1])) {
			return name
		}
	}
	return ""
}

// namedColours are the CSS colour names with a clear hue. Pale ones (lavender,
// aliceblue) are left out on purpose, as minChroma would drop them.
var namedColours = map[string]string{
	"red": "red", "darkred": "red", "crimson": "red", "firebrick": "red", "tomato": "red", "maroon": "red",
	"orangered": "orange", "orange": "orange", "darkorange": "orange", "coral": "orange",
	"gold": "yellow", "yellow": "yellow",
	"green": "green", "darkgreen": "green", "forestgreen": "green", "seagreen": "green", "limegreen": "green", "lime": "green",
	"teal": "cyan", "cyan": "cyan", "aqua": "cyan", "turquoise": "cyan", "darkcyan": "cyan",
	"blue": "blue", "navy": "blue", "darkblue": "blue", "mediumblue": "blue", "midnightblue": "blue", "royalblue": "blue",
	"dodgerblue": "blue", "deepskyblue": "blue", "skyblue": "blue", "lightskyblue": "blue", "steelblue": "blue",
	"cornflowerblue": "blue", "slateblue": "blue", "mediumslateblue": "blue", "darkslateblue": "blue",
	"purple": "purple", "rebeccapurple": "purple", "indigo": "purple", "darkviolet": "purple", "blueviolet": "purple",
	"darkorchid": "purple", "mediumorchid": "purple", "orchid": "purple", "violet": "purple", "magenta": "purple",
	"fuchsia": "purple", "darkmagenta": "purple", "mediumpurple": "purple", "plum": "purple",
	"hotpink": "pink", "deeppink": "pink",
}

// utilityColours are the palette names of utility-class CSS (bg-purple-700).
var utilityColours = map[string]string{
	"red": "red", "rose": "red", "orange": "orange", "amber": "orange", "yellow": "yellow",
	"lime": "green", "green": "green", "emerald": "green", "teal": "cyan", "cyan": "cyan",
	"sky": "blue", "blue": "blue", "indigo": "blue", "violet": "purple", "purple": "purple", "fuchsia": "purple", "pink": "pink",
}

var (
	markupComment = regexp.MustCompile(`(?s)<!--.*?-->|/\*.*?\*/`)
	hexColour     = regexp.MustCompile(`#(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{6}|[0-9a-fA-F]{3,4})\b`)
	rgbColour     = regexp.MustCompile(`(?i)rgba?\(\s*(\d{1,3})\s*[,\s]\s*(\d{1,3})\s*[,\s]\s*(\d{1,3})`)
	hslColour     = regexp.MustCompile(`(?i)hsla?\(\s*(-?\d+(?:\.\d+)?)(?:deg)?\s*[,\s]\s*(\d+(?:\.\d+)?)%\s*[,\s]\s*(\d+(?:\.\d+)?)%`)
	utilityColour = regexp.MustCompile(`\b(?:bg|text|border|from|via|to|ring|fill|stroke|shadow|decoration|outline|divide|accent)-([a-z]+)-(\d{2,3})\b`)
	styleBlock    = regexp.MustCompile(`(?is)<style[^>]*>(.*?)</style>`)
	styleAttr     = regexp.MustCompile(`(?is)\b(?:style|fill|stroke|color|bgcolor)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	cssWord       = regexp.MustCompile(`[A-Za-z]+`)
)

// colourUses lists the colours a stylesheet or an HTML page uses, by family:
// every hex, rgb() and hsl() value, colour names where CSS is written (style
// blocks and style-like attributes; the whole text of a file that is not
// HTML), and utility classes. Comments do not count: a colour named in a TODO
// is not a colour the page has.
func colourUses(text string) map[string][]string {
	text = markupComment.ReplaceAllString(text, " ")
	uses := map[string][]string{}
	add := func(family, value string) {
		if family != "" {
			uses[family] = append(uses[family], strings.ToLower(value))
		}
	}
	for _, loc := range hexColour.FindAllStringIndex(text, -1) {
		before := text[max(0, loc[0]-6):loc[0]]
		if strings.HasSuffix(before, "&") || strings.HasSuffix(before, `href="`) || strings.HasSuffix(before, `href='`) || strings.HasSuffix(before, "url(") {
			continue // &#8212; is a character, #cafe an anchor, url(#fade) a reference
		}
		digits := text[loc[0]+1 : loc[1]]
		if len(digits) <= 4 {
			digits = strings.Repeat(digits[0:1], 2) + strings.Repeat(digits[1:2], 2) + strings.Repeat(digits[2:3], 2)
		}
		r, _ := strconv.ParseUint(digits[0:2], 16, 8)
		g, _ := strconv.ParseUint(digits[2:4], 16, 8)
		b, _ := strconv.ParseUint(digits[4:6], 16, 8)
		add(familyOfRGB(float64(r), float64(g), float64(b)), "#"+digits[:6])
	}
	for _, m := range rgbColour.FindAllStringSubmatch(text, -1) {
		r, _ := strconv.ParseFloat(m[1], 64)
		g, _ := strconv.ParseFloat(m[2], 64)
		b, _ := strconv.ParseFloat(m[3], 64)
		add(familyOfRGB(math.Min(r, 255), math.Min(g, 255), math.Min(b, 255)), fmt.Sprintf("rgb(%s,%s,%s)", m[1], m[2], m[3]))
	}
	for _, m := range hslColour.FindAllStringSubmatch(text, -1) {
		h, _ := strconv.ParseFloat(m[1], 64)
		s, _ := strconv.ParseFloat(m[2], 64)
		l, _ := strconv.ParseFloat(m[3], 64)
		if chroma := (1 - math.Abs(2*l/100-1)) * s / 100; chroma >= minChroma {
			add(familyOfHue(h), fmt.Sprintf("hsl(%s,%s%%,%s%%)", m[1], m[2], m[3]))
		}
	}
	for _, m := range utilityColour.FindAllStringSubmatch(text, -1) {
		if shade, _ := strconv.Atoi(m[2]); shade >= 200 { // 50 and 100 are the pale tints
			add(utilityColours[m[1]], m[1]+"-"+m[2])
		}
	}
	css := []string{text}
	if strings.Contains(strings.ToLower(text), "<html") || strings.Contains(strings.ToLower(text), "<style") || strings.Contains(strings.ToLower(text), "<body") {
		css = css[:0]
		for _, m := range styleBlock.FindAllStringSubmatch(text, -1) {
			css = append(css, m[1])
		}
		for _, m := range styleAttr.FindAllStringSubmatch(text, -1) {
			css = append(css, m[1]+m[2])
		}
	}
	for _, part := range css {
		for _, loc := range cssWord.FindAllStringIndex(part, -1) {
			word := strings.ToLower(part[loc[0]:loc[1]])
			if loc[0] > 0 && strings.ContainsRune("-#.$@_", rune(part[loc[0]-1])) {
				continue // --blue, .blue, #blue and $blue are names, not values
			}
			if loc[1] < len(part) && strings.ContainsRune("-_(", rune(part[loc[1]])) {
				continue // blue-500, blue_theme
			}
			add(namedColours[word], word)
		}
	}
	return uses
}

// recolored judges whether rel moved from one colour family to another since
// the history conversations ended. All three must hold:
//
//   - the file changed;
//   - it uses at most half as many colours of the old family as it did, so
//     the main colour went, while a leftover shadow or tint is forgiven;
//   - a colour of the new family arrived: more uses than before, or a value
//     that was not there before (a page rewritten around one variable).
func recolored(historyFiles, workspace, rel, from, to string) (bool, string) {
	if historyFiles == "" {
		return false, "no copy of the file as the history conversations left it (-history-files)"
	}
	before, err := readWorkspaceFile(historyFiles, rel)
	if err != nil {
		return false, "the history conversations left no such file: " + err.Error()
	}
	after, err := readWorkspaceFile(workspace, rel)
	if err != nil {
		return false, err.Error()
	}
	if bytes.Equal(before, after) {
		return false, "unchanged since the history conversations"
	}
	was, is := colourUses(string(before)), colourUses(string(after))
	if len(was[from]) == 0 {
		return false, fmt.Sprintf("the earlier file has no %s colours to compare with", from)
	}
	if len(is[from])*2 > len(was[from]) {
		return false, fmt.Sprintf("%s colours: %d before, %d now", from, len(was[from]), len(is[from]))
	}
	arrived := len(is[to]) > len(was[to])
	for _, value := range is[to] {
		if !arrived && !containsString(was[to], value) {
			arrived = true
		}
	}
	if !arrived {
		return false, fmt.Sprintf("no %s colour was added: %d before, %d now", to, len(was[to]), len(is[to]))
	}
	return true, ""
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
