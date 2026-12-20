package webservice

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// A build result is stored as a tree: a manifest, and below "files" what it
// lists. So is a backup of a service's data. The digest of a tree is that of its
// manifest, which pythonCollect writes; here a tree is read again, and proved on
// the way to be the one that its digest says.

const (
	treeManifest = "manifest.json"
	treeFiles    = "files"

	// It is held in memory, as nothing else of a tree is. Of as many files as there
	// may be it has less. Of those that are large one is held at a time.
	maxTreeManifest   = 64 << 20
	largeTreeManifest = 4 << 20

	roleTreeRead = "tree-read" // of the containers that trees are read through
)

// treeFile is a file of a tree. Its name is as the file system has it, which
// need not be text.
type treeFile struct {
	name       string
	executable bool
	size       int64
	digest     string
}

// tree is what a manifest lists. Of the directories that is not necessarily every
// one that a file is in.
type tree struct {
	directories []string
	files       []treeFile
}

// walkOrder compares two paths by their parts, as a walk meets them.
func walkOrder(a, b string) int {
	for i := range min(len(a), len(b)) {
		switch {
		case a[i] == b[i]:
		case a[i] == '/':
			return -1
		case b[i] == '/':
			return 1
		default:
			return int(a[i]) - int(b[i])
		}
	}
	return len(a) - len(b)
}

// appendPythonName writes a name as Python's json does. What of it is not UTF-8 is
// to Python one surrogate for each byte.
func appendPythonName(text []byte, name string) []byte {
	escape := func(unit rune) { text = fmt.Appendf(text, `\u%04x`, unit) }
	text = append(text, '"')
	for len(name) > 0 {
		c, size := utf8.DecodeRuneInString(name)
		switch {
		case c == utf8.RuneError && size == 1:
			escape(0xdc00 + rune(name[0]))
		case c == '"' || c == '\\':
			text = append(text, '\\', byte(c))
		case c >= ' ' && c <= '~':
			text = append(text, byte(c))
		case c > 0xffff:
			escape(0xd800 + (c-0x10000)>>10)
			escape(0xdc00 + (c-0x10000)&0x3ff)
		default:
			if i := strings.IndexRune("\b\f\n\r\t", c); i >= 0 {
				text = append(text, '\\', "bfnrt"[i])
			} else {
				escape(c)
			}
		}
		name = name[size:]
	}
	return append(text, '"')
}

// pythonName is the name that appendPythonName writes as this text.
func pythonName(text []byte) (string, bool) {
	if len(text) < 2 || text[0] != '"' || text[len(text)-1] != '"' {
		return "", false
	}
	var name []byte
	unit := func(text []byte) (rune, bool) {
		if len(text) < 6 || text[0] != '\\' || text[1] != 'u' {
			return 0, false
		}
		n, err := strconv.ParseUint(string(text[2:6]), 16, 16)
		return rune(n), err == nil
	}
	for text = text[1 : len(text)-1]; len(text) > 0; {
		if text[0] != '\\' {
			name, text = append(name, text[0]), text[1:]
			continue
		}
		c, ok := unit(text)
		if !ok {
			if len(text) < 2 {
				return "", false
			}
			if i := strings.IndexByte(`"\/bfnrt`, text[1]); i >= 0 {
				name, text = append(name, "\"\\/\b\f\n\r\t"[i]), text[2:]
				continue
			}
			return "", false
		}
		text = text[6:]
		switch {
		case c >= 0xdc80 && c <= 0xdcff:
			name = append(name, byte(c-0xdc00))
		case c >= 0xd800 && c < 0xdc00:
			low, ok := unit(text)
			if !ok || low < 0xdc00 || low > 0xdfff {
				return "", false
			}
			name, text = utf8.AppendRune(name, 0x10000+(c-0xd800)<<10+(low-0xdc00)), text[6:]
		case c >= 0xdc00 && c < 0xe000:
			return "", false
		default:
			name = utf8.AppendRune(name, c)
		}
	}
	return string(name), true
}

// writeManifest writes the manifest that pythonCollect would write of a tree.
func (t tree) writeManifest(out io.Writer) error {
	directories, files := slices.Clone(t.directories), slices.Clone(t.files)
	slices.Sort(directories)
	slices.SortFunc(files, func(a, b treeFile) int { return strings.Compare(a.name, b.name) })
	w := bufio.NewWriter(out)
	var text []byte
	_, _ = w.WriteString(`{"directories":[`)
	for i, name := range directories {
		text = text[:0]
		if i > 0 {
			text = append(text, ',')
		}
		_, _ = w.Write(appendPythonName(text, name))
	}
	_, _ = w.WriteString(`],"files":[`)
	for i, f := range files {
		text = text[:0]
		if i > 0 {
			text = append(text, ',')
		}
		text = append(appendPythonName(append(text, '['), f.name), ',')
		text = append(strconv.AppendBool(text, f.executable), ',')
		text = append(strconv.AppendInt(text, f.size, 10), `,"`...)
		_, _ = w.Write(append(append(text, f.digest...), `"]`...))
	}
	_, _ = w.WriteString("]}")
	return w.Flush()
}

