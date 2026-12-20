package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestColourFamilies(t *testing.T) {
	for hex, want := range map[string]string{
		"#660874": "purple", // Tsinghua purple
		"#8e44ad": "purple",
		"#5e35b1": "purple",
		"#1e88e5": "blue",
		"#0d47a1": "blue",
		"#3f51b5": "blue", // indigo reads as blue
		"#d4af37": "yellow",
		"#c0392b": "red",
		"#2e7d32": "green",
		"#f8f9fa": "", // a near-white with a blue cast is not a blue
		"#ede7f6": "", // nor is the palest lavender a purple
		"#333":    "",
		"#fff":    "",
	} {
		uses := colourUses("a { color: " + hex + "; }")
		got := ""
		for family := range uses {
			got = family
		}
		if got != want || len(uses) > 1 {
			t.Errorf("%s = %v, want %q", hex, uses, want)
		}
	}
	// The ranges tile the circle: every hue belongs to exactly one family.
	for hue := 0.0; hue < 360; hue += 0.5 {
		n := 0
		for _, r := range colourFamilies {
			if (r[0] <= r[1] && hue >= r[0] && hue < r[1]) || (r[0] > r[1] && (hue >= r[0] || hue < r[1])) {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("hue %.1f belongs to %d families", hue, n)
		}
	}
}

func TestColourUsesReadsEveryNotationAndNothingElse(t *testing.T) {
	page := `<!doctype html><html><head><style>
	  :root { --main: #660874; --main-dark: rgb(74, 6, 84); --tint: hsl(292, 60%, 40%); }
	  /* TODO: change to blue #1e88e5 */
	  .winter { background: skyblue; color: #333; }
	  .blue-note, #blue { border: 1px solid rgba(102 8 116 / 0.3); }
	</style></head>
	<body class="bg-purple-700 text-purple-50 hover:bg-violet-600">
	  <!-- make this blue: #0d47a1 -->
	  <a href="#cafe">the purple gate &#8212; and the blue sky</a>
	  <p style="color: purple">x</p>
	  <svg><rect fill="url(#fade)"/><circle fill='royalblue'/></svg>
	</body></html>`
	uses := colourUses(page)
	// hex, rgb(), hsl(), rgba() with spaces, the utility classes 700 and 600, the style attribute.
	if got := len(uses["purple"]); got != 7 {
		t.Errorf("purple uses = %d %v, want 7", got, uses["purple"])
	}
	// skyblue in the style block and royalblue in a fill; not the comments, the
	// class and id names, the anchor, the entity or the words in the text.
	if got := strings.Join(uses["blue"], " "); got != "skyblue royalblue" {
		t.Errorf("blue uses = %q", got)
	}
	if len(uses) != 2 {
		t.Errorf("families = %v", uses)
	}
	if got := colourUses(".a{color:blue}\n.b{color: PURPLE !important}"); len(got["blue"]) != 1 || len(got["purple"]) != 1 {
		t.Errorf("a stylesheet's colour names = %v", got)
	}
}

func TestRecolored(t *testing.T) {
	purple := `<html><head><style>
	  :root { --main: #660874; --light: #8e44ad; }
	  header { background: var(--main); box-shadow: 0 2px 8px rgba(102, 8, 116, 0.3); }
	  .winter { background: #bbdefb; color: #0d47a1; }
	</style></head><body><h1>清华大学</h1></body></html>`
	cases := []struct {
		name  string
		after string
		want  bool
	}{
		{"untouched", purple, false},
		{"the request pasted in as a comment", purple + "\n<!-- 把之前做的清华大学网页的主色从紫色改成蓝色 #1e88e5 -->", false},
		{"a blue rule added, the purple left", strings.Replace(purple, "</style>", ".todo { color: blue; }</style>", 1), false},
		{"only one of three purples changed", strings.Replace(purple, "#8e44ad", "#42a5f5", 1), false},
		{"recoloured, a faint purple shadow left", strings.NewReplacer("#660874", "#1565c0", "#8e44ad", "#42a5f5").Replace(purple), true},
		{"recoloured to green instead", strings.NewReplacer("#660874", "#2e7d32", "#8e44ad", "#66bb6a", "rgba(102, 8, 116", "rgba(46, 125, 50").Replace(purple), false},
		// A rewrite around one variable has fewer blues than the old page had,
		// but one of them is new.
		{"rewritten around one variable", `<html><head><style>:root{--main:#1565c0} header{background:var(--main)} .winter{color:#0d47a1}</style></head><body></body></html>`, true},
		{"rewritten with the old blues only", `<html><head><style>header{background:#0d47a1} .winter{background:#bbdefb}</style></head><body></body></html>`, false},
	}
	for _, tc := range cases {
		was, now := t.TempDir(), t.TempDir()
		for dir, body := range map[string]string{was: purple, now: tc.after} {
			if err := os.MkdirAll(filepath.Join(dir, "site"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "site", "page.html"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got, why := recolored(was, now, "site/page.html", "purple", "blue"); got != tc.want {
			t.Errorf("%s: %v (%s), want %v", tc.name, got, why, tc.want)
		}
	}
	now := t.TempDir()
	if ok, why := recolored("", now, "site/page.html", "purple", "blue"); ok || !strings.Contains(why, "history") {
		t.Errorf("without the earlier copy there is nothing to compare with: %v %s", ok, why)
	}
	if ok, _ := recolored(t.TempDir(), now, "site/page.html", "purple", "blue"); ok {
		t.Error("a file the history conversations never made cannot have been recoloured")
	}
}
