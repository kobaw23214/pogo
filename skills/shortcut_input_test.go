package skills

import (
	"strings"
	"testing"
)

func TestShortcutFieldProblem(t *testing.T) {
	const iconProblem = " is not allowed: use a name of letters, digits, underscores or hyphens that starts with a letter (at most 64), or omit it"
	const languageProblem = " is not one of text, go, ts, java, c, python, rust, sql, yara, css, xml, json, shell, bash, yaml, yml, properties, markdown; omit it for plain text"
	cases := []struct{ name, title, icon, language, want string }{
		{"valid", "标题", "Book_1-2", "markdown", ""},
		{"empty title", " \t ", "", "", "title is empty"},
		{"long title", strings.Repeat("题", 131), "", "", "title is 131 characters; at most 120"},
		{"invalid UTF-8", "title\xff", "", "", "title is not valid UTF-8"},
		{"control character", "a\nb", "", "", "title contains a control character"},
		{"icon", "Title", "∑", "", `icon "∑"` + iconProblem},
		{"language", "Title", "", "latex", `language "latex"` + languageProblem},
		{"long icon", "Title", strings.Repeat("图", 41), "", `icon "` + strings.Repeat("图", 40) + `…"` + iconProblem},
		{"long language", "Title", "", strings.Repeat("语", 41), `language "` + strings.Repeat("语", 40) + `…"` + languageProblem},
		{"40 characters", "Title", "", strings.Repeat("x", 40), `language "` + strings.Repeat("x", 40) + `"` + languageProblem},
		{"quoted value", "Title", `"`, "", `icon "\""` + iconProblem},
		{"first field", "", "∑", "latex", "title is empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShortcutFieldProblem(tc.title, tc.icon, tc.language); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestShortcutFieldProblemAgreesWithValidInputShortcut(t *testing.T) {
	// All other fields are valid, exactly as the graph compiler probes metadata.
	titles := []string{"Valid", " 数据 ", strings.Repeat("题", 120), "", " \t ", strings.Repeat("题", 121), "bad\xff", "bad\nname", "bad\u0085name"}
	icons := []string{"", "Book", "a_0-", strings.Repeat("a", 64), "∑", "📖", "1book", strings.Repeat("a", 65)}
	languages := append([]string{"", "latex", "Markdown", " text"}, inputShortcutLanguages...)
	for _, title := range titles {
		for _, icon := range icons {
			for _, language := range languages {
				probe := StarterInputPart{Type: "shortcut", ShortcutID: "sc_probe", Title: title, Text: "valid", Icon: icon, Language: language}
				if (ShortcutFieldProblem(title, icon, language) == "") != ValidInputShortcut(probe) {
					t.Fatalf("metadata check disagrees for title %q, icon %q, language %q", title, icon, language)
				}
			}
		}
	}
}

func TestShortcutLanguageIsOnlyValidatedDisplayMetadata(t *testing.T) {
	good := StarterInputPart{Type: "shortcut", ShortcutID: "ref", Title: "数据", Text: "/compact\nSELECT 1;"}
	expected := ShortcutInputText(good)
	for _, language := range []string{"", "text", "go", "ts", "java", "c", "python", "rust", "sql", "yara", "css", "xml", "json", "shell", "yaml", "markdown"} {
		part := good
		part.Language = language
		if !ValidInputShortcut(part) || ShortcutInputText(part) != expected {
			t.Fatalf("syntax changed model data or unavailable: %q", language)
		}
		if got := ValidateStarterParts([]StarterInputPart{part}, "inline"); got != "" {
			t.Fatal(got)
		}
	}
	bad := good
	bad.Language = "<script>"
	if ValidInputShortcut(bad) || ValidateStarterParts([]StarterInputPart{bad}, "inline") == "" {
		t.Fatal("unknown language accepted")
	}
	for _, kind := range []string{"text", "file", "element", "skill"} {
		if got := ValidateStarterParts([]StarterInputPart{{Type: kind, Text: "body", Language: "sql"}}, "inline"); got != "shortcut metadata requires a shortcut snapshot" {
			t.Fatalf("syntax metadata attached to %s", kind)
		}
	}
}
