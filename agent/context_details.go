package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// ContextDetail is held beside a breakdown, rather than sent with every
// /context response. An id only addresses a member of this snapshot. Path is
// provenance, never permission for the endpoint to read an arbitrary file.
type ContextDetail struct {
	Title       string `json:"title"`
	Kind        string `json:"kind"`
	Content     string `json:"content"`
	Path        string `json:"path,omitempty"`
	Description string `json:"description,omitempty"`
}

func (b *ContextBreakdown) addDetail(it *ContextItem, detail ContextDetail, identity string) {
	if b.Details == nil {
		b.Details = map[string]ContextDetail{}
	}
	sum := sha256.Sum256([]byte(detail.Kind + "\x00" + identity + "\x00" + detail.Content))
	it.DetailID = hex.EncodeToString(sum[:16])
	b.Details[it.DetailID] = detail
}

func contextSchemas(schemas []llm.ToolSchema) string {
	if len(schemas) == 0 {
		return ""
	}
	wire, err := llm.ToolsWireJSON(schemas)
	if err != nil {
		return ""
	}
	var formatted bytes.Buffer
	if json.Indent(&formatted, wire, "", "  ") == nil {
		return formatted.String()
	}
	return string(wire)
}

func contextDeclarationDetail(declared, deferred []llm.ToolSchema) string {
	var sections []string
	if len(declared) > 0 {
		sections = append(sections, "Declared in this request:\n"+contextSchemas(declared))
	}
	if len(deferred) > 0 {
		sections = append(sections, "Available on demand; not declared in this request:\n"+contextSchemas(deferred))
	}
	return strings.Join(sections, "\n\n")
}

type contextBody struct {
	ContextItem
	Content string
}

var (
	contextXMLAttribute = regexp.MustCompile(`([a-zA-Z_-]+)="([^"]*)"`)
	contextSkillEntry   = regexp.MustCompile(`(?s)<skill>\s*<name>[^<]*</name>.*?</skill>`)
	contextSkillName    = regexp.MustCompile(`<name>([^<]*)</name>`)
	contextSkillDesc    = regexp.MustCompile(`<description>([^<]*)</description>`)
	contextSkillPath    = regexp.MustCompile(`<location>([^<]*)</location>`)
	contextLegacySkill  = regexp.MustCompile(`<skill\s+name="[^"]*"[^>]*/>`)
	contextIndex        = regexp.MustCompile(`<index\s+[^>]*>`)
	contextTruncated    = regexp.MustCompile(`<truncated\s+[^>]*>`)
)

func contextAttrs(tag string) map[string]string {
	out := map[string]string{}
	for _, match := range contextXMLAttribute.FindAllStringSubmatch(tag, -1) {
		out[match[1]] = html.UnescapeString(match[2])
	}
	return out
}

func contextXMLText(pattern *regexp.Regexp, text string) string {
	if match := pattern.FindStringSubmatch(text); match != nil {
		return html.UnescapeString(match[1])
	}
	return ""
}

// Catalog entries are part of the request even before any body is read.
// Their detail may be previewed by the host against its own Skill membership;
// this package never reads a current file while describing a prompt snapshot.
func contextSkillCatalog(text string) []contextBody {
	var out []contextBody
	for _, entry := range contextSkillEntry.FindAllString(text, -1) {
		out = append(out, contextBody{ContextItem: ContextItem{
			Name:        contextXMLText(contextSkillName, entry),
			Description: contextXMLText(contextSkillDesc, entry),
			Path:        contextXMLText(contextSkillPath, entry),
			Tokens:      int64(len(entry) / llm.BytesPerToken),
		}, Content: entry})
	}
	for _, entry := range contextLegacySkill.FindAllString(text, -1) {
		attrs := contextAttrs(entry)
		out = append(out, contextBody{ContextItem: ContextItem{
			Name: attrs["name"], Description: attrs["description"], Path: attrs["location"],
			Tokens: int64(len(entry) / llm.BytesPerToken),
		}, Content: entry})
	}
	return out
}

