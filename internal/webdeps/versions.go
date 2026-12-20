package webdeps

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	api "github.com/yosukeno/pogo/webdeps"
)

// What a build that missed something could take instead: of a package, the
// versions that the cache and the base library have whole, which builds get
// without a repository. Nothing is fetched and nothing is changed, not even
// when something was last used; and of a package nothing is told but its
// versions.
//
// The cache knows entries by the hashes of their names. So the versions of
// Maven's artifacts and Go's modules are found by reading the name in each
// entry of the kind, one request at a time; npm's and PyPI's are those that a
// package's document or a project's page lists and of which the files are
// there.

// A wanted package is what a query comes to.
type wanted struct {
	kind    api.Kind
	name    string // as the answer has it; empty for none
	version string // that a path is of
	prefix  string // of the names of its versions' files (Maven, Go)
}

func (p *Proxy) adminVersions(w http.ResponseWriter, r *http.Request) {
	var request api.VersionsRequest
	err := adminRead(w, r, &request)
	if err == nil && (len(request.Packages) == 0 || len(request.Packages) > api.MaxVersionQueries) {
		err = invalidRequest(fmt.Sprintf("packages: from 1 to %d", api.MaxVersionQueries))
	}
	for _, q := range request.Packages {
		if err != nil {
			break
		}
		if _, err = kindOf(string(q.Kind)); err == nil && ((q.Name == "") == (q.Path == "") || len(q.Name) > maxPath || len(q.Path) > maxPath) {
			err = invalidRequest("a package is asked about by its name or by a path")
		}
	}
	var answer api.Versions
	if err == nil {
		answer, err = p.versions(r, request)
	}
	if err != nil {
		p.fail(w, r, err)
		return
	}
	adminAnswer(w, answer)
}

func (p *Proxy) versions(r *http.Request, request api.VersionsRequest) (api.Versions, error) {
	ctx := r.Context()
	// One at a time: reading the names of a kind reads all of its entries.
	select {
	case p.versionTurn <- struct{}{}:
		defer func() { <-p.versionTurn }()
	case <-ctx.Done():
		return api.Versions{}, ctx.Err()
	}
	target := request.Target
	target.OS, target.Arch = cmp.Or(target.OS, "linux"), cmp.Or(target.Arch, runtime.GOARCH)
	wants := make([]wanted, len(request.Packages))
	for i, q := range request.Packages {
		wants[i] = wantedOf(q)
	}
	found := make([][]api.AvailableVersion, len(wants))
	for _, kind := range []api.Kind{api.Maven, api.Go} {
		var prefixes []string
		for _, w := range wants {
			if w.kind == kind && w.prefix != "" && !slices.Contains(prefixes, w.prefix) {
				prefixes = append(prefixes, w.prefix)
			}
		}
		if len(prefixes) == 0 {
			continue
		}
		named, err := p.cache.named(ctx, kind, prefixes)
		if err != nil {
			return api.Versions{}, err
		}
		for i, w := range wants {
			if w.kind != kind || w.prefix == "" {
				continue
			}
			if kind == api.Maven {
				found[i] = mavenWhole(w.prefix, named[w.prefix], p.cache.present)
			} else {
				found[i] = goWhole(w.prefix, named[w.prefix], p.cache.present)
			}
		}
	}
	listed := map[string][]api.AvailableVersion{} // npm and PyPI, by kind and name
	for i, w := range wants {
		if w.name == "" || (w.kind != api.NPM && w.kind != api.PyPI) {
			continue
		}
		id := string(w.kind) + " " + w.name
		versions, seen := listed[id]
		if !seen {
			var err error
			if w.kind == api.NPM {
				versions, err = p.npmWhole(r, w.name)
			} else {
				versions, err = p.pypiWhole(r, w.name, target)
			}
			if err != nil {
				return api.Versions{}, err
			}
			listed[id] = versions
		}
		found[i] = versions
	}
	answer := api.Versions{Packages: make([]api.PackageVersions, len(wants))}
	for i, w := range wants {
		versions := slices.Clone(found[i])
		slices.SortStableFunc(versions, func(a, b api.AvailableVersion) int { return versionCompare(w.kind, b.Version, a.Version) })
		out := api.PackageVersions{Kind: w.kind, Name: w.name, Version: w.version, Versions: []api.AvailableVersion{}}
		if len(versions) > api.MaxVersionsListed {
			out.More = len(versions) - api.MaxVersionsListed
			versions = versions[:api.MaxVersionsListed]
		}
		out.Versions = append(out.Versions, versions...)
		answer.Packages[i] = out
	}
	return answer, nil
}

