package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type overviewRefs []ReadAttachment

func (r overviewRefs) ReadAttachments() []ReadAttachment { return r }
func (overviewRefs) ResolveReadAttachment(string) (string, func([sha256.Size]byte) bool) {
	return "", nil
}

func TestWorkspaceOverviewListings(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, ".pogo/memory/note.md", "private")
	write(t, dir, ".pogo/uploads/.cache/data.json", "private")
	access := &FileAccess{Root: dir, Confine: true, Workspace: &WorkspaceContext{Type: "agent"}}
	for _, handles := range []bool{true, false} {
		ls := &Ls{Cwd: dir, FileAccess: access, handles: handles}
		read := &Read{Cwd: dir, FileAccess: access, handles: handles}
		for _, tool := range []Tool{ls, read} {
			res, err := tool.Execute(t.Context(), json.RawMessage(`{"path":"."}`))
			if err != nil || !strings.Contains(res.Text, ".pogo/\n\n[工作区概览] 本层有 0 个项目文件、0 个项目目录") || !strings.Contains(res.Text, "附件区暂无文件") || strings.Contains(res.Text, "note.md") {
				t.Fatalf("workspace listing %s: %q %v", tool.Name(), res.Text, err)
			}
		}
	}
	write(t, dir, ".github/workflows/test.yaml", "")
	write(t, dir, ".env", "")
	write(t, dir, ".pogo/uploads/user.txt", "")
	ls := &Ls{Cwd: dir, FileAccess: access}
	res, err := ls.Execute(t.Context(), json.RawMessage(`{}`))
	if err != nil || !strings.Contains(res.Text, "1 个项目文件、1 个项目目录") || !strings.Contains(res.Text, "顶层有 1 个文件") || res.Details.(LsDetails).Entries != 3 {
		t.Fatalf("wrong counts: %#v %v", res, err)
	}
	if res, err := ls.Execute(t.Context(), json.RawMessage(`{"limit":1}`)); err != nil || strings.Contains(res.Text, "工作区概览") || !res.Details.(LsDetails).Truncated {
		t.Fatalf("limited listing made definitive claims: %#v, %v", res, err)
	}
	if res, err := (&Ls{Cwd: dir}).Execute(t.Context(), json.RawMessage(`{}`)); err != nil || strings.Contains(res.Text, "工作区概览") {
		t.Fatalf("plain ls changed: %s %v", res.Text, err)
	}
}

func TestWorkspaceInfoScopeAndBounds(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	write(t, dir, ".pogo/memory/memo.md", "private")
	write(t, dir, ".pogo/uploads/new.txt", "private")
	write(t, dir, ".pogo/uploads/.cache/internal.json", "private")
	write(t, dir, "uploads/old.txt", "private")
	write(t, dir, "uploads/project.txt", "private")
	write(t, dir, "reports/output.html", "private")
	write(t, dir, "src/project.go", "private")
	write(t, dir, ".env", "private")
	write(t, dir, ".github/file", "private")
	outside := write(t, root, "other/secret.txt", "private")
	if err := os.Symlink(outside, filepath.Join(dir, ".pogo/uploads/link")); err != nil {
		t.Fatal(err)
	}
	refs := overviewRefs{{"new-id", ".pogo/uploads/new.txt"}, {"", "uploads/old.txt"}, {"stale", "uploads/deleted.txt"}, {"unsafe", ".pogo/uploads/link"}, {"internal", ".pogo/uploads/.cache/internal.json"}, {"not-attachment", "src/project.go"}}
	access := &FileAccess{Root: root, Confine: true, FullAccess: func() bool { return true }, Workspace: &WorkspaceContext{Type: "custom", Role: "agent"}}
	for _, handles := range []bool{true, false} {
		tool := &WorkspaceInfo{cwd: dir, access: access, attachments: refs, handles: handles}
		for _, args := range []string{`{"path":".."}`, "null", "[]", "{}{}"} {
			if _, err := tool.Execute(t.Context(), json.RawMessage(args)); err == nil {
				t.Fatal("accepted", args)
			}
		}
		res, err := tool.Execute(t.Context(), json.RawMessage(`{}`))
		var got workspaceOverview
		if err != nil || json.Unmarshal([]byte(res.Text), &got) != nil {
			t.Fatal(err, res.Text)
		}
		if got.Cwd != "." || got.Location != "project" || len(got.Attachments) != 2 || got.Attachments[0].ID != "new-id" || got.Attachments[1].Path != "uploads/old.txt" || len(got.Reports) != 1 || got.Reports[0] != "reports/output.html" || strings.Contains(res.Text, "private") || strings.Contains(res.Text, "secret.txt") {
			t.Fatalf("unexpected overview %s", res.Text)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	tool := &WorkspaceInfo{cwd: dir, access: access}
	if _, err := tool.Execute(ctx, json.RawMessage(`{}`)); err != context.Canceled {
		t.Fatal(err)
	}
	for i := 0; i < 501; i++ {
		write(t, dir, "file-"+strconv.Itoa(i), "")
	}
	res, err := tool.Execute(t.Context(), json.RawMessage(`{}`))
	var got workspaceOverview
	if err != nil || json.Unmarshal([]byte(res.Text), &got) != nil || !got.Truncated || len(got.Entries) != 40 || got.Counts.Files != 502 || len(res.Text) > 16<<10 {
		t.Fatal(err, res.Text)
	}
	access.Root = t.TempDir()
	if _, err := tool.Execute(t.Context(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("escaped the workspace boundary")
	}
}

func TestWorkspaceInfoDoesNotFollowOptionalLinks(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	write(t, other, "uploads/secret.txt", "private")
	write(t, other, "secret.html", "private")
	for _, name := range []string{"reports", ".pogo"} {
		if err := os.Symlink(other, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	access := &FileAccess{Root: root, Confine: true, Workspace: &WorkspaceContext{}}
	for _, tool := range []Tool{&WorkspaceInfo{cwd: root, access: access, handles: true}, &Ls{Cwd: root, FileAccess: access, handles: true}} {
		res, err := tool.Execute(t.Context(), json.RawMessage(`{}`))
		if err != nil || strings.Contains(res.Text, "secret") || strings.Contains(res.Text, "顶层有 1 个文件") {
			t.Fatalf("redirected folder was followed: %v %s", err, res.Text)
		}
	}
}
