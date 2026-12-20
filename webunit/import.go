package webunit

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// Importing takes two steps. The first looks at a package and says what it is,
// what would come of it and what is wrong with it; nothing of the account's is
// changed. The second, with the token of the first, stores it: as a new
// service, or as the next version of the one it was exported from.

const (
	importKept        = time.Hour // how long an import waits to be confirmed
	importsPerOwner   = 3         // beyond it the oldest is dropped
	importsAltogether = 24
	uploadsPerOwner   = 3 // arriving at the same time
	uploadsAltogether = 12
	originBytes       = 64 << 10
)

// Import.Mode values.
const (
	ModeNew    = "new"
	ModeUpdate = "update"
)

// Origin is the mark an exported package carries: which service it came from,
// which version of it, and what that version's content was.
type Origin struct {
	Schema     int       `json:"schema"`
	Unit       string    `json:"unit"`
	Name       string    `json:"name,omitempty"`
	Version    int       `json:"version"`
	Label      string    `json:"label,omitempty"` // what Version is called (label.go), for a person reading it; an update goes by Version
	ExportedAt time.Time `json:"exported_at"`
	Digest     string    `json:"digest"` // "sha256:" and Tree.Digest
}

// Import is a package that was looked at and waits to be confirmed.
type Import struct {
	Token     string
	ExpiresAt time.Time
	// Mode is ModeUpdate when the package came from one of the account's own
	// services that is still there: then Unit is that service, Base the version
	// the package was made from, and Latest the newest there is.
	Mode   string
	Unit   *Unit
	Base   int
	Latest int
	// Name is what a new service would be called.
	Name     string
	Manifest Manifest
	// Guessed reports that the package brought no manifest and this one was
	// drafted from its files.
	Guessed  bool
	Files    int
	Bytes    int64
	Packed   int64
	Root     string // the directory of the package that is the project, if not its root
	Skipped  []Skipped
	Warnings []Problem
	// Changes is what is different from Base, for an update. Behind lists the
	// files that versions after Base changed and the package does not have the
	// changes of; Conflicts the ones of them it changed as well. Unchanged is
	// set when the package is the newest version as it is.
	Changes   []Change
	Behind    []string
	Conflicts []string
	Unchanged bool

	owner  string
	agent  string
	tree   Tree
	unsaid map[string]bool // paths the package says no mode of
	files  *staged
	busy   bool
	held   []func() // versions kept whole while it is looked at (holdCompared)
}

// letGo lets go of the versions a package was compared with.
func (imp *Import) letGo() {
	for _, release := range imp.held {
		release()
	}
	imp.held = nil
}

// Upload is a package that arrives. Agent is what a new service goes on. Unit
// names the service it is to update, whatever mark it carries: files whose
// names begin with a dot are easily left behind when a folder is zipped.
type Upload struct {
	Agent   string
	Unit    string
	Content io.Reader
}

// Check reads an uploaded package and says what importing it would do. It
// never reads more than the limits allow, whatever the package says it holds.
func (s *Store) Check(ctx context.Context, owner string, upload Upload, view webservice.CapabilityView) (*Import, error) {
	if owner == "" {
		return nil, notFound()
	}
	var target *Unit
	if upload.Unit != "" {
		u, err := s.unit(ctx, owner, upload.Unit)
		if err != nil {
			return nil, err
		}
		if u.State != UnitActive {
			return nil, fail(CodeUnitDeleting, "this service is being deleted")
		}
		target = &u
	}
	arrived, err := s.arriving(owner)
	if err != nil {
		return nil, err
	}
	defer arrived()
	files, err := s.objects.stage()
	if err != nil {
		return nil, err
	}
	kept := false
	defer func() {
		if !kept {
			files.close()
		}
	}()
	imp := &Import{owner: owner, agent: upload.Agent, files: files, Mode: ModeNew, Skipped: []Skipped{}, Warnings: []Problem{}, Changes: []Change{}, Behind: []string{}, Conflicts: []string{}}
	defer imp.letGo()
	origin, err := s.unpackUpload(ctx, imp, upload.Content)
	if err != nil {
		return nil, err
	}
	if err = s.relate(ctx, imp, origin, target); err != nil {
		return nil, err
	}
	if err = imp.readManifest(view); err != nil {
		return nil, err
	}
	if err = s.compare(ctx, imp); err != nil {
		return nil, err
	}
	imp.warnAboutRunning()
	imp.Files, imp.Bytes = len(imp.tree), imp.tree.Bytes()
	imp.Token, imp.ExpiresAt = randomID("imp_"), s.now().Add(importKept)
	s.importsMu.Lock()
	defer s.importsMu.Unlock()
	if s.ctx.Err() != nil {
		return nil, s.ctx.Err()
	}
	if err = s.makeRoomLocked(owner, imp); err != nil {
		return nil, err
	}
	kept = true
	s.imports[imp.Token] = imp
	return imp, nil
}

