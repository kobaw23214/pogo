package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/internal/workspacepaths"
)

const maxSnapshotBytes = 50 << 20
const maxSnapshotFiles = 5000

func excludedSource(name string) bool {
	if workspacepaths.IsSystemComponent(name) {
		return true
	}
	name = strings.ToLower(name)
	switch name {
	case ".git", ".hg", ".svn", ".ssh", ".aws", "node_modules", ".venv", "venv", "__pycache__", "providers.json", "users.json", "users.json.secret", "mcp.json", "id_rsa", "id_ed25519":
		return true
	}
	return name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key")
}

func canonicalWorkspace(workspace, private string) (string, error) {
	if !filepath.IsAbs(workspace) {
		return "", Fail("INVALID_PROJECT_ROOT", "host workspace must be absolute")
	}
	workspace = filepath.Clean(workspace)
	if _, err := workspaceInfo(workspace); err != nil {
		return "", Fail("INVALID_PROJECT_ROOT", "workspace is unavailable")
	}
	within := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if within(workspace, private) || within(private, workspace) {
		return "", Fail("INVALID_PROJECT_ROOT", "service control storage must be outside the workspace")
	}
	return workspace, nil
}

func workspaceInfo(path string) (os.FileInfo, error) {
	var result os.FileInfo
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, Fail("INVALID_PROJECT_ROOT", "workspace path must contain real directories")
		}
		if result == nil {
			result = info
		}
		if filepath.Dir(p) == p {
			return result, nil
		}
	}
}

func projectRelative(name string) (string, error) {
	if name == "" || filepath.IsAbs(name) || strings.ContainsAny(name, "\\\x00") {
		return "", Fail("INVALID_PROJECT_ROOT", "project_root must be a workspace-relative directory")
	}
	name = filepath.Clean(name)
	if name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
		return "", Fail("INVALID_PROJECT_ROOT", "project_root escapes the workspace")
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if excludedSource(part) {
			return "", Fail("INVALID_PROJECT_ROOT", "private directories cannot be projects")
		}
	}
	return name, nil
}

func snapshot(workspace, project string) ([]byte, string, error) {
	return snapshotContext(context.Background(), workspace, project)
}

func snapshotContext(ctx context.Context, workspace, project string) ([]byte, string, error) {
	project, err := projectRelative(project)
	if err != nil {
		return nil, "", err
	}
	for attempt := 0; attempt < 2; attempt++ {
		archive, digest, err := snapshotOnce(ctx, workspace, project)
		if err == nil {
			return archive, digest, nil
		}
		if e, ok := err.(*Error); !ok || e.Code != "SOURCE_CHANGED" {
			return nil, "", err
		}
	}
	return nil, "", Fail("SOURCE_CHANGED", "project changed while taking its snapshot; finish edits and retry")
}

// openedProject is a project directory pinned by identity, so that a walk cannot
// be led elsewhere by a link swapped in under the workspace or the project.
type openedProject struct {
	workspace, project string
	root, dir          *os.Root
	before, pinned     os.FileInfo
}

func openProject(workspace, project string) (*openedProject, error) {
	before, err := workspaceInfo(workspace)
	if err != nil {
		return nil, err
	}
	w, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, Fail("INVALID_PROJECT_ROOT", "workspace cannot be opened")
	}
	opened, err := w.Stat(".")
	after, pathErr := workspaceInfo(workspace)
	if err != nil || pathErr != nil || !os.SameFile(before, opened) || !os.SameFile(before, after) {
		w.Close()
		return nil, Fail("SOURCE_CHANGED", "workspace identity changed")
	}
	part := ""
	var projectInfo os.FileInfo
	for _, component := range strings.Split(filepath.ToSlash(project), "/") {
		part = filepath.Join(part, component)
		info, err := w.Lstat(part)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			w.Close()
			return nil, Fail("INVALID_PROJECT_ROOT", "project path must contain real directories")
		}
		projectInfo = info
	}
	r, err := w.OpenRoot(project)
	if err != nil {
		w.Close()
		return nil, Fail("INVALID_PROJECT_ROOT", "project cannot be opened")
	}
	pinnedProject, err := r.Stat(".")
	currentProject, pathErr := w.Lstat(project)
	if err != nil || pathErr != nil || currentProject.Mode()&os.ModeSymlink != 0 || !os.SameFile(projectInfo, pinnedProject) || !os.SameFile(projectInfo, currentProject) {
		r.Close()
		w.Close()
		return nil, Fail("SOURCE_CHANGED", "project directory identity changed")
	}
	return &openedProject{workspace: workspace, project: project, root: w, dir: r, before: before, pinned: projectInfo}, nil
}