// wantedOf reads a query. What names nothing that the kind has is a package
// without a name, of which there are no versions.
func wantedOf(q api.PackageQuery) wanted {
	w := wanted{kind: q.Kind}
	var group []string
	var artifact, module string
	if q.Name != "" {
		switch q.Kind {
		case api.Maven:
			groupName, artifactName, ok := strings.Cut(q.Name, ":")
			if ok && !strings.Contains(artifactName, ":") {
				group, artifact = strings.Split(groupName, "."), artifactName
			}
		case api.Go:
			if escaped, ok := goEscapePath(q.Name); ok {
				module = escaped
			}
		case api.PyPI:
			if pypiName.MatchString(q.Name) {
				w.name = pypiNormal(q.Name)
			}
		case api.NPM:
			if npmq, ok := parseNPM(q.Name); ok && npmq.file == "" && npmq.version == "" && !strings.ContainsAny(q.Name, "%") {
				w.name = npmq.name
			}
		}
	} else {
		rest, ok := strings.CutPrefix(q.Path, "/"+string(q.Kind)+"/")
		if !ok || strings.HasSuffix(rest, "...") {
			return w
		}
		switch q.Kind {
		case api.Maven:
			group, artifact, w.version = mavenOfPath(rest)
		case api.Go:
			module, w.version = goOfPath(rest)
		case api.PyPI:
			w.name, w.version = pypiOfPath(rest)
		case api.NPM:
			if npmq, ok := parseNPM(rest); ok {
				w.name, w.version = npmq.name, cmp.Or(npmq.version, npmFileVersion(npmq.name, npmq.file))
			}
		}
	}
	switch q.Kind {
	case api.Maven:
		if artifact != "" && mavenPath(append(slices.Clone(group), artifact)) {
			w.name = strings.Join(group, ".") + ":" + artifact
			w.prefix = "maven/" + strings.Join(group, "/") + "/" + artifact + "/"
		} else {
			w.version = ""
		}
	case api.Go:
		name, ok := goUnescape(module)
		if names := strings.Split(module, "/"); ok && module != "" && goModule(names) && names[0] != "sumdb" {
			w.name = name
			w.prefix = "go/" + module + "/@v/"
		} else {
			w.version = ""
		}
	}
	return w
}

// mavenOfPath is the artifact that a path is of, and its version if the path
// names one: one of its files or their checksums, or a list of its versions.
func mavenOfPath(rest string) (group []string, artifact, version string) {
	names, ok := segments(rest)
	if !ok || !mavenPath(names) {
		return nil, "", ""
	}
	n := len(names)
	file := names[n-1]
	for _, suffix := range []string{".md5", ".sha1", ".sha256", ".sha512", ".asc"} {
		file = strings.TrimSuffix(file, suffix)
	}
	switch {
	case file == "maven-metadata.xml" && n >= 4 && strings.HasSuffix(names[n-2], "-SNAPSHOT"):
		return names[:n-3], names[n-3], names[n-2]
	case file == "maven-metadata.xml" && n >= 3:
		return names[:n-2], names[n-2], ""
	case n >= 4 && mavenFixed(append(slices.Clone(names[:n-1]), file)):
		return names[:n-3], names[n-3], names[n-2]
	}
	return nil, "", ""
}

// goOfPath is the module that a path is of, as a proxy writes it, and the
// version that it names.
func goOfPath(rest string) (module, version string) {
	names, ok := segments(rest)
	if !ok {
		return "", ""
	}
	at := slices.IndexFunc(names, func(name string) bool { return name == "@v" || name == "@latest" })
	if at <= 0 {
		return "", ""
	}
	module = strings.Join(names[:at], "/")
	if names[at] == "@v" && at == len(names)-2 {
		for _, suffix := range []string{".info", ".mod", ".zip"} {
			if v, ok := strings.CutSuffix(names[at+1], suffix); ok && goVersion.MatchString(v) {
				version, _ = goUnescape(v)
			}
		}
	}
	return module, version
}

