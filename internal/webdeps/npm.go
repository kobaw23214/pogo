package webdeps

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	api "github.com/yosukeno/pogo/webdeps"
)

// npm is an npm registry: a document for each package, and the files that the
// documents name.
type npm struct{}

const (
	npmShort = "application/vnd.npm.install-v1+json" // has what an installation needs
	npmFull  = "application/json"

	// What is made of a document in memory, in sizes of it: what was found in
	// it, and for an answer another document.
	npmFound = 1
	npmMade  = 2
)

var (
	npmPart        = regexp.MustCompile(`^[A-Za-z0-9_~-][A-Za-z0-9._~-]*$`)
	npmVersion     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~+-]*$`)
	npmArchiveName = regexp.MustCompile(`^[A-Za-z0-9_~-][A-Za-z0-9._~+-]*\.(tgz|tar\.gz)$`)
	// Tools write the slash of a scoped name in this way.
	npmScoped = regexp.MustCompile(`(?i)^(@[^/%]+)%2f`)
	npmHost   = regexp.MustCompile(`^([A-Za-z0-9._-]+|\[[0-9A-Fa-f:]+\])(:[0-9]{1,5})?$`)
)

// npmRequest is what a path asks for.
type npmRequest struct {
	name    string // of the package
	file    string // of it, or
	version string // the document of one version, or a tag; or neither
}

func parseNPM(path string) (npmRequest, bool) {
	names, ok := segments(npmScoped.ReplaceAllString(path, "$1/"))
	if !ok {
		return npmRequest{}, false
	}
	var q npmRequest
	scope := ""
	if part, scoped := strings.CutPrefix(names[0], "@"); scoped {
		if len(names) < 2 || !npmPart.MatchString(part) || !npmPart.MatchString(names[1]) {
			return npmRequest{}, false
		}
		scope, q.name, names = names[0], names[0]+"/"+names[1], names[2:]
	} else {
		if names[0] == "-" || !npmPart.MatchString(names[0]) {
			return npmRequest{}, false
		}
		q.name, names = names[0], names[1:]
	}
	switch {
	case len(names) == 0:
		return q, true
	case len(names) == 1 && npmVersion.MatchString(names[0]):
		q.version = names[0]
		return q, true
	}
	// In lock files there are also addresses of registries that have archives
	// at /download/, or the scope in their names. Of those nothing but the host
	// becomes this one's.
	if len(names) == 3 && scope != "" && names[1] == scope {
		names = slices.Delete(names, 1, 2)
	}
	if len(names) == 2 && (names[0] == "-" || names[0] == "download") && npmArchiveName.MatchString(names[1]) {
		q.file = names[1]
		return q, true
	}
	return npmRequest{}, false
}

func npmKey(name string, short bool) string {
	if short {
		return "npm/short/" + name
	}
	return "npm/full/" + name
}

func (n npm) serve(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, path string) *failure {
	if path == "-/ping" {
		w.Header().Set("Content-Type", npmFull)
		fmt.Fprintln(w, "{}")
		return nil
	}
	q, ok := parseNPM(path)
	switch {
	case !ok:
		return notMade(api.NPM)
	case q.file != "":
		return n.archive(p, up, w, r, q)
	default:
		return n.document(p, up, w, r, q)
	}
}

// wantsShort: the tool says that the short document is enough.
func wantsShort(r *http.Request) bool {
	return strings.Contains(strings.Join(r.Header.Values("Accept"), ","), npmShort)
}

func (n npm) document(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, q npmRequest) *failure {
	doc, e, release, f := n.load(p, up, r, q.name, wantsShort(r))
	if f != nil {
		return f
	}
	defer release()
	d, err := readNPM(doc)
	if err == nil && up == nil {
		// npm takes the newest that there is. What is not here must not be it.
		doc = npmPresent(doc, d, func(a npmArchive) bool { return p.cache.has(npmFileKey(q.name, npmFile(q.name, a.version, a.url))) })
		if d, err = readNPM(doc); err == nil && len(d.archives) == 0 {
			return notConfigured(api.NPM)
		}
	}
	if err != nil {
		return damaged(p, e)
	}
	part, media := span{0, len(doc)}, e.Media
	if q.version != "" {
		a, found := npmFind(doc, d, q.version)
		if !found {
			return notFound("the package has no such version")
		}
		part, media = a.about, npmFull
	}
	here := "http://" + r.Host
	if !npmHost.MatchString(r.Host) {
		here = "http://pogo-deps"
	}
	p.sendMade(w, r, cmp.Or(media, npmFull), npmRewrite(doc, d, part, q.name, here), release)
	return nil
}

// damaged: something in the cache cannot be read. It has been looked at when it
// came, so that this is an import's doing, or the disk's.
func damaged(p *Proxy, e entry) *failure {
	p.cache.discard(e.Digest)
	f := internalFailure()
	f.status = http.StatusBadGateway
	f.detail = "what was in the cache for it was damaged, and has been removed"
	return f
}

// load is a package's document, in the form that was asked for or in the other
// one. It is in memory until it is released.
func (n npm) load(p *Proxy, up *upstream, r *http.Request, name string, short bool) ([]byte, entry, func(), *failure) {
	file, e, f := p.document(r.Context(), n.describe(p, up, r, name, short))
	if f != nil && up == nil {
		// Whichever there is: the one has all of the other, or enough of it.
		if other, oe, ok := p.cache.open(npmKey(name, !short)); ok {
			file, e, f = other, oe, nil
		}
	}
	if f != nil {
		return nil, entry{}, nil, f
	}
	doc, release, f := p.load(r, file, e, npmMade)
	return doc, e, release, f
}

func (npm) describe(p *Proxy, up *upstream, r *http.Request, name string, short bool) document {
	d := document{key: npmKey(name, short), kind: api.NPM, up: up, accept: npmFull, limit: p.limits.pageSize, factor: npmFound}
	if short {
		d.accept = npmShort + "; q=1.0, " + npmFull + "; q=0.8"
	}
	d.problem = func(f *failure) { p.note(r, api.NPM, f) }
	if up == nil {
		return d
	}
	d.target = under(up.base, strings.Replace(name, "/", "%2f", 1))
	d.prepare = func(raw []byte, media string, from *url.URL) ([]byte, string, *failure) {
		if _, err := readNPM(raw); err != nil || !json.Valid(raw) {
			return nil, "", up.badAnswer(from, "it sent something else than a package's document")
		}
		if media != npmShort {
			media = npmFull
		}
		return nil, media, nil
	}
	return d
}

// npmFind is a version's, or that which a tag stands for.
func npmFind(doc []byte, d npmDocument, version string) (npmArchive, bool) {
	find := func(version string) (npmArchive, bool) {
		i := slices.IndexFunc(d.archives, func(a npmArchive) bool { return a.version == version })
		if i < 0 {
			return npmArchive{}, false
		}
		return d.archives[i], true
	}
	if a, found := find(version); found {
		return a, true
	}
	var tags map[string]string
	if json.Unmarshal(d.tags.of(doc), &tags) != nil || tags[version] == "" {
		return npmArchive{}, false
	}
	return find(tags[version])
}

func npmFileKey(name, file string) string { return "npm/file/" + name + "/" + file }

// archive sends a package's file. A tool that has the addresses in a lock file
// asks for files without having asked for the document, and nearly all
// registries have them at the same place, so that the document is got only if
// this one has not.
func (n npm) archive(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, q npmRequest) *failure {
	c := content{key: npmFileKey(q.name, q.file), kind: api.NPM, media: "application/octet-stream", up: up}
	for _, short := range []bool{true, false} {
		file, e, ok := p.cache.open(npmKey(q.name, short))
		if !ok {
			continue
		}
		doc, release, f := p.load(r, file, e, npmFound)
		if f != nil {
			return f
		}
		defer release()
		a, found := npmListed(doc, q)
		release()
		if found {
			return n.listed(p, w, r, c, a)
		}
	}
	if up == nil {
		return p.send(w, r, c)
	}
	c.target = under(up.base, q.name+"/-/"+q.file)
	f := p.send(w, r, c)
	if f == nil || !f.gone() {
		return f
	}
	doc, _, release, fail := n.load(p, up, r, q.name, true)
	if fail != nil {
		return fail
	}
	defer release()
	a, found := npmListed(doc, q)
	release()
	if !found {
		return f
	}
	return n.listed(p, w, r, c, a)
}

// listed sends a file that the package's document names.
func (npm) listed(p *Proxy, w http.ResponseWriter, r *http.Request, c content, a npmArchive) *failure {
	c.want = a.sum()
	if c.up != nil {
		target, err := c.up.base.Parse(a.url)
		if err != nil {
			return c.up.badAnswer(c.up.base, "a package's document has an address that cannot be read")
		}
		target.Fragment, target.RawFragment = "", ""
		// A registry behind another server may not know that it is asked in
		// this way.
		if base := c.up.base; target.Scheme == "http" && base.Scheme == "https" && target.Port() == "" && strings.EqualFold(target.Hostname(), base.Hostname()) {
			target.Scheme, target.Host = base.Scheme, base.Host
		}
		c.target = target
	}
	return p.send(w, r, c)
}

func npmListed(doc []byte, q npmRequest) (npmArchive, bool) {
	d, err := readNPM(doc)
	if err != nil {
		return npmArchive{}, false
	}
	for _, a := range d.archives {
		if npmFile(q.name, a.version, a.url) == q.file {
			return a, true
		}
	}
	for _, a := range d.archives {
		if npmUsualFile(q.name, a.version) == q.file {
			return a, true
		}
	}
	return npmArchive{}, false
}

// sum is the strongest that the document has.
func (a npmArchive) sum() *sum {
	values := map[string]string{}
	for _, one := range strings.Fields(a.integrity) {
		kind, value, _ := strings.Cut(one, "-")
		value, _, _ = strings.Cut(value, "?")
		if values[kind] == "" {
			values[kind] = value
		}
	}
	for _, kind := range sumOrder {
		if s := newSum64(kind, values[kind]); s != nil {
			return s
		}
	}
	return newSum("sha1", a.shasum)
}

func (npm) refuse(w http.ResponseWriter, r *http.Request, f *failure) { refuseWithJSON(w, r, f) }

func (npm) valid(name string, e entry) bool {
	form, rest, _ := strings.Cut(name, "/")
	switch form {
	case "short", "full":
		q, ok := parseNPM(rest)
		return ok && q.file == "" && q.version == "" && q.name == rest && !e.Fixed && (e.Media == npmFull || e.Media == npmShort)
	case "file":
		i := strings.LastIndexByte(rest, '/')
		if i < 0 {
			return false
		}
		q, ok := parseNPM(rest[:i] + "/-/" + rest[i+1:])
		return ok && q.file == rest[i+1:] && q.name == rest[:i] && e.Fixed && e.Media == ""
	}
	return false
}

func (n npm) probe(ctx context.Context, p *Proxy, up *upstream) api.Check {
	raw, res, f := p.tryPage(ctx, up, under(up.base, "once"), npmShort+", "+npmFull+";q=0.8")
	switch {
	case f != nil && f.gone():
		return p.tryRoot(ctx, up, under(up.base, "-/ping"), true)
	case f != nil:
		return checkOf(f)
	}
	d, err := readNPM(raw)
	if err != nil || len(d.archives) == 0 || !json.Valid(raw) {
		return checkOf(up.badAnswer(res.Request.URL, "it does not answer as an npm registry does"))
	}
	target, err := up.base.Parse(d.archives[len(d.archives)-1].url)
	if err != nil {
		return checkOf(up.badAnswer(res.Request.URL, "a package's document has an address that cannot be read"))
	}
	return p.tryFile(ctx, up, target)
}
