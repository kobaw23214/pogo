package information

import (
	"io"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const excerptReadBytes = 4096
const excerptRunes = 120

// markdownLead is one Markdown block mark at the start of a line.
var markdownLead = regexp.MustCompile(`^(?:#{1,6}|>|[-*+]|\d{1,3}[.)])\s+`)

// HTTP requests reopen the store. Keep even empty results across those handles,
// keyed by content within the trusted namespace and guarded by its shared mu.
var fileExcerpts sync.Map

type excerptKey struct{ root, scope, sha string }

func firstLineExcerpt(content string) string {
	for _, line := range strings.FieldsFunc(content, func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = strings.Join(strings.Fields(line), " ")
		// The text, not its Markdown: a heading's #, a quote's >, a list's
		// bullet or number would otherwise be the first thing a row says.
		line = strings.TrimSpace(markdownLead.ReplaceAllString(line, ""))
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > excerptRunes {
			runes = runes[:excerptRunes]
		}
		return string(runes)
	}
	return ""
}

func excerptTextAsset(a Asset) bool {
	mimeType, _, _ := strings.Cut(strings.ToLower(a.Mime), ";")
	mimeType = strings.TrimSpace(mimeType)
	if strings.HasPrefix(mimeType, "image/") || mimeType == "application/pdf" || strings.Contains(mimeType, "officedocument") || strings.Contains(mimeType, "msword") || strings.Contains(mimeType, "ms-excel") || strings.Contains(mimeType, "ms-powerpoint") {
		return false
	}
	ext := strings.ToLower(path.Ext(a.Name))
	switch ext {
	case ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".pdf":
		return false
	case ".md", ".markdown", ".txt", ".csv", ".tsv", ".json", ".yaml", ".yml", ".log", ".xml", ".html", ".css", ".js", ".ts", ".go", ".py", ".sh":
		return true
	}
	return strings.HasPrefix(mimeType, "text/")
}

func (s *Store) fileExcerpt(r *os.Root, a Asset) string {
	if !excerptTextAsset(a) {
		return ""
	}
	key := excerptKey{s.root, s.scope, a.SHA256}
	if cached, ok := fileExcerpts.Load(key); ok {
		return cached.(string)
	}
	value := readFileExcerpt(r, a)
	fileExcerpts.Store(key, value)
	return value
}

func readFileExcerpt(r *os.Root, a Asset) string {
	// Assets are immutable and content-addressed. Do not use assetRead here:
	// its full-file integrity hash would defeat the bounded list preview read.
	f, err := regular(r, "assets/"+a.SHA256+"/data", MaxAssetBytes)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, excerptReadBytes))
	if err != nil {
		return ""
	}
	// Only an incomplete rune at the read limit may be dropped. An invalid
	// byte anywhere else (including an incomplete rune at EOF) rejects it.
	if len(data) == excerptReadBytes && a.Size > excerptReadBytes {
		start := len(data) - 1
		for start > 0 && !utf8.RuneStart(data[start]) {
			start--
		}
		if !utf8.FullRune(data[start:]) {
			data = data[:start]
		}
	}
	if !utf8.Valid(data) {
		return ""
	}
	for _, ch := range string(data) {
		if unicode.IsControl(ch) && !unicode.IsSpace(ch) {
			return ""
		}
	}
	return firstLineExcerpt(string(data))
}