func contextMemoryCounts(text string, listed int) (total, omitted, preferences int) {
	attrs := contextAttrs(contextIndex.FindString(text))
	total, _ = strconv.Atoi(attrs["total"])
	preferences, _ = strconv.Atoi(attrs["preferences"])
	omitted, _ = strconv.Atoi(contextAttrs(contextTruncated.FindString(text))["omitted"])
	if total < listed+omitted {
		total = listed + omitted
	}
	return max(0, total), max(0, omitted), max(0, preferences)
}

type contextMemoryRoot struct{ path, scope string }

func contextMemoryRoots(text string) []contextMemoryRoot {
	var out []contextMemoryRoot
	for _, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, "<directory ") {
			continue
		}
		attrs := contextAttrs(line)
		if filepath.IsAbs(attrs["path"]) {
			out = append(out, contextMemoryRoot{filepath.Clean(attrs["path"]), attrs["scope"]})
		}
	}
	return out
}

func contextAbsolutePath(cwd, path string) string {
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		if cwd == "" {
			return ""
		}
		path = filepath.Join(cwd, path)
	}
	return filepath.Clean(path)
}

// memoryReadPath does not require a note to still be in today's index: a
// deleted or newly written note can remain in this prompt's read results.
// Only an ordinary managed note directly inside a trusted root qualifies.
func memoryReadPath(roots []contextMemoryRoot, cwd, path string) (string, string) {
	absolute := contextAbsolutePath(cwd, path)
	if !memory.ValidNoteName(filepath.Base(absolute)) {
		return "", ""
	}
	for _, root := range roots {
		if filepath.Dir(absolute) == root.path {
			return absolute, root.scope
		}
	}
	return "", ""
}

type contextReadCall struct {
	name, skill string
	paths       []string
	partial     bool
}

func contextReadArguments(block llm.Block) contextReadCall {
	var args struct {
		Path   string   `json:"path"`
		Paths  []string `json:"paths"`
		Skill  string   `json:"skill"`
		Offset int      `json:"offset"`
		Limit  int      `json:"limit"`
	}
	if block.InputInvalid || json.Unmarshal(block.Input, &args) != nil {
		return contextReadCall{}
	}
	call := contextReadCall{name: block.Name, skill: args.Skill, partial: args.Offset > 1 || args.Limit > 0}
	if args.Path != "" {
		call.paths = []string{args.Path}
	} else {
		// Read.targets drops exact duplicates before deciding whether its
		// result is a single-file ReadDetails or a ReadManyDetails value.
		seen := map[string]bool{}
		for _, path := range args.Paths {
			if !seen[path] {
				seen[path] = true
				call.paths = append(call.paths, path)
			}
		}
	}
	return call
}

type contextReadPiece struct {
	path, text string
	partial    bool
}

