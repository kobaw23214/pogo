package webdeps

import (
	"bufio"
	"cmp"
	"encoding/json"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	api "github.com/yosukeno/pogo/webdeps"
)

// What a fill is made of: the files of a request, read into the things that a
// build would ask for. A thing is a path below its kind, as serveBuild has it;
// some of them say what is to be done once they are there (a Maven project is
// followed down, the files of a version are chosen from a PyPI page).

type fillNext int

const (
	nextNothing fillNext = iota
	nextPOM              // read the project and get what it needs
	nextPyPI             // choose the files of a version from the page
)

type fillThing struct {
	kind api.Kind
	path string // below the kind, escaped
	next fillNext
	// For nextPOM: the project that it is for, whose management decides the
	// versions of what it needs; nil for a project that is a root, or a plugin.
	walk *pomWalk
	// For nextPyPI.
	pick *pypiPick
	// extra: what builds ask for beside a file (Maven's checksum of it). It
	// goes into the export when the repository has it; one that it has not is
	// no failure, and none of them is counted.
	extra bool
}

func (t fillThing) id() string { return string(t.kind) + "/" + t.path }

type pypiPick struct {
	project string
	version string
	hashes  []string // sha256, when the requirement has them
	// noBinary: the requirements keep pip from the project's wheels.
	noBinary bool
}

// maxSkips: of each file, the things that cannot be used that are named.
const maxSkips = 20

// readFillFiles reads the files of a request. Things are each once; roots are
// Maven projects whose own pom.xml is given.
func readFillFiles(files []api.FillFile, target api.Target) (things []fillThing, roots []*pomModel, sources []api.FillSource) {
	// A file says how much it names, whatever the others name; what is got is
	// each thing once.
	seen := map[string]bool{}
	var own map[string]bool
	add := func(source *api.FillSource, t fillThing) {
		if !own[t.id()] {
			own[t.id()] = true
			source.Things++
		}
		if seen[t.id()] {
			return
		}
		seen[t.id()] = true
		things = append(things, t)
	}
	for _, f := range files {
		own = map[string]bool{}
		source := api.FillSource{Name: f.Name, Form: fillForm(f.Name, f.Content)}
		// What is for another platform is named last: nothing is missing for
		// it, and a lock file has dozens of such packages.
		var elsewhere []api.FillSkip
		skip := func(what, why string) {
			source.SkippedCount++
			if i := slices.IndexFunc(source.SkippedBy, func(c api.FillSkipCount) bool { return c.Why == why }); i >= 0 {
				source.SkippedBy[i].Count++
			} else {
				source.SkippedBy = append(source.SkippedBy, api.FillSkipCount{Why: why, Count: 1})
			}
			switch s := (api.FillSkip{What: what, Why: why}); {
			case why == api.SkipPlatform:
				if len(elsewhere) < maxSkips {
					elsewhere = append(elsewhere, s)
				}
			case len(source.Skipped) < maxSkips:
				source.Skipped = append(source.Skipped, s)
			}
		}
		switch source.Form {
		case api.FormMissing:
			source.Target = readMissing(f.Content, func(t fillThing) { add(&source, t) }, skip)
		case api.FormPackageLock:
			source.Kind = api.NPM
			if !readPackageLock(f.Content, target, func(t fillThing) { add(&source, t) }, skip) {
				source.Form = api.FormUnknown
			}
		case api.FormPNPMLock:
			source.Kind = api.NPM
			source.Form = readPNPMLock(f.Content, target, func(t fillThing) { add(&source, t) }, skip)
		case api.FormGoSum:
			source.Kind = api.Go
			readGoSum(f.Content, func(t fillThing) { add(&source, t) }, skip)
		case api.FormRequirements:
			source.Kind = api.PyPI
			readRequirements(f.Content, func(t fillThing) { add(&source, t) }, skip)
		case api.FormPOM:
			source.Kind = api.Maven
			model, err := parsePOM([]byte(f.Content))
			if err != nil {
				source.Form = api.FormUnknown
				break
			}
			source.About = model.coordinates()
			if len(model.raw.Modules) > 0 {
				skip(strings.Join(model.raw.Modules, ", "), "modules")
			}
			roots = append(roots, model)
		}
		source.Skipped = append(source.Skipped, elsewhere[:min(len(elsewhere), maxSkips-len(source.Skipped))]...)
		// What is for another platform last, there too.
		slices.SortStableFunc(source.SkippedBy, func(x, y api.FillSkipCount) int {
			return cmp.Compare(boolRank(x.Why == api.SkipPlatform), boolRank(y.Why == api.SkipPlatform))
		})
		if source.Form == api.FormUnknown {
			source.Kind, source.Things, source.Skipped, source.SkippedCount, source.SkippedBy = "", 0, nil, 0, nil
		}
		sources = append(sources, source)
	}
	return things, roots, sources
}