// unpackUpload writes the upload down, checks what it lists and unpacks it.
func (s *Store) unpackUpload(ctx context.Context, imp *Import, upload io.Reader) (*Origin, error) {
	f, err := os.CreateTemp(s.objects.tmp, "upload-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	src := &entryReader{r: &ctxReader{ctx, upload}}
	packed, err := io.Copy(f, io.LimitReader(src, s.limits.PackageBytes+1))
	if src.err != nil {
		return nil, errors.Join(ctx.Err(), fail(CodeUploadInterrupted, "the upload ended before all of the package arrived, nothing was changed"))
	}
	if err != nil {
		return nil, err
	}
	if packed > s.limits.PackageBytes {
		return nil, tooLarge(s.limits.PackageBytes)
	}
	imp.Packed = packed
	// However slowly uploads arrive, only so many are unpacked at a time.
	select {
	case s.reading <- struct{}{}:
		defer func() { <-s.reading }()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Minute):
		return nil, importBusy("other packages are being read; try again in a moment")
	}
	if err = countEntries(f, packed, maxEntries); err != nil {
		return nil, rejected("TOO_MANY_FILES", "", "the package lists more than "+strconv.Itoa(maxEntries)+" files and directories", maxEntries)
	}
	archive, err := zip.NewReader(f, packed)
	if err != nil {
		return nil, rejected("NOT_A_ZIP", "", "the package cannot be opened: it is not a zip file, or not all of it arrived", 0)
	}
	l, err := list(archive, s.limits, s.now())
	if err != nil {
		return nil, err
	}
	imp.Root = l.stripped
	imp.Skipped = append(imp.Skipped, l.skipped...)
	if l.decoded != "" {
		imp.Warnings = append(imp.Warnings, Problem{Code: "FILE_NAMES_DECODED", File: l.decoded, Message: "the package writes file names that are not UTF-8; they were read as GBK"})
	}
	if imp.tree, imp.unsaid, err = unpack(ctx, l, imp.files); err != nil {
		return nil, err
	}
	if l.origin == nil {
		return nil, nil
	}
	origin, err := readOrigin(l.origin)
	if err != nil {
		imp.Warnings = append(imp.Warnings, Problem{Code: "ORIGIN_UNREADABLE", File: OriginFile, Message: "the mark that says which service the package came from cannot be read; it is imported as a new one"})
		return nil, nil
	}
	return origin, nil
}

func tooLarge(limit int64) error {
	return failWith(CodePackageTooLarge, "the package is larger than "+size(limit)+", nothing was changed", map[string]any{"limit": limit})
}

func readOrigin(f *zip.File) (*Origin, error) {
	if f.UncompressedSize64 > originBytes {
		return nil, errTooMuch
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, originBytes+1))
	if err != nil || len(data) > originBytes {
		return nil, errors.Join(err, errTooMuch)
	}
	return parseOrigin(data)
}

func parseOrigin(data []byte) (*Origin, error) {
	var origin Origin
	if err := json.Unmarshal(data, &origin); err != nil {
		return nil, err
	}
	if origin.Schema != 1 || origin.Version < 1 || origin.Unit == "" {
		return nil, errors.New("not an origin mark")
	}
	return &origin, nil
}