// retainedResultSegments returns byte ranges in the original uncited result
// that actually survive in its request view. UI offsets continue to refer to
// the original, so they must not be applied to a cached JSON envelope.
func retainedResultSegments(original, current llm.Block) [][2]int {
	_, originalText := toolCitationPrefix(original)
	_, currentText := toolCitationPrefix(current)
	if originalText == currentText {
		if originalText == "" {
			return nil
		}
		// Native read pages retain ReadDetails and bypass first-stage
		// preview storage. A stored result of another tool may already be a
		// preview before this view was installed. Without body provenance do
		// not charge that envelope's recovery metadata as loaded instructions.
		if original.ResultID != "" {
			var details tools.ReadDetails
			var envelope struct {
				PreviewOnly bool `json:"preview_only"`
			}
			if (json.Unmarshal(original.Details, &details) != nil || details.Path == "") && json.Unmarshal([]byte(originalText), &envelope) == nil && envelope.PreviewOnly {
				return nil
			}
		}
		return [][2]int{{0, len(originalText)}}
	}
	var envelope struct {
		PreviewOnly bool `json:"preview_only"`
		TextPreview struct {
			Text string `json:"text"`
			Head string `json:"head"`
			Tail string `json:"tail"`
		} `json:"text_preview"`
	}
	// A changed request view is host-produced. The unchanged original is never
	// parsed as an envelope, even if a note happens to contain this JSON shape.
	if json.Unmarshal([]byte(currentText), &envelope) != nil || !envelope.PreviewOnly {
		return nil
	}
	if text := envelope.TextPreview.Text; text != "" && text == originalText {
		return [][2]int{{0, len(originalText)}}
	}
	var spans [][2]int
	if head := envelope.TextPreview.Head; head != "" && strings.HasPrefix(originalText, head) {
		spans = append(spans, [2]int{0, len(head)})
	}
	if tail := envelope.TextPreview.Tail; tail != "" && strings.HasSuffix(originalText, tail) {
		start := len(originalText) - len(tail)
		if len(spans) > 0 {
			start = max(start, spans[0][1])
		}
		if start < len(originalText) {
			spans = append(spans, [2]int{start, len(originalText)})
		}
	}
	return spans
}

func (a *Agent) contextReadPieces(position toolResultPosition, current llm.Block, call contextReadCall) []contextReadPiece {
	if current.IsError || current.Text == "" || a.cleared[current.ToolUseID] || position.message >= len(a.messages) || position.block >= len(a.messages[position.message].Content) {
		return nil
	}
	original := a.messages[position.message].Content[position.block]
	if original.Type != llm.BlockToolResult || original.ToolUseID != current.ToolUseID || original.IsError {
		return nil
	}
	spans := retainedResultSegments(original, current)
	if len(spans) == 0 {
		return nil
	}
	_, body := toolCitationPrefix(original)
	var out []contextReadPiece
	appendBody := func(path string, start, end int, limited bool) {
		if start < 0 || end <= start || end > len(body) {
			return
		}
		for _, span := range spans {
			first, last := max(start, span[0]), min(end, span[1])
			if last <= first || strings.TrimSpace(body[first:last]) == "" {
				continue
			}
			out = append(out, contextReadPiece{path: path, text: body[first:last], partial: limited || first > start || last < end})
		}
	}
	if call.name != "read" || len(call.paths) == 1 {
		path := ""
		if len(call.paths) == 1 {
			path = call.paths[0]
		}
		partial := call.partial
		var details tools.ReadDetails
		if call.name == "read" && json.Unmarshal(original.Details, &details) == nil && details.Path != "" {
			partial = details.Truncated || details.FirstLine > 1 || details.Offset > 1 || details.ShownLines < details.TotalLines
		}
		appendBody(path, 0, len(body), partial)
		return out
	}
	var details tools.ReadManyDetails
	if json.Unmarshal(original.Details, &details) != nil {
		return nil
	}
	for _, file := range details.Files {
		if file.Error != "" || file.BodyLength <= 0 {
			continue
		}
		// Match host details to a requested target before attributing its body.
		for _, path := range call.paths {
			if contextAbsolutePath(a.cwd, path) == contextAbsolutePath(a.cwd, file.Path) {
				appendBody(file.Path, file.BodyOffset, file.BodyOffset+file.BodyLength, file.Truncated || file.ShownLines < file.TotalLines)
				break
			}
		}
	}
	return out
}

