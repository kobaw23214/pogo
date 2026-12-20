package webdeps

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	api "github.com/yosukeno/pogo/webdeps"
)

// An archive that is not an export may be a local repository: a folder that a
// build tool fills, packed as it is (api.LocalSummary says which). It is read
// once, as it comes. Each file that may be taken is kept as content is (by its
// hash, nothing of its path is ever part of a path here) and noted, with what
// the poms and go.mod files say of where their repository is in the archive.
// When all of it has been read, those notes become the entries of an arrival,
// as the lines of an export would be, with the lists of versions that are made
// of them; from there on it is as any other import.

const (
	// What the files that say where a repository is are read for, at most.
	maxGoMod = 1 << 20
	// Of an example of what is left out, the end is kept.
	maxExample = 160
	// The disk is looked at each time that much more has been taken.
	localLookEvery = 64 << 20
)

// maxLocalMembers: files and folders of an archive that are read, at most.
// What is taken is within the number of entries; what is left out besides may
// be more.
func (c *cache) maxLocalMembers() int { return max(8*c.most, 100_000) }

// An archive is an import as it is read: its members, and of one that is
// gzipped what comes after them, which says whether all of it is as it was.
type archive struct {
	*tar.Reader
	unzipped *gzip.Reader
}

// end reads what is after the last member, so that gzip has looked at all of
// it.
func (a archive) end() error {
	if a.unzipped == nil {
		return nil
	}
	_, err := io.Copy(io.Discard, io.LimitReader(a.unzipped, 1<<20))
	return err
}

// openArchive reads the first member of an archive, which may be gzipped.
func openArchive(ctx context.Context, r io.Reader) (archive, *tar.Header, error) {
	buffered := bufio.NewReaderSize(ctxReader{ctx, r}, 64<<10)
	var in archive
	var stream io.Reader = buffered
	if magic, _ := buffered.Peek(2); bytes.Equal(magic, []byte{0x1f, 0x8b}) {
		unzipped, err := gzip.NewReader(buffered)
		if err != nil {
			return in, nil, unreadable(ctx, err)
		}
		in.unzipped, stream = unzipped, unzipped
	}
	in.Reader = tar.NewReader(stream)
	first, err := in.Next()
	switch {
	case ctx.Err() != nil:
		return in, nil, ctx.Err()
	case errors.Is(err, io.EOF), errors.Is(err, tar.ErrHeader):
		return in, nil, unknownArchive()
	case errors.Is(err, tar.ErrInsecurePath):
		return in, nil, outside(first.Name)
	case err != nil:
		return in, nil, unreadable(ctx, err)
	}
	return in, first, nil
}

func unknownArchive() *api.Error {
	return &api.Error{Code: api.CodeInvalidArchive, Message: "this is neither an exported cache nor a local repository", Details: map[string]string{"why": api.ArchiveUnknown}}
}

func outside(name string) *api.Error {
	return &api.Error{Code: api.CodeInvalidArchive, Message: "there is a path in the archive that leads outside of it: " + example(name),
		Details: map[string]string{"why": api.ArchivePath, "path": example(name)}}
}

// localReader reads a local repository.
type localReader struct {
	c   *cache
	ctx context.Context
	a   *arrival
	now time.Time
	// within: the most bytes and entries that the import can have where it is
	// held; it is refused as soon as it has more.
	mostBytes   int64
	mostEntries int

	members, taken int
	bytes          int64 // of what is held
	sinceLook      int64
	// files: what may be taken, as it was read: lines of localFile.
	files *os.File
	out   *bufio.Writer
	// Where repositories are in the archive, as the files say: of each folder
	// of a Maven version that has a pom, and of each Go module (the folder above
	// @v), the folder that its repository is in, as an index of roots, or -1 if
	// its pom or go.mod does not say; and how many said so of each root.
	roots     []string
	mavenDirs map[string]int
	goDirs    map[string]int
	votes     map[api.Kind]map[int]int
	skipped   map[string]*api.LocalSkip
}

