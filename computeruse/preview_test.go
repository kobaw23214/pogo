package computeruse

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

type previewResult struct {
	p   *Preview
	err error
}

func (r *realtimeLab) previewChallenge(ctx context.Context, quality, fps int) (protocol.Message, <-chan previewResult) {
	r.t.Helper()
	done := make(chan previewResult, 1)
	go func() {
		p, err := r.OpenPreview(ctx, r.binding.Principal, r.binding.Device, quality, fps)
		done <- previewResult{p, err}
	}()
	q := r.read(r.manager, "preview.open")
	if q.Quality != quality || q.FPS != fps || q.ID == "" || q.Conn == "" {
		r.t.Fatal("bad preview request")
	}
	select {
	case <-done:
		r.t.Fatal("returned before a device connected")
	default:
	}
	return q, done
}

func (r *realtimeLab) previewSocket(client *http.Client, q protocol.Message, allowed bool) *websocket.Conn {
	r.t.Helper()
	ws := r.dial(client, PreviewPath)
	r.send(ws, protocol.Message{Type: "preview.hello", ID: q.ID, Conn: q.Conn})
	if !allowed {
		if _, _, err := ws.Read(r.ctx); err == nil || r.ctx.Err() != nil {
			r.t.Fatal("did not reject stale or unauthorized socket")
		}
		return nil
	}
	if ready := r.read(ws, "preview.ready"); ready.ID != q.ID || ready.Conn != q.Conn {
		r.t.Fatal("preview handshake mismatch")
	}
	return ws
}

func (r *realtimeLab) preview(ctx context.Context, quality, fps int) (*Preview, *websocket.Conn) {
	r.t.Helper()
	q, done := r.previewChallenge(ctx, quality, fps)
	ws := r.previewSocket(r.client, q, true)
	res := <-done
	checkLab(r.t, res.err)
	r.t.Cleanup(res.p.Close)
	return res.p, ws
}

func previewImage(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	checkLab(t, jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)), nil))
	return b.Bytes()
}

func previewStopped(t *testing.T, p *Preview) {
	t.Helper()
	select {
	case <-p.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("preview did not stop")
	}
	select {
	case _, ok := <-p.Frames():
		if ok {
			t.Fatal("stale frame after cancellation")
		}
	default:
		t.Fatal("frame channel did not close")
	}
}

func TestPreviewIndependentOfControl(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win/17")
	p, ws := r.preview(r.ctx, 1, 3)
	rows, err := r.Devices("owner")
	checkLab(t, err)
	if len(rows) != 1 || rows[0].Busy || rows[0].ControlConnected || cap(p.Frames()) != 1 {
		t.Fatal("preview reserved control or queued frames")
	}
	r.binding.FullDesktop, r.binding.DesktopFusion = true, true
	checkLab(t, r.acquire(r.binding.Capabilities))
	if !r.lease.IndependentVision() || !r.lease.SystemShortcuts() {
		t.Fatal("v17 lost v16 features")
	}
	// WebSocket ping serves as a barrier after both frames were processed.
	read := make(chan error, 1)
	go func() { _, _, err := ws.Read(r.ctx); read <- err }()
	first, last := previewImage(t, 24, 16), previewImage(t, 16, 24)
	for _, frame := range [][]byte{first, last} {
		checkLab(t, ws.Write(r.ctx, websocket.MessageBinary, frame))
	}
	checkLab(t, ws.Ping(r.ctx))
	_, err = r.observe(1, nil)
	checkLab(t, err)
	if data := <-p.Frames(); !bytes.Equal(data, last) {
		t.Fatal("slow consumer received stale frame")
	}
	next, ws2 := r.preview(r.ctx, 3, 15)
	previewStopped(t, p)
	p.Close()
	if err := <-read; err == nil || r.ctx.Err() != nil {
		t.Fatal("old channel still active or returned an extra ACK")
	}
	r.pause(true, 2)
	r.pause(false, 3)
	r.stop()
	checkLab(t, ws2.Write(r.ctx, websocket.MessageBinary, first))
	if data := <-next.Frames(); !bytes.Equal(data, first) {
		t.Fatal("stopping lease interrupted preview")
	}
	next.Close()
	previewStopped(t, next)
}

func TestPreviewAuthorization(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win-test/17")
	b := r.binding
	for _, tc := range []struct {
		user, device string
		quality, fps int
		want         error
	}{
		{"other", b.Device, 2, 5, ErrOffline},
		{b.Principal, "missing", 2, 5, ErrOffline},
		{b.Principal, b.Device, 0, 5, ErrDenied},
		{b.Principal, b.Device, 4, 5, ErrDenied},
		{b.Principal, b.Device, 1, 4, ErrDenied},
	} {
		if p, err := r.OpenPreview(r.ctx, tc.user, tc.device, tc.quality, tc.fps); p != nil || !errors.Is(err, tc.want) {
			t.Fatal("unexpected permission", err)
		}
	}
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.Endpoint+PreviewPath, nil)
	checkLab(t, err)
	req.Header.Set("Sec-WebSocket-Protocol", protocol.Subprotocol)
	res, err := r.web.Do(req)
	checkLab(t, err)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatal("preview missing mTLS guard")
	}
	_, second := r.issue()
	q, done := r.previewChallenge(r.ctx, 2, 10)
	r.previewSocket(second, q, false)
	bad := q
	bad.Conn = protocol.NewID()
	r.previewSocket(r.client, bad, false)
	bad = q
	bad.ID = protocol.NewID()
	r.previewSocket(r.client, bad, false)
	r.previewSocket(r.client, q, true)
	out := <-done
	checkLab(t, out.err)
	r.previewSocket(r.client, q, false)
	r.send(r.manager, protocol.Message{Type: "presence", ID: protocol.NewID(), Conn: q.Conn, State: "locked"})
	previewStopped(t, out.p)
	if _, err := r.OpenPreview(r.ctx, b.Principal, b.Device, 1, 1); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
}

