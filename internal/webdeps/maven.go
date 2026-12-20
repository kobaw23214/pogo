package webdeps

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	api "github.com/yosukeno/pogo/webdeps"
)

// maven is a Maven repository: files, at the paths that their coordinates make.
type maven struct{}

var (
	mavenName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+~-]*$`)
	// One build of a snapshot has its time and its number in its name.
	snapshotBuild = regexp.MustCompile(`^[0-9]{8}\.[0-9]{6}-[0-9]+[-.]`)

	mavenChecksums = map[string]func() hash.Hash{".md5": md5.New, ".sha1": sha1.New, ".sha256": sha256.New, ".sha512": sha512.New}
)

func mavenPath(names []string) bool {
	for _, name := range names {
		if !mavenName.MatchString(name) {
			return false
		}
	}
	return len(names) > 0
}

// mavenFixed: a release, or one build of a snapshot, never changes, nor does
// what belongs to it. maven-metadata.xml does, and a snapshot under its plain
// name, and whatever is not at the place of an artifact.
func mavenFixed(names []string) bool {
	n := len(names)
	if n < 4 {
		return false
	}
	artifact, version, file := names[n-3], names[n-2], names[n-1]
	rest, ok := strings.CutPrefix(file, artifact+"-")
	if !ok {
		return false
	}
	if base, snapshot := strings.CutSuffix(version, "-SNAPSHOT"); snapshot {
		rest, ok = strings.CutPrefix(rest, base+"-")
		return ok && snapshotBuild.MatchString(rest)
	}
	rest, ok = strings.CutPrefix(rest, version)
	return ok && (strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "-"))
}

func mavenMedia(file string) string {
	switch {
	case strings.HasSuffix(file, ".xml"), strings.HasSuffix(file, ".pom"):
		return "text/xml"
	case strings.HasSuffix(file, ".md5"), strings.HasSuffix(file, ".sha1"), strings.HasSuffix(file, ".sha256"), strings.HasSuffix(file, ".sha512"), strings.HasSuffix(file, ".asc"):
		return "text/plain"
	}
	return "application/octet-stream"
}

func (maven) serve(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, path string) *failure {
	names, ok := segments(path)
	if !ok || !mavenPath(names) {
		return notMade(api.Maven)
	}
	file := names[len(names)-1]
	if mavenFixed(names) {
		c := content{key: "maven/" + strings.Join(names, "/"), kind: api.Maven, media: mavenMedia(file), up: up}
		if up != nil {
			c.target = under(up.base, strings.Join(names, "/"))
		}
		return p.send(w, r, c)
	}
	// What a checksum is asked of may have changed at the repository since it
	// was given out here, so that it is made of what is given out.
	for suffix, create := range mavenChecksums {
		if base, ok := strings.CutSuffix(file, suffix); ok && base != "" {
			names[len(names)-1] = base
			return sendChecksum(p, up, w, r, names, create())
		}
	}
	doc, e, f := p.document(r.Context(), mavenDocument(p, up, r, names))
	if f != nil {
		return f
	}
	defer doc.Close()
	p.serveFile(w, r, doc, e, mavenMedia(file))
	return nil
}

func mavenDocument(p *Proxy, up *upstream, r *http.Request, names []string) document {
	path := strings.Join(names, "/")
	d := document{key: "maven/" + path, kind: api.Maven, up: up, accept: "*/*", limit: p.opts.MaxFile}
	d.problem = func(f *failure) { p.note(r, api.Maven, f) }
	if up != nil {
		d.target = under(up.base, path)
	}
	if names[len(names)-1] == "maven-metadata.xml" {
		d.limit = p.limits.pageSize
		d.prepare = func(raw []byte, _ string, from *url.URL) ([]byte, string, *failure) {
			if !isMetadata(raw) {
				return nil, "", up.badAnswer(from, "it sent something else than a maven-metadata.xml")
			}
			return nil, "", nil
		}
	}
	return d
}

func isMetadata(raw []byte) bool {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	decoder.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		if element, ok := token.(xml.StartElement); ok {
			return element.Name.Local == "metadata"
		}
	}
}

func sendChecksum(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, names []string, h hash.Hash) *failure {
	doc, _, f := p.document(r.Context(), mavenDocument(p, up, r, names))
	if f != nil {
		return f
	}
	defer doc.Close()
	if _, err := io.Copy(h, doc); err != nil {
		return p.diskFailure(err)
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Cache-Control", "no-cache")
	fmt.Fprint(w, hex.EncodeToString(h.Sum(nil)))
	return nil
}

func (maven) refuse(w http.ResponseWriter, r *http.Request, f *failure) { refuseWithText(w, r, f) }

func (maven) valid(name string, e entry) bool {
	names := strings.Split(name, "/")
	return mavenPath(names) && e.Fixed == mavenFixed(names) && e.Media == ""
}

func (maven) probe(ctx context.Context, p *Proxy, up *upstream) api.Check {
	// What Maven itself asks of a repository first.
	raw, res, f := p.tryPage(ctx, up, under(up.base, "org/apache/maven/plugins/maven-metadata.xml"), "*/*")
	switch {
	case f != nil && f.gone():
		return p.tryRoot(ctx, up, under(up.base, ""), false)
	case f != nil:
		return checkOf(f)
	case !isMetadata(raw):
		return checkOf(up.badAnswer(res.Request.URL, "it does not answer as a Maven repository does"))
	}
	return p.tryFile(ctx, up, under(up.base, "junit/junit/4.13.2/junit-4.13.2.pom"))
}
