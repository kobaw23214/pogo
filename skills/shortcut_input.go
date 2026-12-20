package skills

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxInputShortcutTextBytes = 64 << 10

var inputShortcutID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`)
var inputShortcutIcon = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
var inputShortcutLanguages = []string{"text", "go", "ts", "java", "c", "python", "rust", "sql", "yara", "css", "xml", "json", "shell", "bash", "yaml", "yml", "properties", "markdown"}

// ValidShortcutLanguage accepts exactly the existing UI syntax scanners. Empty
// is the backwards-compatible plain-text default. No language changes model text.
func ValidShortcutLanguage(value string) bool {
	if value == "" {
		return true
	}
	for _, language := range inputShortcutLanguages {
		if value == language {
			return true
		}
	}
	return false
}

// ShortcutFieldProblem explains the first invalid display metadata field.
// ValidInputShortcut remains the validator for the complete input snapshot.
func ShortcutFieldProblem(title, icon, language string) string {
	if strings.TrimSpace(title) == "" {
		return "title is empty"
	}
	if count := utf8.RuneCountInString(title); count > 120 {
		return fmt.Sprintf("title is %d characters; at most 120", count)
	}
	if !utf8.ValidString(title) {
		return "title is not valid UTF-8"
	}
	for _, r := range title {
		if unicode.IsControl(r) {
			return "title contains a control character"
		}
	}
	short := func(value string) string {
		runes := []rune(value)
		if len(runes) > 40 {
			return string(runes[:40]) + "…"
		}
		return value
	}
	if icon != "" && !inputShortcutIcon.MatchString(icon) {
		return fmt.Sprintf("icon %q is not allowed: use a name of letters, digits, underscores or hyphens that starts with a letter (at most 64), or omit it", short(icon))
	}
	if !ValidShortcutLanguage(language) {
		return fmt.Sprintf("language %q is not one of %s; omit it for plain text", short(language), strings.Join(inputShortcutLanguages, ", "))
	}
	return ""
}

// ValidInputShortcut validates only user data, not any executable reference.
// Newlines and tabs in the body are meaningful (for example connection data).
func ValidInputShortcut(part StarterInputPart) bool {
	if part.Type != "shortcut" || !inputShortcutID.MatchString(part.ShortcutID) ||
		part.Path != "" || part.Name != "" || part.Server != "" || part.PluginID != "" || part.AsFile || part.Favicon != "" ||
		!utf8.ValidString(part.Title) || strings.TrimSpace(part.Title) == "" || utf8.RuneCountInString(part.Title) > 120 ||
		!utf8.ValidString(part.Text) || (part.Parts == nil && strings.TrimSpace(part.Text) == "") || (part.Parts == nil && len(part.Text) > MaxInputShortcutTextBytes) ||
		part.Office != nil ||
		part.Icon != "" && !inputShortcutIcon.MatchString(part.Icon) || !ValidShortcutLanguage(part.Language) {
		return false
	}
	for _, r := range part.Title {
		if unicode.IsControl(r) {
			return false
		}
	}
	for _, r := range part.Text {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

// ShortcutInputText stays ordinary user text. In particular a body beginning
// /compact or /skill: cannot become a host command just by being referenced.
func ShortcutInputText(part StarterInputPart) string {
	if part.Parts != nil {
		return "[资料：" + part.Title + "]\n"
	}
	return "[资料：" + part.Title + "]\n" + part.Text
}
