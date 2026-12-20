package webservice

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Each step of a build keeps at most 5 MiB of its output: the beginning and the
// end, halves of it. What lies between them is left out as it is written, so
// that a step that writes without end costs no more than one that does not.
const (
	buildLogLimit = 5 << 20
	buildLogHead  = buildLogLimit / 2
	buildLogTail  = buildLogLimit - buildLogHead

	maxLogPage     = 64 << 10
	defaultLogPage = 16 << 10
)

// buildLog is the output of one step while it runs. Positions in it are those
// of the output as it was written, whatever was left out since, so that a
// cursor stays good while the step goes on and after it is over.
type buildLog struct {
	mu    sync.Mutex
	head  []byte
	tail  []byte // what followed the head last; cut back from twice its size
	total int64
}

func (l *buildLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total += int64(len(p))
	rest := p
	if room := buildLogHead - len(l.head); room > 0 {
		n := min(room, len(rest))
		l.head = append(l.head, rest[:n]...)
		rest = rest[n:]
	}
	if len(rest) > buildLogTail {
		l.tail, rest = l.tail[:0], rest[len(rest)-buildLogTail:]
	}
	l.tail = append(l.tail, rest...)
	if len(l.tail) >= 2*buildLogTail {
		l.tail = append(l.tail[:0], l.tail[len(l.tail)-buildLogTail:]...)
	}
	return len(p), nil
}

// note adds a line of the runner's own, on a line of its own.
func (l *buildLog) note(format string, args ...any) {
	l.mu.Lock()
	last := l.tail
	if len(last) == 0 {
		last = l.head
	}
	midLine := len(last) > 0 && last[len(last)-1] != '\n'
	l.mu.Unlock()
	line := "pogo: " + fmt.Sprintf(format, args...) + "\n"
	if midLine {
		line = "\n" + line
	}
	_, _ = l.Write([]byte(line))
}

func (l *buildLog) size() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total
}

// kept is what will be stored of the log.
func (l *buildLog) kept() (data []byte, total int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	tail := l.tail[max(0, len(l.tail)-buildLogTail):]
	return append(append([]byte(nil), l.head...), tail...), l.total
}

// loadBuildLog is a log that was kept, to be continued.
func loadBuildLog(file string, total int64) (*buildLog, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	head := min(len(data), buildLogHead)
	return &buildLog{head: data[:head:head], tail: data[head:], total: max(total, int64(len(data)))}, nil
}

func (l *buildLog) page(offset int64, limit int, over bool) logSlice {
	l.mu.Lock()
	defer l.mu.Unlock()
	return sliceLog(l.total, int64(len(l.head)), int64(len(l.tail)), offset, limit, over, func(at int64, p []byte) error {
		if at < int64(len(l.head)) {
			copy(p, l.head[at:]) // a page does not go over the end of the head
		} else {
			copy(p, l.tail[at-int64(len(l.head)):])
		}
		return nil
	})
}

