package webunit

import (
	"bufio"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
)

// What a build result brings along, read in passing: a delivery package is made
// while it is sent, and nothing of a result is put on the disk or kept in memory
// for it.

// Dependency is something a service was built with and carries.
type Dependency struct {
	Ecosystem string `json:"ecosystem"` // maven, go, npm or pypi
	Name      string `json:"name"`
	Version   string `json:"version"`
	// Checksum is of what was installed: the file itself ("sha256:…"), what Go and
	// npm check it by ("h1:…", "sha512-…"), or for a Python package its RECORD,
	// which has the checksum of each of its files.
	Checksum string `json:"checksum,omitempty"`
	Path     string `json:"path,omitempty"` // of its file among the artifacts
}

// inventory collects the dependencies of a result as its files go by.
type inventory struct {
	entry string  // what is started
	held  *seeker // looks into what an archive holds, nil for not at all
	left  int64   // how much more archives may unpack to
	room  int     // how much more is kept of what is found
	found []Dependency
	notes []string // what could not be read

	sums     map[string]string     // of Go's modules, by module and version
	packages map[string]Dependency // npm, by directory
	locks    map[string]npmLock    // by directory of the lock
	dists    map[string]Dependency // pypi, by directory
	records  map[string]string     // checksum of a RECORD, by directory
}

func newInventory(entry string) *inventory {
	return &inventory{entry: entry, left: inventoryUnpacked, room: inventoryRoom, sums: map[string]string{}, packages: map[string]Dependency{}, locks: map[string]npmLock{}, dists: map[string]Dependency{}, records: map[string]string{}}
}

const (
	inventoryText  = 16 << 20 // how much of a text file is read
	inventoryNotes = 20
)

// What a result says of itself is whoever built it's to make up.
var (
	// inventoryUnpacked is how much its archives may unpack to: a small one can be
	// made to unpack to very much.
	inventoryUnpacked int64 = 4 << 30
	// inventoryRoom is how much text is kept of what is found.
	inventoryRoom = 32 << 20
)

// keep makes room for something that was found, if there is any left.
func (inv *inventory) keep(texts ...string) bool {
	if inv.room < 0 {
		return false
	}
	for _, text := range texts {
		inv.room -= len(text)
	}
	if inv.room -= 64; inv.room < 0 {
		inv.notes = append(inv.notes, "there are more dependencies than are listed")
		return false
	}
	return true
}

var errUnpacked = errors.New("the archives unpack to too much to be looked through")

// unpacking counts what an archive unpacks to.
type unpacking struct {
	*inventory
	from io.Reader
}

func (u unpacking) Read(p []byte) (int, error) {
	if u.left <= 0 {
		return 0, errUnpacked
	}
	n, err := u.from.Read(p[:min(int64(len(p)), u.left)])
	u.left -= int64(n)
	return n, err
}

func (inv *inventory) note(format string, args ...any) {
	if len(inv.notes) < inventoryNotes {
		inv.notes = append(inv.notes, fmt.Sprintf(format, args...))
	}
}

var (
	npmPackage = regexp.MustCompile(`(?:^|/)node_modules/(?:@[^/]+/)?[^/]+/package\.json$`)
	jarName    = regexp.MustCompile(`^(.+?)-(\d[0-9A-Za-z.+_-]*)\.[jw]ar$`)
)

// reader is what reads a file for its dependencies, nil for one that says
// nothing. head is how the file begins. A reader need not read to the end.
func (inv *inventory) reader(name string, head []byte, exec bool) func(io.Reader) {
	base := path.Base(name)
	switch {
	case strings.HasSuffix(base, ".jar") || strings.HasSuffix(base, ".war"):
		return func(r io.Reader) { inv.jar(name, r) }
	case bytes.HasPrefix(head, []byte("\x7fELF")) && exec:
		return func(r io.Reader) { inv.program(name, r) }
	case npmPackage.MatchString(name):
		return func(r io.Reader) { inv.npm(name, r) }
	case base == "package-lock.json" || strings.HasSuffix(name, "node_modules/.package-lock.json"):
		return func(r io.Reader) { inv.lock(name, r) }
	case base == "METADATA" && strings.HasSuffix(path.Dir(name), ".dist-info"):
		return func(r io.Reader) { inv.dist(name, r) }
	case base == "RECORD" && strings.HasSuffix(path.Dir(name), ".dist-info"):
		return func(r io.Reader) {
			m := newMeter()
			if _, err := io.Copy(m, r); err == nil && inv.keep(name) {
				inv.records[path.Dir(name)] = "sha256:" + m.content().Hash.String()
			}
		}
	}
	return nil
}

