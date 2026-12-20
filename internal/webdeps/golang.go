package webdeps

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	api "github.com/yosukeno/pogo/webdeps"
)

// golang is a Go module proxy, and the checksum database if there is one.
type golang struct{}

// sumName is the database that the go command asks for unless it is told
// another one; sum.golang.google.cn is the same under another address.
const sumName = "sum.golang.org"

var (
	// Upper case letters are written as an exclamation mark and the letter.
	goElement = regexp.MustCompile(`^([a-z0-9._~-]|![a-z])+$`)
	goVersion = regexp.MustCompile(`^([a-z0-9._~+-]|![a-z])+$`)
	// What is at a canonical version never changes. Others, such as the names
	// of branches, stand for one.
	goCanonical = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.!-]+)?(\+incompatible)?$`)
	sumTile     = regexp.MustCompile(`^tile/[0-9]+/(data|[0-9]+)/(x[0-9]{3}/)*[0-9]{3}(\.p/[0-9]+)?$`)
)

func goModule(names []string) bool {
	for _, name := range names {
		if !goElement.MatchString(name) || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
			return false
		}
	}
	return len(names) > 0
}

// goThing says what a path below a module proxy's address is: whether it can be
// anything, whether it never changes, and of which kind it is.
func goThing(names []string) (ok, fixed bool, media string) {
	n := len(names)
	if n >= 2 && names[n-1] == "@latest" && goModule(names[:n-1]) {
		return true, false, "application/json"
	}
	if n < 3 || names[n-2] != "@v" || !goModule(names[:n-2]) {
		return false, false, ""
	}
	file := names[n-1]
	if file == "list" {
		return true, false, "text/plain; charset=utf-8"
	}
	for suffix, media := range map[string]string{".info": "application/json", ".mod": "text/plain; charset=utf-8", ".zip": "application/zip"} {
		if version, ok := strings.CutSuffix(file, suffix); ok && goVersion.MatchString(version) && !strings.HasPrefix(version, ".") {
			return true, goCanonical.MatchString(version), media
		}
	}
	return false, false, ""
}

// sumThing is goThing for what is below the checksum database's address.
func sumThing(names []string) (ok, fixed bool, media string) {
	path := strings.Join(names, "/")
	switch {
	case path == "latest":
		return true, false, "text/plain; charset=utf-8"
	case sumTile.MatchString(path):
		return true, true, "application/octet-stream"
	case len(names) >= 2 && names[0] == "lookup":
		// module@version; what is known about one never changes, and comes with
		// a state of the database that stays a valid one.
		module, version, found := strings.Cut(strings.Join(names[1:], "/"), "@")
		return found && goModule(strings.Split(module, "/")) && goCanonical.MatchString(version), true, "text/plain; charset=utf-8"
	}
	return false, false, ""
}

func (g golang) serve(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, path string) *failure {
	names, ok := segments(path)
	if !ok {
		return notMade(api.Go)
	}
	var base *url.URL
	if up != nil {
		base = up.base
	}
	key, below := "go/"+strings.Join(names, "/"), names
	thing := goThing
	if len(names) >= 3 && names[0] == "sumdb" {
		below, thing = names[2:], sumThing
		supported := len(below) == 1 && below[0] == "supported"
		// Without a repository there is none either, whatever is in the cache of
		// one: what a lookup is checked against may not be.
		if names[1] != sumName || up != nil && up.sums == nil || up == nil && supported {
			return notFound("no checksum database is configured")
		}
		if supported {
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			return nil
		}
		if up != nil {
			base = up.sums
		}
	}
	ok, fixed, media := thing(below)
	if !ok {
		return notMade(api.Go)
	}
	var target *url.URL
	if up != nil {
		target = under(base, strings.Join(below, "/"))
	}
	if fixed {
		return p.send(w, r, content{key: key, kind: api.Go, media: media, up: up, target: target})
	}
	d := document{key: key, kind: api.Go, up: up, target: target, accept: "*/*", limit: p.limits.pageSize}
	d.problem = func(f *failure) { p.note(r, api.Go, f) }
	if media == "application/json" {
		d.prepare = func(raw []byte, _ string, from *url.URL) ([]byte, string, *failure) {
			if !json.Valid(raw) {
				return nil, "", up.badAnswer(from, "it sent something else than what is known about a version")
			}
			return nil, "", nil
		}
	}
	doc, e, f := p.document(r.Context(), d)
	if f != nil {
		return f
	}
	defer doc.Close()
	if up == nil && below[len(below)-1] == "list" {
		return p.presentVersions(w, doc, strings.TrimSuffix(key, "list"), media)
	}
	p.serveFile(w, r, doc, e, media)
	return nil
}

// presentVersions answers with those versions of a list that are in the cache:
// the go command takes the newest of them.
func (p *Proxy) presentVersions(w http.ResponseWriter, list io.Reader, prefix, media string) *failure {
	var out strings.Builder
	lines := bufio.NewScanner(list)
	for lines.Scan() {
		// The go command reads the first field of a line.
		fields := strings.Fields(lines.Text())
		if len(fields) > 0 && p.cache.has(prefix+goEscape(fields[0])+".mod") {
			out.WriteString(fields[0] + "\n")
		}
	}
	if err := lines.Err(); err != nil {
		return p.diskFailure(err)
	}
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.WriteString(w, out.String())
	return nil
}

// goEscape writes a version as it is in an address.
func goEscape(version string) string {
	var out strings.Builder
	for _, c := range version {
		if 'A' <= c && c <= 'Z' {
			out.WriteByte('!')
			c += 'a' - 'A'
		}
		out.WriteRune(c)
	}
	return out.String()
}

func (golang) refuse(w http.ResponseWriter, r *http.Request, f *failure) { refuseWithText(w, r, f) }

func (golang) valid(name string, e entry) bool {
	names := strings.Split(name, "/")
	thing := goThing
	if len(names) >= 3 && names[0] == "sumdb" && names[1] == sumName {
		names, thing = names[2:], sumThing
	}
	ok, fixed, _ := thing(names)
	return ok && e.Fixed == fixed && e.Media == ""
}

func (golang) probe(ctx context.Context, p *Proxy, up *upstream) api.Check {
	if up.sums != nil {
		raw, res, f := p.tryPage(ctx, up, under(up.sums, "latest"), "*/*")
		if f == nil && !strings.HasPrefix(string(raw), "go.sum database tree\n") {
			f = up.badAnswer(res.Request.URL, "it does not answer as a checksum database does")
		}
		if f != nil {
			check := checkOf(f)
			check.Message = "checksum database: " + check.Message
			return check
		}
	}
	raw, res, f := p.tryPage(ctx, up, under(up.base, "golang.org/x/text/@v/list"), "*/*")
	switch {
	case f != nil && f.gone():
		return p.tryRoot(ctx, up, under(up.base, ""), false)
	case f != nil:
		return checkOf(f)
	}
	for _, line := range strings.Fields(string(raw)) {
		if !goCanonical.MatchString(line) {
			return checkOf(up.badAnswer(res.Request.URL, "it does not answer as a Go module proxy does"))
		}
	}
	return p.tryFile(ctx, up, under(up.base, "rsc.io/quote/@v/v1.5.2.zip"))
}
