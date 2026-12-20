package computeruse

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

const (
	DiscoveryPath          = "/.well-known/awesomedive"
	AwesomeDiveSubprotocol = "awesomedive.v1"
)

// DiscoveryHandler provides static, public metadata for the pinned device
// origin. Capabilities describe the server, never a grant to access a device.
// ListenWithServerName installs this before enrollment on its TLS listener.
func DiscoveryHandler(name string) (http.Handler, error) {
	if name == "" || strings.TrimSpace(name) != name || !utf8.ValidString(name) ||
		utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return nil, errors.New("expected a trimmed, printable server name of 1–64 characters")
	}
	data, err := json.Marshal(struct {
		Protocol     string   `json:"protocol"`
		Versions     []string `json:"versions"`
		Server       string   `json:"server"`
		Capabilities []string `json:"capabilities"`
	}{
		Protocol:     "awesomedive",
		Versions:     []string{AwesomeDiveSubprotocol},
		Server:       name,
		Capabilities: []string{"pairing", "management", "control", "frames", "preview", "dive_display"},
	})
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.TLS == nil || r.URL.EscapedPath() != DiscoveryPath || r.URL.RawQuery != "" || r.URL.ForceQuery ||
			r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("X-Forwarded-Client-Cert") != "" {
			http.Error(w, "invalid discovery request", http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "expected GET", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}), nil
}

// Discovery selects one exact wire token before the upgrade. A peer cannot
// supply a fallback list, repeat the header or switch profiles mid-session.
func deviceSubprotocol(h http.Header) string {
	values := h.Values("Sec-WebSocket-Protocol")
	if len(values) == 1 && (values[0] == AwesomeDiveSubprotocol || values[0] == protocol.Subprotocol) {
		return values[0]
	}
	return ""
}