// A localFile is a file that may be taken, as it was read.
type localFile struct {
	Path   string    `json:"p"`
	Kind   api.Kind  `json:"k"`
	Digest string    `json:"d"`
	Size   int64     `json:"s"`
	Time   time.Time `json:"t"`
}

// receiveLocal reads a local repository, and holds what it has as an arrival.
// What waits for a summary is held as the base library's, whatever the options
// say of where it goes: there it is within no limit of bytes, so that nothing
// is removed to make room for it before that is known.
func (c *cache) receiveLocal(ctx context.Context, in archive, first *tar.Header, options api.ImportOptions) (_ *arrival, err error) {
	hold := options.Base || options.Summary
	r := &localReader{
		c: c, ctx: ctx, now: c.now().UTC(),
		a:         &arrival{brought: map[string]int64{}, base: hold, local: &api.LocalSummary{}},
		mavenDirs: map[string]int{}, goDirs: map[string]int{},
		votes:   map[api.Kind]map[int]int{api.Maven: {}, api.Go: {}},
		skipped: map[string]*api.LocalSkip{},
	}
	c.mu.Lock()
	bases := c.baseEntries
	c.mu.Unlock()
	switch {
	case options.Summary:
		// It has to fit in one or the other.
		r.mostBytes, r.mostEntries = -1, c.most
	case hold:
		r.mostBytes, r.mostEntries = -1, c.most-bases
	default:
		r.mostBytes, r.mostEntries = c.limit, c.most
	}
	if r.files, err = os.CreateTemp(c.dir+"/new", "local-*"); err != nil {
		return nil, err
	}
	defer func() {
		r.files.Close()
		_ = os.Remove(r.files.Name())
		if err != nil {
			c.release(r.a)
		}
	}()
	r.out = bufio.NewWriterSize(r.files, 64<<10)
	if err := r.read(in, first); err != nil {
		return nil, err
	}
	if err := r.finish(); err != nil {
		return nil, unreadable(ctx, err)
	}
	if c.durable {
		syncDisks()
	}
	return r.a, nil
}

func (r *localReader) read(in archive, header *tar.Header) error {
	most := r.c.maxLocalMembers()
	for {
		if r.members++; r.members > most {
			return &api.Error{Code: api.CodeInvalidArchive, Message: fmt.Sprintf("the archive has more than %d files and folders", most),
				Details: map[string]string{"why": api.ArchiveMembers, "most": strconv.Itoa(most)}}
		}
		if err := r.member(in, header); err != nil {
			return unreadable(r.ctx, err)
		}
		var err error
		header, err = in.Next()
		switch {
		case err == io.EOF:
			if err := in.end(); err != nil {
				return unreadable(r.ctx, err)
			}
			return nil
		case errors.Is(err, tar.ErrInsecurePath):
			return outside(header.Name)
		case err != nil:
			return unreadable(r.ctx, err)
		}
	}
}

func (r *localReader) member(in io.Reader, header *tar.Header) error {
	switch header.Typeflag {
	case tar.TypeDir, tar.TypeXGlobalHeader:
		return nil
	case tar.TypeReg:
	default:
		return &api.Error{Code: api.CodeInvalidArchive, Message: "there is a link, or something else that is not a file, in the archive: " + example(header.Name),
			Details: map[string]string{"why": api.ArchiveLink, "path": example(header.Name)}}
	}
	name, ok := localPath(header.Name)
	if !ok {
		return outside(header.Name)
	}
	if name == "" {
		return nil
	}
	kind, why := localKind(name)
	if why != "" {
		r.skip(why, name, header.Size)
		return nil
	}
	return r.take(in, name, kind, header)
}

// localPath is a member's path as it is read here, or "" for the archive's
// top. Nothing of it is ever a path on the disk; but a path that leads out of
// the archive is not what a copy of a folder has.
func localPath(name string) (string, bool) {
	if strings.HasPrefix(name, "/") || strings.ContainsRune(name, 0) {
		return "", false
	}
	for _, element := range strings.Split(name, "/") {
		if element == ".." {
			return "", false
		}
	}
	if clean := path.Clean(name); clean != "." {
		return clean, true
	}
	return "", true
}

