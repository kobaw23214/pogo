package webservice

import (
	"context"
	"testing"
	"time"
)

// What an Agent reads of a preview it started: the build run of a candidate,
// and what the running candidate prints. Only the account the preview runs
// for reads them, and nothing that is not a preview is read this way.
func TestAPreviewsBuildAndLogsAreReadForItsAccount(t *testing.T) {
	m, s, _, _ := previewFixture(t)
	ctx := context.Background()
	if page, err := m.WorkspacePreviewLogs(ctx, s.Owner, previewTestID, "", 0); err == nil {
		t.Fatalf("a preview that was never reserved has logs: %+v", page)
	}
	if err := m.ReserveWorkspacePreview(ctx, s.Owner, previewTestID, time.Now().Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if page, err := m.WorkspacePreviewLogs(ctx, s.Owner, previewTestID, "", 0); err != nil || !page.EOF || page.Text != "" {
		t.Fatalf("before a candidate runs: %+v %v", page, err)
	}
	run, err := m.BuildWorkspacePreview(ctx, s, previewTestID, appSpec("app"), "first")
	if err != nil {
		t.Fatal(run, err)
	}
	page, err := m.WorkspacePreviewLogs(ctx, s.Owner, previewTestID, "", 4096)
	if err != nil || page.Text != "fixture output" {
		t.Fatalf("the running candidate's logs: %+v %v", page, err)
	}
	if _, err := m.WorkspacePreviewLogs(ctx, "someone-else", previewTestID, "", 0); err == nil {
		t.Fatal("another account read the preview's logs")
	}
	got, err := m.WorkspacePreviewBuild(s.Owner, previewTestID, run.ID)
	if err != nil || got.ID != run.ID || got.State != RunSucceeded {
		t.Fatalf("%+v %v", got, err)
	}
	for name, read := range map[string]func() error{
		"another account": func() error { _, err := m.WorkspacePreviewBuild("someone-else", previewTestID, run.ID); return err },
		"not a preview":   func() error { _, err := m.WorkspacePreviewBuild(s.Owner, "ws_1", run.ID); return err },
		"no account":      func() error { _, err := m.WorkspacePreviewBuild("", previewTestID, run.ID); return err },
		"another run": func() error {
			_, err := m.WorkspacePreviewBuild(s.Owner, previewTestID, "bld_00000000000000000000000000000000")
			return err
		},
	} {
		if read() == nil {
			t.Errorf("%s: read", name)
		}
	}
	if err := m.StopWorkspacePreview(ctx, s.Owner, previewTestID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.WorkspacePreviewLogs(ctx, s.Owner, previewTestID, "", 0); err == nil {
		t.Fatal("a stopped preview has logs")
	}
}
