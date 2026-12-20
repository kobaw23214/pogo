package computeruse

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

func splice(body []byte, head, tail int) []byte {
	d := make([]byte, 40)
	binary.LittleEndian.PutUint32(d, uint32(head))
	binary.LittleEndian.PutUint32(d[4:], uint32(tail))
	hash := sha256.Sum256(body)
	copy(d[8:], hash[:])
	return append(d, body[head:len(body)-tail]...)
}
func TestFrameDeltaBounds(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 3072)
	a := reservation{fusion: true}
	f := protocol.Frame{Width: 64, Height: 20, FrameID: protocol.NewID(), Revision: 1}
	key := frameSlot{retain: true, bytes: data}
	if !a.commitFrame(&key, f, false) {
		t.Fatal("no key")
	}
	b := a.reference
	raw := b.data
	next := bytes.Clone(data)
	next[1202] = 'y'
	good := splice(next, 1024, 1024)
	got, ok := b.restore(good)
	if !ok || !bytes.Equal(got, next) {
		t.Fatal("lost changed pixels")
	}
	for _, broken := range [][]byte{nil, good[:39], good[:40], bytes.Repeat([]byte{255}, 48), append(bytes.Clone(good), 0), splice(data, 0, 0)} {
		if _, ok := b.restore(broken); ok {
			t.Fatal("accepted invalid splice")
		}
	}
	if _, ok := (*pngReference)(nil).restore(good); ok {
		t.Fatal("missing key")
	}
	wrong := f
	wrong.TargetWidth, wrong.TargetHeight = 3, 4
	if a.commitFrame(&frameSlot{base: b, delta: true, retain: true, bytes: next}, wrong, false) || a.reference != nil {
		t.Fatal("wrong geometry")
	}
	if !bytes.Equal(raw, make([]byte, len(raw))) || !bytes.Equal(got, next) {
		t.Fatal("private reference not wiped or caller copy lost")
	}
	for _, tc := range []struct {
		fusion bool
		age    time.Duration
		depth  int
		prefix string
	}{
		{false, 0, 0, "secret"}, {true, 0, 0, "pd1_"}, {true, 5 * time.Second, 0, "pk1_"}, {true, 0, 7, "pk1_"},
	} {
		a.fusion = tc.fusion
		a.commitFrame(&key, f, false)
		a.reference.depth = tc.depth
		s := &frameSlot{}
		if !strings.HasPrefix(a.offerFrame(s, "secret", a.reference.at.Add(tc.age)), tc.prefix) {
			t.Fatal(tc)
		}
	}
}
func TestFrameDeltaRoundTrip(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win/8")
	r.binding.DesktopFusion = true
	checkLab(t, r.acquire(r.binding.Capabilities))
	img := image.NewNRGBA(image.Rect(0, 0, 96, 64))
	random := rand.New(rand.NewPCG(18, 53))
	for i := range img.Pix {
		img.Pix[i] = byte(random.Uint32())
	}
	var prevID, prevObs string
	for index := 0; index < 11; index++ {
		if index == 9 {
			r.pause(true, 90)
			r.pause(false, 91)
		}
		var buf bytes.Buffer
		if index == 3 {
			img.Pix[len(img.Pix)-5] ^= 1
		}
		checkLab(t, png.Encode(&buf, img))
		pixels := buf.Bytes()
		done := make(chan Observation, 1)
		go func() { o, _ := r.lease.ObserveVisual(r.ctx); done <- o }()
		q := r.read(r.control, "observe")
		isDelta := index != 0 && index != 8 && index != 9
		wire := pixels
		if isDelta {
			if !strings.HasPrefix(q.UploadTicket, "pd1_"+prevID+"_") {
				t.Fatal("missing bound reference", index)
			}
			prefix := len(pixels)
			if index == 3 {
				prefix = 512
			}
			wire = splice(pixels, prefix, 0)
		} else if !strings.HasPrefix(q.UploadTicket, "pk1_") {
			t.Fatal("expected key", index)
		}
		path := "/node/v1/frames/" + q.ID
		req, err := http.NewRequestWithContext(r.ctx, "POST", r.Endpoint+path, bytes.NewReader(wire))
		checkLab(t, err)
		req.Header.Set("Content-Type", "image/png")
		req.Header.Set("Authorization", "Bearer "+q.UploadTicket)
		req.Header.Set("Pogo-Frame-Codec", frameCodec)
		if isDelta {
			req.Header.Set("Content-Encoding", frameCodec)
		}
		resp, err := r.client.Do(req)
		checkLab(t, err)
		if resp.StatusCode != 200 {
			t.Fatal("upload", index, resp.StatusCode)
		}
		var f protocol.Frame
		checkLab(t, json.NewDecoder(resp.Body).Decode(&f))
		resp.Body.Close()
		if f.FrameID == prevID {
			t.Fatal("frame ID reused")
		}
		r.post(r.client, path, "image/png", q.UploadTicket, wire, 403, nil)
		f.Revision = int64(index + 1)
		if index >= 9 {
			f.Revision += 100
		}
		m := rtReply(q, "observed")
		m.Window, m.Observation, m.ValidMS, m.Frame = q.Window, protocol.NewID(), 10000, &f
		m.Nodes = []protocol.Node{{Role: "Text", Ref: "title", Name: "test"}}
		r.send(r.control, m)
		o := <-done
		if !bytes.Equal(o.Pixels, pixels) || o.WireBytes != len(wire) || o.ID == prevObs {
			t.Fatalf("bad reconstruction %d, %d", index, o.WireBytes)
		}
		prevID, prevObs = f.FrameID, o.ID
		clear(o.Pixels)
	}
	r.stop()
}

// Optional fixture files are generated only by the offline C# codec test.
// No real desktop, credentials, service, disk history or network calls.
func TestFrameDeltaCrossLanguage(t *testing.T) {
	dir := os.Getenv("POGO_TEST_SYNTHETIC_PNGS")
	if dir == "" {
		t.Skip("run the offline replay to produce fixtures")
	}
	for _, name := range []string{"idle", "cursor", "scroll", "motion", "edit"} {
		src, err := os.Open(filepath.Join(dir, name+".pngs"))
		checkLab(t, err)
		defer src.Close()
		delta, err := os.Open(filepath.Join(dir, name+".pack"))
		checkLab(t, err)
		defer delta.Close()
		var base *pngReference
		read := func(r io.Reader) []byte {
			var n uint32
			checkLab(t, binary.Read(r, binary.LittleEndian, &n))
			if n == 0 || n > maxFrameBytes {
				t.Fatal("bad fixture")
			}
			b := make([]byte, n)
			_, err := io.ReadFull(r, b)
			checkLab(t, err)
			return b
		}
		for i := 0; i < 60; i++ {
			original := read(src)
			body := read(delta)
			if body[0] == 1 {
				var ok bool
				body, ok = base.restore(body[1:])
				if !ok {
					t.Fatal(name, i, "reconstruction")
				}
			} else {
				body = body[1:]
			}
			if !bytes.Equal(body, original) {
				t.Fatal(name, i, "mismatch")
			}
			base = &pngReference{data: body}
		}
		t.Log(name, "60/60 exact PNGs")
	}
}
