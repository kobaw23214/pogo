package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Each account sets its own avatar; every signed-in account sees it; the
// file must be a raster image (SVG and text are refused), at most 1 MB; a
// replacement is a new version; removing it brings the initial back.
func TestAccountAvatars(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("ok")))
	alice, bob := h.alice(t), h.bob(t)

	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 200, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	picture := buf.String()

	put := func(bearer, body string) (int, map[string]any) {
		t.Helper()
		resp := h.doAs(bearer, http.MethodPut, "/api/me/avatar", body)
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	index := func(bearer string) map[string]float64 {
		t.Helper()
		resp := h.doAs(bearer, http.MethodGet, "/api/avatars", "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("avatar index: %d", resp.StatusCode)
		}
		var out struct {
			Avatars map[string]float64 `json:"avatars"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Avatars
	}

	code, out := put(alice, picture)
	if code != http.StatusOK || out["version"] == nil {
		t.Fatalf("alice uploads: %d %v", code, out)
	}
	first := out["version"].(float64)
	if got := index(bob); len(got) != 1 || got["alice"] != first {
		t.Fatalf("index as bob = %v, want alice only at %v", got, first)
	}

	// Any account reads it, typed and not sniffable as anything else.
	resp := h.doAs(bob, http.MethodGet, "/api/avatars/alice", "")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" || string(body) != picture {
		t.Fatalf("bob reads alice's avatar: %d %q %q (%d bytes)", resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("X-Content-Type-Options"), len(body))
	}
	for _, path := range []string{"/api/avatars/bob", "/api/avatars/nobody"} {
		resp := h.doAs(alice, http.MethodGet, path, "")
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s: %d, want 404", path, resp.StatusCode)
		}
	}
	resp = h.doAs("", http.MethodGet, "/api/avatars", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous index: %d, want 401", resp.StatusCode)
	}

	// Only raster images, and not too large; a refused upload changes nothing.
	for _, bad := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"just some text",
	} {
		if code, out := put(alice, bad); code != http.StatusUnsupportedMediaType || out["code"] != "avatar_type" {
			t.Fatalf("upload %.20q: %d %v, want 415 avatar_type", bad, code, out)
		}
	}
	if code, out := put(alice, picture+strings.Repeat("\x00", avatarMaxBytes)); code != http.StatusRequestEntityTooLarge || out["code"] != "avatar_too_large" {
		t.Fatalf("oversized upload: %d %v, want 413 avatar_too_large", code, out)
	}
	if got := index(alice); got["alice"] != first {
		t.Fatalf("a refused upload moved the version: %v", got)
	}

	// A replacement is a new version.
	if code, out := put(alice, picture); code != http.StatusOK || out["version"].(float64) == first {
		t.Fatalf("replacement: %d %v, want a new version", code, out)
	}

	// Removing it: gone from the index and the URL.
	resp = h.doAs(alice, http.MethodDelete, "/api/me/avatar", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove: %d, want 204", resp.StatusCode)
	}
	if got := index(bob); len(got) != 0 {
		t.Fatalf("index after removal = %v", got)
	}
	resp = h.doAs(bob, http.MethodGet, "/api/avatars/alice", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("removed avatar: %d, want 404", resp.StatusCode)
	}
}