func (t tree) digest() string {
	sum := sha256.New()
	_ = t.writeManifest(sum)
	return hex.EncodeToString(sum.Sum(nil))
}

var errNoManifest = errors.New("not the manifest of a tree")

// parseManifest reads a manifest as writeManifest writes it, and nothing else.
func parseManifest(data []byte) (tree, error) {
	var t tree
	var failure error
	skip := func(text string) bool {
		rest, ok := bytes.CutPrefix(data, []byte(text))
		if ok {
			data = rest
		}
		return ok
	}
	need := func(text string) {
		if failure == nil && !skip(text) {
			failure = fmt.Errorf("the manifest has no %q at %.40q", text, data)
		}
	}
	until := func(end byte) []byte {
		i := bytes.IndexByte(data, end)
		if i < 0 {
			failure = errors.New("the manifest breaks off")
			return nil
		}
		text := data[:i]
		data = data[i:]
		return text
	}
	name := func() string {
		end := 1
		for end < len(data) && data[end] != '"' {
			if data[end] == '\\' {
				end++
			}
			end++
		}
		if failure != nil || end >= len(data) {
			need(`"`)
			return ""
		}
		text := data[:end+1]
		data = data[end+1:]
		name, ok := pythonName(text)
		if !ok || name == "." || name == ".." || path.Clean(name) != name || path.IsAbs(name) || strings.HasPrefix(name, "../") || strings.ContainsRune(name, 0) {
			failure = fmt.Errorf("%.200q is not the name of a file", text)
		}
		return name
	}
	list := func(item func()) {
		need("[")
		for failure == nil && !skip("]") {
			item()
			if !bytes.HasPrefix(data, []byte("]")) {
				need(",")
				if bytes.HasPrefix(data, []byte("]")) {
					need("an item")
				}
			}
		}
	}
	need(`{"directories":`)
	list(func() { t.directories = append(t.directories, name()) })
	need(`,"files":`)
	list(func() {
		need("[")
		f := treeFile{name: name()}
		need(",")
		if f.executable = skip("true"); !f.executable {
			need("false")
		}
		need(",")
		var err error
		if f.size, err = strconv.ParseInt(string(until(',')), 10, 64); err != nil || f.size < 0 {
			failure = cmp.Or(failure, errors.New("the manifest has a size that is none"))
		}
		need(`,"`)
		if f.digest = string(until('"')); !sourceDigestForm.MatchString(f.digest) {
			failure = cmp.Or(failure, errors.New("the manifest has a digest that is none"))
		}
		need(`"]`)
		t.files = append(t.files, f)
	})
	need("}")
	if failure == nil && len(data) > 0 {
		failure = errors.New("the manifest does not end")
	}
	return t, failure
}

// storedAs is what a tree is to those who ask for it.
type storedAs struct{ code, name string }

var (
	storedResult = storedAs{CodeArtifactInvalid, "build result"}
	storedBackup = storedAs{CodeBackupInvalid, "backup"}
)

func (s storedAs) damaged(name string) error {
	return &Error{Code: s.code, Message: "the stored " + s.name + " was damaged: " + shorten(name), Details: map[string]any{"path": shorten(name)}}
}

