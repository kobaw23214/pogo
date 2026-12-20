package webunit

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// A delivery package is a version for somewhere without this platform: its
// source, what was built of it, what both were made with, and how to run them.
// It is made while it is sent. What was built is read twice: once to look at
// it, before anything is sent, and once to send it.

// CodeNoResult: nothing that was built of a version is kept.
const CodeNoResult = "NO_RESULT"

// The places of a delivery package.
const (
	deliverySource    = "source/"
	deliveryArtifacts = "artifacts/"
	deliveryManifest  = "MANIFEST.json"
	deliveryDocker    = "Dockerfile"
	deliverySums      = "SHA256SUMS"
)

// delivered is what there is of a result.
type delivered struct {
	files Tree // what it holds; sorted
	deps  []Dependency
	notes []string
}

// Export prepares a version as a package. number is the version, zero the one in
// use.
func (h *Host) Export(ctx context.Context, owner, id, kind string, number int, by string) (*Package, error) {
	if kind != KindDelivery {
		return h.Store.Export(ctx, owner, id, kind, number, by)
	}
	u, err := h.owned(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	// Whole, with what was built of it, until the package is written.
	release, err := h.pin(ctx, u.ID, u.sourceNumber(number))
	if err != nil {
		return nil, err
	}
	done := false
	defer func() {
		if !done {
			release()
		}
	}()
	v, tree, err := h.source(ctx, u, number)
	if err != nil {
		return nil, err
	}
	for _, f := range tree {
		if !h.objects.has(f.Hash, f.Size) {
			return nil, damaged(f, nil)
		}
	}
	if err = h.searchSecrets(ctx, u, tree, nil); err != nil {
		return nil, err
	}
	p := &Package{Unit: u, Version: v, store: h.Store, tree: tree, prefix: deliverySource, docs: map[string][]byte{}, release: release}
	entry := ""
	var read func(context.Context) (io.ReadCloser, error)
	switch {
	case v.Result != nil && u.Service != "":
		entry = v.Result.Entry
		scope, digest := h.scope(u), v.Result.Digest
		read = func(ctx context.Context) (io.ReadCloser, error) {
			r, err := h.services.ReadResult(ctx, scope, u.Service, digest)
			switch codeOf(err) {
			case webservice.CodeArtifactInvalid:
				err = noResult(v)
			case "FEATURE_UNAVAILABLE":
				err = fail(CodeDeliveryUnavailable, "this platform cannot hand out what a build leaves behind; export the source package")
			}
			return r, err
		}
	case len(v.Manifest.Build) == 0:
		// Nothing is built of it: what runs is its source, as far as it is kept.
		files, kept := v.Manifest.kept(tree)
		entry = kept
		read = func(context.Context) (io.ReadCloser, error) { return h.packed(ctx, files), nil }
	default:
		return nil, noResult(v)
	}
	out, err := h.lookThrough(ctx, u, entry, tree, read)
	if err != nil {
		return nil, err
	}
	p.artifacts, p.read = out.files, read
	about, err := h.about(ctx, u, v, entry, out)
	if err != nil {
		return nil, err
	}
	if p.docs[deliveryManifest], err = json.MarshalIndent(about, "", "  "); err != nil {
		return nil, err
	}
	p.docs[deliveryManifest] = append(p.docs[deliveryManifest], '\n')
	recipe := newRecipe(u, v, entry, about, h.services.Capabilities())
	p.docs[deliveryDocker], p.docs[ReadmeFile] = recipe.dockerfile(), recipe.readme()
	p.FileName = fmt.Sprintf("%s-%s-delivery.zip", u.Slot, about.Label)
	p.docs[deliverySums] = p.sums()
	p.Bytes = tree.Bytes() + p.artifacts.Bytes()
	for _, data := range p.docs {
		p.Bytes += int64(len(data))
	}
	if err = h.record(ctx, u.Owner, u.ID, by, "export", fmt.Sprintf("%d %s", v.Number, kind)); err != nil {
		return nil, err
	}
	done = true
	return p, nil
}

// undeliverable is why no package is made of a build result.
func undeliverable(code, file, message string, limit int64) error {
	where := ""
	if file != "" {
		where = file + ": "
	}
	return failWith(CodePackageRejected, "the package cannot be made: "+where+message, map[string]any{"problems": []Problem{{Code: code, File: file, Message: message, Limit: limit}}})
}

func noResult(v Version) error {
	return failWith(CodeNoResult, fmt.Sprintf("nothing that was built of %s is kept; put it into use, which builds it, and export it then", v.Label), map[string]any{"service_version": v.Number, "service_version_label": v.Label})
}

// kept is the part of a source that a version runs from that builds nothing, and
// the file it is started with.
func (m Manifest) kept(tree Tree) (files Tree, entry string) {
	if m.Artifact == nil {
		return tree, ""
	}
	for _, f := range tree {
		for _, pattern := range m.Artifact.Include {
			if includes(pattern, f.Path) {
				files = append(files, f)
				break
			}
		}
	}
	for _, f := range files {
		if m.Artifact.Entry != "" && includes(m.Artifact.Entry, f.Path) {
			entry = f.Path
		}
	}
	return files, entry
}

// includes reports whether a pattern of a manifest takes a path in: part by
// part, "**" for any number of them, and a directory with all it holds.
func includes(pattern, name string) bool {
	pattern = path.Clean(pattern)
	if pattern == "." {
		return true
	}
	return matchParts(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchParts(pattern, name []string) bool {
	if len(pattern) == 0 {
		return true // all of it matched: the file, or a directory it is in
	}
	if pattern[0] == "**" {
		for i := range len(name) + 1 {
			if len(pattern) > 1 && matchParts(pattern[1:], name[i:]) || len(pattern) == 1 && i < len(name) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], name[0])
	return err == nil && ok && matchParts(pattern[1:], name[1:])
}

// packed is files of a version the way a result is read.
func (s *Store) packed(ctx context.Context, files Tree) io.ReadCloser {
	r, w := io.Pipe()
	go func() {
		out := tar.NewWriter(w)
		err := func() error {
			for _, f := range files {
				mode := int64(0o644)
				if f.Exec {
					mode = 0o755
				}
				if err := out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.Path, Size: f.Size, Mode: mode, ModTime: f.Time}); err != nil {
					return err
				}
				if err := s.objects.copyTo(ctx, out, f); err != nil {
					return err
				}
			}
			return out.Close()
		}()
		_ = w.CloseWithError(err)
	}()
	return r
}

// lookThrough reads a result from its start to its end: what it holds and what
// that brings along. One that holds the value of a secret is refused, and so is
// one with a name that cannot be packed.
func (h *Host) lookThrough(ctx context.Context, u Unit, entry string, source Tree, read func(context.Context) (io.ReadCloser, error)) (delivered, error) {
	needles, names, err := h.searched(ctx, u)
	if err != nil {
		return delivered{}, err
	}
	inv := newInventory(entry)
	for _, f := range source {
		if base := path.Base(f.Path); base == "package-lock.json" || base == "go.sum" {
			if r, err := h.objects.open(f); err == nil {
				inv.project(f.Path, r)
				_ = r.Close()
			}
		}
	}
	r, err := read(ctx)
	if err != nil {
		return delivered{}, err
	}
	defer r.Close()
	out := delivered{}
	held := newSeeker(needles)
	inv.held = held
	in := tar.NewReader(r)
	for {
		header, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return delivered{}, err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		name := path.Clean(header.Name)
		if !packable(name) {
			return delivered{}, undeliverable("NAME", strings.ToValidUTF8(name, "?"), "a file of the build result has a name that cannot be put into a package", 0)
		}
		if len(out.files) >= h.limits.Files*2 {
			return delivered{}, undeliverable("TOO_MANY_FILES", name, "the build result has too many files for a package", int64(h.limits.Files*2))
		}
		m := newMeter()
		content := bufio.NewReaderSize(in, 64<<10)
		head, _ := content.Peek(4)
		exec := header.Mode&0o111 != 0
		into := []io.Writer{m, held.file(name)}
		done := func() {}
		if look := inv.reader(name, head, exec); look != nil {
			var aside io.Writer
			aside, done = passing(look)
			into = append(into, aside)
		}
		_, err = io.Copy(io.MultiWriter(into...), &ctxReader{ctx, content})
		done()
		if err != nil {
			return delivered{}, err
		}
		c := m.content()
		out.files = append(out.files, File{Path: name, Hash: c.Hash, Size: c.Size, Exec: exec, Time: header.ModTime.UTC().Truncate(time.Second)})
	}
	if err = whole(r); err != nil {
		return delivered{}, err
	}
	if err = held.refusal(names); err != nil {
		return delivered{}, err
	}
	if inv.left <= 0 && len(needles) > 0 {
		// Whether a value is in what was not looked at is not known.
		return delivered{}, undeliverable("TOO_LARGE", "", "the archives in the build result unpack to too much to be looked through for the service's secrets", inventoryUnpacked)
	}
	out.files.sort()
	for i := 1; i < len(out.files); i++ {
		if out.files[i].Path == out.files[i-1].Path {
			return delivered{}, undeliverable("NAME", out.files[i].Path, "the build result has this file twice", 0)
		}
	}
	out.deps, out.notes = inv.list(), inv.notes
	return out, nil
}

// whole reads what comes after the end of a result's tar. That the result was
// read whole, and is what its digest says, is only known where that ends.
func whole(r io.Reader) error {
	_, err := io.Copy(io.Discard, r)
	return err
}

// packable reports whether a name is one that a zip and a list of checksums can
// have, wherever they are opened.
func packable(name string) bool {
	if name == "." || name == ".." || strings.HasPrefix(name, "../") || path.IsAbs(name) || !utf8.ValidString(name) || strings.Contains(name, `\`) {
		return false
	}
	return !strings.ContainsFunc(name, unicode.IsControl)
}

// passing hands what is written to a reader of it, beside where else it goes.
// The reader may stop early. done waits for it.
func passing(read func(io.Reader)) (w io.Writer, done func()) {
	r, in := io.Pipe()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		read(r)
		_, _ = io.Copy(io.Discard, r)
	}()
	return in, func() {
		_ = in.Close()
		<-finished
	}
}

// seeker looks for values in what is written to it, file by file.
type seeker struct {
	needles [][]byte
	overlap int

	mu    sync.Mutex
	found map[int]bool
	files []string
}

func newSeeker(needles [][]byte) *seeker {
	s := &seeker{needles: needles, found: map[int]bool{}}
	for _, needle := range needles {
		s.overlap = max(s.overlap, len(needle)-1)
	}
	return s
}

func (s *seeker) file(name string) io.Writer {
	if len(s.needles) == 0 {
		return io.Discard
	}
	return &seekerFile{seeker: s, name: name}
}

type seekerFile struct {
	*seeker
	name string
	tail []byte
}

func (f *seekerFile) Write(p []byte) (int, error) {
	seen := append(f.tail, p...)
	for i, needle := range f.needles {
		if bytes.Contains(seen, needle) {
			f.mu.Lock()
			f.found[i] = true
			if len(f.files) < maxProblems && !slices.Contains(f.files, f.name) {
				f.files = append(f.files, f.name)
			}
			f.mu.Unlock()
		}
	}
	f.tail = append([]byte(nil), seen[max(0, len(seen)-f.overlap):]...)
	return len(p), nil
}

// refusal is what a package is refused with that would hold a value.
func (s *seeker) refusal(names []string) error {
	if len(s.found) == 0 {
		return nil
	}
	named := []string{}
	for i := range s.found {
		named = append(named, names[i])
	}
	slices.Sort(named)
	return failWith(CodeSecretInSource, "the value of a secret ("+strings.Join(named, ", ")+") is in what was built, in "+strings.Join(s.files[:min(len(s.files), 3)], ", ")+"; it does not leave with a package", map[string]any{"files": s.files, "secrets": named})
}

// ---- what it says of itself ----

// about is a delivery package's MANIFEST.json.
type about struct {
	Schema       int          `json:"schema"`
	Name         string       `json:"name"`
	Slot         string       `json:"slot"`
	Version      int          `json:"version"`
	Label        string       `json:"label"` // what Version is called (label.go)
	Note         string       `json:"note,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
	ExportedAt   time.Time    `json:"exported_at"`
	Profile      string       `json:"profile"`
	Runtime      string       `json:"runtime_version,omitempty"`
	Arch         string       `json:"arch,omitempty"`
	Source       aboutFiles   `json:"source"`
	Build        aboutBuild   `json:"build"`
	Artifacts    aboutFiles   `json:"artifacts"`
	Run          aboutRun     `json:"run"`
	Dependencies []Dependency `json:"dependencies"`
	Incomplete   []string     `json:"dependencies_incomplete,omitempty"`
}

type aboutFiles struct {
	Digest string `json:"digest"`
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
	Entry  string `json:"entry,omitempty"`
}

type aboutBuild struct {
	Steps      []webservice.BuildStep `json:"steps"`
	Include    []string               `json:"include,omitempty"`
	Toolchains []aboutToolchain       `json:"toolchains"`
}

// aboutToolchain is what a step was run with. Image is the digest of the image
// it ran in, where that is still known.
type aboutToolchain struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Image   string `json:"image_digest,omitempty"`
}

type aboutRun struct {
	Start   []string   `json:"start"`
	Port    int        `json:"port"`
	Health  string     `json:"health,omitempty"`
	DataDir string     `json:"data_dir"`
	Env     []aboutEnv `json:"env"`
}

type aboutEnv struct {
	Name   string `json:"name"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret,omitempty"`
}

func (h *Host) about(ctx context.Context, u Unit, v Version, entry string, out delivered) (about, error) {
	m, view := v.Manifest, h.services.Capabilities()
	label, err := h.label(ctx, u.ID, v.Number)
	if err != nil {
		return about{}, err
	}
	a := about{
		Schema: 1, Name: u.Name, Slot: u.Slot, Version: v.Number, Label: label, Note: v.Note, CreatedAt: v.CreatedAt.UTC().Truncate(time.Second), ExportedAt: h.now().UTC().Truncate(time.Second),
		Profile: m.Profile, Runtime: m.Version,
		Source:       aboutFiles{Digest: "sha256:" + v.Digest, Files: v.Files, Bytes: v.Bytes},
		Build:        aboutBuild{Steps: m.Build, Toolchains: []aboutToolchain{}},
		Artifacts:    aboutFiles{Digest: "sha256:" + out.files.Digest(), Files: len(out.files), Bytes: out.files.Bytes(), Entry: entry},
		Run:          aboutRun{Start: m.Start, Port: deliveryPort, Health: m.Health, DataDir: deliveryData, Env: []aboutEnv{}},
		Dependencies: out.deps, Incomplete: out.notes,
	}
	if a.Build.Steps == nil {
		a.Build.Steps = []webservice.BuildStep{}
	}
	if m.Artifact != nil {
		a.Build.Include = m.Artifact.Include
	}
	if row, ok := view.Profile(m.Profile, m.Version); ok {
		a.Runtime, a.Arch = row.Version, row.Arch
	}
	images, err := h.toolchainsOf(ctx, u, v)
	if err != nil {
		return a, err
	}
	for _, step := range m.Build {
		if slices.ContainsFunc(a.Build.Toolchains, func(t aboutToolchain) bool { return t.Name == step.Toolchain }) {
			continue
		}
		t := aboutToolchain{Name: step.Toolchain, Image: images[step.Toolchain]}
		for _, row := range view.Profiles {
			if row.Profile == step.Toolchain+"-web" && row.Build && (row.Profile != m.Profile || m.Version == "" || m.Version == row.Version) {
				t.Version = row.Version
				break
			}
		}
		a.Build.Toolchains = append(a.Build.Toolchains, t)
	}
	for _, e := range m.Env {
		a.Run.Env = append(a.Run.Env, aboutEnv{Name: e.Name, Value: e.Value, Secret: e.Secret})
	}
	return a, nil
}

// toolchainsOf are the images a version's result was built in, by toolchain, as
// far as that is known.
func (h *Host) toolchainsOf(ctx context.Context, u Unit, v Version) (map[string]string, error) {
	build := v.BuildID
	if v.Result != nil && v.Result.BuildID != "" {
		build = v.Result.BuildID // also of a version that was copied with it
	}
	if build == "" {
		return nil, nil
	}
	images, err := h.runToolchains(ctx, u.ID, build)
	if err != nil || len(images) > 0 {
		return images, err
	}
	if run, err := h.services.BuildRun(h.scope(u), build); err == nil {
		return run.Toolchains, nil
	}
	return nil, nil
}

// ---- sending ----

// sums lists the checksum of every file of a package but its own.
func (p *Package) sums() []byte {
	lines := []string{}
	for name, data := range p.docs {
		lines = append(lines, measure(data).Hash.String()+"  "+name)
	}
	for _, f := range p.tree {
		lines = append(lines, f.Hash.String()+"  "+p.prefix+f.Path)
	}
	for _, f := range p.artifacts {
		lines = append(lines, f.Hash.String()+"  "+deliveryArtifacts+f.Path)
	}
	slices.SortFunc(lines, func(a, b string) int { return strings.Compare(a[66:], b[66:]) })
	return []byte(strings.Join(lines, "\n") + "\n")
}

// errResultChanged: a result is not what it was when it was looked at.
var errResultChanged = errors.New("the build result changed while it was read")

// writeArtifacts sends a result's files, each as it was when it was looked at.
func (p *Package) writeArtifacts(ctx context.Context, out *zip.Writer) error {
	r, err := p.read(ctx)
	if err != nil {
		return err
	}
	defer r.Close()
	in := tar.NewReader(r)
	sent := 0
	for {
		header, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		f, known := p.artifacts.Find(path.Clean(header.Name))
		if !known || f.Size != header.Size {
			return errResultChanged
		}
		entry, err := out.CreateHeader(zipHeader(deliveryArtifacts+f.Path, f))
		if err != nil {
			return err
		}
		m := newMeter()
		if _, err = io.Copy(io.MultiWriter(entry, m), &ctxReader{ctx, in}); err != nil {
			return err
		}
		if m.content().Hash != f.Hash {
			return errResultChanged
		}
		sent++
	}
	if err = whole(r); err != nil {
		return err
	}
	if sent != len(p.artifacts) {
		return errResultChanged
	}
	return nil
}

// alreadyPacked is what zipping again makes no smaller.
var alreadyPacked = []string{".jar", ".war", ".zip", ".whl", ".gz", ".tgz", ".png", ".jpg", ".jpeg", ".webp", ".woff", ".woff2", ".mp4"}

func zipHeader(name string, f File) *zip.FileHeader {
	header := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: f.Time}
	if slices.Contains(alreadyPacked, strings.ToLower(path.Ext(name))) {
		header.Method = zip.Store
	}
	header.SetMode(0o644)
	if f.Exec {
		header.SetMode(0o755)
	}
	return header
}