// localKind says, by its path alone, of which kind a file may be, or why it is
// left out.
func localKind(name string) (api.Kind, string) {
	names := strings.Split(name, "/")
	n := len(names)
	dirs, file := names[:n-1], names[n-1]
	lower := strings.ToLower(file)
	switch {
	case file == ".DS_Store" || strings.HasPrefix(file, "._") || lower == "thumbs.db" || lower == "desktop.ini" || slices.Contains(dirs, "__MACOSX"):
		return "", api.LocalSkipSystem
	case slices.Contains(dirs, "_cacache"):
		return "", api.LocalSkipNPM
	}
	if i := slices.Index(dirs, "@v"); i >= 0 {
		return goKind(names, i)
	}
	switch {
	case slices.Contains(dirs, "sumdb"):
		return "", api.LocalSkipSumDB
	case file == "_remote.repositories" || file == "resolver-status.properties" || strings.HasSuffix(file, ".lastUpdated") ||
		strings.HasPrefix(file, "maven-metadata") && strings.Contains(file, ".xml"):
		return "", api.LocalSkipRecords
	case partialName(file):
		return "", api.LocalSkipPartial
	case strings.HasSuffix(file, ".whl"):
		// Never a file of Maven's, wherever it is.
		if pythonProject(file) != "" {
			return api.PyPI, ""
		}
		return "", api.LocalSkipUnknown
	}
	if n >= 4 {
		artifact, version := names[n-3], names[n-2]
		if strings.HasSuffix(version, "-SNAPSHOT") && strings.HasPrefix(file, artifact+"-") {
			return "", api.LocalSkipSnapshot
		}
		if mavenShaped(names) {
			return api.Maven, ""
		}
	}
	if pythonProject(file) != "" {
		return api.PyPI, ""
	}
	return "", api.LocalSkipUnknown
}

func partialName(file string) bool {
	for _, end := range []string{".part", ".lock", ".partial", ".tmp"} {
		if strings.HasSuffix(file, end) {
			return true
		}
	}
	return strings.Contains(file, ".tmp-") || strings.Contains(file, ".partial-")
}

// goKind says what a file below @v is: what the go command downloaded (list,
// .info, .mod, .zip of a version that never changes), or why it is left out.
func goKind(names []string, at int) (api.Kind, string) {
	file := names[len(names)-1]
	switch {
	case at != len(names)-2 || at == 0:
		return "", api.LocalSkipUnknown
	case file == "list":
		return api.Go, ""
	case strings.HasSuffix(file, ".ziphash"):
		return "", api.LocalSkipRecords
	case partialName(file):
		return "", api.LocalSkipPartial
	}
	for _, end := range []string{".info", ".mod", ".zip"} {
		if version, ok := strings.CutSuffix(file, end); ok && goVersion.MatchString(version) && !strings.HasPrefix(version, ".") && goCanonical.MatchString(version) {
			return api.Go, ""
		}
	}
	return "", api.LocalSkipUnknown
}

// mavenShaped: a file at the place of an artifact, by the last folders of its
// path, which are the artifact's and the version's.
func mavenShaped(names []string) bool {
	n := len(names)
	artifact, version, file := names[n-3], names[n-2], names[n-1]
	if !mavenName.MatchString(artifact) || !mavenName.MatchString(version) || !mavenName.MatchString(file) {
		return false
	}
	rest, ok := strings.CutPrefix(file, artifact+"-"+version)
	return ok && (strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "-"))
}

// pythonProject is the project of a wheel or of a source archive, by its name
// (PEP 427, PEP 625; an older source archive's name may have dashes, and its
// version begins with a digit), as PyPI's pages are called; or "".
func pythonProject(file string) string {
	if !pypiFile.MatchString(file) {
		return ""
	}
	if stem, ok := strings.CutSuffix(file, ".whl"); ok {
		parts := strings.Split(stem, "-")
		if len(parts) != 5 && len(parts) != 6 || !pypiName.MatchString(parts[0]) || !startsWithDigit(parts[1]) {
			return ""
		}
		return pypiNormal(parts[0])
	}
	for _, end := range []string{".tar.gz", ".zip", ".tar.bz2", ".tgz"} {
		stem, ok := strings.CutSuffix(file, end)
		if !ok {
			continue
		}
		for i := 1; i < len(stem)-1; i++ {
			if stem[i] == '-' && startsWithDigit(stem[i+1:]) {
				if name := stem[:i]; pypiName.MatchString(name) {
					return pypiNormal(name)
				}
				return ""
			}
		}
		return ""
	}
	return ""
}

