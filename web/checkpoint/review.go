package checkpoint

import (
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/internal/workspacepaths"
	"github.com/yosukeno/pogo/session"
)

const (
	maxReviewCandidates = 8192
	maxReviewListing    = 1 << 20
	maxReviewFiles      = 256
	maxReviewPathBytes  = 64 << 10
	maxReviewFile       = 4 << 20
	maxReviewBytes      = 32 << 20
	noBlob              = "0000000000000000000000000000000000000000"
)

var errListingLimit = errors.New("review path listing exceeds budget")

var ErrChanged = errors.New("file changed since this edit")

type Receipt struct{ Before, After string }

// A receipt chain breaks when another writer intervenes between two edits.
func (r Receipt) Then(next Receipt) Receipt {
	if r.After == "" {
		return next
	}
	if r.After != next.Before {
		return Receipt{After: next.After}
	}
	return Receipt{Before: r.Before, After: next.After}
}

// CaptureReview stages only exact, bounded working files into the private
// shadow index. The second workspace enumeration is needed only for opaque
// tools such as Bash, whose output cannot authoritatively name their writes.
func (r *ShadowRepo) CaptureReview(base, end, folder string, receipts map[string]Receipt, opaque bool, allow func(string) bool) (*session.TurnReview, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	before, err := r.resolve(base)
	if err != nil {
		return nil, err
	}
	out := &session.TurnReview{Before: base, After: end, Files: []session.ReviewFile{}}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	legacy := workspacepaths.NewLegacyFilter(root)
	var candidates []string
	var pathBytes int
	seen := map[string]bool{}
	add := func(p string) {
		if !fs.ValidPath(p) || p == "." || seen[p] || checkpointMetadata(p) {
			return
		}
		if owned, err := legacy.Contains(p); err != nil {
			out.Truncated = true
			return
		} else if owned {
			return
		}
		if len(candidates) >= maxReviewFiles || pathBytes+len(p) > maxReviewPathBytes {
			out.Truncated = true
			return
		}
		if !allow(p) {
			return
		}
		seen[p] = true
		pathBytes += len(p)
		candidates = append(candidates, p)
	}
	native := make([]string, 0, len(receipts))
	for p := range receipts {
		native = append(native, p)
	}
	sort.Strings(native)
	for _, p := range native {
		add(p)
	}
	if opaque {
		scope := "."
		if folder != "" {
			scope = folder
		}
		diff, err := runShadowGitLimited(nil, "", maxReviewListing, "--git-dir="+r.dir, "--work-tree="+r.root, "--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", before, "--", scope)
		if errors.Is(err, errListingLimit) {
			out.Truncated = true
		} else if err != nil {
			return nil, err
		}
		for _, p := range nulPaths(diff) {
			add(p)
		}
		others, err := r.untrackedFiles(nil, scope)
		if errors.Is(err, errListingLimit) {
			out.Truncated = true
		} else if err != nil {
			return nil, err
		}
		for _, p := range others {
			add(p)
		}
	}
	if len(candidates) == 0 {
		return out, nil
	}

	// check-ignore reports even explicitly named untracked files a write tool
	// mentioned. Never pull ignored files into history merely for review.
	ignoredRaw, err := runShadowGit(inputPaths(candidates), "", "--git-dir="+r.dir, "--work-tree="+r.root, "check-ignore", "--non-matching", "--verbose", "-z", "--stdin")
	// Exit 1: no paths ignored. Other failures must not expose omitted files.
	if err != nil && !gitExitOne(err) {
		return nil, err
	}
	ignored := map[string]bool{}
	fields := nulPaths(ignoredRaw)
	for len(fields) >= 4 {
		if fields[2] != "" && !strings.HasPrefix(fields[2], "!") {
			ignored[fields[3]] = true
		}
		fields = fields[4:]
	}
	var index bytes.Buffer
	afterBytes := map[string]int64{}
	kept := make([]string, 0, len(candidates))
	var used int64
	for _, p := range candidates {
		if ignored[p] {
			continue
		}
		mode, data, err := readRegular(root, p, min(int64(maxReviewFile), int64(maxReviewBytes)-used))
		if err != nil {
			out.Truncated = true
			continue
		}
		oid := noBlob
		if mode != "000000" {
			used += int64(len(data))
			raw, err := runShadowGit(bytes.NewReader(data), "", "--git-dir="+r.dir, "hash-object", "-w", "--stdin")
			if err != nil {
				return nil, err
			}
			oid = strings.TrimSpace(raw)
		}
		fmt.Fprintf(&index, "%s %s\t%s%c", mode, oid, p, 0)
		afterBytes[p] = int64(len(data))
		kept = append(kept, p)
	}
	if len(kept) == 0 {
		return out, nil
	}
	if _, err = runShadowGit(&index, "", "--git-dir="+r.dir, "--work-tree="+r.root, "update-index", "-z", "--index-info"); err != nil {
		return nil, err
	}
	if err = r.commitCheckpoint(end); err != nil {
		return nil, err
	}
	after, err := r.resolve(end)
	if err != nil {
		return nil, err
	}
	diff := func(format string) (string, error) {
		args := []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-abbrev", format, "-z", before, after, "--"}
		return r.git(append(args, kept...)...)
	}
	raw, err := diff("--raw")
	if err != nil {
		return nil, err
	}
	num, err := diff("--numstat")
	if err != nil {
		return nil, err
	}
	counts := map[string][2]int{}
	for _, line := range nulPaths(num) {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			return nil, errors.New("invalid shadow diff statistics")
		}
		a, d := parseNumstat(parts[0] + "\t" + parts[1])
		counts[parts[2]] = [2]int{a, d}
	}
	entries := nulPaths(raw)
	for len(entries) >= 2 {
		header, p := strings.Fields(strings.TrimPrefix(entries[0], ":")), entries[1]
		entries = entries[2:]
		if len(header) != 5 || !seen[p] {
			return nil, errors.New("invalid shadow diff")
		}
		if header[0] != "000000" && header[0] != "100644" && header[0] != "100755" {
			out.Truncated = true
			continue
		}
		if header[1] != "000000" && header[1] != "100644" && header[1] != "100755" {
			out.Truncated = true
			continue
		}
		file := session.ReviewFile{NewBytes: afterBytes[p], Path: p, Status: header[4], OldMode: header[0], NewMode: header[1], OldBlob: header[2], NewBlob: header[3], Added: counts[p][0], Removed: counts[p][1], Source: "workspace"}
		if receipt, ok := receipts[p]; ok && receipt.Before == file.OldBlob && receipt.After == file.NewBlob && (file.OldMode == "000000" || file.OldMode == file.NewMode) {
			file.Source = "tool"
			file.CanUndo = true
		}
		out.Files = append(out.Files, file)
	}
	return out, nil
}