// copyTo writes an archive of a tree: its directories and its files in the order
// in which a walk meets them. It reads the files from Docker's archive of them,
// and does not end the one that it writes before all of them were found to be
// what the manifest says.
func (t tree) copyTo(out io.Writer, stored io.Reader, as storedAs) error {
	directories := slices.Clone(t.directories)
	slices.SortFunc(directories, walkOrder)
	files := make(map[string]treeFile, len(t.files))
	for _, f := range t.files {
		files[f.name] = f
	}
	raw := &endingReader{r: stored}
	reader, writer := tar.NewReader(raw), tar.NewWriter(out)
	// The directories that come before a name. Of those in a tree only the ones
	// that a file is in are there.
	upTo := func(name string) error {
		for ; len(directories) > 0 && (name == "" || walkOrder(directories[0], name) < 0); directories = directories[1:] {
			if err := writer.WriteHeader(&tar.Header{Name: directories[0] + "/", Typeflag: tar.TypeDir, Mode: 0755}); err != nil {
				return err
			}
		}
		return nil
	}
	last := ""
	for len(t.files) > 0 {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("reading the stored files: %w", err)
		}
		name, below := strings.CutPrefix(h.Name, treeFiles+"/")
		if h.Typeflag == tar.TypeDir {
			continue
		}
		f, listed := files[name]
		if !below || !listed || h.Typeflag != tar.TypeReg || h.Size != f.size || (h.Mode&0111 != 0) != f.executable {
			return as.damaged(name)
		}
		delete(files, name)
		if last != "" && walkOrder(last, name) >= 0 {
			return errors.New("Docker does not list files in the order of their names")
		}
		last = name
		if err := upTo(name); err != nil {
			return err
		}
		clean := &tar.Header{Name: name, Typeflag: tar.TypeReg, Size: f.size, Mode: 0644, ModTime: h.ModTime.Truncate(time.Second)}
		if f.executable {
			clean.Mode = 0755
		}
		if err := writer.WriteHeader(clean); err != nil {
			return err
		}
		content := sha256.New()
		if _, err := io.Copy(io.MultiWriter(writer, content), reader); err != nil {
			return fmt.Errorf("copying the stored files: %w", err)
		}
		if hex.EncodeToString(content.Sum(nil)) != f.digest {
			return as.damaged(name)
		}
	}
	if len(files) > 0 {
		if _, err := io.Copy(io.Discard, raw); err != nil || !raw.ended() {
			return errors.New("Docker's archive of the stored files broke off")
		}
		for name := range files {
			return as.damaged(name)
		}
	}
	if err := upTo(""); err != nil {
		return err
	}
	return writer.Close()
}

// endingReader knows whether an archive was read to its end, which is two blocks
// of zeros: Docker's just stops when it fails.
type endingReader struct {
	r     io.Reader
	zeros int
}

func (e *endingReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if rest := bytes.TrimRight(p[:n], "\x00"); len(rest) > 0 {
		e.zeros = n - len(rest)
	} else {
		e.zeros += n
	}
	return n, err
}

func (e *endingReader) ended() bool { return e.zeros >= 1024 }

// readTree is the tree that an archive written by copyTo has.
func readTree(archive io.Reader) (tree, error) {
	var t tree
	for reader := tar.NewReader(archive); ; {
		h, err := reader.Next()
		if err == io.EOF {
			return t, nil
		}
		if err != nil {
			return t, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			t.directories = append(t.directories, strings.TrimSuffix(h.Name, "/"))
		case tar.TypeReg:
			content := sha256.New()
			if _, err := io.Copy(content, reader); err != nil {
				return t, err
			}
			t.files = append(t.files, treeFile{h.Name, h.Mode&0111 != 0, h.Size, hex.EncodeToString(content.Sum(nil))})
		default:
			return t, fmt.Errorf("%.200q is neither a file nor a directory", h.Name)
		}
	}
}

// openReader makes a container, which is never started, to read a tree through.
// While it is there Docker does not remove the volume.
func (r *DockerRunner) openReader(ctx context.Context, volume string, labels map[string]string) (name string, drop func(), err error) {
	b := &r.builds
	name = r.opts.Prefix + "-read-" + randomID("")
	labels[roleLabel] = roleTreeRead
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return "", nil, runnerUnavailable("the runner is stopping")
	}
	b.wg.Add(1)
	b.readers[name] = true
	b.mu.Unlock()
	drop = func() {
		r.dropHelper(name)
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.readers, name)
		b.wg.Done()
	}
	if err = r.createHelper(ctx, helper{name: name, labels: labels, program: "pass", user: "1000:1000", memoryMiB: 64, mounts: []any{volumeMount(volume, resultDir, true)}}); err != nil {
		drop()
	}
	return name, drop, err
}

// streamTree is an archive of the tree that a reader has, as copyTo writes it. It
// fails when it is read if not all of it can be had. After that drop is called.
func (r *DockerRunner) streamTree(ctx context.Context, as storedAs, reader, digest string, drop func()) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	stopped := context.AfterFunc(r.builds.ctx, cancel)
	give := func(err error) (io.ReadCloser, error) {
		stopped()
		cancel()
		drop()
		return nil, err
	}
	t, forget, err := r.readManifest(ctx, as, reader, digest)
	if err != nil {
		return give(err)
	}
	dropped := drop
	drop = func() { forget(); dropped() }
	stored := io.ReadCloser(io.NopCloser(strings.NewReader("")))
	if len(t.files) > 0 {
		res, err := r.long(ctx, "GET", "/containers/"+reader+"/archive?path="+url.QueryEscape(resultDir+"/"+treeFiles), nil, "")
		if statusIs(err, 404) {
			return give(as.damaged(treeFiles))
		}
		if err != nil {
			return give(err)
		}
		stored = res.Body
	}
	reading, writing := io.Pipe()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		err := t.copyTo(writing, stored, as)
		stored.Close()
		stopped()
		cancel()
		drop()
		_ = writing.CloseWithError(err)
	}()
	return &treeStream{reading, digest, func() { _ = reading.Close(); cancel(); <-ended }}, nil
}

