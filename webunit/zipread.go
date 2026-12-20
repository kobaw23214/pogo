package webunit

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// An uploaded package is read as what it is: a file from anywhere. Nothing in
// it decides where something is written (files are kept under the hash of
// their content), and every size that counts is counted while it is read.

const (
	// maxEntries bounds what a package may list, left out or not: reading the
	// list itself takes memory.
	maxEntries = 200000
	// maxProblems is how many reasons a refusal gives.
	maxProblems = 50
)

// Skipped is a directory or a file of a package that was left out.
type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Files  int    `json:"files"`
}

// entry is a file of a package that is kept.
type entry struct {
	name string // where it is stored
	raw  string // what the package calls it
	mode *bool  // whether it is executable, when the package says
	time time.Time
	zip  *zip.File
}

// refusal collects why a package cannot be imported.
type refusal struct{ problems []Problem }

func (r *refusal) add(p Problem) {
	if len(r.problems) < maxProblems {
		r.problems = append(r.problems, p)
	}
}

func (r *refusal) err() error {
	if len(r.problems) == 0 {
		return nil
	}
	message := r.problems[0].Message
	if r.problems[0].File != "" {
		message = r.problems[0].File + ": " + message
	}
	if n := len(r.problems) - 1; n > 0 {
		message += fmt.Sprintf(" (and %d more)", n)
	}
	return failWith(CodePackageRejected, "the package cannot be imported, nothing was changed: "+message, map[string]any{"problems": r.problems})
}

func rejected(code, file, message string, limit int64) error {
	r := refusal{}
	r.add(Problem{Code: code, File: file, Message: message, Limit: limit})
	return r.err()
}

// countEntries walks the list of a zip and fails when it holds more than limit
// entries, before anything is made of them. Where the list starts depends on
// how the end record is read, so every place it could start is walked.
func countEntries(r io.ReaderAt, length int64, limit int) error {
	for _, start := range listStarts(r, length) {
		in := bufio.NewReaderSize(io.NewSectionReader(r, start, length-start), 64<<10)
		var header [46]byte
		for n := 0; ; n++ {
			if _, err := io.ReadFull(in, header[:]); err != nil || binary.LittleEndian.Uint32(header[:]) != 0x02014b50 {
				break // the end of the list; whether it ends well is the reader's to say
			}
			if n >= limit {
				return errTooMuch
			}
			rest := int(binary.LittleEndian.Uint16(header[28:])) + int(binary.LittleEndian.Uint16(header[30:])) + int(binary.LittleEndian.Uint16(header[32:]))
			if _, err := in.Discard(rest); err != nil {
				break
			}
		}
	}
	return nil
}

// listStarts is where the list of a zip may start: where its end record says,
// or so far in front of the end record as it says the list is long (that is
// where it is when something was put in front of the archive); and the same
// for the zip64 end record.
func listStarts(r io.ReaderAt, length int64) []int64 {
	tail := make([]byte, min(length, 65<<10+22))
	base := length - int64(len(tail))
	if n, err := r.ReadAt(tail, base); err != nil && n < len(tail) {
		return nil
	}
	starts := []int64{}
	add := func(at int64, size, offset uint64) {
		for _, start := range []int64{int64(offset), at - int64(size)} {
			if size <= uint64(length) && offset <= uint64(length) && start >= 0 && start < length && !slices.Contains(starts, start) {
				starts = append(starts, start)
			}
		}
	}
	for i := len(tail) - 22; i >= 0; i-- {
		if binary.LittleEndian.Uint32(tail[i:]) != 0x06054b50 || i+22+int(binary.LittleEndian.Uint16(tail[i+20:])) > len(tail) {
			continue
		}
		at := base + int64(i)
		add(at, uint64(binary.LittleEndian.Uint32(tail[i+12:])), uint64(binary.LittleEndian.Uint32(tail[i+16:])))
		var locator [20]byte
		var end64 [56]byte
		if at < 20 {
			break
		}
		if _, err := r.ReadAt(locator[:], at-20); err != nil || binary.LittleEndian.Uint32(locator[:]) != 0x07064b50 {
			break
		}
		at64 := binary.LittleEndian.Uint64(locator[8:])
		if at64 > uint64(length) {
			break
		}
		if _, err := r.ReadAt(end64[:], int64(at64)); err == nil && binary.LittleEndian.Uint32(end64[:]) == 0x06064b50 {
			add(int64(at64), binary.LittleEndian.Uint64(end64[40:]), binary.LittleEndian.Uint64(end64[48:]))
		}
		break
	}
	return starts
}

// listing is what a package lists: the files to keep, and what is left out.
type listing struct {
	entries  []entry
	skipped  []Skipped
	origin   *zip.File
	stripped string // the directory everything was in
	decoded  string // a name that was not UTF-8 and was read as GBK
}

