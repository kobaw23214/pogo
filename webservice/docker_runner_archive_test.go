package webservice

import (
	"archive/tar"
	"bytes"
	"io"
	"testing"
	"time"
)

// A compiled program needs its execute bit to start, and a build needs real
// modification times (Maven silently skips resources dated at the epoch). The
// runner keeps exactly those two things from an untrusted archive and nothing
// else: no set-user-ID, set-group-ID or sticky bit, owner, name or attribute.
func TestRuntimeArchiveKeepsOnlyExecuteBitAndModificationTime(t *testing.T) {
	modified := time.Date(2026, 11, 20, 8, 30, 15, 0, time.UTC)
	var input bytes.Buffer
	w := tar.NewWriter(&input)
	entries := []struct {
		name string
		kind byte
		mode int64
		time time.Time
		want int64
	}{
		{"bin", tar.TypeDir, 0700, modified, 0755},
		{"bin/owner", tar.TypeReg, 0100, modified, 0755},
		{"bin/group", tar.TypeReg, 0610, modified.Add(time.Hour), 0755},
		{"bin/other", tar.TypeReg, 0601, modified, 0755},
		{"bin/special", tar.TypeReg, 07755, modified, 0755},
		{"app.py", tar.TypeReg, 0600, modified, 0644},
		{"sticky", tar.TypeReg, 07666, modified, 0644},
		{"subsecond", tar.TypeReg, 0644, modified.Add(900 * time.Millisecond), 0644},
		{"undated", tar.TypeReg, 0644, time.Time{}, 0644},
	}
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: e.mode, ModTime: e.time, Uid: 4242, Gid: 4343, Uname: "someone", Gname: "somegroup",
			Format: tar.FormatPAX, AccessTime: modified, ChangeTime: modified, PAXRecords: map[string]string{"SCHILY.xattr.security.capability": "\x01\x02", "EXAMPLE.note": "kept?"}}
		if e.kind == tar.TypeReg {
			h.Size = 4
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.kind == tar.TypeReg {
			_, _ = w.Write([]byte("body"))
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := runtimeArchive(input.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*tar.Header{}
	reader := tar.NewReader(bytes.NewReader(output))
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = h
	}
	if root := got["."]; root == nil || root.Uid != 1000 || root.Mode != 0755 {
		t.Fatalf("archive root: %+v", root)
	}
	for _, e := range entries {
		h := got[e.name]
		if h == nil && e.kind == tar.TypeDir {
			h = got[e.name+"/"]
		}
		if h == nil {
			t.Errorf("%s is missing", e.name)
			continue
		}
		if h.Mode != e.want {
			t.Errorf("%s: mode %o, want %o", e.name, h.Mode, e.want)
		}
		want := e.time.Truncate(time.Second)
		if e.time.IsZero() {
			want = time.Unix(0, 0)
		}
		if !h.ModTime.Equal(want) {
			t.Errorf("%s: modified %s, want %s", e.name, h.ModTime.UTC(), want.UTC())
		}
		if h.Uid != 1000 || h.Gid != 1000 || h.Uname != "" || h.Gname != "" || len(h.PAXRecords) != 0 || !h.AccessTime.IsZero() || !h.ChangeTime.IsZero() {
			t.Errorf("%s: untrusted metadata kept: %+v", e.name, h)
		}
	}
}
