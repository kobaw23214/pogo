package web

import (
	"bytes"
	"github.com/yosukeno/pogo/tools"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An attachment is not read through a link out of the workspace, and an
// upload is not written through one.
//
// Attachment paths were checked by their spelling only. A link a command of
// the conversation's own left under uploads/ was followed: sent as an
// attachment it put the file it points at — another account's, or the
// server's own account file — into the prompt and the transcript; and with
// uploads/ itself a link, an upload was written into the directory it points
// at.
func TestAttachmentsDoNotFollowLinksOutOfTheWorkspace(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("done")))
	bobRoot := h.mgr.UserRoot(h.psrv.localIdentity("bob").Scope)
	// Bob's picture: an image is what a message carries whole, as it is sent.
	picture := pngBytes2(t, 8, 6)
	if err := os.WriteFile(filepath.Join(bobRoot, "secret.png"), picture, 0o600); err != nil {
		t.Fatal(err)
	}
	sid := h.createAs(aliceToken)
	cwd := h.session(sid).cwd
	transcript := func() string {
		raw, _ := os.ReadFile(filepath.Join(h.mgr.cfg.SessionDir, sid+".jsonl"))
		return string(raw)
	}
	send := func(body string) int {
		t.Helper()
		resp := h.doAs(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", body)
		resp.Body.Close()
		if resp.StatusCode < 300 {
			waitFor(t, 10*time.Second, func() bool { return strings.Contains(transcript(), `"done"`) })
		}
		return resp.StatusCode
	}
	upload := func(name string, data []byte) int {
		t.Helper()
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", name)
		fw.Write(data)
		mw.Close()
		req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/api/sessions/"+sid+"/attachments", &buf)
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := h.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// 1. A link under uploads/ to another account's file is not an attachment,
	// in either shape a message names its attachments in.
	uploads := filepath.Join(cwd, UploadsDir)
	if err := os.MkdirAll(uploads, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(bobRoot, "secret.png"), filepath.Join(uploads, "leak.png")); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"prompt":"what is in it","attachments":[".pogo/uploads/leak.png"]}`,
		`{"parts":[{"type":"text","text":"what is in it"},{"type":"file","path":".pogo/uploads/leak.png"}]}`,
	} {
		if code := send(body); code < 400 {
			t.Errorf("a message attaching a link out of the workspace was accepted: %d (%s)", code, body)
		}
		if strings.Contains(transcript(), "leak.png") {
			t.Fatalf("the picture the link points at went into the conversation (%s)", body)
		}
	}
	if _, err := attachmentDataURL(tools.FilesIn(cwd, cwd, false), cwd, ".pogo/uploads/leak.png"); err == nil {
		t.Errorf("the picture the link points at was read for the model")
	}
	// An ordinary upload is still an attachment.
	if code := upload("shot.png", picture); code != http.StatusOK {
		t.Fatalf("an ordinary upload: %d", code)
	}
	if code := send(`{"prompt":"and this","attachments":[".pogo/uploads/shot.png"]}`); code >= 300 {
		t.Errorf("a message attaching an ordinary upload: %d", code)
	}

	// 2. A name under uploads/ that is a link is a name taken, not a place to
	// write through: the upload lands beside it.
	target := filepath.Join(bobRoot, "planted.png")
	if err := os.Symlink(target, filepath.Join(uploads, "plan.png")); err != nil {
		t.Fatal(err)
	}
	if code := upload("plan.png", picture); code != http.StatusOK {
		t.Errorf("an upload whose name is taken by a link: %d", code)
	}
	if _, err := os.Lstat(target); err == nil {
		t.Errorf("the upload was written through the link, into another account's workspace")
	}

	// 3. With uploads/ itself a link, nothing is written where it points.
	if err := os.RemoveAll(uploads); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bobRoot, uploads); err != nil {
		t.Fatal(err)
	}
	if code := upload("drop.png", picture); code != http.StatusBadRequest {
		t.Errorf("an upload with uploads/ a link out of the workspace: %d, want 400", code)
	}
	entries, _ := os.ReadDir(bobRoot)
	for _, e := range entries {
		if e.Name() != "secret.png" {
			t.Errorf("something was left in another account's workspace: %s", e.Name())
		}
	}
}