// holdCompared keeps whole, while a package is looked at, what it is compared
// with: the newest version of its service, and the one it says it was made
// from. A version stored meanwhile leaves either only a record otherwise
// (records.go). The newest is read again once it is held.
func (s *Store) holdCompared(ctx context.Context, imp *Import, target *Unit, origin *Origin) error {
	if origin != nil && origin.Unit == target.ID {
		release, err := s.pin(ctx, target.ID, origin.Version)
		if err != nil {
			return err
		}
		imp.held = append(imp.held, release)
	}
	for range 10 {
		release, err := s.pin(ctx, target.ID, target.Last)
		if err != nil {
			return err
		}
		imp.held = append(imp.held, release)
		now, err := s.byID(ctx, target.ID)
		if err != nil || now.Last == target.Last {
			return err
		}
		*target = now
	}
	return nil
}

// relate finds out which service a package came from, and what it was made
// from there. A service of another account, or one that is gone, is the same
// as none.
func (s *Store) relate(ctx context.Context, imp *Import, origin *Origin, target *Unit) error {
	if target == nil && origin != nil {
		u, err := s.unit(ctx, imp.owner, origin.Unit)
		var gone *webservice.Error
		switch {
		case errors.As(err, &gone) && gone.Code == CodeNotFound:
		case err != nil:
			return err
		case u.State == UnitActive:
			target = &u
		}
	}
	if target == nil {
		return imp.settleModes(Tree{})
	}
	if err := s.holdCompared(ctx, imp, target, origin); err != nil {
		return err
	}
	imp.Mode, imp.Unit, imp.Latest = ModeUpdate, target, target.Last
	number, why := 0, ""
	switch {
	case origin == nil:
		why = "the package does not say which version it was made from; it is compared with the newest one"
	case origin.Unit != target.ID:
		why = "the package was made from another service; it is compared with the newest version of this one"
	default:
		number = origin.Version
		label, err := s.label(ctx, target.ID, number)
		if err != nil {
			return err
		}
		why = fmt.Sprintf("%s, which the package was made from, is not kept any more; it is compared with the newest version", label)
	}
	if number > 0 {
		v, err := s.version(ctx, target.ID, number)
		var gone *webservice.Error
		switch {
		case errors.As(err, &gone) && gone.Code == CodeNotFound:
			if r, err := s.recordOf(ctx, target.ID, number); err == nil {
				why = fmt.Sprintf("only the record of %s, which the package was made from, is kept now, not its files; it is compared with the newest version", r.Label)
			}
		case err != nil:
			return err
		case "sha256:"+v.Digest != origin.Digest:
			why = fmt.Sprintf("%s is not what the package was made from; it is compared with the newest version", v.Label)
		default:
			imp.Base, why = number, ""
		}
	}
	if why != "" {
		imp.warn("BASE_UNKNOWN", OriginFile, why)
	}
	against := imp.Base
	if against == 0 {
		against = target.Last
	}
	if against == 0 {
		return imp.settleModes(Tree{})
	}
	v, err := s.version(ctx, target.ID, against)
	if err != nil {
		return err
	}
	tree, err := s.tree(ctx, v)
	if err != nil {
		return err
	}
	imp.dropGenerated(v, tree, target.Slot)
	return imp.settleModes(tree)
}

func (imp *Import) warn(code, file, message string) {
	imp.Warnings = append(imp.Warnings, Problem{Code: code, File: file, Message: message})
}

// dropGenerated takes the documents out that the export added to a version
// without them, when they came back as they left: they are not a change.
func (imp *Import) dropGenerated(v Version, base Tree, slot string) {
	for name, data := range v.generated(base, slot) {
		if f, ok := imp.tree.Find(name); ok && f.Hash == measure(data).Hash {
			imp.tree = imp.tree.With(nil, name)
		}
	}
}

// generated are the documents a package has at its root that a version does
// not: the export writes them, the same each time.
//
// A readme.md in other letters is one as well: next to each other the two
// could not be unpacked on a system that does not tell them apart.
func (v Version) generated(tree Tree, slot string) map[string][]byte {
	has := func(name string) bool {
		return slices.ContainsFunc(tree, func(f File) bool { return strings.EqualFold(f.Path, name) })
	}
	docs := map[string][]byte{}
	if !has(ReadmeFile) {
		docs[ReadmeFile] = v.Manifest.readme(slot)
	}
	if !has(EnvExampleFile) {
		docs[EnvExampleFile] = v.Manifest.envExample()
	}
	return docs
}

