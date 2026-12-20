package webservice

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// readLog pages through a log from its beginning.
func readLog(t *testing.T, page func(offset int64, limit int) logSlice, limit int) (text string, cuts int) {
	t.Helper()
	offset := int64(0)
	for i := 0; ; i++ {
		p := page(offset, limit)
		if p.next < offset || p.next == offset && p.text != "" || i > 20_000_000/limit {
			t.Fatalf("page at %d does not advance: next %d, %d bytes of text", offset, p.next, len(p.text))
		}
		text += p.text
		if p.cut {
			cuts++
		}
		if p.eof {
			return text, cuts
		}
		if p.next == offset {
			return text, cuts
		}
		offset = p.next
	}
}

func TestBuildLogKeepsTheBeginningAndTheEnd(t *testing.T) {
	line := func(i int) string { return fmt.Sprintf("line %08d of the output\n", i) }
	var all strings.Builder
	log := &buildLog{}
	for i := 0; all.Len() < 3*buildLogLimit; i++ {
		all.WriteString(line(i))
		_, _ = log.Write([]byte(line(i)))
	}
	whole := all.String()
	data, total := log.kept()
	if total != int64(len(whole)) || len(data) != buildLogLimit || string(data[:buildLogHead]) != whole[:buildLogHead] || string(data[buildLogHead:]) != whole[len(whole)-buildLogTail:] {
		t.Fatalf("kept %d of %d bytes", len(data), total)
	}
	for _, over := range []bool{false, true} {
		text, cuts := readLog(t, func(offset int64, limit int) logSlice { return log.page(offset, limit, over) }, maxLogPage)
		head, tail, found := strings.Cut(text, "bytes of output left out …\n")
		if !found || cuts != 1 || !strings.HasPrefix(whole, head[:buildLogHead]) || !strings.HasSuffix(whole, tail) || len(tail) < buildLogTail-8 {
			t.Fatalf("over=%t cuts=%d head=%d tail=%d", over, cuts, len(head), len(tail))
		}
	}
	file := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	stored, cuts := readLog(t, func(offset int64, limit int) logSlice {
		p, err := storedLogPage(file, total, offset, limit)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}, 1000)
	want := whole[:buildLogHead] + leftOut(total-buildLogLimit) + whole[len(whole)-buildLogTail:]
	if cuts != 1 || stored != want {
		t.Fatalf("%d cuts, %d bytes, want %d", cuts, len(stored), len(want))
	}
}

func TestBuildLogOfOrdinarySizeLosesNothing(t *testing.T) {
	random := rand.New(rand.NewSource(7))
	for _, size := range []int{0, 1, 100, buildLogHead - 1, buildLogHead, buildLogHead + 1, buildLogLimit - 1, buildLogLimit} {
		whole := make([]byte, size)
		for i := range whole {
			whole[i] = byte('a' + random.Intn(26))
		}
		log := &buildLog{}
		for rest := whole; len(rest) > 0; {
			n := min(len(rest), 1+random.Intn(200_000))
			_, _ = log.Write(rest[:n])
			rest = rest[n:]
		}
		data, total := log.kept()
		if !bytes.Equal(data, whole) || total != int64(size) {
			t.Fatalf("%d bytes: kept %d, total %d", size, len(data), total)
		}
		text, cuts := readLog(t, func(offset int64, limit int) logSlice { return log.page(offset, limit, true) }, 10_007)
		if text != string(whole) || cuts != 0 {
			t.Fatalf("%d bytes: read %d with %d cuts", size, len(text), cuts)
		}
	}
	// One write larger than all that is kept.
	log := &buildLog{}
	whole := bytes.Repeat([]byte("0123456789abcdef"), buildLogLimit/8)
	_, _ = log.Write(whole)
	data, total := log.kept()
	if len(data) != buildLogLimit || total != int64(len(whole)) || !bytes.Equal(data[:buildLogHead], whole[:buildLogHead]) || !bytes.Equal(data[buildLogHead:], whole[len(whole)-buildLogTail:]) {
		t.Fatal("one large write")
	}
}

// A cursor that was given out stays good while more is written, even when what
// it pointed at has since been left out.
func TestBuildLogCursorsOutliveWhatIsLeftOut(t *testing.T) {
	log := &buildLog{}
	_, _ = log.Write(bytes.Repeat([]byte("a"), buildLogHead+10))
	first := log.page(buildLogHead+3, 100, false)
	if first.text != "aaaaaaa" || first.next != buildLogHead+10 || first.cut || first.eof {
		t.Fatalf("%+v", first)
	}
	if p := log.page(first.next, 100, false); p.text != "" || p.next != first.next || p.cut || p.eof {
		t.Fatalf("nothing new: %+v", p)
	}
	_, _ = log.Write(bytes.Repeat([]byte("b"), 3*buildLogTail))
	p := log.page(first.next, 100, false)
	if !p.cut || !strings.Contains(p.text, "left out") || !strings.HasSuffix(p.text, "bbb") || p.next <= first.next+buildLogTail {
		t.Fatalf("%+v", p)
	}
	if p := log.page(1<<40, 100, true); p.text != "" || !p.eof || p.next != log.size() {
		t.Fatalf("past the end: %+v", p)
	}
	if p := log.page(-5, 3, true); p.text != "aaa" || p.next != 3 {
		t.Fatalf("before the beginning: %+v", p)
	}
}