func startsWithDigit(s string) bool { return s != "" && '0' <= s[0] && s[0] <= '9' }

// take keeps a file's content, and notes it. A pom, or a module's go.mod, says
// where its repository is.
func (r *localReader) take(in io.Reader, name string, kind api.Kind, header *tar.Header) error {
	part, err := r.c.create()
	if err != nil {
		return err
	}
	defer part.drop()
	var said *bytes.Buffer
	content := in
	if most := sayingLimit(kind, name); most > 0 && header.Size <= most {
		said = &bytes.Buffer{}
		content = io.TeeReader(in, said)
	}
	if _, err := io.Copy(part, content); err != nil {
		return err
	}
	if part.size != header.Size {
		return invalidArchive("the archive has been cut off")
	}
	if err := r.hold(part); err != nil {
		return err
	}
	if r.taken++; r.taken > r.mostEntries {
		return r.tooMany(r.taken)
	}
	names := strings.Split(name, "/")
	switch {
	case kind == api.Maven && strings.HasSuffix(name, ".pom"):
		r.mavenDirs[path.Dir(name)] = r.rootIndex(api.Maven, said, func(data []byte) (string, bool) { return mavenRootOf(names, data) })
	case kind == api.Go && strings.HasSuffix(name, ".mod"):
		dir := names[:len(names)-2]
		r.goDirs[strings.Join(dir, "/")] = r.rootIndex(api.Go, said, func(data []byte) (string, bool) { return goRootOf(dir, data) })
	}
	when := header.ModTime.UTC()
	if when.IsZero() || when.After(r.now) {
		when = r.now
	}
	line, _ := json.Marshal(localFile{Path: name, Kind: kind, Digest: part.digest(), Size: part.size, Time: when})
	_, err = r.out.Write(append(line, '\n'))
	return err
}

// sayingLimit: of a file that says where its repository is, how much of it is
// read; 0 of others.
func sayingLimit(kind api.Kind, name string) int64 {
	switch {
	case kind == api.Maven && strings.HasSuffix(name, ".pom"):
		return maxPOM
	case kind == api.Go && strings.HasSuffix(name, ".mod"):
		return maxGoMod
	}
	return 0
}

// rootIndex is where a file says its repository is, as an index of roots, and
// counts it; -1 if it does not say.
func (r *localReader) rootIndex(kind api.Kind, said *bytes.Buffer, of func([]byte) (string, bool)) int {
	if said == nil {
		return -1
	}
	root, ok := of(said.Bytes())
	if !ok {
		return -1
	}
	i := slices.Index(r.roots, root)
	if i < 0 {
		i = len(r.roots)
		r.roots = append(r.roots, root)
	}
	r.votes[kind][i]++
	return i
}

// mavenRootOf is the folder that a pom's repository is in, by its groupId: the
// folders above the pom are those of its group, artifact and version.
func mavenRootOf(names []string, data []byte) (string, bool) {
	m, err := parsePOM(data)
	n := len(names)
	if err != nil || m.group == "" || strings.Contains(m.group, "${") || m.artifact != names[n-3] {
		return "", false
	}
	group := strings.Split(m.group, ".")
	dir := names[:n-3]
	if len(dir) < len(group) || !slices.Equal(dir[len(dir)-len(group):], group) {
		return "", false
	}
	return strings.Join(dir[:len(dir)-len(group)], "/"), true
}

