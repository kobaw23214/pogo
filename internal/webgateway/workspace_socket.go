package webgateway

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nhooyr.io/websocket"
)

// Only the authenticated Pogo-origin shell reaches this endpoint. Apply the
// same per-connection cancellation and ACL rechecks as streamed HTTP. Bridge
// two fresh handshakes so browser/session headers never reach the runtime.
func (r *Router) proxyPreviewSocket(ctx context.Context, w http.ResponseWriter, req *http.Request, target url.URL, rawPath string) {
	target.Scheme = "ws"
	target.Path, _ = url.PathUnescape("/" + rawPath)
	target.RawPath = "/" + rawPath
	target.RawQuery = req.URL.RawQuery
	var protocols []string
	for _, field := range req.Header.Values("Sec-Websocket-Protocol") {
		for _, p := range strings.Split(field, ",") {
			if p = strings.TrimSpace(p); p != "" {
				protocols = append(protocols, p)
			}
		}
	}
	client := &http.Client{Transport: r.appTransport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	dialCtx, stopDial := context.WithTimeout(ctx, 5*time.Second)
	up, _, err := websocket.Dial(dialCtx, target.String(), &websocket.DialOptions{HTTPClient: client, Subprotocols: protocols})
	stopDial()
	if err != nil {
		http.Error(w, "application socket unavailable", http.StatusBadGateway)
		return
	}
	defer up.CloseNow()
	var selected []string
	if negotiated := up.Subprotocol(); negotiated != "" {
		selected = []string{negotiated}
	}
	down, err := websocket.Accept(w, req, &websocket.AcceptOptions{Subprotocols: selected})
	if err != nil {
		return
	}
	defer down.CloseNow()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	up.SetReadLimit(-1)
	down.SetReadLimit(-1)
	pipe := func(src, dst *websocket.Conn) {
		defer cancel()
		for {
			kind, reader, err := src.Reader(ctx)
			if err != nil {
				return
			}
			writer, err := dst.Writer(ctx, kind)
			if err != nil {
				return
			}
			if _, err = io.Copy(writer, reader); err != nil {
				return
			}
			if err = writer.Close(); err != nil {
				return
			}
		}
	}
	finished := make(chan struct{})
	go func() { defer close(finished); pipe(down, up) }()
	pipe(up, down)
	<-finished
}