// list reads what a package lists and checks every entry of it.
func list(archive *zip.Reader, limits Limits, now time.Time) (*listing, error) {
	bad, out := &refusal{}, &listing{}
	type row struct {
		entry
		dir bool
	}
	rows := []row{}
	for _, f := range archive.File {
		name, problem := entryName(f)
		if problem != nil {
			bad.add(*problem)
			continue
		}
		clean, problem := checkPath(name)
		if problem != nil {
			bad.add(*problem)
			continue
		}
		if !utf8.ValidString(f.Name) && out.decoded == "" {
			out.decoded = clean
		}
		dir := f.Mode().IsDir()
		if clean == "." {
			if !dir {
				bad.add(Problem{Code: "PATH_INVALID", File: name, Message: "the path names the project itself"})
			}
			continue
		}
		rows = append(rows, row{entry{name: clean, raw: name, mode: executable(f), time: modified(f, now), zip: f}, dir})
	}
	if err := bad.err(); err != nil {
		return nil, err
	}
	// A folder that was zipped whole: everything is one directory down, and
	// that directory is the project.
	top := ""
	for _, r := range rows {
		first, _, nested := strings.Cut(r.name, "/")
		if skippedNames[strings.ToLower(first)] == skipJunk {
			continue
		}
		if !nested && !r.dir || top != "" && first != top {
			top = ""
			break
		}
		top = first
	}
	if top != "" && skipName(top, true) == "" {
		kept := rows[:0]
		for _, r := range rows {
			if rest, inside := strings.CutPrefix(r.name, top+"/"); inside {
				r.name = rest
				kept = append(kept, r)
			} else if r.name != top {
				kept = append(kept, r)
			}
		}
		rows = kept
	} else {
		top = ""
	}
	out.stripped = top
	left := map[string]*Skipped{}
	files, dirs := map[string]bool{}, map[string]string{}
	declared, allowed := uint64(0), uint64(limits.UnpackedBytes)
	var largest *entry
	for _, r := range rows {
		if r.name == OriginFile && !r.dir {
			if problem := entryKind(r.zip, r.raw); problem != nil {
				bad.add(*problem)
			} else if out.origin != nil {
				bad.add(Problem{Code: "PATH_TWICE", File: r.raw, Message: "the same path is listed twice"})
			}
			out.origin = r.zip
			continue
		}
		// What is left out is not looked at any further: installed dependencies
		// are full of links, and a link in the place of their directory is as
		// good as the directory.
		if part, why := skipPath(r.name, r.dir || isLink(r.zip)); why != "" {
			if why == skipReserved && part == path.Dir(OriginFile) {
				continue // where the origin mark is; not something left out
			}
			if left[part] == nil {
				left[part] = &Skipped{Path: part, Reason: why}
			}
			if !r.dir {
				left[part].Files++
			}
			continue
		}
		if problem := entryKind(r.zip, r.raw); problem != nil {
			bad.add(*problem)
			continue
		}
		for parent := path.Dir(r.name); parent != "."; parent = path.Dir(parent) {
			if files[parent] {
				bad.add(Problem{Code: "PATH_CONFLICT", File: r.raw, Message: "a directory of the path is listed as a file"})
				break
			}
			if dirs[parent] != "" {
				break
			}
			dirs[parent] = r.raw
		}
		if r.dir {
			if files[r.name] {
				bad.add(Problem{Code: "PATH_CONFLICT", File: r.raw, Message: "the same path is listed as a file and as a directory"})
			}
			dirs[r.name] = r.raw
			continue
		}
		switch {
		case files[r.name]:
			bad.add(Problem{Code: "PATH_TWICE", File: r.raw, Message: "the same path is listed twice"})
			continue
		case dirs[r.name] != "":
			bad.add(Problem{Code: "PATH_CONFLICT", File: r.raw, Message: "the same path is listed as a file and as a directory"})
			continue
		}
		files[r.name] = true
		e := r.entry
		out.entries = append(out.entries, e)
		declared += min(r.zip.UncompressedSize64, allowed+1) // a sum that cannot wrap
		if largest == nil || r.zip.UncompressedSize64 > largest.zip.UncompressedSize64 {
			largest = &e
		}
	}
	switch {
	case len(out.entries) > limits.Files:
		bad.add(Problem{Code: "TOO_MANY_FILES", File: out.entries[limits.Files].raw, Message: fmt.Sprintf("the package has %d files, more than the %d allowed", len(out.entries), limits.Files), Limit: int64(limits.Files)})
	case len(out.entries) == 0:
		bad.add(Problem{Code: "PACKAGE_EMPTY", Message: "the package holds no source files"})
	case declared > allowed:
		bad.add(Problem{Code: "UNPACKED_TOO_LARGE", File: largest.raw, Message: "the package unpacks to more than " + size(limits.UnpackedBytes) + "; this is its largest file", Limit: limits.UnpackedBytes})
	}
	if err := bad.err(); err != nil {
		return nil, err
	}
	for _, s := range left {
		out.skipped = append(out.skipped, *s)
	}
	sort.Slice(out.skipped, func(i, j int) bool { return out.skipped[i].Path < out.skipped[j].Path })
	return out, nil
}