// list is everything that was found, in order.
func (inv *inventory) list() []Dependency {
	out := slices.Clone(inv.found)
	for i, d := range out {
		if d.Ecosystem == "go" && d.Checksum == "" {
			// Built from vendored source, a program does not say.
			out[i].Checksum = inv.sums[d.Name+" "+d.Version]
		}
	}
	for dir, d := range inv.dists {
		d.Checksum = inv.records[dir]
		out = append(out, d)
	}
	out = append(out, inv.npmList()...)
	slices.SortFunc(out, func(a, b Dependency) int {
		return strings.Compare(a.Ecosystem+"\x00"+a.Name+"\x00"+a.Version+"\x00"+a.Path, b.Ecosystem+"\x00"+b.Name+"\x00"+b.Version+"\x00"+b.Path)
	})
	return slices.CompactFunc(out, func(a, b Dependency) bool { return a == b })
}

// ---- Java ----

// jar reads an archive: what it holds in the places a server looks for
// libraries in, and what Maven says it was made of.
func (inv *inventory) jar(name string, r io.Reader) {
	m := newMeter()
	libraries, poms, err := inv.archive(name, io.TeeReader(r, m), 0)
	if err != nil {
		inv.note("%s: %v", name, err)
	}
	inv.found = append(inv.found, libraries...)
	if name != inv.entry {
		// A library beside what is started.
		if _, err = io.Copy(m, r); err != nil {
			return
		}
		d := library(path.Base(name), poms)
		d.Checksum, d.Path = "sha256:"+m.content().Hash.String(), name
		if inv.keep(d.Name, d.Version, d.Checksum, d.Path) {
			inv.found = append(inv.found, d)
		}
		return
	}
	// What was merged into it; its own project is what its name says.
	own := library(path.Base(name), poms)
	for _, pom := range poms {
		if len(libraries) == 0 && len(poms) > 1 && pom != own {
			inv.found = append(inv.found, pom)
		}
	}
}

// library is what an archive is, by its name and what Maven says in it.
func library(file string, poms []Dependency) Dependency {
	out := Dependency{Ecosystem: "maven", Name: strings.TrimSuffix(strings.TrimSuffix(file, ".jar"), ".war")}
	if m := jarName.FindStringSubmatch(file); m != nil {
		out.Name, out.Version = m[1], m[2]
	}
	for _, pom := range poms {
		_, artifact, _ := strings.Cut(pom.Name, ":")
		if len(poms) == 1 || artifact == out.Name || strings.HasPrefix(file, artifact+"-"+pom.Version) {
			return pom
		}
	}
	return out
}

// archive reads a zip from its start to its end.
func (inv *inventory) archive(of string, r io.Reader, depth int) (libraries, poms []Dependency, err error) {
	z := &zipStream{r: bufio.NewReaderSize(r, 64<<10)}
	for {
		name, content, err := z.next()
		if err == io.EOF {
			return libraries, poms, nil
		}
		if err != nil {
			return libraries, poms, err
		}
		content = unpacking{inv, content}
		if inv.held != nil {
			content = io.TeeReader(content, inv.held.file(of+"!/"+name))
		}
		dir, base := path.Split(name)
		switch {
		case strings.HasPrefix(name, "META-INF/maven/") && base == "pom.properties":
			data, err := io.ReadAll(io.LimitReader(content, 64<<10))
			if err != nil {
				return libraries, poms, err
			}
			if pom, ok := pomOf(data); ok && inv.keep(pom.Name, pom.Version) {
				poms = append(poms, pom)
			}
		case depth == 0 && (dir == "BOOT-INF/lib/" || dir == "WEB-INF/lib/") && strings.HasSuffix(base, ".jar"):
			m := newMeter()
			passing := io.TeeReader(content, m)
			_, inner, err := inv.archive(of+"!/"+name, passing, depth+1)
			if err != nil {
				inv.note("%s: %v", name, err)
			}
			if _, err = io.Copy(io.Discard, passing); err != nil {
				return libraries, poms, err
			}
			d := library(base, inner)
			d.Checksum, d.Path = "sha256:"+m.content().Hash.String(), name
			if inv.keep(d.Name, d.Version, d.Checksum, d.Path) {
				libraries = append(libraries, d)
			}
		}
		if _, err = io.Copy(io.Discard, content); err != nil {
			return libraries, poms, err
		}
	}
}