func TestPreviewInvalidation(t *testing.T) {
	for _, reason := range []string{"caller", "mTLS disconnect", "manager disconnect", "unpair", "oversize", "truncated", "text"} {
		t.Run(reason, func(t *testing.T) {
			r := newRealtimeLab(t, "pogo-win/17")
			ctx, cancel := context.WithCancel(r.ctx)
			defer cancel()
			p, ws := r.preview(ctx, 1, 1)
			checkLab(t, ws.Write(r.ctx, websocket.MessageBinary, previewImage(t, 32, 32)))
			for len(p.Frames()) == 0 {
				select {
				case <-r.ctx.Done():
					t.Fatal("no frame")
				case <-time.After(time.Millisecond):
				}
			}
			switch reason {
			case "caller":
				cancel()
			case "mTLS disconnect":
				ws.CloseNow()
			case "manager disconnect":
				r.manager.CloseNow()
			case "unpair":
				checkLab(t, r.Revoke("owner", r.binding.Device))
			case "oversize":
				checkLab(t, ws.Write(r.ctx, websocket.MessageBinary, previewImage(t, 961, 16)))
			case "truncated":
				checkLab(t, ws.Write(r.ctx, websocket.MessageBinary, []byte{0xff, 0xd8, 0xff, 0xd9}))
			case "text":
				checkLab(t, ws.Write(r.ctx, websocket.MessageText, []byte("{}")))
			}
			previewStopped(t, p)
			if reason == "text" {
				checkLab(t, r.acquire(r.binding.Capabilities))
				r.stop()
			}
		})
	}
}

func TestPreviewVersionAndBounds(t *testing.T) {
	for _, v := range []string{"pogo-win/16", "pogo-win-test/16", "pogo-win/017", "pogo-win/21", "pogo-win-test/17 "} {
		if SupportsPreview(v) {
			t.Fatalf("bad version %q", v)
		}
	}
	r := newRealtimeLab(t, "pogo-win/16")
	if _, err := r.OpenPreview(r.ctx, "owner", r.binding.Device, 1, 3); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	checkLab(t, r.acquire(r.binding.Capabilities))
	r.stop()
	valid := previewImage(t, 16, 2160)
	if !validPreviewJPEG(valid, 2160) || validPreviewJPEG(valid, 1440) {
		t.Fatal("quality bound")
	}
	for _, bad := range [][]byte{nil, valid[:len(valid)-1], bytes.Repeat(valid, 2), make([]byte, maxPreviewBytes+1), append(bytes.Clone(valid[:len(valid)-32]), 0xff, 0xd9)} {
		if validPreviewJPEG(bad, 2160) {
			t.Fatal("malformed JPEG")
		}
	}
}

func TestPreviewUnclaimedReplacementAndCancellation(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win/17")
	q, first := r.previewChallenge(r.ctx, 1, 1)
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	second, latest := r.previewChallenge(ctx, 2, 5)
	if out := <-first; out.p != nil || !errors.Is(out.err, ErrOffline) {
		t.Fatal("replaced pending request succeeded", out.err)
	}
	r.previewSocket(r.client, q, false)
	cancel()
	if out := <-latest; out.p != nil || !errors.Is(out.err, context.Canceled) {
		t.Fatal("canceled pending request succeeded", out.err)
	}
	r.previewSocket(r.client, second, false)
	p, _ := r.preview(r.ctx, 2, 5)
	p.Close()
	previewStopped(t, p)
}

func TestPreviewTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("waiting for the real device timeout")
	}
	// Neither an unanswered challenge nor a hung stream can extend its
	// lifetime via normal management traffic.
	unanswered := newRealtimeLab(t, "pogo-win/17")
	hung := newRealtimeLab(t, "pogo-win/17")
	q, pending := unanswered.previewChallenge(unanswered.ctx, 2, 5)
	p, _ := hung.preview(hung.ctx, 1, 1)
	select {
	case out := <-pending:
		if out.p != nil || !errors.Is(out.err, context.DeadlineExceeded) {
			t.Fatal("wrong challenge timeout", out.err)
		}
	case <-unanswered.ctx.Done():
		t.Fatal("challenge hung")
	}
	previewStopped(t, p)
	unanswered.previewSocket(unanswered.client, q, false)
	checkLab(t, hung.acquire(hung.binding.Capabilities))
	hung.stop()
}