func (a *Agent) contextMemoryBodies(view []llm.Message, listing string) []contextBody {
	roots := contextMemoryRoots(listing)
	for _, root := range a.memoryRoots {
		if filepath.IsAbs(root) {
			// A root is sufficient to attribute a read. While the index is
			// paused, no scope label is available and none should be guessed.
			roots = append(roots, contextMemoryRoot{filepath.Clean(root), ""})
		}
	}
	var out []contextBody
	byPath := map[string]int{}
	reads := map[string]contextReadCall{}
	for i, message := range view {
		for j, block := range message.Content {
			if block.Type == llm.BlockToolUse && block.Name == "read" {
				reads[block.ID] = contextReadArguments(block)
				continue
			}
			call, ok := reads[block.ToolUseID]
			if block.Type != llm.BlockToolResult || !ok {
				continue
			}
			for _, piece := range a.contextReadPieces(toolResultPosition{i, j}, block, call) {
				path, scope := memoryReadPath(roots, a.cwd, piece.path)
				if path == "" {
					continue
				}
				if a.registry != nil {
					if _, skill := a.registry.SkillDocumentAt(path); skill {
						continue // one retained body belongs to one category
					}
				}
				index, ok := byPath[path]
				if !ok {
					index = len(out)
					byPath[path] = index
					out = append(out, contextBody{ContextItem: ContextItem{Name: filepath.Base(path), Path: path, Scope: scope, Status: "retained"}})
				}
				it := &out[index]
				if it.Content != "" {
					it.Content += "\n\n"
				}
				it.Content += piece.text
				it.Tokens += int64(len(piece.text) / llm.BytesPerToken)
				it.Count++
				if piece.partial {
					it.Status = "partial"
				}
			}
		}
	}
	return out
}

// contextSkillBodies recognizes both authored skill_read and ordinary read
// of the catalog's exact SKILL.md. Only the surviving request view is counted.
func (a *Agent) contextSkillBodies(view []llm.Message) []contextBody {
	var out []contextBody
	byName := map[string]int{}
	add := func(name, path, text string, partial bool) {
		if name == "" || strings.TrimSpace(text) == "" {
			return
		}
		i, ok := byName[name]
		if !ok {
			i = len(out)
			byName[name] = i
			out = append(out, contextBody{ContextItem: ContextItem{Name: name, Path: path, Status: "loaded"}})
		}
		if out[i].Content != "" {
			out[i].Content += "\n\n"
		}
		out[i].Content += text
		out[i].Tokens += int64(len(text) / llm.BytesPerToken)
		out[i].Count++
		if partial {
			out[i].Status = "partial"
		}
	}
	reads := map[string]contextReadCall{}
	for i, message := range view {
		for j, block := range message.Content {
			switch block.Type {
			case llm.BlockToolUse:
				if block.Name == tools.SkillReadName || block.Name == "read" {
					reads[block.ID] = contextReadArguments(block)
				}
			case llm.BlockToolResult:
				call, ok := reads[block.ToolUseID]
				if !ok {
					continue
				}
				for _, piece := range a.contextReadPieces(toolResultPosition{i, j}, block, call) {
					if call.name == tools.SkillReadName {
						add(call.skill, piece.path, piece.text, piece.partial)
						continue
					}
					if a.registry == nil {
						continue
					}
					// Registry membership, not a filename heuristic, proves this read
					// loaded a Skill. This also handles captured private locations.
					if doc, ok := a.registry.SkillDocumentAt(contextAbsolutePath(a.cwd, piece.path)); ok {
						add(doc.Name, doc.Path, piece.text, piece.partial)
					}
				}
			case llm.BlockText:
				if message.Role != llm.RoleUser {
					continue
				}
				if block.InputSkill != "" {
					// A Router also attaches InputSkill to a hand-off reference.
					// Only an expanded invocation contains Skill instructions;
					// a reference alone stays in the messages category.
					name, _, expanded := parseSkillInvocation(block.Text)
					if !expanded || name != block.InputSkill {
						continue
					}
				}
				for _, match := range skillBlock.FindAllStringSubmatchIndex(block.Text, -1) {
					name := html.UnescapeString(block.Text[match[2]:match[3]])
					text := block.Text[match[0]:]
					if end := strings.Index(text, "</skill>"); end >= 0 {
						text = text[:end+len("</skill>")]
					}
					add(name, contextAttrs(text)["location"], text, false)
				}
			}
		}
	}
	return out
}
