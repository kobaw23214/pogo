package webservice

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultSourceBytes = 200 << 20
	defaultSourceFiles = 20000

	maxSourcePath = 1024
	maxSourceName = 255
)

type intakeLimits struct {
	bytes   int64
	files   int  // and as many directories
	anyTime bool // also the epoch
}

// sourceSummary is what a source stream contained.
type sourceSummary struct {
	files int
	bytes int64
	// The digests of names, sizes and contents, as the host's snapshots compute
	// them: of the files in the order in which they came, and in that of a
	// directory walk.
	streamed, walked string
	// The same, with a mark at each file that can be executed. Of a source that
	// has none, they are the same.
	markedStreamed, markedWalked string
}

func (s sourceSummary) matches(digest string) bool {
	return digest != "" && slices.Contains([]string{s.streamed, s.walked, s.markedStreamed, s.markedWalked}, digest)
}

// sourceDigests hashes the lines that stand for a source's files.
type sourceDigests struct{ plain, marked hash.Hash }

func newSourceDigests() sourceDigests { return sourceDigests{sha256.New(), sha256.New()} }

func (d sourceDigests) add(line string, executable bool) {
	_, _ = io.WriteString(d.plain, line+"\n")
	if executable {
		line += "\x00x"
	}
	_, _ = io.WriteString(d.marked, line+"\n")
}

func (d sourceDigests) sums() (plain, marked string) {
	return hex.EncodeToString(d.plain.Sum(nil)), hex.EncodeToString(d.marked.Sum(nil))
}

// cleanSource reads a source archive and writes another one, for the build's
// volume, as it goes. Of everything the sender wrote about a file only its name,
// its content, whether it may be executed and its modification time are kept.
// Links and special files are refused, and so is every name that could mean
// another place than one inside the project.
func cleanSource(in io.Reader, out io.Writer, limits intakeLimits) (sourceSummary, error) {
	var summary sourceSummary
	source := &watchedReader{r: in}
	reader, writer := tar.NewReader(source), tar.NewWriter(out)
	type line struct {
		path       []string
		text       string
		executable bool
	}
	var lines []line
	streamed, walked := newSourceDigests(), newSourceDigests()
	const isFile, isDir = 1, 2
	seen := map[string]byte{}
	dirs := 0
	exceeded := func(limit string, most int64) error {
		return &Error{Code: "SNAPSHOT_LIMIT_EXCEEDED", Message: fmt.Sprintf("the source has more than %d %s", most, limit), Details: map[string]any{"limit": limit, "max": most}}
	}
	// Directories are written in any case, with an owner: one that only the
	// name of a file implies would be made by Docker, and be root's.
	var ensureDir func(string) error
	ensureDir = func(dir string) error {
		if dir == "." || seen[dir] == isDir {
			return nil
		}
		if seen[dir] == isFile {
			return badSource(dir, "is both a file and a directory")
		}
		if err := ensureDir(path.Dir(dir)); err != nil {
			return err
		}
		if dirs++; dirs > limits.files {
			return exceeded("files", int64(limits.files))
		}
		seen[dir] = isDir
		return writer.WriteHeader(&tar.Header{Name: dir + "/", Typeflag: tar.TypeDir, Mode: 0755, Uid: 1000, Gid: 1000, ModTime: time.Now().Truncate(time.Second)})
	}
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return summary, source.failure(err)
		}
		name, err := cleanSourcePath(h.Name)
		if err != nil {
			return summary, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := ensureDir(name); err != nil {
				return summary, err
			}
			continue
		case tar.TypeReg:
		default:
			return summary, badSource(name, "is neither a regular file nor a directory")
		}
		if name == "." || seen[name] != 0 {
			return summary, badSource(name, "is in the archive twice")
		}
		if summary.files++; summary.files > limits.files {
			return summary, exceeded("files", int64(limits.files))
		}
		if h.Size > limits.bytes-summary.bytes {
			return summary, exceeded("bytes", limits.bytes)
		}
		summary.bytes += h.Size
		if err := ensureDir(path.Dir(name)); err != nil {
			return summary, err
		}
		seen[name] = isFile
		clean := &tar.Header{Name: name, Typeflag: tar.TypeReg, Size: h.Size, Mode: 0644, Uid: 1000, Gid: 1000, ModTime: h.ModTime.Truncate(time.Second)}
		executable := h.Mode&0111 != 0
		if executable {
			clean.Mode = 0755
		}
		// Maven leaves out resources whose time is the epoch, and says nothing.
		if clean.ModTime.Unix() <= 0 && !limits.anyTime {
			clean.ModTime = time.Now().Truncate(time.Second)
		}
		if err := writer.WriteHeader(clean); err != nil {
			return summary, err
		}
		content := sha256.New()
		// By turns, so that it is known which side failed.
		target := &watchedWriter{w: writer}
		if _, err := io.Copy(io.MultiWriter(target, content), reader); err != nil {
			if target.err != nil {
				return summary, target.err
			}
			return summary, source.failure(err)
		}
		text := fmt.Sprintf("%s\x00%d\x00%s", name, h.Size, hex.EncodeToString(content.Sum(nil)))
		streamed.add(text, executable)
		lines = append(lines, line{strings.Split(name, "/"), text, executable})
	}
	if summary.files == 0 {
		return summary, Fail("INVALID_PROJECT_ROOT", "the source archive contains no files")
	}
	slices.SortFunc(lines, func(a, b line) int { return slices.Compare(a.path, b.path) })
	for _, l := range lines {
		walked.add(l.text, l.executable)
	}
	summary.streamed, summary.markedStreamed = streamed.sums()
	summary.walked, summary.markedWalked = walked.sums()
	return summary, writer.Close()
}

func cleanSourcePath(name string) (string, error) {
	if name == "" || len(name) > maxSourcePath || !utf8.ValidString(name) || strings.ContainsAny(name, "\x00\\") || path.IsAbs(name) {
		return "", badSource(name, "is not a path inside the project")
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." || len(part) > maxSourceName {
			return "", badSource(name, "is not a path inside the project")
		}
	}
	return path.Clean(name), nil
}

func badSource(name, what string) error {
	if len(name) > 200 {
		name = name[:200] + "…"
	}
	return Fail("INVALID_PROJECT_ROOT", fmt.Sprintf("source entry %q %s", strings.ToValidUTF8(name, "�"), what))
}

// watchedReader remembers how the stream itself ended.
type watchedReader struct {
	r   io.Reader
	err error
}

func (w *watchedReader) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if err != nil && err != io.EOF {
		w.err = err
	}
	return n, err
}

func (w *watchedReader) failure(err error) error {
	if w.err != nil {
		return &Error{Code: "RUNNER_UNAVAILABLE", Message: "the source stream was interrupted", Retryable: true}
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return Fail("INVALID_PROJECT_ROOT", "the source archive ends in the middle of an entry")
	}
	return Fail("INVALID_PROJECT_ROOT", "the source is not a tar archive")
}

type watchedWriter struct {
	w   io.Writer
	err error
}

func (w *watchedWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	if err != nil {
		w.err = err
	}
	return n, err
}