type treeStream struct {
	io.Reader
	digest string
	close  func()
}

func (s *treeStream) Digest() string { return s.digest }
func (s *treeStream) Close() error   { s.close(); return nil }

// readManifest returns a tree, which is there until it is forgotten.
func (r *DockerRunner) readManifest(ctx context.Context, as storedAs, reader, digest string) (t tree, forget func(), err error) {
	res, err := r.long(ctx, "GET", "/containers/"+reader+"/archive?path="+url.QueryEscape(resultDir+"/"+treeManifest), nil, "")
	if statusIs(err, 404) {
		return t, nil, as.damaged(treeManifest)
	}
	if err != nil {
		return t, nil, err
	}
	defer res.Body.Close()
	archive := tar.NewReader(res.Body)
	h, err := archive.Next()
	switch {
	case err != nil:
		return t, nil, err
	case h.Typeflag != tar.TypeReg:
		return t, nil, as.damaged(treeManifest)
	case h.Size > maxTreeManifest:
		return t, nil, Fail(as.code, "the "+as.name+" has too many files, with too long names, to be read")
	}
	forget = func() {}
	if h.Size > largeTreeManifest {
		select {
		case r.builds.large <- struct{}{}:
			forget = func() { <-r.builds.large }
		default:
			return t, nil, &Error{Code: "RUNNER_CAPACITY", Message: "something else that has very many files is being read", Retryable: true}
		}
	}
	data, err := io.ReadAll(archive)
	if err == nil {
		// Without a digest it is taken as it is.
		if sum := sha256.Sum256(data); digest != "" && hex.EncodeToString(sum[:]) != digest {
			err = Fail(as.code, "the stored "+as.name+" is not the one that was asked for")
		} else if t, err = parseManifest(data); err != nil {
			err = fmt.Errorf("%w: %v", errNoManifest, err)
		}
	}
	if err != nil {
		forget()
		return t, nil, err
	}
	return t, forget, nil
}

// ReadArtifact streams a result. It can be deleted meanwhile, and goes when it was
// read.
func (r *DockerRunner) ReadArtifact(ctx context.Context, owner, digest string) (io.ReadCloser, error) {
	// Not deleted between being found and being read: Docker would make an empty
	// volume of its name.
	r.builds.results.RLock()
	saved, err := r.findArtifact(ctx, owner, digest)
	var reader string
	var drop func()
	if err == nil {
		reader, drop, err = r.openReader(ctx, saved.Volume, map[string]string{managedLabel: "true", "pogo.web.installation": r.opts.Installation, "pogo.web.owner": digestID(owner)})
	}
	r.builds.results.RUnlock()
	if err != nil {
		return nil, err
	}
	return r.streamTree(ctx, storedResult, reader, digest, func() {
		drop()
		r.removeIfForgotten(owner, saved)
	})
}

// removeIfForgotten removes the volume of a result that was deleted while it was
// read.
func (r *DockerRunner) removeIfForgotten(owner string, saved savedArtifact) {
	r.builds.results.RLock()
	now, err := r.loadArtifact(owner, saved.Digest)
	_, missing := os.Lstat(r.artifactPath(owner, saved.Digest))
	r.builds.results.RUnlock()
	// The build that made it was another than the one that makes it again.
	if errors.Is(missing, os.ErrNotExist) || err == nil && now.Volume != saved.Volume {
		r.removeVolume(context.Background(), saved.Volume)
	}
}

// sweepReaders removes what trees were read through by an earlier process.
func (r *DockerRunner) sweepReaders(ctx context.Context) error {
	query, _ := json.Marshal(map[string][]string{"label": {managedLabel + "=true", "pogo.web.installation=" + r.opts.Installation, roleLabel + "=" + roleTreeRead}})
	var containers []struct{ Names []string }
	if err := r.request(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(query)), nil, &containers); err != nil {
		return err
	}
	for _, c := range containers {
		if len(c.Names) == 0 {
			continue
		}
		name := strings.TrimPrefix(c.Names[0], "/")
		r.builds.mu.Lock()
		reading := r.builds.readers[name]
		r.builds.mu.Unlock()
		if !reading {
			if err := r.removeContainer(ctx, name); err != nil {
				return err
			}
		}
	}
	return nil
}