// pypiOfPath is the project that a path is of, and the version of a file.
func pypiOfPath(rest string) (project, version string) {
	names, ok := segments(strings.TrimSuffix(rest, "/"))
	switch {
	case !ok:
	case len(names) == 2 && names[0] == "simple" && pypiName.MatchString(names[1]):
		return pypiNormal(names[1]), ""
	case len(names) == 3 && names[0] == "files" && pypiName.MatchString(names[1]) && pypiFile.MatchString(names[2]):
		version, _ := pypiFileVersion(strings.TrimSuffix(names[2], metadataEnd))
		return pypiNormal(names[1]), version
	}
	return "", ""
}

// npmFileVersion is the version that a file has in its usual name.
func npmFileVersion(name, file string) string {
	if _, short, scoped := strings.Cut(name, "/"); scoped {
		name = short
	}
	for _, end := range []string{".tgz", ".tar.gz"} {
		if stem, ok := strings.CutSuffix(file, end); ok {
			if version, ok := strings.CutPrefix(stem, name+"-"); ok && npmVersion.MatchString(version) {
				return version
			}
		}
	}
	return ""
}

// named reads which entries of a kind have names that begin with one of the
// prefixes. An entry that cannot be read, or has gone meanwhile, is none.
func (c *cache) named(ctx context.Context, kind api.Kind, prefixes []string) (map[string][]entry, error) {
	out := map[string][]entry{}
	root := filepath.Join(c.dir, "entries", string(kind))
	folders, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, folder := range folders {
		if !folder.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(root, folder.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !file.Type().IsRegular() {
				continue
			}
			e, _, err := c.readEntry(string(kind) + "/" + folder.Name() + "/" + file.Name())
			if err != nil {
				continue
			}
			for _, prefix := range prefixes {
				if strings.HasPrefix(e.Key, prefix) {
					out[prefix] = append(out[prefix], e)
				}
			}
		}
	}
	return out, nil
}

// present says whether an entry's content is there.
func (c *cache) present(e entry) bool {
	info, err := os.Stat(c.blobPath(e.Digest))
	return err == nil && info.Mode().IsRegular() && info.Size() == e.Size
}

// lookup is an entry whose content is there, without using it.
func (c *cache) lookup(key string) (entry, bool) {
	e, _, err := c.readEntry(entryName(key))
	return e, err == nil && c.present(e)
}

