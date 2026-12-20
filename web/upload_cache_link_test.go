package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/yosukeno/pogo/tools"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// uploadAs posts one file to a conversation's attachments.
func uploadAs(t *testing.T, h *muHarness, bearer, sid, name string, data []byte) int {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(data)
	mw.Close()
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/api/sessions/"+sid+"/attachments", &buf)
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// What the host keeps beside the uploads — each conversation's ledger, the
// metadata and the picture descriptions by content hash, under uploads/.cache
// — does not follow a link a command left there.
//
// These were read and written by path with the server's permissions. A link
// under the ledger's name had the file it points at replaced by a list of
// upload paths on the next upload; a link under a metadata entry's name (the
// name is the hash of what is about to be uploaded, which whoever uploads it
// knows) had it replaced by the upload's metadata; a link under a description
// entry's name was read out and handed to the model as what the picture
// shows, before any helper was asked; and with .cache itself a link, entries
// were made, and swept, in the directory it points at.
func TestUploadBookkeepingDoesNotFollowLinksOutOfTheWorkspace(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("done")))
	bobRoot := h.mgr.UserRoot(h.psrv.localIdentity("bob").Scope)
	sid := h.createAs(aliceToken)
	cwd := h.session(sid).cwd
	cache := filepath.Join(cwd, UploadsDir, attachCacheDir)

	// bobs is a file of another account's, and still reports whether it is as
	// it was left.
	bobs := func(name, content string) (path string, still func(what string)) {
		t.Helper()
		path = filepath.Join(bobRoot, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path, func(what string) {
			t.Helper()
			if got, err := os.ReadFile(path); err != nil || string(got) != content {
				t.Errorf("%s: another account's file is now %q (%v)", what, got, err)
			}
		}
	}
	link := func(target, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	hashOf := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}

	// 1. The ledger's name and the metadata entry's name are links.
	picture := pngBytes2(t, 8, 6)
	ledgerTarget, ledgerStill := bobs("ledger-target.json", `{"bob":"ledger"}`)
	metaTarget, metaStill := bobs("meta-target.json", `{"bob":"meta"}`)
	link(ledgerTarget, uploadLedgerPath(cwd, sid))
	link(metaTarget, filepath.Join(cache, hashOf(picture)+".json"))
	if code := uploadAs(t, h, aliceToken, sid, "shot.png", picture); code != http.StatusOK {
		t.Fatalf("an upload: %d", code)
	}
	ledgerStill("an upload with the ledger's name a link")
	metaStill("an upload with its metadata entry's name a link")
	// The upload is still noted, in a file of the conversation's own.
	if refs := sessionUploadLedger(cwd, sid); len(refs) != 1 || refs[0] != ".pogo/uploads/shot.png" {
		t.Errorf("the ledger after the upload: %v", refs)
	}
	if info, err := os.Lstat(uploadLedgerPath(cwd, sid)); err != nil || !info.Mode().IsRegular() {
		t.Errorf("the ledger is not a file of its own: %v", err)
	}
	// A ledger that is a link is not read either: it lists nothing.
	if err := os.Remove(uploadLedgerPath(cwd, sid)); err != nil {
		t.Fatal(err)
	}
	listed, _ := bobs("listed.json", `[".pogo/uploads/shot.png"]`)
	link(listed, uploadLedgerPath(cwd, sid))
	if refs := sessionUploadLedger(cwd, sid); len(refs) != 0 {
		t.Errorf("a ledger that is a link was read: %v", refs)
	}
	if err := os.Remove(uploadLedgerPath(cwd, sid)); err != nil {
		t.Fatal(err)
	}

	// 2. A description entry's name is a link: what it points at is not the
	// picture's description, with no helper configured and with one.
	const secret = "BOB_PRIVATE_KEY_7f3a"
	secretPath, secretStill := bobs("secret.txt", secret+"\n")
	hash, err := attachmentHash(tools.FilesIn(cwd, cwd, false), cwd, ".pogo/uploads/shot.png")
	if err != nil {
		t.Fatal(err)
	}
	described := filepath.Join(cache, hash+".txt")
	link(secretPath, described)
	if text, _ := h.mgr.describeImage(context.Background(), cwd, ".pogo/uploads/shot.png"); strings.Contains(text, secret) {
		t.Errorf("another account's file was handed over as the picture's description")
	}
	calls := visionSeams2(t, "a blue rectangle", nil)
	if text, ok := h.mgr.describeImage(context.Background(), cwd, ".pogo/uploads/shot.png"); !ok || text != "a blue rectangle" {
		t.Errorf("the description with its entry's name a link: %q, %v", text, ok)
	}
	secretStill("a description written with its entry's name a link")
	// It is kept, in a file of its own, and the helper is not asked again.
	if info, err := os.Lstat(described); err != nil || !info.Mode().IsRegular() {
		t.Errorf("the description is not kept in a file of its own: %v", err)
	}
	if text, ok := h.mgr.describeImage(context.Background(), cwd, ".pogo/uploads/shot.png"); !ok || text != "a blue rectangle" || *calls != 1 {
		t.Errorf("the kept description: %q, %v, after %d calls to the helper", text, ok, *calls)
	}

	// 3. .cache itself is a link to a directory of another account's: nothing
	// is made there by an upload, and nothing there is swept when the
	// conversation is deleted.
	elsewhere := filepath.Join(bobRoot, "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	orphan := strings.Repeat("ab", 32) + ".json" // the shape of a cache entry no upload stands behind
	if err := os.WriteFile(filepath.Join(elsewhere, orphan), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(cache); err != nil {
		t.Fatal(err)
	}
	link(elsewhere, cache)
	if code := uploadAs(t, h, aliceToken, sid, "again.png", pngBytes2(t, 5, 7)); code != http.StatusOK {
		t.Fatalf("an upload with .cache a link: %d", code)
	}
	if code := func() int {
		resp := h.doAs(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"look","attachments":[".pogo/uploads/again.png"]}`)
		resp.Body.Close()
		return resp.StatusCode
	}(); code >= 300 {
		t.Fatalf("sending the upload: %d", code)
	}
	waitFor(t, 10*time.Second, func() bool {
		raw, _ := os.ReadFile(filepath.Join(h.mgr.cfg.SessionDir, sid+".jsonl"))
		return strings.Contains(string(raw), `"done"`) && !h.session(sid).Active()
	})
	resp := h.doAs(aliceToken, http.MethodDelete, "/api/sessions/"+sid, "")
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("deleting the conversation: %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(cwd, UploadsDir, "again.png")); !os.IsNotExist(err) {
		t.Errorf("the deleted conversation's own upload is still there: %v", err)
	}
	entries, _ := os.ReadDir(elsewhere)
	if len(entries) != 1 || entries[0].Name() != orphan {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("another account's directory behind the .cache link now holds %v, want only %s", names, orphan)
	}
}

// The sweep of the cache counts as content only a file that is there: a link
// under uploads/ is not hashed, so a cache entry is not kept or dropped by
// what a file elsewhere holds.
func TestTheCacheSweepDoesNotHashThroughALink(t *testing.T) {
	cwd := realTempDir(t)
	outside := filepath.Join(realTempDir(t), "elsewhere.txt")
	content := []byte("the content of a file elsewhere\n")
	if err := os.WriteFile(outside, content, 0o600); err != nil {
		t.Fatal(err)
	}
	uploads := filepath.Join(cwd, UploadsDir)
	cache := filepath.Join(uploads, attachCacheDir)
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(uploads, "probe.txt")); err != nil {
		t.Fatal(err)
	}
	own := []byte("an upload of the conversation's own\n")
	if err := os.WriteFile(filepath.Join(uploads, "own.txt"), own, 0o644); err != nil {
		t.Fatal(err)
	}
	entry := func(data []byte) string {
		sum := sha256.Sum256(data)
		return filepath.Join(cache, hex.EncodeToString(sum[:])+".json")
	}
	for _, data := range [][]byte{content, own} {
		if err := os.WriteFile(entry(data), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sweepUploadCache(cwd)
	if _, err := os.Stat(entry(own)); err != nil {
		t.Errorf("the entry of a file that is there was swept: %v", err)
	}
	if _, err := os.Stat(entry(content)); !os.IsNotExist(err) {
		t.Errorf("an entry was kept because a file elsewhere, behind a link, has that content")
	}
}