func (p *openedProject) Close() {
	p.dir.Close()
	p.root.Close()
}

// settled reports whether the workspace and the project are still the
// directories that were opened.
func (p *openedProject) settled() error {
	after, err := workspaceInfo(p.workspace)
	if err != nil || !os.SameFile(p.before, after) {
		return Fail("SOURCE_CHANGED", "workspace identity changed")
	}
	current, err := p.root.Lstat(p.project)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(p.pinned, current) {
		return Fail("SOURCE_CHANGED", "project directory identity changed")
	}
	return nil
}

func snapshotOnce(ctx context.Context, workspace, project string) ([]byte, string, error) {
	p, err := openProject(workspace, project)
	if err != nil {
		return nil, "", err
	}
	defer p.Close()
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	first, err := p.walk(ctx, writer, websiteShape)
	if closeErr := writer.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, "", err
	}
	second, err := p.walk(ctx, nil, websiteShape)
	if err != nil {
		return nil, "", err
	}
	if first.Digest != second.Digest {
		return nil, "", Fail("SOURCE_CHANGED", "project changed during snapshot")
	}
	if err = p.settled(); err != nil {
		return nil, "", err
	}
	return archive.Bytes(), first.Digest, nil
}

// walkLimits bounds one walk over a project.
type walkLimits struct {
	files int
	bytes int64
}

func (l walkLimits) exceeded() error {
	size := strconv.FormatInt(l.bytes, 10) + " bytes"
	if l.bytes >= 1<<20 && l.bytes%(1<<20) == 0 {
		size = strconv.FormatInt(l.bytes>>20, 10) + " MiB"
	}
	return Fail("SNAPSHOT_LIMIT_EXCEEDED", fmt.Sprintf("project exceeds %d files or %s", l.files, size))
}

// walkShape is how a walk writes what it finds. The archive a website is
// started from holds files only. The stream a build is given also holds each
// directory, and every entry belongs to the user builds run as, so that a
// build can write beside its sources.
//
// executables is set for a build's source: a file with any execute bit is
// written as one that can be executed, and its line of the digest says so. A
// website's snapshot reads the owner's bit only and keeps it out of its
// digest, which is a label of running containers and must not change.
type walkShape struct {
	limits      walkLimits
	directories bool
	owner       int
	executables bool
}

const (
	// A build's source may be larger than what a website is started from: it
	// is streamed to the runner and never held in memory.
	defaultBuildSourceBytes = 200 << 20
	defaultBuildSourceFiles = 20000
	buildSourceOwner        = 1000
)

var websiteShape = walkShape{limits: walkLimits{files: maxSnapshotFiles, bytes: maxSnapshotBytes}}

func buildShape(limits walkLimits) walkShape {
	return walkShape{limits: limits, directories: true, owner: buildSourceOwner, executables: true}
}

// executableMark ends the digest line of a file that can be executed, before
// the newline. A file that cannot has the line it always had, so a project
// without executable files has the digest it always had.
const executableMark = "\x00x"

// projectDigest walks a project without archiving it and says what a stream of
// it will hold. The digest covers names, sizes and contents in walk order, as
// every snapshot's does, and whether each file can be executed: a build is
// given that too, and a source that differs in it is another source. Times
// are not part of it.
func projectDigest(ctx context.Context, workspace, project string, limits walkLimits) (SourceReceipt, error) {
	return walkProject(ctx, workspace, project, limits, nil)
}

// BuildSourceDigest reads a project the way a build's source is read and says
// what its digest is, execute bits included: what BuildRun.Source says of what
// a build was given, and what SourceDigest says of a record that runs a result
// (Artifact is set). The source of a record that runs its source as it is has
// another digest, that of its snapshot.
func BuildSourceDigest(ctx context.Context, workspace, projectRoot string) (SourceReceipt, error) {
	return projectDigest(ctx, workspace, projectRoot, walkLimits{files: defaultBuildSourceFiles, bytes: defaultBuildSourceBytes})
}

// streamProject writes a project to w as the tar stream a build is given:
// regular files and directories only, with their real modification times and
// execute bits. Nothing but the file being copied is held in memory. The
// caller compares the receipt with the digest it announced; a project that
// changed in between has another one.
func streamProject(ctx context.Context, workspace, project string, limits walkLimits, w io.Writer) (SourceReceipt, error) {
	return walkProject(ctx, workspace, project, limits, w)
}