// entryName is an entry's name as text. Programs that do not write UTF-8 write
// the names in the code page of the computer they ran on; on a Chinese one
// that is GBK.
func entryName(f *zip.File) (string, *Problem) {
	if utf8.ValidString(f.Name) {
		return f.Name, nil
	}
	name, err := simplifiedchinese.GB18030.NewDecoder().String(f.Name)
	if err != nil || strings.ContainsRune(name, utf8.RuneError) {
		return "", &Problem{Code: "PATH_INVALID", File: showName(f.Name), Message: "the file name is neither UTF-8 nor GBK"}
	}
	return name, nil
}

// The kind of an entry is read from its Unix mode whatever system it says it
// comes from: that is what unpacking programs go by.
const (
	unixKind      = 0o170000
	unixRegular   = 0o100000
	unixDirectory = 0o040000
	unixLink      = 0o120000
)

func isLink(f *zip.File) bool {
	return f.ExternalAttrs>>16&unixKind == unixLink || f.Mode()&fs.ModeSymlink != 0
}

// entryKind refuses anything but a plain file or a directory.
func entryKind(f *zip.File, name string) *Problem {
	refuse := func(code, why string) *Problem {
		return &Problem{Code: code, File: strings.TrimSuffix(showName(name), "/"), Message: why}
	}
	kind := f.ExternalAttrs >> 16 & unixKind
	switch {
	case isLink(f):
		return refuse("LINK", "links are not accepted")
	case kind != 0 && kind != unixRegular && kind != unixDirectory, !f.Mode().IsDir() && !f.Mode().IsRegular():
		return refuse("SPECIAL_FILE", "only plain files and directories are accepted")
	case f.Flags&1 != 0:
		return refuse("ENCRYPTED", "the file is protected with a password")
	case f.Mode().IsDir() && f.UncompressedSize64 > 0:
		return refuse("PATH_INVALID", "a directory holds content")
	case f.Method != zip.Store && f.Method != zip.Deflate:
		return refuse("COMPRESSION_UNSUPPORTED", "the file is compressed in a way that is not supported; make the zip again with the usual one")
	}
	return nil
}

// executable is whether an entry is, when its package says so at all: one made
// on a system without that notion does not.
func executable(f *zip.File) *bool {
	switch f.CreatorVersion >> 8 {
	case 3, 19: // Unix, macOS
		if mode := f.ExternalAttrs >> 16; mode != 0 {
			exec := mode&0o111 != 0
			return &exec
		}
	}
	return nil
}

// modified is when an entry was last changed, or now when the package says
// nothing a file system would accept.
func modified(f *zip.File, now time.Time) time.Time {
	t := f.Modified.UTC().Truncate(time.Second)
	if t.Before(time.Date(1980, 1, 2, 0, 0, 0, 0, time.UTC)) || t.After(now.Add(48*time.Hour)) {
		return now.UTC().Truncate(time.Second)
	}
	return t
}

// unpack reads every kept entry into the stage. What the list said about a
// size is a limit, not a fact: an entry that holds more stops there. Together
// they said no more than is allowed, so that is all that is ever written.
//
// The second result lists the paths whose package does not say whether they
// are executable.
func unpack(ctx context.Context, l *listing, into *staged) (Tree, map[string]bool, error) {
	tree, unsaid := make(Tree, 0, len(l.entries)), map[string]bool{}
	for _, e := range l.entries {
		c, err := into.unpackOne(ctx, e)
		switch {
		case errors.Is(err, errTooMuch), errors.Is(err, errSize):
			return nil, nil, rejected("SIZE_MISMATCH", e.raw, "the file does not have the size the package says it has", 0)
		case errors.Is(err, errContent):
			return nil, nil, rejected("CONTENT_DAMAGED", e.raw, "the content of the file is damaged or does not match its checksum", 0)
		case err != nil:
			return nil, nil, err
		}
		f := File{Path: e.name, Hash: c.Hash, Size: c.Size, Text: c.Text, Time: e.time}
		if e.mode != nil {
			f.Exec = *e.mode
		} else {
			unsaid[f.Path] = true
		}
		tree = append(tree, f)
	}
	return tree.sort(), unsaid, nil
}

var (
	errContent = errors.New("damaged content")
	errSize    = errors.New("another size than listed")
)

func (s *staged) unpackOne(ctx context.Context, e entry) (content, error) {
	r, err := e.zip.Open()
	if err != nil {
		return content{}, errContent
	}
	defer r.Close()
	src := &entryReader{r: r}
	c, err := s.add(ctx, src, int64(e.zip.UncompressedSize64))
	switch {
	case errors.Is(err, errTooMuch):
		return content{}, err
	case errors.Is(src.err, io.ErrUnexpectedEOF), errors.Is(src.err, zip.ErrFormat):
		return content{}, errSize
	case src.err != nil:
		return content{}, errContent
	}
	return c, err
}

// entryReader tells an entry that cannot be read from a disk that cannot be
// written.
type entryReader struct {
	r   io.Reader
	err error
}

func (r *entryReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}