func pomOf(data []byte) (Dependency, bool) {
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok && !strings.HasPrefix(key, "#") {
			values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	d := Dependency{Ecosystem: "maven", Name: values["groupId"] + ":" + values["artifactId"], Version: strings.Clone(values["version"])}
	return d, values["groupId"] != "" && values["artifactId"] != "" && values["version"] != ""
}

// zipStream reads a zip without going back: each entry by what stands before
// it. That is all there is of an archive that is being sent.
type zipStream struct {
	r       *bufio.Reader
	begun   bool
	content io.Reader // of the entry before
	after   int       // the kind of descriptor that follows it
}

const (
	zipLocal      = 0x04034b50
	zipDescriptor = 0x08074b50
	zipPrefix     = 1 << 20 // how much may stand before the first entry
)

const (
	zipNothing   = iota
	zipSizes     // of 32 bits
	zipLongSizes // of 64 bits
)

var errZipStream = errors.New("the archive cannot be read in passing")

// next is the next entry. Its content is read before the one after it; what is
// left of it then is passed over.
func (z *zipStream) next() (name string, content io.Reader, err error) {
	if z.content != nil {
		if _, err = io.Copy(io.Discard, z.content); err != nil {
			return "", nil, err
		}
		z.content = nil
		if err = z.descriptor(); err != nil {
			return "", nil, err
		}
	}
	if !z.begun {
		// A program may stand before it, as in a jar that is one.
		z.begun = true
		for passed := 0; ; passed++ {
			mark, err := z.r.Peek(4)
			if err != nil || passed > zipPrefix {
				return "", nil, errZipStream
			}
			if binary.LittleEndian.Uint32(mark) == zipLocal {
				break
			}
			_, _ = z.r.Discard(1)
		}
	}
	var head [30]byte
	mark, err := z.r.Peek(4)
	if err != nil || binary.LittleEndian.Uint32(mark) != zipLocal {
		return "", nil, io.EOF // the list of what was in it
	}
	if _, err = io.ReadFull(z.r, head[:]); err != nil {
		return "", nil, errZipStream
	}
	short := func(at int) int { return int(binary.LittleEndian.Uint16(head[at:])) }
	flags, method := short(6), short(8)
	size, length := int64(binary.LittleEndian.Uint32(head[18:])), int64(binary.LittleEndian.Uint32(head[22:]))
	text := make([]byte, short(26)+short(28))
	if _, err = io.ReadFull(z.r, text); err != nil {
		return "", nil, errZipStream
	}
	name = string(text[:short(26)])
	long := false
	for extra := text[short(26):]; len(extra) >= 4; {
		id, n := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if 4+n > len(extra) {
			break
		}
		if id == 1 {
			long = true
			if length == 0xffffffff && size == 0xffffffff && n >= 16 {
				size = int64(binary.LittleEndian.Uint64(extra[12:]))
			}
		}
		extra = extra[4+n:]
	}
	if flags&1 != 0 {
		return "", nil, errZipStream // encrypted
	}
	z.after = zipNothing
	if flags&8 != 0 {
		// Its sizes come after it: it says itself where it ends, or nothing does.
		if z.after = zipSizes; long {
			z.after = zipLongSizes
		}
		if method != 8 {
			if size == 0 && !strings.HasSuffix(name, "/") {
				return "", nil, errZipStream
			}
		} else {
			z.content = flate.NewReader(z.r)
			return name, z.content, nil
		}
	}
	if size < 0 {
		return "", nil, errZipStream
	}
	z.content = io.LimitReader(z.r, size)
	if method == 8 {
		// The compressed bytes are passed over to their end whatever they hold.
		raw := z.content
		z.content = io.MultiReader(flate.NewReader(raw), rest{raw})
	} else if method != 0 {
		return name, bytes.NewReader(nil), nil // not one this reads; passed over
	}
	return name, z.content, nil
}

// rest passes over what is left of a reader.
type rest struct{ r io.Reader }

func (r rest) Read([]byte) (int, error) {
	_, err := io.Copy(io.Discard, r.r)
	if err == nil {
		err = io.EOF
	}
	return 0, err
}

// descriptor passes over the sizes that follow an entry.
func (z *zipStream) descriptor() error {
	if z.after == zipNothing {
		return nil
	}
	n := 12
	if z.after == zipLongSizes {
		n = 20
	}
	mark, err := z.r.Peek(4)
	if err != nil {
		return errZipStream
	}
	if binary.LittleEndian.Uint32(mark) == zipDescriptor {
		n += 4
	}
	if _, err = z.r.Discard(n); err != nil {
		return errZipStream
	}
	return nil
}

// ---- Go ----

// program reads what the Go linker wrote into a program of what it was made of.
func (inv *inventory) program(name string, r io.Reader) {
	info := goBuildInfo(r)
	if info == nil {
		return // not a program of Go's, or one that was told to say nothing
	}
	for _, m := range info.Deps {
		for m.Replace != nil {
			m = m.Replace
		}
		if inv.keep(m.Path, m.Version, m.Sum) {
			inv.found = append(inv.found, Dependency{Ecosystem: "go", Name: strings.Clone(m.Path), Version: strings.Clone(m.Version), Checksum: strings.Clone(m.Sum)})
		}
	}
}

// goSum reads the checksums of a project's modules.
func (inv *inventory) goSum(r io.Reader) {
	lines := bufio.NewScanner(io.LimitReader(r, inventoryText))
	for lines.Scan() {
		if part := strings.Fields(lines.Text()); len(part) == 3 && !strings.HasSuffix(part[1], "/go.mod") && inv.keep(part...) {
			inv.sums[part[0]+" "+part[1]] = part[2]
		}
	}
}

// project reads what a project's own files say of what it is built with.
func (inv *inventory) project(name string, r io.Reader) {
	switch path.Base(name) {
	case "package-lock.json":
		inv.lock(name, r)
	case "go.sum":
		inv.goSum(r)
	}
}

var goBuildInfoMark = []byte("\xff Go buildinf:")

// goBuildInfo finds the build information in a program that goes by: the mark,
// what kind it is, and since Go 1.18 the two texts themselves after it. See
// debug/buildinfo, which needs the whole program at hand.
func goBuildInfo(r io.Reader) *debug.BuildInfo {
	const head = 32
	b := bufio.NewReaderSize(r, 64<<10)
	for offset := int64(0); ; {
		seen, err := b.Peek(b.Size())
		if len(seen) < head {
			return nil
		}
		i := bytes.Index(seen, goBuildInfoMark)
		if i < 0 {
			if err != nil {
				return nil
			}
			i = len(seen) - len(goBuildInfoMark)
			_, _ = b.Discard(i)
			offset += int64(i)
			continue
		}
		_, _ = b.Discard(i)
		offset += int64(i)
		start, err := b.Peek(head)
		if err != nil {
			return nil
		}
		if offset%16 != 0 || start[15]&2 == 0 {
			_, _ = b.Discard(1)
			offset++
			continue
		}
		_, _ = b.Discard(head)
		version, n, err := goText(b, 1<<10)
		offset += head + n
		if err != nil || !strings.HasPrefix(version, "go") && !strings.HasPrefix(version, "devel") {
			if err != nil && !errors.Is(err, errGoText) {
				return nil
			}
			continue
		}
		mod, _, err := goText(b, 8<<20)
		if err != nil || len(mod) < 33 || mod[len(mod)-17] != '\n' {
			return nil
		}
		info, err := debug.ParseBuildInfo(mod[16 : len(mod)-16])
		if err != nil {
			return nil
		}
		info.GoVersion = version
		return info
	}
}

var errGoText = errors.New("not a text of the linker's")

// goText reads a text that the linker wrote: its length, and itself.
func goText(b *bufio.Reader, most uint64) (text string, read int64, err error) {
	length, n := uint64(0), uint(0)
	for {
		c, err := b.ReadByte()
		if err != nil {
			return "", read, err
		}
		read++
		if length |= uint64(c&0x7f) << (7 * n); c < 0x80 {
			break
		}
		if n++; n > 4 {
			return "", read, errGoText
		}
	}
	if length > most {
		return "", read, errGoText
	}
	data := make([]byte, length)
	m, err := io.ReadFull(b, data)
	return string(data), read + int64(m), err
}

// ---- JavaScript ----

type npmLock struct {
	Packages map[string]struct {
		Version   string `json:"version"`
		Integrity string `json:"integrity"`
		Dev       bool   `json:"dev"`
		Link      bool   `json:"link"`
	} `json:"packages"`
}

func (inv *inventory) npm(name string, r io.Reader) {
	var is struct{ Name, Version string }
	data, err := io.ReadAll(io.LimitReader(r, inventoryText))
	if err != nil || json.Unmarshal(data, &is) != nil || is.Name == "" || is.Version == "" {
		return // a directory that happens to be there
	}
	if dir := path.Dir(name); inv.keep(dir, is.Name, is.Version) {
		inv.packages[dir] = Dependency{Ecosystem: "npm", Name: is.Name, Version: is.Version, Path: dir}
	}
}

func (inv *inventory) lock(name string, r io.Reader) {
	var lock npmLock
	data, err := io.ReadAll(io.LimitReader(r, inventoryText))
	if err != nil || json.Unmarshal(data, &lock) != nil || len(lock.Packages) == 0 {
		return
	}
	for key, is := range lock.Packages {
		if !inv.keep(key, is.Version, is.Integrity) {
			return
		}
	}
	dir := path.Dir(name)
	if path.Base(name) == ".package-lock.json" {
		dir = path.Dir(dir)
		inv.locks[dir] = lock // what is installed says it better than what was to be
		return
	}
	if strings.Contains(name, "node_modules/") {
		return // a package's own
	}
	if _, known := inv.locks[dir]; !known {
		inv.locks[dir] = lock
	}
}

// npmList is what is installed, as the lock beside it has it, and where nothing
// is installed what the lock says a service needs: it may have been built into
// one file.
func (inv *inventory) npmList() []Dependency {
	out := []Dependency{}
	installed := map[string]bool{}
	for dir, d := range inv.packages {
		root, _, _ := strings.Cut("/"+dir, "/node_modules/")
		root = strings.TrimPrefix(root, "/")
		installed[root] = true
		lock, known := inv.locks[cmpOrDot(root)]
		if known {
			is, listed := lock.Packages[strings.TrimPrefix(dir, root+"/")]
			if root == "" {
				is, listed = lock.Packages[dir]
			}
			if !listed {
				continue // part of another package's tests, say
			}
			d.Checksum = is.Integrity
		}
		out = append(out, d)
	}
	for dir, lock := range inv.locks {
		if dir == "." {
			dir = ""
		}
		if installed[dir] {
			continue
		}
		for key, is := range lock.Packages {
			i := strings.LastIndex(key, "node_modules/")
			if i < 0 || is.Dev || is.Link || is.Version == "" {
				continue
			}
			out = append(out, Dependency{Ecosystem: "npm", Name: key[i+len("node_modules/"):], Version: is.Version, Checksum: is.Integrity})
		}
	}
	return out
}

func cmpOrDot(dir string) string {
	if dir == "" {
		return "."
	}
	return dir
}

// ---- Python ----

// dist reads the headers of an installed package's METADATA.
func (inv *inventory) dist(name string, r io.Reader) {
	d := Dependency{Ecosystem: "pypi", Path: path.Dir(name)}
	lines := bufio.NewScanner(io.LimitReader(r, inventoryText))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		line := strings.TrimRight(lines.Text(), "\r")
		if line == "" {
			break
		}
		key, value, _ := strings.Cut(line, ":")
		switch strings.ToLower(key) {
		case "name":
			d.Name = strings.TrimSpace(value)
		case "version":
			d.Version = strings.TrimSpace(value)
		}
	}
	if d.Name != "" && d.Version != "" && inv.keep(d.Name, d.Version, d.Path) {
		inv.dists[d.Path] = d
	}
}