func walkProject(ctx context.Context, workspace, project string, limits walkLimits, w io.Writer) (SourceReceipt, error) {
	project, err := projectRelative(project)
	if err != nil {
		return SourceReceipt{}, err
	}
	p, err := openProject(workspace, project)
	if err != nil {
		return SourceReceipt{}, err
	}
	defer p.Close()
	var writer *tar.Writer
	if w != nil {
		writer = tar.NewWriter(w)
	}
	receipt, err := p.walk(ctx, writer, buildShape(limits))
	if writer != nil {
		if closeErr := writer.Close(); err == nil {
			err = closeErr
		}
	}
	if err == nil {
		err = p.settled()
	}
	if err != nil {
		return SourceReceipt{}, err
	}
	return receipt, nil
}

// failedWrites remembers that the destination failed, so that a walk reports
// the destination's error and not a change of the source.
type failedWrites struct {
	w   io.Writer
	err error
}

func (f *failedWrites) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err != nil && f.err == nil {
		f.err = err
	}
	return n, err
}

func (p *openedProject) walk(ctx context.Context, archive *tar.Writer, shape walkShape) (SourceReceipt, error) {
	legacy := workspacepaths.NewLegacyFilter(p.root)
	root, project := p.dir, p.project
	manifest := sha256.New()
	var total int64
	files := 0
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return Fail("SOURCE_CHANGED", "project entry changed during snapshot")
		}
		if name == "." {
			return nil
		}
		if excludedSource(entry.Name()) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		owned, err := legacy.Contains(path.Join(filepath.ToSlash(project), name))
		if err != nil {
			return err
		}
		if owned && !entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return Fail("SOURCE_CHANGED", "project entry disappeared")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return Fail("INVALID_PROJECT_ROOT", "project snapshots do not follow symlinks")
		}
		if info.IsDir() {
			if archive != nil && shape.directories {
				return archive.WriteHeader(&tar.Header{Name: name + "/", Mode: 0755, Uid: shape.owner, Gid: shape.owner, Typeflag: tar.TypeDir, ModTime: info.ModTime().Truncate(time.Second)})
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return Fail("INVALID_PROJECT_ROOT", "project contains a non-regular file")
		}
		files++
		total += info.Size()
		if files > shape.limits.files || total > shape.limits.bytes {
			return shape.limits.exceeded()
		}
		file, err := openSnapshotFile(root, name)
		if err != nil {
			return Fail("SOURCE_CHANGED", "project file changed before reading")
		}
		defer file.Close()
		actual, err := file.Stat()
		if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) || actual.Size() != info.Size() {
			return Fail("SOURCE_CHANGED", "project file identity changed")
		}
		// Whether the file can be executed: by its owner for a website's
		// snapshot, by anyone for a build's source.
		executable := info.Mode().Perm()&0100 != 0
		if shape.executables {
			executable = info.Mode().Perm()&0111 != 0
		}
		if archive != nil {
			// A build needs both: Maven skips a resource whose time is the epoch
			// without saying so, and a binary without its execute bit cannot
			// start. Every other permission bit is normalized. The time never
			// enters the source digest.
			mode := int64(0644)
			if executable {
				mode = 0755
			}
			if err := archive.WriteHeader(&tar.Header{Name: name, Mode: mode, Uid: shape.owner, Gid: shape.owner, Size: info.Size(), Typeflag: tar.TypeReg, ModTime: info.ModTime().Truncate(time.Second)}); err != nil {
				return err
			}
		}
		hash := sha256.New()
		var output io.Writer = hash
		var sink *failedWrites
		if archive != nil {
			sink = &failedWrites{w: archive}
			output = io.MultiWriter(hash, sink)
		}
		n, err := io.Copy(output, io.LimitReader(&snapshotReader{ctx, file}, info.Size()+1))
		if sink != nil && sink.err != nil && !errors.Is(sink.err, tar.ErrWriteTooLong) {
			// The destination went away; the source did not change.
			return sink.err
		}
		if err != nil || n != info.Size() {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			return Fail("SOURCE_CHANGED", "project file changed while reading")
		}
		end, err := file.Stat()
		if err != nil || end.Size() != info.Size() || !end.ModTime().Equal(info.ModTime()) {
			return Fail("SOURCE_CHANGED", "project file changed while reading")
		}
		line := fmt.Sprintf("%s\x00%d\x00%s", name, n, hex.EncodeToString(hash.Sum(nil)))
		if shape.executables && executable {
			line += executableMark
		}
		_, _ = io.WriteString(manifest, line+"\n")
		return nil
	})
	if err != nil {
		return SourceReceipt{}, err
	}
	if files == 0 {
		return SourceReceipt{}, Fail("INVALID_PROJECT_ROOT", "project has no included source files")
	}
	return SourceReceipt{Files: files, Bytes: total, Digest: hex.EncodeToString(manifest.Sum(nil))}, nil
}

type snapshotReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *snapshotReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