func TestBuildLogDoesNotBreakCharacters(t *testing.T) {
	text := strings.Repeat("编译失败 ×3 — 第 12 行\n", 400)
	log := &buildLog{}
	_, _ = log.Write([]byte(text))
	for _, limit := range []int{1, 2, 3, 4, 5, 7, 100} {
		for _, over := range []bool{false, true} {
			got, _ := readLog(t, func(offset int64, n int) logSlice {
				p := log.page(offset, n, over)
				if !utf8.ValidString(p.text) || strings.ContainsRune(p.text, utf8.RuneError) {
					t.Fatalf("limit %d: %q", limit, p.text)
				}
				return p
			}, max(limit, utf8.UTFMax))
			if got != text {
				t.Fatalf("limit %d over %t: %d bytes of %d", limit, over, len(got), len(text))
			}
		}
	}
	// Half a character waits for the other half; at the end it is shown as what it is.
	log = &buildLog{}
	_, _ = log.Write([]byte("行"[:2]))
	if p := log.page(0, 100, false); p.text != "" || p.next != 0 {
		t.Fatalf("%+v", p)
	}
	if p := log.page(0, 100, true); p.text != "�" || !p.eof {
		t.Fatalf("%+v", p)
	}
	_, _ = log.Write([]byte("行"[2:] + "x"))
	if p := log.page(0, 100, false); p.text != "行x" {
		t.Fatalf("%+v", p)
	}
	// Output that is no text at all still moves on.
	log = &buildLog{}
	_, _ = log.Write(bytes.Repeat([]byte{0xff, 0xfe, 0x80}, 1000))
	if _, cuts := readLog(t, func(offset int64, n int) logSlice { return log.page(offset, n, true) }, 10); cuts != 0 {
		t.Fatal("cut")
	}
}

func TestBuildLogNotesBeginOnTheirOwnLine(t *testing.T) {
	log := &buildLog{}
	log.note("first")
	_, _ = log.Write([]byte("output\nunfinished"))
	log.note("stopped after %d seconds", 3)
	log.note("again")
	if p := log.page(0, 1000, true); p.text != "pogo: first\noutput\nunfinished\npogo: stopped after 3 seconds\npogo: again\n" {
		t.Fatalf("%q", p.text)
	}
}

func TestBuildLogCursorsBelongToOneStep(t *testing.T) {
	cursor := logCursor("scope", 2, 12345)
	if n, err := parseLogCursor(cursor, "scope", 2); err != nil || n != 12345 {
		t.Fatal(n, err)
	}
	if n, err := parseLogCursor("", "scope", 0); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	for _, bad := range []struct {
		cursor, scope string
		step          int
	}{{cursor, "scope", 1}, {cursor, "other", 2}, {"!!!", "scope", 2}, {logCursor("scope", 2, -1), "scope", 2}, {"c2NvcGU6Mjp4", "scope", 2}} {
		_, err := parseLogCursor(bad.cursor, bad.scope, bad.step)
		requireCode(t, err, "INVALID_LOG_CURSOR")
	}
}

func TestBuildLogIsNotReadWithoutEnd(t *testing.T) {
	log := &buildLog{}
	w := &pacedWriter{w: log}
	chunk := make([]byte, 64<<10)
	began := time.Now()
	for range logBurst / len(chunk) {
		_, _ = w.Write(chunk)
	}
	// Held back, it would take two seconds.
	if took := time.Since(began); took > 1500*time.Millisecond {
		t.Errorf("an ordinary amount took %s", took)
	}
	began = time.Now()
	for range (logRate / 2) / len(chunk) {
		_, _ = w.Write(chunk)
	}
	if took := time.Since(began); took < 250*time.Millisecond || took > 20*time.Second {
		t.Errorf("half a second's worth took %s", took)
	}
	// Having been quiet does not allow for more than at the beginning.
	w.since = w.since.Add(-time.Hour)
	began = time.Now()
	for range (logBurst + logRate/2) / len(chunk) {
		_, _ = w.Write(chunk)
	}
	if took := time.Since(began); took < 250*time.Millisecond {
		t.Errorf("after an hour: %s", took)
	}
	if log.size() != int64((logBurst+logRate/2)/len(chunk)*len(chunk)*2) {
		t.Errorf("%d bytes", log.size())
	}
}

func dockerFrame(stream byte, text string) []byte {
	frame := make([]byte, 8, 8+len(text))
	frame[0] = stream
	binary.BigEndian.PutUint32(frame[4:], uint32(len(text)))
	return append(frame, text...)
}

func TestDockerLogStreamIsUnwrapped(t *testing.T) {
	var out bytes.Buffer
	stream := append(append(dockerFrame(1, "out\n"), dockerFrame(2, "err\n")...), dockerFrame(1, "")...)
	if err := copyDockerLog(&out, bytes.NewReader(stream)); err != nil || out.String() != "out\nerr\n" {
		t.Fatalf("%q %v", out.String(), err)
	}
	for name, bad := range map[string][]byte{"cut header": stream[:4], "cut frame": stream[:10], "not a stream": []byte("plain text output")} {
		if err := copyDockerLog(&bytes.Buffer{}, bytes.NewReader(bad)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
