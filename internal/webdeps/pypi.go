package webdeps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tdewolff/parse/v2"
	htmllex "github.com/tdewolff/parse/v2/html"
	api "github.com/yosukeno/pogo/webdeps"
)

// pypi is a Python package index: a page for each project, in one of two forms,
// and the files that the pages name. In the cache a page is in a form of its
// own, so that it can be given out in either.
type pypi struct{}

const (
	simpleJSON  = "application/vnd.pypi.simple.v1+json"
	simpleHTML  = "application/vnd.pypi.simple.v1+html"
	simpleAny   = simpleJSON + ", " + simpleHTML + ";q=0.2, text/html;q=0.1"
	pypiPrefix  = "pypi/page/"
	metadataEnd = ".metadata" // a wheel's own description, next to the wheel

	// What is made of a page in memory, in sizes of it: the files it names, and
	// another page, which is written with more room than it needs.
	pypiMade = 4
)

var (
	pypiName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	pypiFile = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+!~-]*$`)
	pypiRuns = regexp.MustCompile(`[-_.]+`)
)

// pypiNormal is the one way of writing a project's name that counts.
func pypiNormal(name string) string {
	return strings.ToLower(pypiRuns.ReplaceAllString(name, "-"))
}

// A simplePage is what an index says about a project.
type simplePage struct {
	Versions []string     `json:"versions,omitempty"`
	Files    []simpleFile `json:"files"`
}

type simpleFile struct {
	Name   string            `json:"name"`
	URL    string            `json:"url"` // at the repository
	Hashes map[string]string `json:"hashes,omitempty"`
	Python string            `json:"python,omitempty"` // that it requires
	// Metadata: there is a file with the wheel's metadata, with these hashes.
	Metadata       bool              `json:"metadata,omitempty"`
	MetadataHashes map[string]string `json:"metadata_hashes,omitempty"`
	Yanked         bool              `json:"yanked,omitempty"`
	YankedReason   string            `json:"yanked_reason,omitempty"`
	Size           int64             `json:"size,omitempty"`
	Uploaded       string            `json:"uploaded,omitempty"`
}

func (s pypi) serve(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, path string) *failure {
	// A page's address ends with a slash, because the addresses in it are
	// relative to that.
	trimmed, slash := strings.CutSuffix(path, "/")
	names, ok := segments(trimmed)
	switch {
	case ok && len(names) == 2 && names[0] == "simple" && pypiName.MatchString(names[1]):
		name := pypiNormal(names[1])
		if !slash || name != names[1] {
			w.Header().Set("Location", "/pypi/simple/"+name+"/")
			w.WriteHeader(http.StatusMovedPermanently)
			return nil
		}
		return s.page(p, up, w, r, name)
	case ok && len(names) == 3 && names[0] == "files" && !slash && pypiName.MatchString(names[1]) && pypiFile.MatchString(names[2]):
		return s.file(p, up, w, r, pypiNormal(names[1]), names[2])
	case ok && len(names) == 1 && names[0] == "simple":
		return notFound("the list of all projects is not given out here")
	}
	return notMade(api.PyPI)
}

func (pypi) describe(p *Proxy, up *upstream, r *http.Request, name string) document {
	d := document{key: pypiPrefix + name, kind: api.PyPI, up: up, accept: simpleAny, limit: p.limits.pageSize, factor: pypiMade}
	d.problem = func(f *failure) { p.note(r, api.PyPI, f) }
	if up == nil {
		return d
	}
	d.target = under(up.base, name+"/")
	d.prepare = func(raw []byte, media string, from *url.URL) ([]byte, string, *failure) {
		page, err := readSimple(raw, media, from)
		if err != nil {
			return nil, "", up.badAnswer(from, "it sent something else than a project's page: "+err.Error())
		}
		made, err := json.Marshal(page)
		if err != nil {
			return nil, "", internalFailure()
		}
		return made, "", nil
	}
	return d
}

// load is a project's page. It is in memory until it is released.
func (pypi) load(p *Proxy, r *http.Request, file *os.File, e entry) (simplePage, func(), *failure) {
	raw, release, f := p.load(r, file, e, pypiMade)
	if f != nil {
		return simplePage{}, nil, f
	}
	var page simplePage
	if json.Unmarshal(raw, &page) != nil {
		release()
		return simplePage{}, nil, damaged(p, e)
	}
	return page, release, nil
}

func (s pypi) page(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, name string) *failure {
	file, e, f := p.document(r.Context(), s.describe(p, up, r, name))
	if f != nil {
		return f
	}
	page, release, f := s.load(p, r, file, e)
	if f != nil {
		return f
	}
	defer release()
	if up == nil {
		// pip takes the newest that there is. What is not here must not be it.
		if page = p.present(page, name); len(page.Files) == 0 {
			return notConfigured(api.PyPI)
		}
	}
	media := simpleForm(r.Header.Values("Accept"))
	var body []byte
	if media == simpleJSON {
		body = page.json(name)
	} else {
		body = page.html(name)
		media += "; charset=utf-8"
	}
	p.sendMade(w, r, media, body, release)
	return nil
}

// present is a page with what is in the cache.
func (p *Proxy) present(page simplePage, project string) simplePage {
	out := simplePage{Files: []simpleFile{}}
	for _, f := range page.Files {
		if !p.cache.has("pypi/file/" + project + "/" + f.Name) {
			continue
		}
		f.Metadata = f.Metadata && p.cache.has("pypi/file/"+project+"/"+f.Name+metadataEnd)
		out.Files = append(out.Files, f)
	}
	return out
}

// simpleForm is the form that a tool likes best of those that there are. One
// that says nothing about it gets what was there first.
func simpleForm(accept []string) string {
	best, weight := "text/html", 0.0
	for _, part := range strings.Split(strings.Join(accept, ","), ",") {
		media, params, err := mime.ParseMediaType(part)
		if err != nil {
			continue
		}
		q := 1.0
		if text, ok := params["q"]; ok {
			if q, err = strconv.ParseFloat(text, 64); err != nil {
				continue
			}
		}
		switch media {
		case simpleJSON, "application/vnd.pypi.simple.latest+json":
			media = simpleJSON
		case simpleHTML, "application/vnd.pypi.simple.latest+html":
			media = simpleHTML
		case "text/html":
		default:
			continue
		}
		if q > weight {
			best, weight = media, q
		}
	}
	return best
}

// address is where a file is here, from a project's page.
func (f simpleFile) address(project string) string {
	return "../../files/" + project + "/" + url.PathEscape(f.Name)
}

// fragment is the hash of a file, as an address can have one.
func (f simpleFile) fragment() string {
	for _, kind := range []string{"sha256", "sha512", "sha384", "sha1", "md5"} {
		if value := f.Hashes[kind]; value != "" {
			return "#" + kind + "=" + value
		}
	}
	return ""
}

func (page simplePage) json(project string) []byte {
	type file struct {
		Name     string            `json:"filename"`
		URL      string            `json:"url"`
		Hashes   map[string]string `json:"hashes"`
		Python   string            `json:"requires-python,omitempty"`
		Metadata any               `json:"core-metadata,omitempty"`
		Old      any               `json:"dist-info-metadata,omitempty"` // what it was called before
		Yanked   any               `json:"yanked,omitempty"`
		Size     int64             `json:"size,omitempty"`
		Uploaded string            `json:"upload-time,omitempty"`
	}
	out := struct {
		Meta struct {
			Version string `json:"api-version"`
		} `json:"meta"`
		Name     string   `json:"name"`
		Versions []string `json:"versions,omitempty"`
		Files    []file   `json:"files"`
	}{Name: project, Versions: page.Versions, Files: make([]file, 0, len(page.Files))}
	out.Meta.Version = "1.0"
	if len(page.Versions) > 0 {
		out.Meta.Version = "1.1"
	}
	for _, f := range page.Files {
		one := file{Name: f.Name, URL: f.address(project), Hashes: f.Hashes, Python: f.Python, Size: f.Size, Uploaded: f.Uploaded}
		if one.Hashes == nil {
			one.Hashes = map[string]string{}
		}
		if f.Metadata {
			one.Metadata = true
			if len(f.MetadataHashes) > 0 {
				one.Metadata = f.MetadataHashes
			}
			one.Old = one.Metadata
		}
		if f.Yanked {
			one.Yanked = true
			if f.YankedReason != "" {
				one.Yanked = f.YankedReason
			}
		}
		out.Files = append(out.Files, one)
	}
	body, _ := json.Marshal(out)
	return body
}

func (page simplePage) html(project string) []byte {
	var b bytes.Buffer
	title := html.EscapeString("Links for " + project)
	fmt.Fprintf(&b, "<!DOCTYPE html>\n<html>\n<head>\n<meta name=\"pypi:repository-version\" content=\"1.0\">\n<title>%s</title>\n</head>\n<body>\n<h1>%s</h1>\n", title, title)
	for _, f := range page.Files {
		fmt.Fprintf(&b, "<a href=\"%s\"", html.EscapeString(f.address(project)+f.fragment()))
		if f.Python != "" {
			fmt.Fprintf(&b, " data-requires-python=\"%s\"", html.EscapeString(f.Python))
		}
		if f.Metadata {
			value := "true"
			if hash := f.MetadataHashes["sha256"]; hash != "" {
				value = "sha256=" + hash
			}
			fmt.Fprintf(&b, " data-dist-info-metadata=\"%s\" data-core-metadata=\"%s\"", value, value)
		}
		if f.Yanked {
			fmt.Fprintf(&b, " data-yanked=\"%s\"", html.EscapeString(f.YankedReason))
		}
		fmt.Fprintf(&b, ">%s</a><br>\n", html.EscapeString(f.Name))
	}
	b.WriteString("</body>\n</html>\n")
	return b.Bytes()
}

// file sends a file that the project's page names, or the metadata of one.
func (s pypi) file(p *Proxy, up *upstream, w http.ResponseWriter, r *http.Request, project, name string) *failure {
	c := content{key: "pypi/file/" + project + "/" + name, kind: api.PyPI, media: "application/octet-stream", up: up}
	file, e, f := p.document(r.Context(), s.describe(p, up, r, project))
	if f != nil {
		// It may still be here itself.
		c.up = nil
		if p.send(w, r, c) == nil {
			return nil
		}
		return f
	}
	page, release, f := s.load(p, r, file, e)
	if f != nil {
		return f
	}
	defer release()
	found, ok := page.find(name)
	release()
	if !ok {
		return notFound("the project has no such file")
	}
	return s.listed(p, w, r, c, found, name)
}

func (s pypi) listed(p *Proxy, w http.ResponseWriter, r *http.Request, c content, f simpleFile, name string) *failure {
	hashes := f.Hashes
	if name != f.Name {
		hashes, c.media = f.MetadataHashes, "text/plain; charset=utf-8"
	}
	for _, kind := range sumOrder {
		if c.want = newSum(kind, hashes[kind]); c.want != nil {
			break
		}
	}
	if c.up != nil {
		target, err := url.Parse(f.URL)
		if err != nil {
			return c.up.badAnswer(c.up.base, "a project's page has an address that cannot be read")
		}
		if name != f.Name {
			target.Path += metadataEnd
			if target.RawPath != "" {
				target.RawPath += metadataEnd
			}
		}
		c.target = target
	}
	return p.send(w, r, c)
}

// find is the file, or that which something is the metadata of.
func (page simplePage) find(name string) (simpleFile, bool) {
	i := slices.IndexFunc(page.Files, func(f simpleFile) bool { return f.Name == name || f.Metadata && f.Name+metadataEnd == name })
	if i < 0 {
		return simpleFile{}, false
	}
	return page.Files[i], true
}

// readSimple reads a page in either form. The addresses in it are relative to
// where it was.
func readSimple(raw []byte, media string, from *url.URL) (simplePage, error) {
	switch media {
	case simpleJSON:
		return readSimpleJSON(raw, from)
	case simpleHTML, "text/html":
		return readSimpleHTML(raw, from)
	}
	return simplePage{}, errors.New("its type is neither of those that it can be")
}

// add takes a file whose name can be asked for here.
func (page *simplePage) add(f simpleFile, address string, base *url.URL) {
	u, err := base.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil {
		return
	}
	f.Name = u.Path[strings.LastIndexByte(u.Path, '/')+1:]
	if !pypiFile.MatchString(f.Name) || !strings.Contains(f.Name, ".") || strings.HasSuffix(f.Name, metadataEnd) {
		return
	}
	u.Fragment, u.RawFragment = "", ""
	f.URL = u.String()
	f.Hashes = goodHashes(f.Hashes)
	f.MetadataHashes = goodHashes(f.MetadataHashes)
	page.Files = append(page.Files, f)
}

func goodHashes(in map[string]string) map[string]string {
	var out map[string]string
	for kind, value := range in {
		if s := newSum(kind, value); s != nil {
			if out == nil {
				out = map[string]string{}
			}
			out[kind] = s.value
		}
	}
	return out
}

func readSimpleJSON(raw []byte, from *url.URL) (simplePage, error) {
	var in struct {
		Meta struct {
			Version string `json:"api-version"`
		} `json:"meta"`
		Versions []string `json:"versions"`
		Files    *[]struct {
			URL      string            `json:"url"`
			Hashes   map[string]string `json:"hashes"`
			Python   *string           `json:"requires-python"`
			Metadata json.RawMessage   `json:"core-metadata"`
			Old      json.RawMessage   `json:"dist-info-metadata"`
			Yanked   json.RawMessage   `json:"yanked"`
			Size     int64             `json:"size"`
			Uploaded string            `json:"upload-time"`
		} `json:"files"`
	}
	if json.Unmarshal(raw, &in) != nil || in.Files == nil || !strings.HasPrefix(in.Meta.Version, "1.") {
		return simplePage{}, errors.New("its JSON is not that of a project")
	}
	page := simplePage{Versions: in.Versions, Files: []simpleFile{}}
	for _, f := range *in.Files {
		one := simpleFile{Hashes: f.Hashes, Size: f.Size, Uploaded: f.Uploaded}
		if f.Python != nil {
			one.Python = *f.Python
		}
		metadata := f.Metadata
		if len(metadata) == 0 {
			metadata = f.Old
		}
		if json.Unmarshal(metadata, &one.MetadataHashes) == nil && one.MetadataHashes != nil {
			one.Metadata = true
		} else {
			_ = json.Unmarshal(metadata, &one.Metadata)
		}
		if json.Unmarshal(f.Yanked, &one.YankedReason) == nil && string(f.Yanked) != "null" && len(f.Yanked) > 0 {
			one.Yanked = true
		} else {
			_ = json.Unmarshal(f.Yanked, &one.Yanked)
		}
		page.add(one, f.URL, from)
	}
	return page, nil
}

func readSimpleHTML(raw []byte, from *url.URL) (simplePage, error) {
	page := simplePage{Files: []simpleFile{}}
	base := from
	lexer := htmllex.NewLexer(parse.NewInputBytes(slices.Clone(raw)))
	tag := ""
	attributes := map[string]string{}
	seen := false // anything that a page has
	for {
		kind, _ := lexer.Next()
		switch kind {
		case htmllex.ErrorToken:
			if err := lexer.Err(); err != io.EOF {
				return page, errors.New("its HTML cannot be read")
			}
			if !seen {
				return page, errors.New("there is no page")
			}
			return page, nil
		case htmllex.StartTagToken:
			tag = strings.ToLower(string(lexer.Text()))
			clear(attributes)
			seen = true
		case htmllex.AttributeToken:
			name := strings.ToLower(string(lexer.AttrKey()))
			value := lexer.AttrVal()
			if n := len(value); n >= 2 && (value[0] == '"' || value[0] == '\'') && value[n-1] == value[0] {
				value = value[1 : n-1]
			}
			if _, repeated := attributes[name]; !repeated {
				attributes[name] = html.UnescapeString(string(value))
			}
		case htmllex.StartTagCloseToken, htmllex.StartTagVoidToken:
			switch tag {
			case "base":
				if u, err := from.Parse(attributes["href"]); err == nil && attributes["href"] != "" {
					base = u
				}
			case "input":
				if strings.EqualFold(attributes["type"], "password") {
					return page, errors.New("it is a page to sign in")
				}
			case "a":
				if href := attributes["href"]; href != "" {
					page.add(simpleLink(href, attributes), href, base)
				}
			}
			tag = ""
		}
	}
}

func simpleLink(href string, attributes map[string]string) simpleFile {
	f := simpleFile{Python: attributes["data-requires-python"]}
	if _, fragment, found := strings.Cut(href, "#"); found {
		for _, pair := range strings.Split(fragment, "&") {
			if kind, value, ok := strings.Cut(pair, "="); ok && sumKinds[kind] != nil {
				f.Hashes = map[string]string{kind: value}
			}
		}
	}
	metadata, has := attributes["data-core-metadata"]
	if !has {
		metadata, has = attributes["data-dist-info-metadata"]
	}
	if kind, value, ok := strings.Cut(metadata, "="); ok {
		f.Metadata, f.MetadataHashes = true, map[string]string{kind: value}
	} else {
		f.Metadata = has && metadata == "true"
	}
	f.YankedReason, f.Yanked = attributes["data-yanked"]
	return f
}

func (pypi) refuse(w http.ResponseWriter, r *http.Request, f *failure) { refuseWithText(w, r, f) }

func (pypi) valid(name string, e entry) bool {
	names := strings.Split(name, "/")
	switch {
	case len(names) == 2 && names[0] == "page":
		return pypiName.MatchString(names[1]) && pypiNormal(names[1]) == names[1] && !e.Fixed && e.Media == ""
	case len(names) == 3 && names[0] == "file":
		return pypiName.MatchString(names[1]) && pypiNormal(names[1]) == names[1] && pypiFile.MatchString(names[2]) && e.Fixed && e.Media == ""
	}
	return false
}

func (pypi) probe(ctx context.Context, p *Proxy, up *upstream) api.Check {
	raw, res, f := p.tryPage(ctx, up, under(up.base, "six/"), simpleAny)
	switch {
	case f != nil && f.gone():
		return p.tryRoot(ctx, up, under(up.base, ""), false)
	case f != nil:
		return checkOf(f)
	}
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	page, err := readSimple(raw, media, res.Request.URL)
	if err != nil || len(page.Files) == 0 {
		return checkOf(up.badAnswer(res.Request.URL, "it does not answer as a Python package index does"))
	}
	target, err := url.Parse(page.Files[len(page.Files)-1].URL)
	if err != nil {
		return checkOf(up.badAnswer(res.Request.URL, "a project's page has an address that cannot be read"))
	}
	return p.tryFile(ctx, up, target)
}