// goRootOf is the folder that a module's download cache is in, by the module
// that its go.mod says it is.
func goRootOf(dir []string, data []byte) (string, bool) {
	module := goModulePath(data)
	if module == "" {
		return "", false
	}
	escaped := strings.Split(goEscape(module), "/")
	if !goModule(escaped) || len(dir) < len(escaped) || !slices.Equal(dir[len(dir)-len(escaped):], escaped) {
		return "", false
	}
	return strings.Join(dir[:len(dir)-len(escaped)], "/"), true
}

// goModulePath is the module that a go.mod says it is, or "".
func goModulePath(data []byte) string {
	if !utf8.Valid(data) {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "module")
		if !ok || rest == "" || rest[0] != ' ' && rest[0] != '\t' && rest[0] != '"' {
			continue
		}
		rest = strings.TrimSpace(rest)
		if unquoted, err := strconv.Unquote(rest); err == nil {
			rest = unquoted
		}
		return rest
	}
	return ""
}

// goUnescape is a version as the go command writes it, of the one in a path.
func goUnescape(escaped string) (string, bool) {
	var out strings.Builder
	bang := false
	for _, c := range escaped {
		switch {
		case bang:
			if c < 'a' || c > 'z' {
				return "", false
			}
			out.WriteRune(c - 'a' + 'A')
			bang = false
		case c == '!':
			bang = true
		default:
			out.WriteRune(c)
		}
	}
	return out.String(), !bang
}

// hold keeps a part's content for the arrival, once, however often the archive
// has it.
func (r *localReader) hold(p *part) error {
	digest := p.digest()
	c := r.c
	c.mu.Lock()
	if _, has := r.a.brought[digest]; has {
		c.mu.Unlock()
		return nil
	}
	if err := c.adoptLocked(p); err != nil {
		c.mu.Unlock()
		return err
	}
	c.useLocked(digest, p.size, r.a.base)
	r.a.brought[digest] = p.size
	c.mu.Unlock()
	r.bytes += p.size
	if r.mostBytes >= 0 && r.bytes > r.mostBytes {
		return &api.Error{
			Code:    api.CodeCacheLimit,
			Message: fmt.Sprintf("the archive has more than %d MiB, and the cache takes %d MiB", r.bytes>>20, c.limit>>20),
			Details: map[string]string{"archive_bytes": fmt.Sprint(r.bytes), "limit_bytes": fmt.Sprint(c.limit)},
		}
	}
	if r.sinceLook += p.size; r.sinceLook >= localLookEvery {
		r.sinceLook = 0
		if !c.room(0) {
			return errNoRoom
		}
	}
	return nil
}

func (r *localReader) tooMany(entries int) *api.Error {
	c := r.c
	c.mu.Lock()
	bases := c.baseEntries
	c.mu.Unlock()
	return &api.Error{
		Code:    api.CodeCacheLimit,
		Message: fmt.Sprintf("the archive has more than %d things, and the cache takes %d, of which the base library has %d", entries, c.most, bases),
		Details: map[string]string{"archive_blobs": fmt.Sprint(entries), "most_entries": fmt.Sprint(c.most), "base_entries": fmt.Sprint(bases)},
	}
}

func (r *localReader) skip(why, name string, size int64) {
	s := r.skipped[why]
	if s == nil {
		s = &api.LocalSkip{Why: why}
		r.skipped[why] = s
	}
	s.Count++
	s.Bytes += size
	if len(s.Examples) < api.MaxLocalExamples {
		s.Examples = append(s.Examples, example(name))
	}
}

// example is a path as a summary has it: its end, if it is long.
func example(name string) string {
	name = strings.ToValidUTF8(name, "�")
	if runes := []rune(name); len(runes) > maxExample {
		return "…" + string(runes[len(runes)-maxExample+1:])
	}
	return name
}

// The making of entries, once all of it has been read.

// localForm is what is known of a form while entries are made of it.
type localForm struct {
	files int
	bytes int64
}