// boolRank orders false before true.
func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// fillForm says what a file is, by its name and what is in it.
func fillForm(name, content string) string {
	base := strings.ToLower(path.Base(strings.ReplaceAll(name, "\\", "/")))
	head := strings.TrimSpace(strings.TrimPrefix(content[:min(len(content), 512)], "\ufeff"))
	switch {
	case strings.HasPrefix(head, "# pogo-web-deps missing list"):
		return api.FormMissing
	case base == "package-lock.json" || base == "npm-shrinkwrap.json" || strings.HasPrefix(head, "{") && strings.Contains(content[:min(len(content), 4096)], `"lockfileVersion"`):
		return api.FormPackageLock
	case base == "pnpm-lock.yaml" || strings.HasPrefix(strings.TrimLeft(strings.TrimPrefix(head, "---"), "\r\n"), "lockfileVersion:"):
		return api.FormPNPMLock
	case base == "go.sum":
		return api.FormGoSum
	case base == "pom.xml" || strings.HasSuffix(base, ".pom") || strings.Contains(head, "<project"):
		return api.FormPOM
	case strings.HasPrefix(base, "requirements") && strings.HasSuffix(base, ".txt") || base == "constraints.txt":
		return api.FormRequirements
	}
	return api.FormUnknown
}

// readMissing reads the list of misses that the app makes: a kind and a path
// in each line, or of PyPI a kind and a requirement with a version. Its head
// may say what machine it was made on, which it returns:
//
//	# platform: linux/amd64
//	# python: 3.11
//
// Of several Pythons ("3.11 3.12") none is the target's: a fill takes PyPI's
// files of every version.
func readMissing(content string, add func(fillThing), skip func(what, why string)) *api.Target {
	var target api.Target
	pythons := 0
	lines := bufio.NewScanner(strings.NewReader(content))
	lines.Buffer(make([]byte, 64<<10), 1<<20)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if head, ok := strings.CutPrefix(line, "#"); ok {
			name, value, _ := strings.Cut(head, ":")
			switch strings.TrimSpace(name) {
			case "platform":
				if system, arch, ok := strings.Cut(strings.TrimSpace(value), "/"); ok && system == "linux" && (arch == "amd64" || arch == "arm64") {
					target.OS, target.Arch = system, arch
				}
			case "python":
				for _, version := range strings.Fields(value) {
					if m := listedPython.FindStringSubmatch(version); m != nil {
						pythons++
						target.Python = m[1]
					}
				}
			}
			continue
		}
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		kind := api.Kind(fields[0])
		// A version that pip found no file of has no path: the line has the
		// requirement, project==version, as a build's list of misses does.
		if len(fields) >= 2 && kind == api.PyPI && !strings.HasPrefix(fields[1], "/") {
			if m := requirementLine.FindStringSubmatch(fields[1]); m != nil && strings.Contains(fields[1], "==") && pypiName.MatchString(pypiNormal(m[1])) {
				project := pypiNormal(m[1])
				add(fillThing{kind: api.PyPI, path: "simple/" + project + "/", next: nextPyPI, pick: &pypiPick{project: project, version: m[2]}})
				continue
			}
		}
		rest, ok := strings.CutPrefix(fields[min(1, len(fields)-1)], "/"+string(kind)+"/")
		if len(fields) < 2 || !ok || !slices.Contains(api.Kinds, kind) || strings.Contains(rest, "...") {
			skip(line[:min(len(line), 200)], api.SkipUnread)
			continue
		}
		missed(kind, rest, add, skip)
	}
	if target.OS == "" {
		return nil
	}
	if pythons != 1 {
		target.Python = ""
	}
	return &target
}