// peek opens an entry's content without using it.
func (c *cache) peek(key string) (*os.File, entry, bool) {
	e, _, err := c.readEntry(entryName(key))
	if err != nil {
		return nil, entry{}, false
	}
	f, err := os.Open(c.blobPath(e.Digest))
	if err != nil {
		return nil, entry{}, false
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() != e.Size {
		f.Close()
		return nil, entry{}, false
	}
	return f, e, true
}

// mavenWhole: the versions of an artifact of which there are its pom and its
// jar, or only its pom where no version of it has a jar (a parent, or a bill of
// materials). Snapshots change, and are left out.
func mavenWhole(prefix string, entries []entry, present func(entry) bool) []api.AvailableVersion {
	artifact := path.Base(strings.TrimSuffix(prefix, "/"))
	type files struct{ pom, jar *entry }
	byVersion := map[string]*files{}
	for _, e := range entries {
		version, file, ok := strings.Cut(strings.TrimPrefix(e.Key, prefix), "/")
		if !ok || strings.Contains(file, "/") || strings.HasSuffix(version, "-SNAPSHOT") || !present(e) {
			continue
		}
		f := byVersion[version]
		if f == nil {
			f = &files{}
			byVersion[version] = f
		}
		switch file {
		case artifact + "-" + version + ".pom":
			f.pom = &e
		case artifact + "-" + version + ".jar":
			f.jar = &e
		}
	}
	jars := false
	for _, f := range byVersion {
		jars = jars || f.jar != nil
	}
	var out []api.AvailableVersion
	for version, f := range byVersion {
		if f.pom == nil || jars && f.jar == nil {
			continue
		}
		out = append(out, api.AvailableVersion{Version: version, Base: f.pom.Base && (f.jar == nil || f.jar.Base)})
	}
	return out
}

// goWhole: the versions of a module of which there are its .mod and its .zip,
// which is what a build gets of a version that its go.mod names. A list of
// them is no help where there is no repository: nothing but a query asks for
// it, and the base library seldom has one.
func goWhole(prefix string, entries []entry, present func(entry) bool) []api.AvailableVersion {
	type files struct{ mod, zip *entry }
	byVersion := map[string]*files{}
	for _, e := range entries {
		file := strings.TrimPrefix(e.Key, prefix)
		if strings.Contains(file, "/") || !present(e) {
			continue
		}
		for _, suffix := range []string{".mod", ".zip"} {
			version, ok := strings.CutSuffix(file, suffix)
			if written, sound := goUnescape(version); !ok || !sound || !goCanonical.MatchString(written) {
				continue
			}
			f := byVersion[version]
			if f == nil {
				f = &files{}
				byVersion[version] = f
			}
			if suffix == ".mod" {
				f.mod = &e
			} else {
				f.zip = &e
			}
		}
	}
	var out []api.AvailableVersion
	for version, f := range byVersion {
		if f.mod != nil && f.zip != nil {
			written, _ := goUnescape(version)
			out = append(out, api.AvailableVersion{Version: written, Base: f.mod.Base && f.zip.Base})
		}
	}
	return out
}

// npmWhole: the versions of a package that its document lists and of which the
// file is there, in the short form of the document if there is one.
func (p *Proxy) npmWhole(r *http.Request, name string) ([]api.AvailableVersion, error) {
	for _, short := range []bool{true, false} {
		file, e, ok := p.cache.peek(npmKey(name, short))
		if !ok {
			continue
		}
		doc, release, f := p.load(r, file, e, npmFound)
		if f != nil {
			return nil, unknownVersions(r, f)
		}
		d, err := readNPM(doc)
		if err != nil {
			release()
			continue // the other form may be sound
		}
		var out []api.AvailableVersion
		for _, a := range d.archives {
			if slices.ContainsFunc(out, func(v api.AvailableVersion) bool { return v.Version == a.version }) {
				continue
			}
			if there, ok := p.cache.lookup(npmFileKey(name, npmFile(name, a.version, a.url))); ok {
				out = append(out, api.AvailableVersion{Version: a.version, Base: e.Base && there.Base})
			}
		}
		release()
		return out, nil
	}
	return nil, nil
}

// pypiWhole: the versions of a project of which a file that its page lists is
// there; those of which none is for the target are said to be.
func (p *Proxy) pypiWhole(r *http.Request, project string, target api.Target) ([]api.AvailableVersion, error) {
	file, e, ok := p.cache.peek(pypiPrefix + project)
	if !ok {
		return nil, nil
	}
	raw, release, f := p.load(r, file, e, 0)
	if f != nil {
		return nil, unknownVersions(r, f)
	}
	defer release()
	var page simplePage
	if json.Unmarshal(raw, &page) != nil {
		return nil, nil
	}
	type got struct {
		version    string // as the first of its files has it
		fits, base bool
	}
	var order []string
	byVersion := map[string]*got{}
	for _, f := range page.Files {
		version, ok := pypiFileVersion(f.Name)
		if !ok {
			continue
		}
		there, ok := p.cache.lookup("pypi/file/" + project + "/" + f.Name)
		if !ok {
			continue
		}
		key := pep440Normal(version)
		g := byVersion[key]
		if g == nil {
			g = &got{version: version, base: e.Base}
			byVersion[key] = g
			order = append(order, key)
		}
		g.fits = g.fits || pypiForTarget(f.Name, target)
		g.base = g.base && there.Base
	}
	var out []api.AvailableVersion
	for _, key := range order {
		g := byVersion[key]
		out = append(out, api.AvailableVersion{Version: g.version, Base: g.base, Elsewhere: !g.fits})
	}
	return out, nil
}

// unknownVersions is what a document that could not be read in comes to.
func unknownVersions(r *http.Request, f *failure) error {
	if err := r.Context().Err(); err != nil {
		return err
	}
	if f.status == http.StatusServiceUnavailable || f.status == http.StatusTooManyRequests {
		return &api.Error{Code: api.CodeBusy, Message: "the dependency proxy is busy: ask again later"}
	}
	return errors.New(f.text)
}

// pep440Normal is how pip compares two ways of writing a version.
func pep440Normal(v string) string {
	v = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(v)), "v")
	v = strings.NewReplacer("_", ".", "-", ".").Replace(v)
	for strings.HasSuffix(v, ".0") && strings.Count(v, ".") > 0 {
		v = strings.TrimSuffix(v, ".0")
	}
	return v
}

