package web

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func reviewTestPNG(t *testing.T, side int) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, side, side))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTurnReviewImageTypes(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, 2, 2))
	src.Set(0, 0, color.White)
	var jpg, animation bytes.Buffer
	if err := jpeg.Encode(&jpg, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&animation, src, nil); err != nil {
		t.Fatal(err)
	}
	picture := reviewTestPNG(t, 1)
	ico := []byte{0, 0, 1, 0, 1, 0, 1, 1, 0, 0, 1, 0, 32, 0}
	ico = binary.LittleEndian.AppendUint32(ico, uint32(len(picture)))
	ico = binary.LittleEndian.AppendUint32(ico, 22)
	ico = append(ico, picture...)
	bmp := make([]byte, 58)
	copy(bmp, "BM")
	bmp[2], bmp[10], bmp[14], bmp[18], bmp[22], bmp[26], bmp[28] = 58, 54, 40, 1, 1, 1, 24
	for mime, data := range map[string][]byte{
		"image/png": picture, "image/jpeg": jpg.Bytes(), "image/gif": animation.Bytes(),
		"image/webp": []byte("RIFF\x12\x00\x00\x00WEBPVP8L\x05\x00\x00\x00\x2f\x00\x00\x00\x00\x00"),
		"image/bmp":  bmp, "image/x-icon": ico,
		"image/avif": []byte("\x00\x00\x00\x14ftypmif1\x00\x00\x00\x00avif\x00\x00\x00\x0cmetatest"),
	} {
		if got := reviewImageMIME(data); got != mime {
			t.Errorf("got %q, want %q", got, mime)
		}
	}
	for _, text := range []string{"", "not a picture", "<html><script>alert(1)</script></html>", "<svg/>", "BM some text that starts with these two letters", "GIF89a", "\x00\x00\x02\x00cursor",
		"\x00\x00\x00\x14ftypmp42avifmp41\x00\x00\x00\x08mdat", "\x00\x00\x00\xffftypavif\x00\x00\x00\x00avif", "\x00\x00\x00\x10ftypmp42\x00\x00\x00\x00avif", "RIFF\x00\x00\x00\x00WEBPVP8X"} {
		if got := reviewImageMIME([]byte(text)); got != "" {
			t.Errorf("accepted %q as %q", text, got)
		}
	}
}

func TestTurnReviewImageFrozenWorkspaceAndBoundaries(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("done")))
	dir := filepath.Join(h.mgr.cfg.Cwd, "project")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := h.mgr.Create("", "project")
	if err != nil {
		t.Fatal(err)
	}
	stream := h.start(s.ID, "observe")
	stream.wait(t, EvRunEnd)
	stream.close()
	msg := s.Hub().Snapshot().Messages[0]
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const name = "图片 + #.png"
	before, after := reviewTestPNG(t, 1), reviewTestPNG(t, 420)
	if len(after) <= 512<<10 {
		t.Fatal("test should exercise patch truncation")
	}
	write(name, before)
	write("removed.png", before)
	if err := s.shadow.Checkpoint("image-base"); err != nil {
		t.Fatal(err)
	}
	write(name, after)
	write("created.png", after)
	write("text.png", []byte("plain text"))
	write("unsafe.png", []byte("<svg onload='alert(1)'/>"))
	write("page.jpg", []byte("<html>page</html>"))
	write(".env.test", before)
	write("../outside.png", before)
	if err := os.Symlink(name, filepath.Join(dir, "link.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "removed.png")); err != nil {
		t.Fatal(err)
	}
	s.finishTurnReview(&activeRun{id: s.hub.reviewRun(msg.ID), review: turnCapture{base: "image-base", opaque: true}})
	// The current file may have been rewritten, deleted or replaced by a link.
	write(name, []byte("workspace has changed"))
	if err := os.Remove(filepath.Join(dir, "created.png")); err != nil {
		t.Fatal(err)
	}
	h.mgr.evictAll()
	urlBase := "/api/sessions/" + s.ID + "/turn-changes?message_id=" + url.QueryEscape(msg.ID)
	fetch := func(query string, want int) []byte {
		t.Helper()
		res := h.do(http.MethodGet, urlBase+query, "")
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s got %d %v, want %d", query, res.StatusCode, err, want)
		}
		if want == 200 {
			if res.Header.Get("Content-Type") != "image/png" || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Cache-Control") != "private, no-store" {
				t.Fatalf("unexpected image headers: %v", res.Header)
			}
		}
		return body
	}
	for _, tc := range []struct {
		file, side string
		data       []byte
	}{{name, "before", before}, {name, "after", after}, {"created.png", "after", after}, {"removed.png", "before", before}} {
		data := fetch("&path="+url.QueryEscape(tc.file)+"&image="+tc.side, 200)
		if !bytes.Equal(data, tc.data) {
			t.Fatalf("%s %s drifted from the snapshot", tc.file, tc.side)
		}
	}
	for _, f := range []string{"text.png", "unsafe.png", "page.jpg"} {
		fetch("&path="+f+"&image=after", 415)
	}
	for _, f := range []string{"link.png", "../outside.png", "outside.png", "project/created.png", ".env.test", "no-file.png"} {
		fetch("&path="+f+"&image=after", 404)
	}
	fetch("&path=removed.png&image=after", 404)
	fetch("&path=created.png&image=before", 404)
	fetch("&path=created.png&image=after&image=before", 400)
	fetch("&path=created.png&image=HEAD", 400)
	fetch("&image=after", 400)
	anonymous := h.get(urlBase + "&path=created.png&image=after")
	anonymous.Body.Close()
	if anonymous.StatusCode != http.StatusUnauthorized {
		t.Errorf("anonymous %d", anonymous.StatusCode)
	}
}

func TestTurnReviewImagePrivate(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("done")))
	sid := h.createAs(aliceToken)
	response := h.doAs(bobToken, http.MethodGet, "/api/sessions/"+sid+"/turn-changes?message_id=unknown&path=test.png&image=after", "")
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-account response %d", response.StatusCode)
	}
}