// listedPython is a version of Python in the head of a list of misses, of which
// a target has the first two numbers.
var listedPython = regexp.MustCompile(`^(3\.\d{1,2})(?:\.\d+)?$`)

// missed: what a build that missed this path needs.
func missed(kind api.Kind, rest string, add func(fillThing), skip func(what, why string)) {
	switch kind {
	case api.Maven:
		names, ok := segments(rest)
		if !ok || !mavenPath(names) {
			skip(rest, api.SkipUnread)
			return
		}
		file := names[len(names)-1]
		switch {
		case strings.HasSuffix(file, ".pom"):
			add(fillThing{kind: kind, path: rest, next: nextPOM})
		case mavenFixed(names) && len(names) >= 4 && !strings.HasSuffix(file, ".sha1") && !strings.HasSuffix(file, ".md5"):
			add(fillThing{kind: kind, path: rest})
			artifact, version := names[len(names)-3], names[len(names)-2]
			if strings.HasPrefix(file, artifact+"-"+version) {
				pom := strings.Join(names[:len(names)-1], "/") + "/" + artifact + "-" + version + ".pom"
				add(fillThing{kind: kind, path: pom, next: nextPOM})
			}
		default:
			add(fillThing{kind: kind, path: rest})
		}
	case api.Go:
		names, ok := segments(rest)
		if !ok {
			skip(rest, api.SkipUnread)
			return
		}
		last := names[len(names)-1]
		if last == "list" || last == "@latest" {
			skip(rest, api.SkipNoVersion)
			return
		}
		add(fillThing{kind: kind, path: rest})
	case api.NPM:
		q, ok := parseNPM(rest)
		switch {
		case !ok:
			skip(rest, api.SkipUnread)
		case q.file != "":
			add(fillThing{kind: kind, path: npmDocPath(q.name)})
			add(fillThing{kind: kind, path: npmDocPath(q.name) + "/-/" + q.file})
		case q.version != "" && npmVersion.MatchString(q.version) && !strings.ContainsAny(q.version, "^~<>=* "):
			add(fillThing{kind: kind, path: npmDocPath(q.name)})
			add(fillThing{kind: kind, path: npmDocPath(q.name) + "/-/" + npmUsualFile(q.name, q.version)})
		default:
			skip(q.name, api.SkipNoVersion)
		}
	case api.PyPI:
		trimmed := strings.TrimSuffix(rest, "/")
		names, ok := segments(trimmed)
		switch {
		case ok && len(names) == 3 && names[0] == "files" && pypiName.MatchString(names[1]) && pypiFile.MatchString(names[2]):
			project := pypiNormal(names[1])
			add(fillThing{kind: kind, path: "simple/" + project + "/"})
			add(fillThing{kind: kind, path: "files/" + project + "/" + names[2]})
		case ok && len(names) == 2 && names[0] == "simple":
			skip(names[1], api.SkipNoVersion)
		default:
			skip(rest, api.SkipUnread)
		}
	}
}

func npmDocPath(name string) string { return name }