// versionCompare orders versions as they are listed: releases before what comes
// before a release (alpha, beta, a release candidate, a snapshot; of Go a
// pseudo-version too), each the newer first, as each kind's tools order them,
// or nearly. What is listed is to be read and chosen from, not resolved.
func versionCompare(kind api.Kind, a, b string) int {
	switch kind {
	case api.NPM:
		return npmCompare(a, b)
	case api.Go:
		return npmCompare(strings.TrimPrefix(a, "v"), strings.TrimPrefix(b, "v"))
	}
	return cmp.Or(cmp.Compare(released(a), released(b)), qualifiedCompare(a, b), strings.Compare(a, b))
}

// released: of Maven or PyPI, a version that no word puts before a release.
func released(version string) int {
	for _, part := range versionParts(version) {
		if part.isWord && part.rank() < 0 {
			return 0
		}
	}
	return 1
}

// qualifiedCompare orders versions of Maven and of PyPI: numbers as numbers,
// and words by what they say of a release (alpha before beta before a release
// candidate before the release, and after it a service pack or a post release).
func qualifiedCompare(a, b string) int {
	partsA, partsB := versionParts(a), versionParts(b)
	for i := range max(len(partsA), len(partsB)) {
		x, y := versionPart{isWord: true}, versionPart{isWord: true}
		if i < len(partsA) {
			x = partsA[i]
		}
		if i < len(partsB) {
			y = partsB[i]
		}
		if c := x.compare(y); c != 0 {
			return c
		}
	}
	return 0
}

// A versionPart is a number, or a word. Where one version goes on and the other
// has ended, the other has the word "", which is the release itself.
type versionPart struct {
	word   string
	number uint64
	isWord bool
}

func (x versionPart) rank() int {
	switch x.word {
	case "dev":
		return -6
	case "alpha", "a":
		return -5
	case "beta", "b":
		return -4
	case "milestone", "m":
		return -3
	case "rc", "cr", "c", "pre", "preview":
		return -2
	case "snapshot":
		return -1
	case "", "ga", "final", "release":
		return 0
	case "sp", "post", "r":
		return 1
	}
	return 2
}

func (x versionPart) compare(y versionPart) int {
	switch {
	case !x.isWord && !y.isWord:
		return cmp.Compare(x.number, y.number)
	case x.isWord && y.isWord:
		if c := cmp.Compare(x.rank(), y.rank()); c != 0 || x.rank() != 2 {
			return c
		}
		return strings.Compare(x.word, y.word)
	case !x.isWord && y.word == "":
		return cmp.Compare(x.number, 0)
	case x.word == "" && !y.isWord:
		return cmp.Compare(0, y.number)
	case !x.isWord:
		return 1 // a number is newer than what a word says
	}
	return -1
}

func versionParts(version string) []versionPart {
	version = strings.ToLower(version)
	var parts []versionPart
	for i := 0; i < len(version); {
		c := version[i]
		switch {
		case c >= '0' && c <= '9':
			j := i
			for j < len(version) && version[j] >= '0' && version[j] <= '9' {
				j++
			}
			number, _ := strconv.ParseUint(version[i:j], 10, 64)
			parts = append(parts, versionPart{number: number})
			i = j
		case c >= 'a' && c <= 'z':
			j := i
			for j < len(version) && version[j] >= 'a' && version[j] <= 'z' {
				j++
			}
			parts = append(parts, versionPart{word: version[i:j], isWord: true})
			i = j
		default:
			i++
		}
	}
	return parts
}