// storedLogPage is a page of a log that was kept in a file: the head and the
// tail, one after the other.
func storedLogPage(file string, total, offset int64, limit int) (logSlice, error) {
	f, err := os.Open(file)
	if err != nil {
		return logSlice{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return logSlice{}, err
	}
	head := min(info.Size(), buildLogHead)
	var readErr error
	page := sliceLog(max(total, info.Size()), head, info.Size()-head, offset, limit, true, func(at int64, p []byte) error {
		_, readErr = io.ReadFull(io.NewSectionReader(f, at, int64(len(p))), p)
		return readErr
	})
	return page, readErr
}

// logSlice is a stretch of a log. next is where the one after it begins.
type logSlice struct {
	text string
	next int64
	cut  bool // what lay before the text, or after where it begins, was left out
	eof  bool
}

// sliceLog cuts a page out of a log of which a head and a tail were kept, which
// read addresses as one text. Text that is not over may still grow: an end that
// breaks a character in two is left for the next page.
func sliceLog(total, head, tail, offset int64, limit int, over bool, read func(int64, []byte) error) logSlice {
	tailAt := total - tail
	page := logSlice{next: min(max(offset, 0), total)}
	var marker string
	if page.next >= head && page.next < tailAt {
		marker = leftOut(tailAt - page.next)
		page.next, page.cut = tailAt, true
	}
	end := min(page.next+int64(limit), total)
	if page.next < head {
		end = min(end, head)
	}
	at := page.next
	if page.next >= tailAt {
		at = page.next - tailAt + head
	}
	data := make([]byte, end-page.next)
	if read(at, data) != nil {
		return logSlice{next: page.next, cut: page.cut}
	}
	if page.cut {
		// The tail may begin inside a character.
		for len(data) > 0 && !utf8.RuneStart(data[0]) {
			data, page.next = data[1:], page.next+1
		}
	}
	if n := completeText(data); n > 0 && end < total || !over && end == total {
		data = data[:n]
	}
	page.text = marker + strings.ToValidUTF8(string(data), "�")
	page.next += int64(len(data))
	page.eof = over && page.next >= total
	return page
}

// completeText is how much of the data ends with a whole character.
func completeText(data []byte) int {
	for back := 1; back <= utf8.UTFMax && back <= len(data); back++ {
		if i := len(data) - back; utf8.RuneStart(data[i]) {
			if !utf8.FullRune(data[i:]) {
				return i
			}
			break
		}
	}
	return len(data)
}

func leftOut(bytes int64) string {
	return fmt.Sprintf("\n… %d bytes of output left out …\n", bytes)
}

// logCursor is opaque to callers. It belongs to one step of one build.
func logCursor(scope string, step int, offset int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(scope + ":" + strconv.Itoa(step) + ":" + strconv.FormatInt(offset, 10)))
}

func parseLogCursor(cursor, scope string, step int) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	text, err := base64.RawURLEncoding.DecodeString(cursor)
	offset, ok := strings.CutPrefix(string(text), scope+":"+strconv.Itoa(step)+":")
	if err != nil || !ok {
		return 0, Fail("INVALID_LOG_CURSOR", "cursor belongs to another step or build")
	}
	n, err := strconv.ParseInt(offset, 10, 64)
	if err != nil || n < 0 {
		return 0, Fail("INVALID_LOG_CURSOR", "invalid cursor")
	}
	return n, nil
}

// copyDockerLog writes the payload of Docker's log stream, stdout and stderr
// alike, as it arrives.
func copyDockerLog(out io.Writer, stream io.Reader) error {
	reader := bufio.NewReaderSize(stream, 64<<10)
	var header [8]byte
	for {
		if _, err := io.ReadFull(reader, header[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if header[0] > 2 || header[1] != 0 || header[2] != 0 || header[3] != 0 {
			return Fail("LOG_UNAVAILABLE", "invalid Docker log stream")
		}
		if _, err := io.CopyN(out, reader, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
			return err
		}
	}
}

// pacedWriter reads a log no faster than anyone needs it. A step that writes
// without end would otherwise keep the runner busy, and services wait for it.
// Docker drops what it is not asked for in time, from where most of it would
// have been left out anyway.
type pacedWriter struct {
	w     io.Writer
	room  float64
	since time.Time
}

const (
	logBurst = 16 << 20
	logRate  = 8 << 20 // a second
)

func (p *pacedWriter) Write(data []byte) (int, error) {
	now := time.Now()
	if p.since.IsZero() {
		p.room, p.since = logBurst, now
	}
	p.room = min(p.room+now.Sub(p.since).Seconds()*logRate, logBurst) - float64(len(data))
	p.since = now
	if behind := -p.room / logRate; behind > 0.05 { // seconds; not for every line
		time.Sleep(min(time.Duration(behind*float64(time.Second)), 200*time.Millisecond))
	}
	return p.w.Write(data)
}