// finish makes entries of what was noted: each file where its repository says,
// unless the archive has it twice, and of each module and project, the list of
// its versions. What no entry has is let go of.
func (r *localReader) finish() error {
	if err := r.out.Flush(); err != nil {
		return err
	}
	if _, err := r.files.Seek(0, io.SeekStart); err != nil {
		return err
	}
	list, err := os.CreateTemp(r.c.dir+"/new", "import-*")
	if err != nil {
		return err
	}
	r.a.list = list
	out := bufio.NewWriterSize(list, 64<<10)
	write := func(e entry) error {
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		_, err = out.Write(append(line, '\n'))
		return err
	}
	mavenRoot, goRoot := r.dominant(api.Maven), r.dominant(api.Go)
	used := map[string]bool{}
	seen := map[[16]byte]bool{}
	forms := map[api.Kind]*localForm{}
	versions := map[string][]string{} // of each module: "go/<module>/@v/", and its versions
	pages := map[string][]simpleFile{}
	pythonDirs := map[string]bool{}
	lines := bufio.NewReaderSize(r.files, 64<<10)
	for read := 0; ; read++ {
		if read%1000 == 0 && r.ctx.Err() != nil {
			return r.ctx.Err()
		}
		line, err := lines.ReadBytes('\n')
		if err == io.EOF && len(line) == 0 {
			break
		}
		if err != nil {
			return err
		}
		var f localFile
		if err := json.Unmarshal(line, &f); err != nil {
			return err
		}
		kind, key, why := r.keyOf(f, mavenRoot, goRoot)
		if why != "" {
			r.skip(why, f.Path, f.Size)
			continue
		}
		// A module's list is made again of the versions that are here, below.
		prefix, isList := strings.CutSuffix(key, "/@v/list")
		e := entry{Key: key, Digest: f.Digest, Size: f.Size, Fixed: !isList, Fetched: f.Time}
		if !repositories[kind].valid(strings.TrimPrefix(key, string(kind)+"/"), e) || len(key) > maxPath {
			r.skip(api.LocalSkipUnknown, f.Path, f.Size)
			continue
		}
		sum := sha256.Sum256([]byte(key))
		if id := [16]byte(sum[:16]); seen[id] {
			r.skip(api.LocalSkipTwice, f.Path, f.Size)
			continue
		} else {
			seen[id] = true
		}
		form := forms[kind]
		if form == nil {
			form = &localForm{}
			forms[kind] = form
		}
		form.files++
		form.bytes += f.Size
		if isList {
			if versions[prefix+"/@v/"] == nil {
				versions[prefix+"/@v/"] = []string{}
			}
			continue
		}
		if err := write(e); err != nil {
			return err
		}
		used[f.Digest] = true
		switch kind {
		case api.Go:
			at := strings.LastIndex(key, "/@v/") + len("/@v/")
			if version, ok := strings.CutSuffix(key[at:], ".mod"); ok {
				if plain, ok := goUnescape(version); ok {
					versions[key[:at]] = append(versions[key[:at]], plain)
				}
			}
		case api.PyPI:
			project, file, _ := strings.Cut(strings.TrimPrefix(key, "pypi/file/"), "/")
			pages[project] = append(pages[project], simpleFile{Name: file, Hashes: map[string]string{"sha256": f.Digest}, Size: f.Size})
			pythonDirs[path.Dir(f.Path)] = true
		}
	}
	// The lists of versions that builds find versions by.
	made := 0
	for _, prefix := range sortedKeys(versions) {
		list := versions[prefix]
		if len(list) == 0 {
			continue
		}
		slices.Sort(list)
		if err := r.make(prefix+"list", []byte(strings.Join(slices.Compact(list), "\n")+"\n"), used, write); err != nil {
			return err
		}
		made++
	}
	for _, project := range sortedKeys(pages) {
		files := pages[project]
		slices.SortFunc(files, func(x, y simpleFile) int { return strings.Compare(x.Name, y.Name) })
		page, err := json.Marshal(simplePage{Files: files})
		if err != nil {
			return err
		}
		if err := r.make(pypiPrefix+project, page, used, write); err != nil {
			return err
		}
		made++
	}
	if err := out.Flush(); err != nil {
		return err
	}
	// What no entry has is let go of.
	r.c.mu.Lock()
	for digest := range r.a.brought {
		if !used[digest] {
			r.c.unuseLocked(digest, r.a.base)
			delete(r.a.brought, digest)
		}
	}
	r.c.mu.Unlock()
	summary := r.a.local
	for _, kind := range api.Kinds {
		form := forms[kind]
		if form == nil {
			continue
		}
		one := api.LocalForm{Kind: kind, Files: form.files, Bytes: form.bytes}
		switch kind {
		case api.Maven:
			one.Form, one.Root = api.LocalMaven, mavenRoot
		case api.Go:
			one.Form, one.Root = api.LocalGo, goRoot
		case api.PyPI:
			one.Form = api.LocalPython
			if len(pythonDirs) == 1 {
				for dir := range pythonDirs {
					one.Root = strings.TrimPrefix(dir, ".")
				}
			}
		}
		summary.Forms = append(summary.Forms, one)
	}
	summary.Made = made
	for _, why := range api.LocalSkips {
		if s := r.skipped[why]; s != nil {
			summary.Skipped = append(summary.Skipped, *s)
		}
	}
	if len(summary.Forms) == 0 {
		refusal := unknownArchive()
		if r.skipped[api.LocalSkipNPM] != nil {
			refusal = &api.Error{Code: api.CodeInvalidArchive, Message: "this is npm's cache, which is by content and cannot be imported: npm's packages come with a fill of package-lock.json", Details: map[string]string{"why": api.ArchiveNPMCache}}
		}
		return refusal
	}
	entries := 0
	for _, form := range forms {
		entries += form.files
	}
	if entries+made > r.mostEntries {
		return r.tooMany(entries + made)
	}
	var total int64
	for _, size := range r.a.brought {
		total += size
	}
	r.a.about = manifest{Format: "local", Version: exportVersion, Kinds: api.Kinds, Blobs: len(r.a.brought), Bytes: total, Created: r.now}
	return nil
}

