package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

// Exercise the real API + device TLS listener without a user's desktop.
func previewRequest(t *testing.T, ctx context.Context, h *harness, device, body string) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(ctx, "POST", h.srv.URL+"/api/computers/"+device+"/preview", strings.NewReader(body))
	checkComputer(t, err)
	r.Header.Set("Authorization", "Bearer "+h.token)
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestComputerPreviewAuthorization(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/16")
	a, _ := computerSession(t, h)
	valid := studioBody(previewOptions{Agent: a.ID, Quality: 2, FPS: 5})
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"old client", 426, valid},
		{"wrong agent", 403, studioBody(previewOptions{Agent: "missing", Quality: 2, FPS: 5})},
		{"unsupported fps", 400, studioBody(previewOptions{Agent: a.ID, Quality: 2, FPS: 100})},
		{"bad quality", 400, studioBody(previewOptions{Agent: a.ID, Quality: 4, FPS: 5})},
		{"no control fields", 400, strings.TrimSuffix(valid, "}") + `,"control":true}`},
		{"query", 400, valid}, {"unauthenticated", 401, valid}, {"cross-site", 403, valid}, {"form", 415, valid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := previewRequest(t, d.ctx, h, d.device, tc.body)
			switch tc.name {
			case "query":
				req.URL.RawQuery = "fps=5"
			case "unauthenticated":
				req.Header.Del("Authorization")
			case "cross-site":
				req.Header.Set("Sec-Fetch-Site", "cross-site")
			case "form":
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			resp, err := h.srv.Client().Do(req)
			checkComputer(t, err)
			computerRead(t, resp, tc.status, nil)
		})
	}
}

func TestComputerPreviewStream(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "test-only")
	d := newComputerLab(t)
	h, capture := newStudioHarness(t, nil, d.enable, enableRealtimeVision)
	d.connectVersion(h, "pogo-win/17")
	a, _ := computerSession(t, h)
	var catalog struct {
		Devices []computerRow `json:"devices"`
	}
	computerRead(t, h.do("GET", "/api/computers", ""), 200, &catalog)
	if len(catalog.Devices) != 1 || !catalog.Devices[0].PreviewCapable || !catalog.Devices[0].FullDesktop {
		t.Fatal("preview not advertised")
	}
	ctx, cancel := context.WithCancel(d.ctx)
	defer cancel()
	req := previewRequest(t, ctx, h, d.device, studioBody(previewOptions{Agent: a.ID, Quality: 3, FPS: 10}))
	type result struct {
		r   *http.Response
		err error
	}
	done := make(chan result, 1)
	go func() { resp, err := h.srv.Client().Do(req); done <- result{resp, err} }()
	q := d.read("preview.open")
	wire, err := protocol.Encode(q)
	checkComputer(t, err)
	var options previewOptions
	checkComputer(t, json.Unmarshal(wire, &options))
	if options.FPS != 10 || options.Quality != 3 || options.Agent != "" {
		t.Fatal("wrong device options")
	}
	ws, _, err := websocket.Dial(d.ctx, "wss://"+strings.TrimPrefix(d.cu.Endpoint, "https://")+"/node/v1/preview",
		&websocket.DialOptions{HTTPClient: d.transport, Subprotocols: []string{protocol.Subprotocol}})
	checkComputer(t, err)
	defer ws.CloseNow()
	b, err := json.Marshal(map[string]string{"type": "preview.hello", "id": q.ID, "conn": q.Conn})
	checkComputer(t, err)
	checkComputer(t, ws.Write(d.ctx, websocket.MessageText, b))
	kind, b, err := ws.Read(d.ctx)
	checkComputer(t, err)
	var answer protocol.Message
	checkComputer(t, json.Unmarshal(b, &answer))
	if kind != websocket.MessageText || answer.Type != "preview.ready" || answer.ID != q.ID || answer.Conn != q.Conn {
		t.Fatal("invalid preview handshake")
	}
	var resp *http.Response
	for i := range 2 {
		var buf bytes.Buffer
		im := image.NewRGBA(image.Rect(0, 0, 200, 120))
		im.SetRGBA(40, 52, color.RGBA{R: uint8(255 * i), A: 255})
		checkComputer(t, jpeg.Encode(&buf, im, nil))
		checkComputer(t, ws.Write(d.ctx, websocket.MessageBinary, buf.Bytes()))
		if resp == nil {
			select {
			case z := <-done:
				checkComputer(t, z.err)
				resp = z.r
			case <-d.ctx.Done():
				t.Fatal("no first frame")
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") || resp.Header.Get("Content-Type") != "application/octet-stream" || resp.Header.Get("X-Accel-Buffering") != "no" {
				t.Fatalf("non streaming response: %d", resp.StatusCode)
			}
		}
		var size uint32
		checkComputer(t, binary.Read(resp.Body, binary.BigEndian, &size))
		if int(size) != buf.Len() {
			t.Fatal("wrong frame length")
		}
		pixels := make([]byte, size)
		_, err = io.ReadFull(resp.Body, pixels)
		checkComputer(t, err)
		if !bytes.Equal(pixels, buf.Bytes()) {
			t.Fatal("corrupted frame")
		}
		if i == 0 {
			time.Sleep(150 * time.Millisecond)
		}
	}
	if systems, _, _, _ := capture.snapshot(); len(systems) != 0 {
		t.Fatal("preview called the model")
	}
	list, err := d.cu.List(d.principal)
	checkComputer(t, err)
	if len(list) != 1 || list[0].Busy || list[0].ControlConnected {
		t.Fatal("preview acquired control")
	}
	computerRead(t, h.do("POST", "/api/logout", ""), 200, nil)
	if _, err = resp.Body.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal("stream not released after logout", err)
	}
}