// settleModes decides whether a file is executable when the package does not
// say: as it was in the version the package was made from, else by how it
// starts.
func (imp *Import) settleModes(base Tree) error {
	for i := range imp.tree {
		f := &imp.tree[i]
		if !imp.unsaid[f.Path] {
			continue
		}
		if old, ok := base.Find(f.Path); ok {
			f.Exec = old.Exec
			continue
		}
		exec, err := imp.files.startsLikeProgram(f.Hash)
		if err != nil {
			return err
		}
		f.Exec = exec
	}
	return nil
}

func (s *staged) startsLikeProgram(h Hash) (bool, error) {
	f, err := os.Open(s.path(h))
	if err != nil {
		return false, err
	}
	defer f.Close()
	var head [4]byte
	n, err := io.ReadFull(f, head[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false, err
	}
	return bytes.HasPrefix(head[:n], []byte("#!")) || bytes.Equal(head[:n], []byte("\x7fELF")), nil
}

// small is how much of a project's own files is read to make a draft of its
// manifest.
const small = 1 << 20

// readManifest takes the package's manifest, or drafts one.
func (imp *Import) readManifest(view webservice.CapabilityView) error {
	if f, ok := imp.tree.Find(ManifestFile); ok {
		data, err := imp.files.read(f.Hash, manifestBytes)
		if errors.Is(err, errTooMuch) {
			return rejected("MANIFEST_INVALID", ManifestFile, "the manifest is larger than "+size(manifestBytes), manifestBytes)
		}
		if err != nil {
			return err
		}
		m, problems, warnings := readManifest(data)
		if len(problems) > 0 {
			return (&refusal{problems: problems}).err()
		}
		imp.Manifest, imp.Warnings = m, append(imp.Warnings, warnings...)
	} else {
		read := func(f File) []byte {
			data, err := imp.files.read(f.Hash, small)
			if err != nil {
				return nil
			}
			return data
		}
		m, warnings, ok := guess(imp.tree, read, view)
		if !ok {
			return rejected("KIND_UNKNOWN", "", "the package has no "+ManifestFile+", and its files do not say what kind of service it is: there is no pom.xml, go.mod, package.json, requirements.txt, pyproject.toml or .py file at its root or one directory down", 0)
		}
		if problems := checked(m); len(problems) > 0 {
			return (&refusal{problems: problems}).err()
		}
		imp.Manifest, imp.Guessed, imp.Warnings = m, true, append(imp.Warnings, warnings...)
	}
	for _, name := range []string{imp.Manifest.Name, imp.Root, "service"} {
		if clean, err := cleanName(name); err == nil {
			imp.Name = clean
			break
		}
	}
	return nil
}

// checked is what is wrong with a manifest that was drafted, not read.
func checked(m Manifest) []Problem {
	_, problems, _ := readManifest(m.render())
	return problems
}

// compare lists what the package changes: against the version it was made
// from, and against what happened since.
func (s *Store) compare(ctx context.Context, imp *Import) error {
	if imp.Unit == nil || imp.Latest == 0 {
		return nil
	}
	v, err := s.version(ctx, imp.Unit.ID, imp.Latest)
	if err != nil {
		return err
	}
	latest, err := s.tree(ctx, v)
	if err != nil {
		return err
	}
	imp.Unchanged = imp.tree.Digest() == v.Digest
	if imp.Base == 0 {
		imp.Changes = Compare(latest, imp.tree)
		return nil
	}
	base := latest
	if imp.Base != imp.Latest {
		if v, err = s.version(ctx, imp.Unit.ID, imp.Base); err != nil {
			return err
		}
		if base, err = s.tree(ctx, v); err != nil {
			return err
		}
	}
	imp.Changes = Compare(base, imp.tree)
	mine := map[string]bool{}
	for _, change := range imp.Changes {
		mine[change.Path] = true
	}
	for _, change := range Compare(base, latest) {
		now, has := imp.tree.Find(change.Path)
		if change.New == nil && !has || change.New != nil && has && now.Hash == change.New.Hash && now.Exec == change.New.Exec {
			continue // the package has it as well
		}
		imp.Behind = append(imp.Behind, change.Path)
		if mine[change.Path] {
			imp.Conflicts = append(imp.Conflicts, change.Path)
		}
	}
	return nil
}

// What a service can be started from as it is, or be built from (webservice's
// limits), and the names of files that are left out of either.
const (
	plainSourceFiles = 5000
	plainSourceBytes = 50 << 20
	builtSourceFiles = 20000
	builtSourceBytes = 200 << 20
)

var hiddenAtRuntime = []string{"providers.json", "users.json", "users.json.secret", "mcp.json"}

// warnAboutRunning says what will not work once the service is started.
func (imp *Import) warnAboutRunning() {
	if len(imp.Manifest.Build) > 0 {
		if len(imp.tree) > builtSourceFiles || imp.tree.Bytes() > builtSourceBytes {
			imp.warn("TOO_LARGE_TO_RUN", "", "a service is built from at most "+strconv.Itoa(builtSourceFiles)+" files and "+size(builtSourceBytes)+"; this one has more")
		}
	} else {
		if len(imp.tree) > plainSourceFiles || imp.tree.Bytes() > plainSourceBytes {
			imp.warn("TOO_LARGE_TO_RUN", "", "a service without build steps is started from at most "+strconv.Itoa(plainSourceFiles)+" files and "+size(plainSourceBytes)+"; this one has more")
		}
		if f, ok := imp.tree.Find("requirements.txt"); ok && imp.Manifest.Profile == profilePython {
			if data, err := imp.files.read(f.Hash, small); err == nil && needsInstall(data) {
				imp.warn("DEPENDENCIES_NOT_INSTALLED", f.Path, "the manifest has no build step that installs requirements.txt, so the service cannot be started")
			}
		}
		if f, ok := imp.tree.Find("pyproject.toml"); ok && imp.Manifest.Profile == profilePython {
			if data, err := imp.files.read(f.Hash, small); err == nil {
				if needs, listed := projectDependencies(data); listed && len(needs) > 0 {
					imp.warn("DEPENDENCIES_NOT_INSTALLED", f.Path, "the manifest has no build step that installs what pyproject.toml lists, so the service cannot be started")
				}
			}
		}
		if f, ok := imp.tree.Find("package.json"); ok && imp.Manifest.Profile == profileNode {
			var pkg packageJSON
			if data, err := imp.files.read(f.Hash, small); err == nil && json.Unmarshal(data, &pkg) == nil && len(pkg.Dependencies) > 0 {
				imp.warn("DEPENDENCIES_NOT_INSTALLED", f.Path, "the manifest has no build step that installs the dependencies, so the service cannot be started")
			}
		}
	}
	for _, f := range imp.tree {
		if base := lastPart(f.Path); slices.Contains(hiddenAtRuntime, base) {
			imp.warn("HIDDEN_AT_RUNTIME", f.Path, "files named "+base+" are kept, but a running service does not see them")
		}
	}
}

func lastPart(name string) string {
	for i := len(name) - 1; i >= 0; i-- {
		if name[i] == '/' {
			return name[i+1:]
		}
	}
	return name
}

// ---- waiting imports ----

// makeRoomLocked keeps the number of waiting imports bounded: an account's
// oldest makes room for its newest.
func (s *Store) makeRoomLocked(owner string, imp *Import) error {
	s.dropExpiredLocked()
	mine := []*Import{}
	for _, other := range s.imports {
		if other.owner == owner && !other.busy {
			mine = append(mine, other)
		}
	}
	slices.SortFunc(mine, func(a, b *Import) int { return a.ExpiresAt.Compare(b.ExpiresAt) })
	for len(mine) >= importsPerOwner {
		s.dropLocked(mine[0])
		mine = mine[1:]
	}
	waiting := imp.Bytes
	for _, other := range s.imports {
		waiting += other.Bytes
	}
	if len(s.imports) >= importsAltogether || len(s.imports) > 0 && waiting > 4*s.limits.UnpackedBytes {
		return importBusy("too many packages are waiting to be confirmed on this platform; try again later")
	}
	return nil
}

func importBusy(message string) error {
	return &webservice.Error{Code: CodeImportBusy, Message: message, Retryable: true}
}

// arriving takes a place for an upload, and returns how to give it back.
func (s *Store) arriving(owner string) (arrived func(), err error) {
	s.importsMu.Lock()
	defer s.importsMu.Unlock()
	all := 0
	for _, n := range s.uploads {
		all += n
	}
	if s.uploads[owner] >= uploadsPerOwner || all >= uploadsAltogether {
		return nil, importBusy("other packages are being uploaded; try again when they have arrived")
	}
	s.uploads[owner]++
	return func() {
		s.importsMu.Lock()
		defer s.importsMu.Unlock()
		if s.uploads[owner]--; s.uploads[owner] == 0 {
			delete(s.uploads, owner)
		}
	}, nil
}

func (s *Store) dropLocked(imp *Import) {
	delete(s.imports, imp.Token)
	go imp.files.close()
}

func (s *Store) dropExpired() {
	s.importsMu.Lock()
	defer s.importsMu.Unlock()
	s.dropExpiredLocked()
}

func (s *Store) dropExpiredLocked() {
	now := s.now()
	for _, imp := range s.imports {
		if !imp.busy && !now.Before(imp.ExpiresAt) {
			s.dropLocked(imp)
		}
	}
}

func importGone() error {
	return fail(CodeImportExpired, "this import is not waiting any more; upload the package again")
}

// take marks a waiting import as being stored, so that it is stored once.
func (s *Store) take(owner, token string) (*Import, error) {
	s.importsMu.Lock()
	defer s.importsMu.Unlock()
	s.dropExpiredLocked()
	imp := s.imports[token]
	if imp == nil || imp.owner != owner {
		return nil, importGone()
	}
	if imp.busy {
		return nil, importBusy("this import is already being stored")
	}
	imp.busy = true
	return imp, nil
}

// release ends take: a stored import is gone, one that could not be stored
// waits on.
func (s *Store) release(imp *Import, stored bool) {
	s.importsMu.Lock()
	defer s.importsMu.Unlock()
	imp.busy = false
	if stored {
		s.dropLocked(imp)
	}
}

// Discard forgets a waiting import.
func (s *Store) Discard(owner, token string) error {
	s.importsMu.Lock()
	defer s.importsMu.Unlock()
	imp := s.imports[token]
	if imp == nil || imp.owner != owner {
		return importGone()
	}
	if imp.busy {
		return importBusy("this import is being stored")
	}
	s.dropLocked(imp)
	return nil
}

// dropImports forgets everything of an account that waits to be confirmed.
func (s *Store) dropImports(owner string) {
	s.importsMu.Lock()
	defer s.importsMu.Unlock()
	for _, imp := range s.imports {
		if imp.owner == owner && !imp.busy {
			s.dropLocked(imp)
		}
	}
}

// Confirmation is what a person decided about an import.
type Confirmation struct {
	Token  string
	Mode   string // ModeNew or ModeUpdate
	Name   string // of a new service; empty keeps what the check proposed
	Health string // the health path; empty keeps the manifest's
	// Label is what the version stored is called, empty for the next one of
	// the day: v26.11.30-rc.1 for a new service stored on 30 November 2026.
	Label string
	By    string
}

// Imported is what came of a confirmed import. Version is zero when the
// package was the newest version as it is, and nothing was stored; Label is
// what the version stored is called.
type Imported struct {
	Unit    Unit
	Version int
	Label   string
	New     bool
}

// Confirm stores an import. limit is how many services the account may have.
func (s *Store) Confirm(ctx context.Context, owner string, order Confirmation, limit int) (Imported, error) {
	imp, err := s.take(owner, order.Token)
	if err != nil {
		return Imported{}, err
	}
	stored := false
	defer func() { s.release(imp, stored) }()
	if order.Mode == "" {
		order.Mode = imp.Mode
	}
	if order.Mode != ModeNew && order.Mode != ModeUpdate {
		return Imported{}, fail(CodeInvalidArgument, "mode must be new or update")
	}
	if order.Mode == ModeUpdate && imp.Unit == nil {
		return Imported{}, fail(CodeNotAnUpdate, "this package did not come from one of your services; import it as a new one")
	}
	v, err := s.versionOfImport(ctx, imp, order)
	if err != nil {
		return Imported{}, err
	}
	if order.Mode == ModeUpdate {
		u, err := s.unit(ctx, owner, imp.Unit.ID)
		if err != nil {
			return Imported{}, err
		}
		if last, err := s.version(ctx, u.ID, u.Last); err == nil && last.Digest == v.tree.Digest() {
			stored = true
			return Imported{Unit: u}, nil
		}
		v.base, v.label = imp.Base, order.Label
		if v.against, err = s.baseTree(ctx, u, imp.Base); err != nil {
			return Imported{}, err
		}
		number, err := s.addVersion(ctx, owner, u.ID, 0, v, imp.files, nil)
		if err != nil {
			return Imported{}, err
		}
		stored = true
		if u, err = s.unit(ctx, owner, u.ID); err != nil {
			return Imported{}, err
		}
		label, err := s.label(ctx, u.ID, number)
		return Imported{Unit: u, Version: number, Label: label}, err
	}
	name := order.Name
	if name == "" {
		name = imp.Name
	}
	if name, err = cleanName(name); err != nil {
		return Imported{}, err
	}
	u := newUnit(owner, imp.agent, name, OriginImport, order.By)
	u.Slot = slotName(v.manifest.Name)
	if v.manifest.Name == "" {
		u.Slot = slotName(name)
	}
	v.label = order.Label
	u, err = s.create(ctx, u, &v, imp.files, limit)
	if err != nil {
		return Imported{}, err
	}
	stored = true
	label, err := s.label(ctx, u.ID, 1)
	return Imported{Unit: u, Version: 1, Label: label, New: true}, err
}

func newUnit(owner, agent, name, origin, by string) Unit {
	id := randomID(Prefix)
	return Unit{ID: id, Owner: owner, Agent: agent, Name: name, Slot: slotName(name), Session: "unit:" + id, Origin: origin, State: UnitActive, CreatedBy: by}
}

// baseTree is what the counts of a new version are taken against: the version
// it was made from, else the newest.
func (s *Store) baseTree(ctx context.Context, u Unit, base int) (Tree, error) {
	if base == 0 {
		base = u.Last
	}
	if base == 0 {
		return Tree{}, nil
	}
	v, err := s.version(ctx, u.ID, base)
	var gone *webservice.Error
	if errors.As(err, &gone) && gone.Code == CodeNotFound {
		return Tree{}, nil
	}
	if err != nil {
		return nil, err
	}
	return s.tree(ctx, v)
}

// versionOfImport is the version an import comes to, with its manifest as a
// file and the health path the person chose.
func (s *Store) versionOfImport(ctx context.Context, imp *Import, order Confirmation) (newVersion, error) {
	v := newVersion{tree: imp.tree, manifest: imp.Manifest, source: SourceImport, by: order.By}
	var data []byte
	if f, ok := imp.tree.Find(ManifestFile); ok {
		if order.Health == "" || order.Health == v.manifest.Health {
			return v, nil
		}
		raw, err := imp.files.read(f.Hash, manifestBytes)
		if err != nil {
			return v, err
		}
		if data, err = setField(raw, "health", order.Health); err != nil {
			return v, err
		}
	} else {
		if order.Health != "" {
			v.manifest.Health = order.Health
		}
		data = v.manifest.render()
	}
	m, problems, _ := readManifest(data)
	if len(problems) > 0 {
		return v, fail(CodeInvalidArgument, problems[0].Message)
	}
	v.manifest = m
	c, err := imp.files.add(ctx, bytes.NewReader(data), manifestBytes)
	if err != nil {
		return v, err
	}
	v.tree = imp.tree.With([]File{{Path: ManifestFile, Hash: c.Hash, Size: c.Size, Text: true, Time: s.now().UTC().Truncate(time.Second)}})
	return v, nil
}
