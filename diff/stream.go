package diff

import (
	"strconv"
	"strings"
)

// StreamPreview is a file being written compared with the file it will
// replace, while the new text is still arriving (Streaming).
type StreamPreview struct {
	// Added and Removed count the changes made so far.
	Added, Removed int
	// Reached is how many lines of the new text are complete.
	Reached int
	// Base is how many lines the file being replaced has.
	Base int
	// Body is the changes so far in Display's format: the newest maxRows rows.
	Body string
	// Earlier is how many rows were let go above Body.
	Earlier int
}

const (
	// streamMaxLines caps the region a streaming comparison searches: past it a
	// preview is not worth the work, and the caller shows what it did before.
	streamMaxLines = 4000
	// streamMaxD caps the edits searched for. A text that far from the old one
	// is a rewrite, and the search would cost more than its picture is worth.
	streamMaxD = 600
)

// Streaming compares typed — the new text so far, cut at its last line break —
// with old, the file it will replace. The old lines past the point the writing
// has reached are not compared: they are still to come, not removed, so the
// counts and rows are those of the changes already made. A change to the last
// lines typed may at first read as lines added and later, when the text
// catches up with the old file again, as lines replaced.
//
// ok is false when the comparison would cost too much; nothing else is.
func Streaming(old, typed string, context, maxRows int) (StreamPreview, bool) {
	if context <= 0 {
		context = DefaultContext
	}
	oldLines, typedLines := splitLines(old), splitLines(typed)
	pv := StreamPreview{Reached: len(typedLines), Base: len(oldLines)}
	prefix := 0
	for prefix < len(oldLines) && prefix < len(typedLines) && oldLines[prefix] == typedLines[prefix] {
		prefix++
	}
	if prefix == len(typedLines) {
		return pv, true
	}
	b := typedLines[prefix:]
	// The old text the new one has come to, and some way past it: a change
	// that removed lines makes the new text catch up later in the old one.
	end := min(len(oldLines), prefix+len(b)+max(64, len(b)/2))
	a := oldLines[prefix:end]
	if len(a)+len(b) > streamMaxLines {
		return pv, false
	}
	script, ok := myersBounded(a, b, streamMaxD)
	if !ok {
		return pv, false
	}
	// Past the last line the two texts share, an old line has not been
	// reached yet: it is not removed, only not compared.
	last := -1
	for i, c := range script {
		if c.Kind == Equal {
			last = i
		}
	}
	chunks := []Chunk{}
	push := func(c Chunk) {
		if len(c.Lines) == 0 {
			return
		}
		if n := len(chunks); n > 0 && chunks[n-1].Kind == c.Kind {
			chunks[n-1].Lines = append(append([]string(nil), chunks[n-1].Lines...), c.Lines...)
			return
		}
		chunks = append(chunks, c)
	}
	push(Chunk{Kind: Equal, Lines: oldLines[:prefix]})
	for i, c := range script {
		if i > last && c.Kind == Delete {
			continue
		}
		push(c)
		switch c.Kind {
		case Insert:
			pv.Added += len(c.Lines)
		case Delete:
			pv.Removed += len(c.Lines)
		}
	}
	width := len(strconv.Itoa(max(len(oldLines), len(typedLines))))
	rows, _ := renderChunks(chunks, context, width)
	if maxRows > 0 && len(rows) > maxRows {
		pv.Earlier = len(rows) - maxRows
		rows = rows[pv.Earlier:]
	}
	pv.Body = strings.Join(rows, "\n")
	return pv, true
}

// myersBounded is myers giving up past maxD edits, with its memory bounded by
// that rather than by the lengths: (maxD+1) vectors of 2*maxD+1 entries.
func myersBounded(a, b []string, maxD int) ([]Chunk, bool) {
	n, m := len(a), len(b)
	if n == 0 {
		return []Chunk{{Kind: Insert, Lines: b}}, true
	}
	if m == 0 {
		return []Chunk{{Kind: Delete, Lines: a}}, true
	}
	limit := min(maxD, n+m)
	offset := limit
	v := make([]int, 2*limit+1)
	trace := make([][]int, 0, limit+1)
	for d := 0; d <= limit; d++ {
		snapshot := make([]int, len(v))
		copy(snapshot, v)
		trace = append(trace, snapshot)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				return backtrack(trace, a, b, offset, d, k), true
			}
		}
	}
	return nil, false
}