// readPackageLock reads npm's lock file: each package from a registry, with its
// document. Packages for another platform than the target are left out.
func readPackageLock(content string, target api.Target, add func(fillThing), skip func(what, why string)) bool {
	var lock struct {
		LockfileVersion int                         `json:"lockfileVersion"`
		Packages        map[string]npmLockPackage   `json:"packages"`
		Dependencies    map[string]npmLockPackageV1 `json:"dependencies"`
	}
	if json.Unmarshal([]byte(content), &lock) != nil || lock.LockfileVersion == 0 {
		return false
	}
	take := func(name string, pkg npmLockPackage) {
		switch {
		case pkg.Link || pkg.InBundle || pkg.Version == "":
			return
		case !npmFromRegistry(pkg.Resolved):
			skip(name+"@"+pkg.Version, api.SkipNotHere)
			return
		case !npmForTarget(pkg, target):
			skip(name+"@"+pkg.Version, api.SkipPlatform)
			return
		}
		q, ok := parseNPM(name)
		if !ok || q.file != "" || q.version != "" || !npmVersion.MatchString(pkg.Version) {
			skip(name, api.SkipUnread)
			return
		}
		file := npmFile(q.name, pkg.Version, pkg.Resolved)
		add(fillThing{kind: api.NPM, path: npmDocPath(q.name)})
		add(fillThing{kind: api.NPM, path: npmDocPath(q.name) + "/-/" + file})
	}
	if len(lock.Packages) > 0 {
		for _, at := range slices.Sorted(maps.Keys(lock.Packages)) {
			pkg := lock.Packages[at]
			name := pkg.Name
			if i := strings.LastIndex(at, "node_modules/"); i >= 0 && name == "" {
				name = at[i+len("node_modules/"):]
			}
			if at == "" || name == "" || !strings.Contains(at, "node_modules/") {
				continue // the project itself, or one of its workspaces
			}
			take(name, pkg)
		}
		return true
	}
	var walk func(map[string]npmLockPackageV1)
	walk = func(deps map[string]npmLockPackageV1) {
		for _, name := range slices.Sorted(maps.Keys(deps)) {
			pkg := deps[name]
			real, version := name, pkg.Version
			// An alias: "npm:the-real-name@1.2.3".
			if aliased, ok := strings.CutPrefix(version, "npm:"); ok {
				if at := strings.LastIndex(aliased, "@"); at > 0 {
					real, version = aliased[:at], aliased[at+1:]
				}
			}
			take(real, npmLockPackage{Version: version, Resolved: pkg.Resolved, InBundle: pkg.Bundled})
			walk(pkg.Dependencies)
		}
	}
	walk(lock.Dependencies)
	return true
}

type npmLockPackage struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Resolved string   `json:"resolved"`
	Link     bool     `json:"link"`
	InBundle bool     `json:"inBundle"`
	OS       []string `json:"os"`
	CPU      []string `json:"cpu"`
	Libc     []string `json:"libc"`
}

type npmLockPackageV1 struct {
	Version      string                      `json:"version"`
	Resolved     string                      `json:"resolved"`
	Bundled      bool                        `json:"bundled"`
	Dependencies map[string]npmLockPackageV1 `json:"dependencies"`
}

// npmFromRegistry: an address of a registry's archive, or none (a lock file
// may leave it out).
func npmFromRegistry(resolved string) bool {
	if resolved == "" {
		return true
	}
	u, err := url.Parse(resolved)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && strings.HasSuffix(u.Path, ".tgz")
}

// npmForTarget: npm would install it on the target. Build images have glibc.
func npmForTarget(pkg npmLockPackage, target api.Target) bool {
	cpu := map[string]string{"amd64": "x64", "arm64": "arm64"}[target.Arch]
	return npmAllows(pkg.OS, cmp.Or(target.OS, "linux")) && (cpu == "" || npmAllows(pkg.CPU, cpu)) && npmAllows(pkg.Libc, "glibc")
}

// npmAllows reads npm's list: names that are allowed, or "!name"s that are not.
func npmAllows(list []string, value string) bool {
	if len(list) == 0 {
		return true
	}
	allowed, denied := false, false
	positive := false
	for _, item := range list {
		if name, negated := strings.CutPrefix(item, "!"); negated {
			denied = denied || name == value
		} else {
			positive = true
			allowed = allowed || item == value
		}
	}
	return !denied && (allowed || !positive)
}

// readGoSum reads go.sum: the .mod of each module and version in it, and the
// archive (with what is known about the version) of those whose content is in
// it.
func readGoSum(content string, add func(fillThing), skip func(what, why string)) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 || !strings.HasPrefix(fields[2], "h1:") {
			skip(strings.TrimSpace(line)[:min(len(strings.TrimSpace(line)), 200)], api.SkipUnread)
			continue
		}
		version, modOnly := strings.CutSuffix(fields[1], "/go.mod")
		module, okModule := goEscapePath(fields[0])
		escaped, okVersion := goEscapePath(version)
		if !okModule || !okVersion {
			skip(fields[0]+" "+fields[1], api.SkipUnread)
			continue
		}
		at := module + "/@v/" + escaped
		add(fillThing{kind: api.Go, path: at + ".mod"})
		if !modOnly {
			add(fillThing{kind: api.Go, path: at + ".info"})
			add(fillThing{kind: api.Go, path: at + ".zip"})
		}
	}
}