func gitExitOne(err error) bool {
	var status interface{ ExitCode() int }
	return errors.As(err, &status) && status.ExitCode() == 1
}

// Review only exposes plain files reached through real directories. A link,
// special device, large file or a changed parent makes this entry unavailable.
// realParent opens each original directory and keeps the final one pinned.
func realParent(root *os.Root, name string) (*os.Root, string, error) {
	if !fs.ValidPath(name) || name == "." {
		return nil, "", fs.ErrInvalid
	}
	cur, err := root.OpenRoot(".")
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(name, "/")
	for _, part := range parts[:len(parts)-1] {
		info, err := cur.Lstat(part)
		if err != nil {
			cur.Close()
			return nil, "", err
		}
		if !info.IsDir() {
			cur.Close()
			return nil, "", fs.ErrInvalid
		}
		next, err := cur.OpenRoot(part)
		cur.Close()
		if err != nil {
			return nil, "", err
		}
		pinned, err := next.Stat(".")
		if err != nil || !os.SameFile(info, pinned) {
			next.Close()
			return nil, "", ErrChanged
		}
		cur = next
	}
	return cur, parts[len(parts)-1], nil
}
func readRegular(root *os.Root, path string, limit int64) (string, []byte, error) {
	parent, leaf, err := realParent(root, path)
	if errors.Is(err, fs.ErrNotExist) {
		return "000000", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	defer parent.Close()
	return readLeaf(parent, leaf, limit)
}
func readLeaf(parent *os.Root, leaf string, limit int64) (string, []byte, error) {
	info, err := parent.Lstat(leaf)
	if errors.Is(err, fs.ErrNotExist) {
		return "000000", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return "", nil, fs.ErrInvalid
	}
	file, err := parent.Open(leaf)
	if err != nil {
		return "", nil, err
	}
	defer file.Close()
	live, err := file.Stat()
	if err != nil || !os.SameFile(info, live) {
		return "", nil, ErrChanged
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return "", nil, ErrChanged
	}
	mode := "100644"
	if info.Mode()&0100 != 0 {
		mode = "100755"
	}
	return mode, data, nil
}
func blobHash(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return fmt.Sprintf("%x", h.Sum(nil))
}

type ReviewPatch struct {
	Patch     string `json:"patch"`
	Binary    bool   `json:"binary,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type reviewSide struct {
	tree, mode, oid string
	size            int64
}

// Verify both ends against the exact path in the review. The receipt is an
// assertion to check, never permission to read a caller-selected object.
// Caller holds r.mu across verification and the subsequent read.
func (r *ShadowRepo) reviewSides(before, after, path string, file session.ReviewFile) ([2]reviewSide, error) {
	sides := [2]reviewSide{{mode: file.OldMode, oid: file.OldBlob}, {mode: file.NewMode, oid: file.NewBlob}}
	if !fs.ValidPath(path) || path == "." {
		return sides, ErrNoCheckpoint
	}
	if excluded, err := r.excludedPaths(path); err != nil || len(excluded) > 0 {
		return sides, ErrNoCheckpoint
	}
	for i, name := range []string{before, after} {
		side := &sides[i]
		tree, err := r.resolve(name)
		if err != nil {
			return sides, err
		}
		side.tree = tree
		meta, err := r.git("--literal-pathspecs", "ls-tree", "-z", tree, "--", path)
		if err != nil {
			return sides, ErrNoCheckpoint
		}
		if side.oid == noBlob {
			if meta != "" || side.mode != "000000" {
				return sides, ErrNoCheckpoint
			}
			continue
		}
		if (side.mode != "100644" && side.mode != "100755") || meta != side.mode+" blob "+side.oid+"\t"+path+"\x00" {
			return sides, ErrNoCheckpoint
		}
		n, err := r.git("cat-file", "-s", side.oid)
		if err != nil {
			return sides, err
		}
		side.size, err = strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		if err != nil || side.size < 0 {
			return sides, ErrNoCheckpoint
		}
	}
	return sides, nil
}

// ReviewContent returns a bounded frozen file, even if the working tree has
// since changed or disappeared. The Web handler further restricts its MIME.
func (r *ShadowRepo) ReviewContent(before, after string, file session.ReviewFile, post bool) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sides, err := r.reviewSides(before, after, file.Path, file)
	if err != nil {
		return nil, err
	}
	side := sides[0]
	if post {
		side = sides[1]
	}
	if side.oid == noBlob {
		return nil, fs.ErrNotExist
	}
	if side.size > maxReviewFile {
		return nil, ErrNoCheckpoint
	}
	data, err := runShadowGitLimited(nil, "", maxReviewFile, "--git-dir="+r.dir, "cat-file", "blob", side.oid)
	if err != nil || int64(len(data)) != side.size {
		return nil, ErrNoCheckpoint
	}
	return []byte(data), nil
}

func (r *ShadowRepo) ReviewPatch(before, after, path string, file session.ReviewFile) (ReviewPatch, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sides, err := r.reviewSides(before, after, path, file)
	if err != nil {
		return ReviewPatch{}, err
	}
	if sides[0].size > 512<<10 || sides[1].size > 512<<10 {
		return ReviewPatch{Truncated: true}, nil
	}
	base, end := sides[0].tree, sides[1].tree
	if file.Added < 0 || file.Removed < 0 {
		return ReviewPatch{Binary: true}, nil
	}
	patch, err := r.git("--literal-pathspecs", "-c", "core.quotepath=false", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", base, end, "--", path)
	if err != nil {
		return ReviewPatch{}, err
	}
	if !utf8.ValidString(patch) || strings.ContainsRune(patch, 0) {
		return ReviewPatch{Binary: true}, nil
	}
	const limit = 128 << 10
	result := ReviewPatch{Patch: patch}
	if len(patch) > limit {
		stop := limit
		for !utf8.RuneStart(patch[stop]) {
			stop--
		}
		result.Patch = patch[:stop]
		result.Truncated = true
	}
	return result, nil
}

func (r *ShadowRepo) MatchesReview(file session.ReviewFile, path string, post bool) bool {
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return false
	}
	defer root.Close()
	if checkpointMetadata(path) {
		return false
	}
	if owned, err := workspacepaths.NewLegacyFilter(root).Contains(path); err != nil || owned {
		return false
	}
	return matchesReview(root, file, path, post)
}

func matchesReview(root *os.Root, file session.ReviewFile, path string, post bool) bool {
	want, mode := file.OldBlob, file.OldMode
	if post {
		want, mode = file.NewBlob, file.NewMode
	}
	limit := int64(maxReviewFile)
	if post {
		limit = min(limit, file.NewBytes)
	}
	current, data, err := readRegular(root, path, limit)
	if err != nil || current != mode {
		return false
	}
	if current == "000000" {
		return want == noBlob
	}
	return blobHash(data) == want
}

type preparedRestore struct {
	parent               *os.Root
	leaf, staged, backup string
	file                 session.ReviewFile
}

func stageContent(parent *os.Root, data []byte, perm fs.FileMode) (string, error) {
	var seed [12]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return "", err
	}
	name := fmt.Sprintf(".pogo-restore-%x", seed[:])
	f, err := parent.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(perm)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		parent.Remove(name)
		return "", err
	}
	return name, nil
}
func (op *preparedRestore) close() {
	if op.staged != "" {
		op.parent.Remove(op.staged)
	}
	if op.backup != "" {
		op.parent.Remove(op.backup)
	}
	op.parent.Close()
}
func (op *preparedRestore) replace(staged string) error {
	if staged == "" {
		return op.parent.Remove(op.leaf)
	}
	return op.parent.Rename(staged, op.leaf)
}
func (op *preparedRestore) matches(root *os.Root, post bool) bool {
	// Both captures must name the same directory after a concurrent rename.
	fresh, _, err := realParent(root, op.file.Path)
	if err != nil {
		return false
	}
	defer fresh.Close()
	a, err := op.parent.Stat(".")
	if err != nil {
		return false
	}
	b, err := fresh.Stat(".")
	if err != nil || !os.SameFile(a, b) {
		return false
	}
	want, mode := op.file.OldBlob, op.file.OldMode
	if post {
		want, mode = op.file.NewBlob, op.file.NewMode
	}
	got, data, err := readLeaf(op.parent, op.leaf, maxReviewFile)
	return err == nil && got == mode && (got == "000000" && want == noBlob || got != "000000" && blobHash(data) == want)
}

// RestoreReview prepares every target and a rollback copy before publishing any
// bytes. A failed rename or transcript append rolls back only versions we just
// published; a concurrent external edit is left alone.
func (r *ShadowRepo) RestoreReview(point string, files []session.ReviewFile, redo bool, record func() error) (result error) {
	if len(files) == 0 || len(files) > maxReviewFiles {
		return ErrNoCheckpoint
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	commit, err := r.resolve(point)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return err
	}
	defer root.Close()
	prepared := make([]*preparedRestore, 0, len(files))
	applied := 0
	defer func() {
		if result != nil {
			for i := applied - 1; i >= 0; i-- {
				op := prepared[i]
				if !op.matches(root, redo) {
					continue
				}
				if err := op.replace(op.backup); err != nil {
					result = errors.Join(result, fmt.Errorf("roll back file restore: %w", err))
				}
			}
		}
		for _, op := range prepared {
			op.close()
		}
	}()
	legacy := workspacepaths.NewLegacyFilter(root)
	var previousBytes, targetBytes int64
	for _, f := range files {
		if !f.CanUndo || !fs.ValidPath(f.Path) || f.Path == "." || checkpointMetadata(f.Path) {
			return ErrChanged
		}
		if owned, err := legacy.Contains(f.Path); err != nil || owned {
			return ErrChanged
		}
		if !matchesReview(root, f, f.Path, !redo) {
			return ErrChanged
		}
		parent, leaf, err := realParent(root, f.Path)
		if err != nil {
			return ErrChanged
		}
		op := &preparedRestore{parent: parent, leaf: leaf, file: f}
		prepared = append(prepared, op)
		current, original, err := readLeaf(parent, leaf, min(int64(maxReviewFile), int64(maxReviewBytes)-previousBytes))
		if err != nil {
			return ErrChanged
		}
		previousBytes += int64(len(original))
		perm := fs.FileMode(0644)
		if current != "000000" {
			info, err := parent.Lstat(leaf)
			if err != nil {
				return err
			}
			perm = info.Mode().Perm()
			op.backup, err = stageContent(parent, original, perm)
			if err != nil {
				return err
			}
		}
		oid, mode := f.OldBlob, f.OldMode
		if redo {
			oid, mode = f.NewBlob, f.NewMode
		}
		raw, err := r.git("--literal-pathspecs", "ls-tree", "-z", commit, "--", f.Path)
		if err != nil {
			return err
		}
		if mode == "000000" {
			if raw != "" {
				return ErrNoCheckpoint
			}
			continue
		}
		header, _, ok := strings.Cut(raw, "\t")
		if !ok || header != mode+" blob "+oid {
			return ErrNoCheckpoint
		}
		size, err := r.git("cat-file", "-s", oid)
		if err != nil {
			return ErrNoCheckpoint
		}
		n, err := strconv.ParseInt(strings.TrimSpace(size), 10, 64)
		if err != nil || n < 0 || n > maxReviewFile || targetBytes+n > maxReviewBytes {
			return ErrNoCheckpoint
		}
		targetBytes += n
		blob, err := r.git("cat-file", "blob", oid)
		if err != nil || int64(len(blob)) != n {
			return ErrNoCheckpoint
		}
		if mode == "100755" {
			perm |= 0100
		} else {
			perm &^= 0100
		}
		op.staged, err = stageContent(parent, []byte(blob), perm)
		if err != nil {
			return err
		}
	}
	for _, op := range prepared {
		if !op.matches(root, !redo) {
			return ErrChanged
		}
		if err := op.replace(op.staged); err != nil {
			return err
		}
		applied++
	}
	if record != nil {
		return record()
	}
	return nil
}

// A retained review record can outlive its snapshots under the workspace's
// normal retention policy. Never offer restoration from an expired pair.
func (r *ShadowRepo) HasReview(before, after string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, first := r.resolve(before)
	_, last := r.resolve(after)
	return first == nil && last == nil
}
