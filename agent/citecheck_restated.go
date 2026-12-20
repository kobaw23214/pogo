package agent

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
)

// The note that an answer cites nothing (answerLacksCitations) is for an
// answer that says what its run read. It used to go on any answer after a
// read, so "here is what to do next", "the port is changed" and "the notes do
// not say" carried it too, although the citation contract tells the model that
// such sentences need no citation, and the note was mostly noise. Whether an
// answer restates what was read is decided here, without the model: a place
// in the answer (a sentence, a list item, a table row) restates the material
// when it shares something specific with what the reads gave the model, and
// the person did not say it themselves.
//
// Specific means a version, path, address or identifier (letters joined by
// . / : - _), a number of four digits or with a decimal point or colon, a
// quotation, or six Han characters in a row. A number of two or three digits,
// a year, or a short camelCase word turns up by chance in a long result: it
// counts in a result shorter than citeShortMaterial bytes, or with a second
// such signal in the same place.
//
// It is lexical, so an answer that puts what it read entirely in its own
// words is not noted. That is the side to err on: the note is advice, and a
// note on an answer that took nothing from the material is what made it
// noise. A citation that is present is checked exactly as before.
const (
	citeHanWindow       = 6
	citeShortMaterial   = 2000
	citeMaterialPerRead = 256 << 10
	citeMaterialTotal   = 4 << 20
	citeQuotesChecked   = 24
)

// citationGrepTool is the one search whose result is material itself: the
// lines it matched. A listing (ls) or a file search (find) says where
// material is; reading it is another call.
const citationGrepTool = "grep"

// citationMaterial is the text the run's material reads gave the model, and
// the names they were stamped with. Bounded: what an answer restates is near
// the top of what it read, and the check runs once per answer.
type citationMaterial struct {
	texts []string
	names []string
	size  int
}

// add keeps, for each label the run counted as a read, the text of the result
// that carries its stamp: the copy the model was given (a budgeted view when
// the result was too large), less the stamp and the host's bracketed notes.
func (m *citationMaterial) add(results []llm.Block, labels []string, store *SourceStore) {
	if store == nil {
		return
	}
	for _, label := range labels {
		if source, ok := store.Get(label); ok {
			m.names = append(m.names, source.Title, source.Locator)
		}
		prefix := "[cite:" + label + " | "
		for _, result := range results {
			if !strings.HasPrefix(result.Text, prefix) {
				continue
			}
			text := clipUTF8(citationMaterialText(result.Text), min(citeMaterialPerRead, citeMaterialTotal-m.size))
			if text != "" {
				m.texts = append(m.texts, text)
				m.size += len(text)
			}
			break
		}
	}
}