// keyOf is the key of a file that was noted, and its kind; or why it is left
// out.
func (r *localReader) keyOf(f localFile, mavenRoot, goRoot string) (api.Kind, string, string) {
	names := strings.Split(f.Path, "/")
	n := len(names)
	switch f.Kind {
	case api.Maven:
		dir := path.Dir(f.Path)
		root, known := r.rootOf(r.mavenDirs, dir, api.Maven, mavenRoot)
		if !known {
			if _, hasPom := r.mavenDirs[dir]; !hasPom {
				// No pom anywhere that says where a repository is, and none beside
				// it: it may well be Python's.
				if project := pythonProject(names[n-1]); project != "" {
					return api.PyPI, "pypi/file/" + project + "/" + names[n-1], ""
				}
				return "", "", api.LocalSkipUnknown
			}
			root = rootAbove(names[:n-3], "repository")
		}
		rel, ok := below(root, f.Path)
		if !ok {
			return "", "", api.LocalSkipOutside
		}
		relNames := strings.Split(rel, "/")
		if len(relNames) < 4 || !mavenPath(relNames) || !mavenFixed(relNames) {
			return "", "", api.LocalSkipUnknown
		}
		return api.Maven, "maven/" + rel, ""
	case api.Go:
		at := slices.Index(names, "@v")
		dir := strings.Join(names[:at], "/")
		root, known := r.rootOf(r.goDirs, dir, api.Go, goRoot)
		if !known {
			root = goCacheRoot(names[:at])
		}
		rel, ok := below(root, f.Path)
		if !ok {
			return "", "", api.LocalSkipOutside
		}
		return api.Go, "go/" + rel, ""
	case api.PyPI:
		if project := pythonProject(names[n-1]); project != "" {
			return api.PyPI, "pypi/file/" + project + "/" + names[n-1], ""
		}
	}
	return "", "", api.LocalSkipUnknown
}

// rootOf is where the repository of a folder is: as its own pom or go.mod
// says, or else as most of them say.
func (r *localReader) rootOf(dirs map[string]int, dir string, kind api.Kind, dominant string) (string, bool) {
	if i, ok := dirs[dir]; ok && i >= 0 {
		return r.roots[i], true
	}
	if len(r.votes[kind]) > 0 {
		return dominant, true
	}
	return "", false
}

