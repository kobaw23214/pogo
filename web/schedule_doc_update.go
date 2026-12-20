package web

// Keeping a document current (docs/work-report.md, phase seven; research
// priority 4): a scheduled task of an Agent that updates one document of its
// workspace on a schedule, and never overwrites what a person changed in it.
//
// The task's prompt opens with the line the page writes (docUpdateMarker)
// naming the document by its path in the run's workspace. The run is told
// to read the document and write the whole updated one to its draft, never
// to the document itself. When the run is done, the host puts the draft in
// its place, but only when the document is as it was when the run began: a
// person who changed it meanwhile keeps their version, and the update is
// kept beside it ("<name>.update-<time><ext>") for them to look at. The
// version the update replaced is kept, once, for going back.
//
// Every path is opened through an os.Root on the workspace: nothing outside
// it is read or written, links included.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

const (
	// docUpdateMarker opens a document task's prompt, followed by the path.
	docUpdateMarker = "定期更新文档："
	// docUpdateDir holds a run's draft and the version an update replaced.
	docUpdateDir = ".pogo/doc-updates"
	// docUpdateMax is the largest document an update writes.
	docUpdateMax = 8 << 20
)

// docUpdateTarget is the document a task keeps current, from its prompt's
// first line: a clean path inside the workspace, not in its .pogo folder.
func docUpdateTarget(prompt string) (string, bool) {
	first, _, _ := strings.Cut(prompt, "\n")
	rest, ok := strings.CutPrefix(strings.TrimSpace(first), docUpdateMarker)
	if !ok {
		return "", false
	}
	p := strings.TrimSpace(rest)
	if p == "" || len(p) > 300 || strings.ContainsAny(p, "\\\x00") || path.IsAbs(p) || path.Clean(p) != p || p == "." ||
		strings.HasPrefix(p, "../") || p == ".." || p == ".pogo" || strings.HasPrefix(p, ".pogo/") {
		return "", false
	}
	return p, true
}

// docUpdateDraft is where a run writes the updated document.
func docUpdateDraft(target string) string { return docUpdateDir + "/" + target }

// docDigest is the document's digest, or "" when there is none.
func docDigest(root *os.Root, p string) (string, error) {
	raw, err := root.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// docUpdateRun is one run of a document task: what the document was when it
// began.
type docUpdateRun struct {
	target, before string
}

// beginDocUpdate notes the document as the run begins, for a task that
// keeps one current; nil for any other task.
func beginDocUpdate(prompt, workspace string) (*docUpdateRun, error) {
	target, ok := docUpdateTarget(prompt)
	if !ok {
		return nil, nil
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	before, err := docDigest(root, target)
	if err != nil {
		return nil, err
	}
	return &docUpdateRun{target: target, before: before}, nil
}

// finish puts the run's draft in, or keeps it beside the document when a
// person changed the document during the run. It says what it did, for the
// run's summary; an error is the run's failure.
func (u *docUpdateRun) finish(workspace string, now time.Time) (string, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	draftPath := docUpdateDraft(u.target)
	draft, err := root.ReadFile(draftPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("这一轮没有写出更新（应写到 %s），%s 没有动", draftPath, u.target)
	}
	if err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(draft)) == 0 {
		return "", fmt.Errorf("这一轮写出的更新是空的，%s 没有动", u.target)
	}
	if len(draft) > docUpdateMax {
		return "", fmt.Errorf("这一轮写出的更新超过 %d MB，%s 没有动", docUpdateMax>>20, u.target)
	}
	now = now.In(time.Local)
	after, err := docDigest(root, u.target)
	if err != nil {
		return "", err
	}
	if after != u.before {
		// A person changed the document while the run worked on it: theirs
		// stays, and the update is kept beside it for them to look at.
		beside, err := freeBeside(root, u.target, now)
		if err == nil {
			err = root.WriteFile(beside, draft, 0o644)
		}
		if err == nil {
			err = root.Remove(draftPath)
		}
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s 在这一轮里被人改过，没有覆盖；这次的更新另存为 %s", u.target, beside), nil
	}
	if dir := path.Dir(u.target); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}
	previous := ""
	if u.before != "" {
		old, err := root.ReadFile(u.target)
		if err != nil {
			return "", err
		}
		previous = draftPath + ".previous"
		if err := root.WriteFile(previous, old, 0o600); err != nil {
			return "", err
		}
	}
	// Written whole beside it, then put in its place in one step.
	tmp := draftPath + ".writing"
	if err := root.WriteFile(tmp, draft, 0o644); err != nil {
		return "", err
	}
	if err := root.Rename(tmp, u.target); err != nil {
		_ = root.Remove(tmp)
		return "", err
	}
	if err := root.Remove(draftPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if previous == "" {
		return fmt.Sprintf("已写好 %s", u.target), nil
	}
	return fmt.Sprintf("已更新 %s（上一版留在 %s）", u.target, previous), nil
}

// freeBeside is a name beside the document for an update not put in:
// "notes.update-20261203-1700.md", with "-2", "-3"… when taken.
func freeBeside(root *os.Root, target string, now time.Time) (string, error) {
	dir, name := path.Split(target)
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	base := dir + stem + ".update-" + now.Format("20060102-1504")
	for n := 1; n < 100; n++ {
		p := base + ext
		if n > 1 {
			p = fmt.Sprintf("%s-%d%s", base, n, ext)
		}
		if _, err := root.Stat(p); errors.Is(err, fs.ErrNotExist) {
			return p, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", errors.New("文档旁边放不下更多的更新")
}