// citationMaterialText is a result as material: without its stamp, and
// without the lines the host adds in brackets ("[Showing lines 1-200 of
// 300 …]", "[Stored result: …]"), whose numbers are not the source's.
func citationMaterialText(text string) string {
	var b strings.Builder
	for _, line := range strings.Split(StripCiteHeader(text), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func clipUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

type citeQuote struct {
	text string
	unit int
}

var citeQuoteRe = regexp.MustCompile(`[“"「『]([^”"」』\n]{4,200})[”"」』]`)

// citationRestatedPlaces counts the places in an answer that restate the
// material: zero means the answer reports, suggests or asks, and needs no
// note. asked is what the person said in this run, which an answer may repeat
// without having taken it from a source.
func citationRestatedPlaces(answer string, material citationMaterial, asked []string) int {
	units := citationUnits(answer)
	if len(units) == 0 || len(material.texts) == 0 {
		return 0
	}
	type candidate struct {
		strong bool
		units  []int
	}
	candidates := make(map[string]*candidate)
	var quotes []citeQuote
	for i, unit := range units {
		eachCiteSignal(unit, func(token string, strong bool) {
			c := candidates[token]
			if c == nil {
				c = &candidate{strong: strong}
				candidates[token] = c
			}
			if n := len(c.units); n == 0 || c.units[n-1] != i {
				c.units = append(c.units, i)
			}
		})
		for _, match := range citeQuoteRe.FindAllStringSubmatch(unit, -1) {
			if len(quotes) < citeQuotesChecked {
				quotes = append(quotes, citeQuote{text: strings.ToLower(match[1]), unit: i})
			}
		}
	}
	// What the person said, and the names of what was read: an answer that
	// says "config.yaml" or repeats the request has taken neither from a
	// source's content.
	drop := func(token string, _ bool) { delete(candidates, token) }
	var said []string
	for _, text := range asked {
		eachCiteSignal(text, drop)
		said = append(said, strings.ToLower(text))
	}
	for _, name := range material.names {
		eachCiteSignal(name, drop)
		eachCiteSignal(path.Base(name), drop)
	}
	strong := make([]bool, len(units))
	weak := make([]map[string]bool, len(units))
	for _, text := range material.texts {
		short := len(text) < citeShortMaterial
		eachCiteSignal(text, func(token string, _ bool) {
			c := candidates[token]
			if c == nil {
				return
			}
			for _, u := range c.units {
				if c.strong || short {
					strong[u] = true
					continue
				}
				if weak[u] == nil {
					weak[u] = make(map[string]bool)
				}
				weak[u][token] = true
			}
		})
	}
	if len(quotes) > 0 {
		lower := strings.ToLower(strings.Join(material.texts, "\n"))
	quote:
		for _, q := range quotes {
			for _, text := range said {
				if strings.Contains(text, q.text) {
					continue quote
				}
			}
			if strings.Contains(lower, q.text) {
				strong[q.unit] = true
			}
		}
	}
	places := 0
	for u := range units {
		if strong[u] || len(weak[u]) >= 2 {
			places++
		}
	}
	return places
}

var citeTableRuleRe = regexp.MustCompile(`^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?$`)

// citationUnits splits an answer's prose into the places a citation would
// go: a table row, a list item or a sentence. Fenced code is left out (it is
// mostly what the answer writes, not what it read); inline code is kept as
// text, since paths and names are written that way.
func citationUnits(answer string) []string {
	var units []string
	add := func(s string) {
		if strings.TrimSpace(s) != "" {
			units = append(units, s)
		}
	}
	for _, line := range citationProseLines(answer) {
		line = strings.TrimSpace(strings.ReplaceAll(citeAnchorWideRe.ReplaceAllString(line, ""), "`", ""))
		if line == "" || citeTableRuleRe.MatchString(line) {
			continue
		}
		if strings.HasPrefix(line, "|") {
			add(line)
			continue
		}
		runes := []rune(line)
		start := 0
		for i, r := range runes {
			// A Han stop always ends a sentence; an ASCII one only before a
			// space or the line's end, not in "v2.3", "a?b=1" or "x;y".
			if strings.ContainsRune("。！？；", r) || strings.ContainsRune(".!?;", r) && (i+1 == len(runes) || runes[i+1] == ' ') {
				add(string(runes[start : i+1]))
				start = i + 1
			}
		}
		add(string(runes[start:]))
	}
	return units
}

// citationProseLines is an answer's lines outside fenced code blocks.
func citationProseLines(text string) []string {
	var lines []string
	eachLineOutsideFences(strings.Split(text, "\n"), func(_ int, line string) { lines = append(lines, line) })
	return lines
}

// eachLineOutsideFences calls fn for each line that is not inside a fenced
// code block and is not a fence, by the rule stripCodeSpans follows.
func eachLineOutsideFences(lines []string, fn func(int, string)) {
	var fence byte
	fenceLength := 0
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if len(trimmed) > 0 && (trimmed[0] == '`' || trimmed[0] == '~') {
			marker := trimmed[0]
			n := len(trimmed) - len(strings.TrimLeft(trimmed, string(marker)))
			if n >= 3 && fence == 0 {
				fence, fenceLength = marker, n
				continue
			}
			if marker == fence && n >= fenceLength && strings.TrimSpace(trimmed[n:]) == "" {
				fence, fenceLength = 0, 0
				continue
			}
		}
		if fence == 0 {
			fn(i, line)
		}
	}
}

var citeNumberRe = regexp.MustCompile(`\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:[.:]\d+)*`)

// eachCiteSignal emits the specific things in a text, lowercased, each with
// whether it is specific enough on its own (see the top of this file).
func eachCiteSignal(text string, emit func(token string, strong bool)) {
	var ascii strings.Builder
	var han []rune
	flushASCII := func() {
		if ascii.Len() > 0 {
			citeASCIISignals(ascii.String(), emit)
			ascii.Reset()
		}
	}
	flushHan := func() {
		for i := 0; i+citeHanWindow <= len(han); i++ {
			emit(string(han[i:i+citeHanWindow]), true)
		}
		han = han[:0]
	}
	for _, r := range text {
		switch {
		case r < utf8.RuneSelf && (citeASCIILetter(r) || citeASCIIDigit(r) || strings.ContainsRune("_./:-,", r)):
			flushHan()
			ascii.WriteRune(r)
		case unicode.Is(unicode.Han, r):
			flushASCII()
			han = append(han, r)
		default:
			flushASCII()
			flushHan()
		}
	}
	flushASCII()
	flushHan()
}

func citeASCIISignals(run string, emit func(string, bool)) {
	for _, number := range citeNumberRe.FindAllString(run, -1) {
		number = strings.ReplaceAll(number, ",", "")
		digits := 0
		for _, r := range number {
			if citeASCIIDigit(r) {
				digits++
			}
		}
		switch {
		case digits < 2:
		case strings.ContainsAny(number, ".:") && digits >= 3:
			emit(number, true)
		case digits >= 4 && !citeYear(number):
			emit(number, true)
		default:
			emit(number, false)
		}
	}
	for _, part := range strings.Split(run, ",") {
		part = strings.Trim(part, ".:-")
		if len(part) < 4 || !strings.ContainsFunc(part, citeASCIILetter) {
			continue
		}
		lower := strings.ToLower(part)
		switch {
		case strings.ContainsAny(part, "/._-:"):
			emit(lower, true)
		case len(part) >= 6 && citeCamel(part):
			emit(lower, len(part) >= 12)
		case strings.ContainsFunc(part, citeASCIIDigit):
			emit(lower, false)
		}
	}
}

func citeASCIILetter(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }
func citeASCIIDigit(r rune) bool  { return r >= '0' && r <= '9' }

func citeYear(number string) bool {
	return len(number) == 4 && (strings.HasPrefix(number, "19") || strings.HasPrefix(number, "20") || number == "2100")
}

// citeCamel reports a lower-case letter followed by an upper-case one:
// citationReadLabels, ValidateCitations.
func citeCamel(word string) bool {
	for i := 1; i < len(word); i++ {
		if word[i-1] >= 'a' && word[i-1] <= 'z' && word[i] >= 'A' && word[i] <= 'Z' {
			return true
		}
	}
	return false
}

// The near misses of [1](#cite:S3) that a model writes, normalized before the
// answer is recorded when every label in them is one this session produced.
// Each was read as "no citation" before: the reader saw text that could not
// be followed and a note that the answer cited nothing, although it had named
// its source. A label the session never produced is left as written.
var (
	// A link-shaped anchor with the wrong punctuation: "#" or "cite:"
	// missing, a space after the colon, full-width brackets, or several
	// labels in one link. The display must be a number; one that is not goes
	// to the wide pass and its one rewrite, as before.
	citeNearMissLinkRe = regexp.MustCompile(`[\[［【]\s*\d+\s*[\]］】]\s*[(（]\s*#?\s*(?:cite\s*[:：]\s*)?([Ss]\d+(?:\s*[,，、]\s*[Ss]\d+)*)\s*[)）]`)
	citeCanonicalRe    = regexp.MustCompile(`^\[\d+\]\(#cite:S\d+\)$`)
	// The stamp copied as if it were the anchor: [cite:S3], [cite:S3 | read | x].
	citeHeaderCopyRe = regexp.MustCompile(`\[\s*cite\s*[:：]\s*([Ss]\d+)(?:\s*\|[^\]\n]*)?\]`)
	// A bare label in brackets: [S3], [S3, S5].
	citeBracketLabelRe = regexp.MustCompile(`[\[［【]\s*([Ss]\d+(?:\s*[,，、]\s*[Ss]\d+)*)\s*[\]］】]`)
	// A parenthesis that names the label as the source: （来源：S3）, (source: S3).
	citeSourceNoteRe = regexp.MustCompile(`[(（]\s*(?:来源|出处|來源|出處|[Ss]ources?)\s*[:：]?\s*([Ss]\d+(?:\s*[,，、]\s*[Ss]\d+)*)\s*[)）]`)
	citeLabelSplitRe = regexp.MustCompile(`\s*[,，、]\s*`)
)

// normalizeMessageCitations normalizes the anchors in a message's text
// blocks (normalizeCitations); everything else is kept as it is.
func normalizeMessageCitations(message llm.Message, store *SourceStore) llm.Message {
	var content []llm.Block
	for i, block := range message.Content {
		if block.Type != llm.BlockText {
			continue
		}
		normalized := normalizeCitations(block.Text, store)
		if normalized == block.Text {
			continue
		}
		if content == nil {
			content = append([]llm.Block(nil), message.Content...)
		}
		content[i].Text = normalized
	}
	if content != nil {
		message.Content = content
	}
	return message
}

// normalizeCitations rewrites the near misses above to [1](#cite:S3), one
// anchor per label. Code is left alone, fenced or inline: an anchor there is
// the format being shown. So is an answer that is JSON: its values are data
// (citationCheckedText), and a declared sources array has its own check.
func normalizeCitations(text string, store *SourceStore) string {
	if store == nil || !strings.ContainsAny(text, "[［【(（") {
		return text
	}
	if json.Valid([]byte(strings.TrimSpace(text))) || parseCitationJSONObject(text) != nil {
		return text
	}
	lines := strings.Split(text, "\n")
	changed := false
	eachLineOutsideFences(lines, func(i int, line string) {
		var b strings.Builder
		last := 0
		for _, span := range inlineCodeRe.FindAllStringIndex(line, -1) {
			b.WriteString(normalizeCitationProse(line[last:span[0]], store))
			b.WriteString(line[span[0]:span[1]])
			last = span[1]
		}
		b.WriteString(normalizeCitationProse(line[last:], store))
		if out := b.String(); out != line {
			lines[i], changed = out, true
		}
	})
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

func normalizeCitationProse(text string, store *SourceStore) string {
	text = replaceCitationForms(text, citeNearMissLinkRe, store, func(match string, _, _ rune) bool {
		return !citeCanonicalRe.MatchString(match)
	})
	// Followed by "(" it is the display of a link, which the wide pass judges.
	text = replaceCitationForms(text, citeHeaderCopyRe, store, func(_ string, _, next rune) bool {
		return next != '(' && next != '（'
	})
	// Nor a reference-style link ([text][S3]) or its definition ([S3]: …).
	text = replaceCitationForms(text, citeBracketLabelRe, store, func(_ string, prev, next rune) bool {
		return next != '(' && next != '（' && next != ':' && prev != ']'
	})
	return replaceCitationForms(text, citeSourceNoteRe, store, func(string, rune, rune) bool { return true })
}

func replaceCitationForms(text string, re *regexp.Regexp, store *SourceStore, ok func(match string, prev, next rune) bool) string {
	matches := re.FindAllStringSubmatchIndex(text, -1)
	if matches == nil {
		return text
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		prev, _ := utf8.DecodeLastRuneInString(text[:m[0]])
		next, _ := utf8.DecodeRuneInString(text[m[1]:])
		if !ok(text[m[0]:m[1]], prev, next) {
			continue
		}
		labels := citeLabelSplitRe.Split(strings.TrimSpace(text[m[2]:m[3]]), -1)
		anchors := make([]string, 0, len(labels))
		for _, label := range labels {
			source, known := store.Get(label)
			if !known {
				anchors = nil
				break
			}
			anchors = append(anchors, "[1](#cite:"+source.Label+")")
		}
		if anchors == nil {
			continue
		}
		b.WriteString(text[last:m[0]])
		b.WriteString(strings.Join(anchors, " "))
		last = m[1]
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}
