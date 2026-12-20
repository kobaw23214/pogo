package webunit

import (
	"context"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// Keep recognizable compiler locations without exposing an absolute build,
// Docker or host path. Relative locations from the source tree stay intact.
var (
	previewCompilerPath   = regexp.MustCompile(`(?im)(^|[[:space:]"'(=,:\[])(?:[a-z]:)?[/\\](?:[^[:space:]"'<>()\[\]:/\\]+[/\\])*([\pL\pN_.-]+\.(?:go|java|kt|py|tsx?|jsx?|mjs|cjs|vue|json|xml|c|h|cc|cpp|rs))(:[0-9]+(?::[0-9]+)?|:\[[0-9]+,[0-9]+\]|["'], line [0-9]+)`)
	previewAbsolutePath   = regexp.MustCompile(`(?:^|[^\pL\pN_.-])(?:[a-zA-Z]:[/\\]|[/\\])|(?:^|[/\\])\.\.[/\\]|\.\.[/\\]`)
	previewTerminalEscape = regexp.MustCompile("\\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\\x07\\x1b]*(?:\\x07|\\x1b\\\\))")
)

func previewFailureText(result previewBuildResult) string {
	if result.run.Excerpt != "" {
		return result.run.Excerpt
	}
	e := asError(result.err)
	if e.Code == CodeManifestInvalid {
		if issues, ok := e.Details["problems"].([]Problem); ok {
			lines := make([]string, 0, min(4, len(issues)))
			for _, p := range issues[:min(4, len(issues))] {
				lines = append(lines, ManifestFile+": "+p.Message)
			}
			return strings.Join(lines, "\n")
		}
	}
	return ""
}

func (h *Host) previewExcerpt(ctx context.Context, unit, raw string) string {
	if raw == "" || len(raw) > 16<<10 || !utf8.ValidString(raw) {
		return ""
	}
	var owner string
	if h.db.QueryRowContext(ctx, "SELECT owner FROM units WHERE id=?", unit).Scan(&owner) != nil {
		return ""
	}
	// A copy owned by an editor still belongs to the source service for
	// redaction. A lost key means we cannot safely share any output.
	secrets, err := h.values(ctx, owner, unit, nil)
	if err != nil {
		return ""
	}
	values := make([]string, 0, len(secrets))
	for _, v := range secrets {
		values = append(values, v)
	}
	raw = webservice.RedactLogSecrets(raw, values)
	raw = previewTerminalEscape.ReplaceAllString(raw, "")
	raw = strings.Map(func(r rune) rune {
		switch r {
		case '\n':
			return r
		case '\t':
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, raw)
	raw = previewCompilerPath.ReplaceAllString(raw, "${1}${2}${3}")
	raw = webservice.RedactLogSecrets(raw, values)
	var lines []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		// The runner may return the tail of an oversized, incomplete log
		// line. Skip such lines; never cut through an unseen secret or path.
		if line == "" || len(line) > 250 || previewAbsolutePath.MatchString(line) {
			continue
		}
		lines = append(lines, line)
		if len(lines) == 4 {
			break
		}
	}
	return strings.Join(lines, "\n")
}