// goEscapePath writes a module's path or a version as a module proxy has it:
// an upper-case letter as "!" and the letter.
func goEscapePath(s string) (string, bool) {
	var out strings.Builder
	for _, c := range s {
		switch {
		case 'A' <= c && c <= 'Z':
			out.WriteByte('!')
			out.WriteRune(c + 'a' - 'A')
		case c == '!' || c < ' ' || c > '~':
			return "", false
		default:
			out.WriteRune(c)
		}
	}
	return out.String(), s != ""
}

var (
	requirementLine = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)(?:\[[^\]]*\])?\s*===?\s*([A-Za-z0-9.!+_-]+)\s*(?:;.*)?$`)
	requirementName = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)`)
	requirementHash = regexp.MustCompile(`--hash[=\s]+sha256:([0-9a-fA-F]{64})`)
)

// readRequirements reads pip's requirements: each project with a version (==),
// and the hashes of its files where they are given. A line without a version
// is no use: which version pip would take is not known here. pip's
// --no-binary and --only-binary are of the whole file, as pip takes them.
func readRequirements(content string, add func(fillThing), skip func(what, why string)) {
	content = strings.ReplaceAll(content, "\\\r\n", " ")
	content = strings.ReplaceAll(content, "\\\n", " ")
	formats := pipFormats{no: map[string]bool{}, only: map[string]bool{}}
	var picks []*pypiPick
	for _, line := range strings.Split(content, "\n") {
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-") {
			formats.read(line)
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var hashes []string
		for _, m := range requirementHash.FindAllStringSubmatch(line, -1) {
			hashes = append(hashes, strings.ToLower(m[1]))
		}
		bare := strings.TrimSpace(requirementHash.ReplaceAllString(line, ""))
		m := requirementLine.FindStringSubmatch(bare)
		if m == nil {
			if name := requirementName.FindString(bare); name != "" {
				skip(bare, api.SkipNoVersion)
			} else {
				skip(bare, api.SkipUnread)
			}
			continue
		}
		project := pypiNormal(m[1])
		if !pypiName.MatchString(project) {
			skip(bare, api.SkipUnread)
			continue
		}
		pick := &pypiPick{project: project, version: m[2], hashes: hashes}
		picks = append(picks, pick)
		add(fillThing{kind: api.PyPI, path: "simple/" + project + "/", next: nextPyPI, pick: pick})
	}
	// What the options say is known at the end; the picks added are these.
	for _, pick := range picks {
		pick.noBinary = formats.noBinary(pick.project)
	}
}

// pipFormats is what pip's --no-binary and --only-binary come to (pip's
// FormatControl): the projects, or :all:, whose wheels (no) or source archives
// (only) pip does not take.
type pipFormats struct{ no, only map[string]bool }

// read takes the options of a line, one after the other, as pip does.
func (f pipFormats) read(line string) {
	fields := strings.Fields(line)
	for i := 0; i < len(fields); i++ {
		option, value, given := strings.Cut(fields[i], "=")
		if option != "--no-binary" && option != "--only-binary" {
			continue
		}
		if !given && i+1 < len(fields) {
			i++
			value = fields[i]
		}
		these, others := f.no, f.only
		if option == "--only-binary" {
			these, others = f.only, f.no
		}
		names := strings.Split(value, ",")
		for {
			all := slices.Index(names, ":all:")
			if all < 0 {
				break
			}
			clear(these)
			clear(others)
			these[":all:"] = true
			if names = names[all+1:]; !slices.Contains(names, ":none:") {
				names = nil
			}
		}
		for _, name := range names {
			switch name {
			case "":
			case ":none:":
				clear(these)
			default:
				delete(others, pypiNormal(name))
				these[pypiNormal(name)] = true
			}
		}
	}
}

// noBinary: pip takes no wheel of the project.
func (f pipFormats) noBinary(project string) bool {
	switch {
	case f.only[project]:
		return false
	case f.no[project]:
		return true
	case f.only[":all:"]:
		return false
	}
	return f.no[":all:"]
}