// dominant is the root that most files of a kind say their repository is in;
// of as many, the one nearest to the top.
func (r *localReader) dominant(kind api.Kind) string {
	best, votes := -1, 0
	for i, n := range r.votes[kind] {
		if best < 0 || n > votes || n == votes && (len(r.roots[i]) < len(r.roots[best]) || len(r.roots[i]) == len(r.roots[best]) && r.roots[i] < r.roots[best]) {
			best, votes = i, n
		}
	}
	if best < 0 {
		return ""
	}
	return r.roots[best]
}

// rootAbove: the folders up to the first one of that name, if there is one.
func rootAbove(dirs []string, name string) string {
	if i := slices.Index(dirs, name); i >= 0 {
		return strings.Join(dirs[:i+1], "/")
	}
	return ""
}

// goCacheRoot: of a module whose go.mod does not say what it is, where the
// download cache is, by the folders that the go command puts it in.
func goCacheRoot(dirs []string) string {
	for i := len(dirs) - 2; i >= 0; i-- {
		if dirs[i] == "cache" && dirs[i+1] == "download" {
			return strings.Join(dirs[:i+2], "/")
		}
	}
	return ""
}

// below is a path below a root, which is "" at the archive's top.
func below(root, name string) (string, bool) {
	if root == "" {
		return name, true
	}
	return strings.CutPrefix(name, root+"/")
}

// make keeps a list of versions that was made here, as an entry that is merged
// with the one here, if there is one.
func (r *localReader) make(key string, content []byte, used map[string]bool, write func(entry) error) error {
	p, err := r.c.create()
	if err != nil {
		return err
	}
	defer p.drop()
	if _, err := p.Write(content); err != nil {
		return err
	}
	if err := r.hold(p); err != nil {
		return err
	}
	used[p.digest()] = true
	return write(entry{Key: key, Digest: p.digest(), Size: p.size, Fetched: r.now})
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// fitsOf says whether an import can go into the base library, and into the
// cache: the base library takes as many more entries as there may be, and the
// cache what is within its limits.
func (c *cache) fitsOf(review api.Review, promoted int) (base, cache bool) {
	c.mu.Lock()
	bases := c.baseEntries
	c.mu.Unlock()
	return bases+review.New+promoted <= c.most, review.Bytes <= c.limit && review.Entries <= c.most
}

// refusedFor is why an import does not fit where it is to go.
func (c *cache) refusedFor(review api.Review, base bool) *api.Error {
	c.mu.Lock()
	bases := c.baseEntries
	c.mu.Unlock()
	if !base && review.Bytes > c.limit {
		return &api.Error{
			Code:    api.CodeCacheLimit,
			Message: fmt.Sprintf("the archive has %d MiB, and the cache takes %d MiB", review.Bytes>>20, c.limit>>20),
			Details: map[string]string{"archive_bytes": fmt.Sprint(review.Bytes), "limit_bytes": fmt.Sprint(c.limit)},
		}
	}
	return &api.Error{
		Code:    api.CodeCacheLimit,
		Message: fmt.Sprintf("the archive has %d things, and the cache takes %d, of which the base library has %d", review.Entries, c.most, bases),
		Details: map[string]string{"archive_blobs": fmt.Sprint(review.Entries), "most_entries": fmt.Sprint(c.most), "base_entries": fmt.Sprint(bases)},
	}
}

// holdAs holds what an arrival brought as the base library's, or not.
func (c *cache) holdAs(a *arrival, base bool) {
	if a.base == base {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for digest, size := range a.brought {
		c.useLocked(digest, size, base)
		c.unuseLocked(digest, a.base)
	}
	a.base = base
}

// damagedStream: what gzip says of a stream that is not one, or is damaged.
func damagedStream(err error) bool {
	var corrupt flate.CorruptInputError
	return errors.Is(err, gzip.ErrHeader) || errors.Is(err, gzip.ErrChecksum) || errors.As(err, &corrupt)
}
