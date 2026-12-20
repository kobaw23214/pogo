package webunit

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// Platform is what this deployment can run and build, as far as a draft of a
// manifest is concerned.
type Platform interface {
	Capabilities() webservice.CapabilityView
}

// The kinds of service, with the version a draft names where the platform
// says nothing.
const (
	profileJava   = "java-web"
	profileGo     = "go-web"
	profilePython = "python-web"
	profileNode   = "node-web"
)

var defaultVersions = map[string]string{profileJava: "17", profileGo: "1.26", profilePython: "3.11", profileNode: "24"}

// draftVersion is the version a new manifest of a kind names: the preferred
// one if the platform has it, else the platform's first, else the design's.
func draftVersion(view webservice.CapabilityView, profile, preferred string) string {
	versions := view.Versions(profile)
	if len(versions) == 0 {
		for _, row := range view.Profiles {
			if row.Profile == profile && row.Version != "" {
				versions = append(versions, row.Version)
			}
		}
	}
	if preferred != "" && (len(versions) == 0 || slices.Contains(versions, preferred)) {
		return preferred
	}
	if len(versions) > 0 {
		if slices.Contains(versions, defaultVersions[profile]) {
			return defaultVersions[profile]
		}
		return versions[0]
	}
	return defaultVersions[profile]
}

// guesser reads what it needs of a project to draft its manifest.
type guesser struct {
	tree Tree
	read func(File) []byte // a small file's content, nil when it cannot be read
	view webservice.CapabilityView
	m    Manifest
	warn []Problem
}

// guess drafts the manifest of a project that has none, from the files it has:
// at the root first, then one directory down. ok is false when nothing says
// what kind of service it is.
func guess(tree Tree, read func(File) []byte, view webservice.CapabilityView) (m Manifest, warnings []Problem, ok bool) {
	for _, dir := range append([]string{""}, topDirs(tree)...) {
		g := &guesser{tree: tree, read: read, view: view, m: Manifest{Schema: manifestSchema, Health: "/"}}
		if g.at(dir) {
			return g.m, g.warn, true
		}
	}
	return Manifest{}, nil, false
}

// topDirs lists the directories at the root, by name.
func topDirs(tree Tree) []string {
	seen := map[string]bool{}
	for _, f := range tree {
		if dir, _, nested := strings.Cut(f.Path, "/"); nested {
			seen[dir] = true
		}
	}
	dirs := make([]string, 0, len(seen))
	for dir := range seen {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	return dirs
}

func (g *guesser) file(dir, name string) (File, bool) { return g.tree.Find(path.Join(dir, name)) }

func (g *guesser) content(dir, name string) ([]byte, bool) {
	f, ok := g.file(dir, name)
	if !ok {
		return nil, false
	}
	return g.read(f), true
}

// list names the files directly in a directory.
func (g *guesser) list(dir string) []string {
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	names := []string{}
	for _, f := range g.tree {
		if rest, found := strings.CutPrefix(f.Path, prefix); found && !strings.Contains(rest, "/") {
			names = append(names, rest)
		}
	}
	return names
}

func (g *guesser) note(code, file, message string) {
	g.warn = append(g.warn, Problem{Code: code, File: file, Message: message})
}

// online reports that the steps of a build reach the deployment's dependency
// proxy. Without it a build has no network: what a project needs comes with it,
// or is on the platform already.
func (g *guesser) online() bool { return g.view.Has(webservice.FeatureDependencies) }

// offline says, where builds have no network, that what a drafted build
// installs has to be there already.
func (g *guesser) offline(file, what string) {
	if g.online() || !g.view.Has(webservice.FeatureBuild) {
		return
	}
	g.note("DEPENDENCIES_OFFLINE", file, "builds on this platform have no network: "+what+" must come with the project, or be among the dependencies an administrator put on the platform")
}

// runs reports whether a toolchain of the platform runs a command. One that
// says nothing of its commands is taken to run it.
func (g *guesser) runs(toolchain, command string) bool {
	known := false
	for _, row := range g.view.Profiles {
		if row.Build && row.Profile == toolchain+"-web" {
			if len(row.BuildCommands) == 0 || slices.Contains(row.BuildCommands, command) {
				return true
			}
			known = true
		}
	}
	return !known
}

// holds reports whether a directory of a project has files of a kind.
func (g *guesser) holds(dir, sub, suffix string) bool {
	prefix := path.Join(dir, sub) + "/"
	for _, f := range g.tree {
		if strings.HasPrefix(f.Path, prefix) && strings.HasSuffix(f.Path, suffix) {
			return true
		}
	}
	return false
}

func (g *guesser) at(dir string) bool {
	has := func(name string) bool { _, ok := g.file(dir, name); return ok }
	names := g.list(dir)
	python := slices.ContainsFunc(names, func(name string) bool { return strings.HasSuffix(name, ".py") })
	switch {
	case has("pom.xml"):
		g.java(dir)
	case has("build.gradle"), has("build.gradle.kts"):
		g.gradle(dir)
	case has("go.mod"):
		g.golang(dir)
	case has("package.json"):
		g.node(dir)
	case has("requirements.txt"), has("pyproject.toml"), python:
		g.python(dir, names)
	default:
		return false
	}
	if dir == "" {
		// What else is there that a build might need: named, not guessed at.
		for _, other := range topDirs(g.tree) {
			if _, nested := g.file(other, "package.json"); nested && g.m.Profile != profileNode {
				g.note("FRONTEND_NOT_BUILT", other+"/package.json", "there is another project in "+other+"/; the drafted manifest does not build it. Add a step for it if the service needs it")
			}
		}
	}
	return true
}

func (g *guesser) artifact(dir, pattern string) {
	pattern = path.Join(dir, pattern)
	g.m.Artifact = &webservice.ArtifactSpec{Include: []string{pattern}, Entry: pattern}
}

// row is the platform's registry entry for a kind, with its default commands.
func (g *guesser) row(profile, version string) (webservice.ProfileInfo, bool) {
	for _, row := range g.view.Profiles {
		if row.Profile == profile && (version == "" || row.Version == version) {
			return row, true
		}
	}
	return webservice.ProfileInfo{}, false
}

func (g *guesser) steps(toolchain, dir string, commands [][]string) []webservice.BuildStep {
	steps := []webservice.BuildStep{}
	for _, argv := range commands {
		if len(argv) > 0 {
			steps = append(steps, webservice.BuildStep{Toolchain: toolchain, Workdir: dir, Argv: slices.Clone(argv)})
		}
	}
	return steps
}

// commands takes the platform's default commands for a kind, or the design's.
func (g *guesser) commands(profile, version string, build, test [][]string) (b, t [][]string) {
	if row, ok := g.row(profile, version); ok {
		if len(row.DefaultBuild) > 0 {
			build = row.DefaultBuild
		}
		if len(row.DefaultTest) > 0 {
			test = row.DefaultTest
		}
	}
	return build, test
}

type pomFile struct {
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Packaging  string `xml:"packaging"`
	Parent     struct {
		Version string `xml:"version"`
	} `xml:"parent"`
	Build struct {
		FinalName string `xml:"finalName"`
	} `xml:"build"`
	Properties struct {
		Java    string `xml:"java.version"`
		Release string `xml:"maven.compiler.release"`
		Source  string `xml:"maven.compiler.source"`
	} `xml:"properties"`
}

func (g *guesser) java(dir string) {
	data, _ := g.content(dir, "pom.xml")
	var pom pomFile
	if xml.Unmarshal(data, &pom) != nil {
		pom = pomFile{}
		g.note("POM_UNREADABLE", path.Join(dir, "pom.xml"), "pom.xml could not be read; check the drafted manifest")
	}
	preferred := ""
	for _, v := range []string{pom.Properties.Java, pom.Properties.Release, pom.Properties.Source} {
		if v = strings.TrimSpace(v); v == "17" || v == "21" {
			preferred = v
			break
		}
	}
	version := draftVersion(g.view, profileJava, preferred)
	build, test := g.commands(profileJava, version, [][]string{{"mvn", "-B", "-DskipTests", "package"}}, [][]string{{"mvn", "-B", "test"}})
	g.m.Profile, g.m.Version = profileJava, version
	g.m.Build, g.m.Test = g.steps("java", dir, build), g.steps("java", dir, test)
	for i := range g.m.Test {
		g.m.Test[i].Report = "target/surefire-reports/*.xml"
	}
	g.m.Start, g.m.StartTimeoutSeconds = []string{"java", "-jar", "{{ARTIFACT}}"}, 120
	jar := "target/*.jar"
	literal := func(s string) string {
		if s = strings.TrimSpace(s); s != "" && plainName.MatchString(s) {
			return s
		}
		return ""
	}
	name, artifactVersion := literal(pom.ArtifactID), literal(pom.Version)
	if artifactVersion == "" {
		artifactVersion = literal(pom.Parent.Version)
	}
	switch {
	case literal(pom.Build.FinalName) != "":
		jar = "target/" + literal(pom.Build.FinalName) + ".jar"
	case name != "" && artifactVersion != "":
		jar = "target/" + name + "-" + artifactVersion + ".jar"
	case name != "":
		jar = "target/" + name + "-*.jar"
	}
	g.artifact(dir, jar)
	if g.m.Name = slotName(name); name == "" {
		g.m.Name = ""
	}
	if packaging := strings.TrimSpace(pom.Packaging); packaging == "pom" || packaging == "war" {
		g.note("PACKAGING_UNSUPPORTED", path.Join(dir, "pom.xml"), "packaging "+packaging+" leaves no runnable jar; say in the manifest which module to build and which file to start")
	}
	g.offline(path.Join(dir, "pom.xml"), "Maven's plugins and what pom.xml uses")
}

// gradleJava is where a Gradle build says which Java it is for.
var gradleJava = regexp.MustCompile(`(?:JavaVersion\.VERSION_|JavaLanguageVersion\.of\(\s*|(?:source|target)Compatibility\s*=\s*['"]?)(17|21)\b`)

// gradle drafts a Gradle build: with its own wrapper where it has one, as the
// design has it. Whether the platform runs it is the platform's to say.
func (g *guesser) gradle(dir string) {
	file := "build.gradle"
	if _, ok := g.file(dir, file); !ok {
		file = "build.gradle.kts"
	}
	data, _ := g.content(dir, file)
	preferred := ""
	if found := gradleJava.FindSubmatch(data); found != nil {
		preferred = string(found[1])
	}
	command := "gradle"
	wrapper, wrapped := g.file(dir, "gradlew")
	if wrapped {
		command = "./gradlew"
	}
	// A Spring Boot build makes one jar that runs; any other build says which
	// jar that is in its own way.
	build := []string{command, "--no-daemon", "--console=plain", "-x", "test", "assemble"}
	boot := bytes.Contains(data, []byte("org.springframework.boot"))
	if boot {
		build = []string{command, "--no-daemon", "--console=plain", "bootJar"}
	}
	g.m.Profile, g.m.Version = profileJava, draftVersion(g.view, profileJava, preferred)
	g.m.Build = g.steps("java", dir, [][]string{build})
	g.m.Test = g.steps("java", dir, [][]string{{command, "--no-daemon", "--console=plain", "test"}})
	for i := range g.m.Test {
		g.m.Test[i].Report = "build/test-results/test/*.xml"
	}
	g.m.Start, g.m.StartTimeoutSeconds = []string{"java", "-jar", "{{ARTIFACT}}"}, 120
	g.artifact(dir, "build/libs/*.jar")
	if settings, ok := g.content(dir, "settings.gradle"); ok {
		if found := regexp.MustCompile(`rootProject\.name\s*=\s*['"]([A-Za-z0-9._-]+)['"]`).FindSubmatch(settings); found != nil {
			g.m.Name = slotName(string(found[1]))
		}
	}
	where := path.Join(dir, file)
	switch {
	case !g.runs("java", command):
		g.note("GRADLE_UNSUPPORTED", where, "this platform's Java toolchain does not run "+command+" yet: an administrator has to allow it, and the dependency proxy to serve Gradle. Until then build the project with Maven, or bring the jar along")
	case wrapped && !wrapper.Exec:
		g.note("WRAPPER_NOT_EXECUTABLE", path.Join(dir, "gradlew"), "gradlew is not executable in the package, so it cannot be run; pack it with its execute bit, as git keeps it")
	case !boot:
		g.note("ENTRY_UNCLEAR", where, "which jar under build/libs runs is not clear from the build; check artifact and start in the drafted manifest")
	}
	g.offline(where, "Gradle and what "+file+" uses")
}

var plainName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (g *guesser) golang(dir string) {
	version := draftVersion(g.view, profileGo, "")
	target := "."
	if !g.hasMain(dir) {
		mains := []string{}
		for _, f := range g.tree {
			if path.Base(f.Path) == "main.go" && strings.HasPrefix(f.Path, path.Join(dir, "cmd")+"/") {
				mains = append(mains, path.Dir(f.Path))
			}
		}
		if len(mains) > 0 {
			rel := mains[0]
			if dir != "" {
				rel = strings.TrimPrefix(rel, dir+"/")
			}
			target = "./" + rel
		}
		if len(mains) != 1 {
			g.note("MAIN_UNCLEAR", path.Join(dir, "go.mod"), "which package to build is not clear; check the build step of the drafted manifest")
		}
	}
	g.m.Profile, g.m.Version = profileGo, version
	g.m.Build = g.steps("go", dir, [][]string{{"go", "build", "-trimpath", "-o", "app", target}})
	_, test := g.commands(profileGo, version, nil, [][]string{{"go", "test", "-json", "./..."}})
	g.m.Test = g.steps("go", dir, test)
	g.m.Start = []string{"{{ARTIFACT}}"}
	g.artifact(dir, "app")
	if data, ok := g.content(dir, "go.mod"); ok {
		if found := regexp.MustCompile(`(?m)^module\s+(\S+)`).FindSubmatch(data); found != nil {
			g.m.Name = slotName(path.Base(string(found[1])))
		}
		if regexp.MustCompile(`(?m)^\s*require\b`).Match(data) {
			if _, summed := g.file(dir, "go.sum"); !summed {
				g.note("NO_LOCK_FILE", path.Join(dir, "go.mod"), "go.mod requires modules and there is no go.sum, which a build checks them against: run go mod tidy, and import again")
			}
			if _, vendored := g.file(dir, "vendor/modules.txt"); !vendored {
				g.offline(path.Join(dir, "go.mod"), "the modules go.mod requires (go mod vendor)")
			}
		}
	}
	for _, f := range g.tree {
		rest := f.Path
		if dir != "" {
			rest = strings.TrimPrefix(f.Path, dir+"/")
		}
		top, _, nested := strings.Cut(rest, "/")
		if nested && slices.Contains([]string{"static", "templates", "public", "assets"}, top) {
			g.note("FILES_NOT_INCLUDED", path.Join(dir, top), "the service runs from the binary alone; add "+top+"/** to artifact.include if it reads these files at run time")
			break
		}
	}
}

var mainPackage = regexp.MustCompile(`(?m)^package\s+main\b`)

func (g *guesser) hasMain(dir string) bool {
	for _, name := range g.list(dir) {
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			if data, _ := g.content(dir, name); mainPackage.Match(data) {
				return true
			}
		}
	}
	return false
}

type packageJSON struct {
	Name         string            `json:"name"`
	Main         string            `json:"main"`
	Scripts      map[string]string `json:"scripts"`
	Dependencies map[string]string `json:"dependencies"`
	Development  map[string]string `json:"devDependencies"`
}

func (g *guesser) node(dir string) {
	data, _ := g.content(dir, "package.json")
	var pkg packageJSON
	if json.Unmarshal(data, &pkg) != nil {
		pkg = packageJSON{}
		g.note("PACKAGE_JSON_UNREADABLE", path.Join(dir, "package.json"), "package.json could not be read; check the drafted manifest")
	}
	version := draftVersion(g.view, profileNode, "")
	g.m.Profile, g.m.Version = profileNode, version
	entry := ""
	// "start": "node server.js" says it plainly; anything more is a shell's.
	if words := strings.Fields(pkg.Scripts["start"]); len(words) == 2 && words[0] == "node" && plainWord.MatchString(words[1]) {
		entry = words[1]
	}
	for _, candidate := range []string{pkg.Main, "server.js", "app.js", "index.js", "main.js"} {
		if entry != "" {
			break
		}
		if _, ok := g.file(dir, candidate); ok && candidate != "" {
			entry = candidate
		}
	}
	if entry == "" {
		entry = "server.js"
		g.note("ENTRY_UNCLEAR", path.Join(dir, "package.json"), "which file starts the service is not clear; check start in the drafted manifest")
	}
	entry = path.Clean(path.Join(dir, entry))
	g.m.Start = []string{"node", entry}
	if len(pkg.Dependencies)+len(pkg.Development) > 0 || pkg.Scripts["build"] != "" {
		has := func(name string) bool { _, ok := g.file(dir, name); return ok }
		tool, commands := "npm", [][]string{{"npm", "ci"}}
		switch {
		case has("package-lock.json"), has("npm-shrinkwrap.json"):
		case has("pnpm-lock.yaml") && g.runs("node", "pnpm"):
			tool, commands = "pnpm", [][]string{{"pnpm", "install", "--frozen-lockfile"}}
		default:
			commands = [][]string{{"npm", "install"}}
			lock := ""
			for _, name := range []string{"pnpm-lock.yaml", "yarn.lock"} {
				if has(name) {
					lock = name
					break
				}
			}
			if lock != "" {
				g.note("LOCK_FILE_UNUSED", path.Join(dir, lock), lock+" is not used here: npm installs from package.json, so the versions may be others than "+lock+" names")
			} else {
				g.note("NO_LOCK_FILE", path.Join(dir, "package.json"), "there is no package-lock.json, so a later build may get other versions of the dependencies")
			}
		}
		if pkg.Scripts["build"] != "" {
			commands = append(commands, []string{tool, "run", "build"})
		}
		if len(pkg.Development) > 0 {
			// What is built runs with what it depends on, not with what built it.
			commands = append(commands, map[string][]string{"npm": {"npm", "prune", "--omit=dev"}, "pnpm": {"pnpm", "prune", "--prod"}}[tool])
		}
		g.m.Build = g.steps("node", dir, commands)
		g.offline(path.Join(dir, "package.json"), "the packages package.json uses")
		g.m.Artifact = &webservice.ArtifactSpec{Include: []string{path.Join(dir, "**")}, Entry: entry}
		g.m.Start = []string{"node", "{{ARTIFACT}}"}
	}
	if pkg.Scripts["test"] != "" && !strings.Contains(pkg.Scripts["test"], "no test specified") {
		g.m.Test = g.steps("node", dir, [][]string{{"npm", "test"}})
	}
	if slot := slotName(path.Base(pkg.Name)); pkg.Name != "" {
		g.m.Name = slot
	}
}

func (g *guesser) python(dir string, names []string) {
	version := draftVersion(g.view, profilePython, "")
	g.m.Profile, g.m.Version = profilePython, version
	entry := ""
	for _, candidate := range []string{"app.py", "main.py", "server.py", "run.py"} {
		if slices.Contains(names, candidate) {
			entry = candidate
			break
		}
	}
	if entry == "" {
		scripts := []string{}
		for _, name := range names {
			if strings.HasSuffix(name, ".py") && !strings.HasPrefix(name, "test_") && name != "setup.py" && name != "conftest.py" {
				scripts = append(scripts, name)
			}
		}
		if len(scripts) == 1 {
			entry = scripts[0]
		}
	}
	if entry == "" {
		entry = "app.py"
		g.note("ENTRY_UNCLEAR", dir, "which file starts the service is not clear; check start in the drafted manifest")
	}
	entry = path.Join(dir, entry)
	g.m.Start = []string{"python3", entry}
	// Wheels that come with the project are installed from, and nothing else.
	install := []string{"python3", "-m", "pip", "install", "--no-compile"}
	wheels := ""
	for _, sub := range []string{"wheels", "wheelhouse"} {
		if g.holds(dir, sub, ".whl") {
			wheels = sub
			install = append(install, "--no-index", "--find-links", sub)
			break
		}
	}
	install = append(install, "--target", "deps")
	requirements, has := g.content(dir, "requirements.txt")
	project, described := g.content(dir, "pyproject.toml")
	switch {
	case has && needsInstall(requirements):
		g.installs(dir, entry, append(install, "-r", "requirements.txt"))
		if !strings.Contains(string(requirements), "--hash") {
			g.note("NO_LOCK_FILE", path.Join(dir, "requirements.txt"), "requirements.txt has no hashes, so a later build may get other files")
		}
		if wheels == "" {
			g.offline(path.Join(dir, "requirements.txt"), "the packages requirements.txt lists (a wheels/ directory)")
		}
	case described:
		where := path.Join(dir, "pyproject.toml")
		needs, listed := projectDependencies(project)
		switch {
		case !listed:
			g.note("DEPENDENCIES_UNCLEAR", where, "pyproject.toml does not list what it needs under [project] dependencies (Poetry's own table, or computed ones), so the drafted manifest installs nothing; add a requirements.txt, or a build step")
		case len(needs) == 0:
		case len(needs) > maxListedDependencies:
			g.note("DEPENDENCIES_UNCLEAR", where, "pyproject.toml lists more packages than a build step can name; add a requirements.txt")
		case !g.online() && wheels == "":
			// Where they cannot be downloaded they are not asked for.
			g.note("DEPENDENCIES_NOT_INSTALLED", where, "the drafted manifest installs nothing of what pyproject.toml lists, which cannot be downloaded here")
			g.offline(where, "the packages pyproject.toml lists (a wheels/ directory)")
		default:
			g.installs(dir, entry, append(install, needs...))
			if slices.ContainsFunc(needs, func(need string) bool { return !strings.Contains(need, "==") && !strings.Contains(need, " @ ") }) {
				g.note("NO_LOCK_FILE", where, "pyproject.toml does not pin each package with ==, so a later build may get other versions")
			}
		}
	}
}

// installs has a Python service built with its packages beside it.
func (g *guesser) installs(dir, entry string, argv []string) {
	g.m.Build = g.steps("python", dir, [][]string{argv})
	g.m.Artifact = &webservice.ArtifactSpec{Include: []string{path.Join(dir, "**")}, Entry: entry}
	g.m.Start = []string{"python3", "{{ARTIFACT}}"}
	g.m.Env = []ManifestEnv{{Name: "PYTHONPATH", Value: path.Join(dir, "deps")}}
}

// maxListedDependencies is how many packages a drafted build step names.
const maxListedDependencies = 100

// projectDependencies reads what pyproject.toml's [project] table says a
// project needs. listed is false where it says that elsewhere or not plainly:
// in Poetry's own table, as dynamic, or in a way this does not read.
func projectDependencies(data []byte) (needs []string, listed bool) {
	lines := strings.Split(string(data), "\n")
	inProject := false
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "[") {
			header, _, _ := strings.Cut(line, "]")
			inProject = strings.TrimSpace(strings.TrimLeft(header, "[")) == "project" && !strings.HasPrefix(line, "[[")
			listed = listed || inProject
			continue
		}
		key, value, assigned := strings.Cut(line, "=")
		if !inProject || !assigned {
			continue
		}
		switch strings.Trim(strings.TrimSpace(key), `"'`) {
		case "dynamic":
			if strings.Contains(value, `"dependencies"`) || strings.Contains(value, `'dependencies'`) {
				return nil, false
			}
		case "dependencies":
			text := value
			for {
				items, closed, ok := tomlStrings(text)
				if !ok {
					return nil, false
				}
				if closed {
					needs = items
					break
				}
				if i++; i >= len(lines) {
					return nil, false
				}
				text += "\n" + lines[i]
			}
		}
	}
	for _, need := range needs {
		if need == "" || strings.HasPrefix(need, "-") || len(need) > 500 || strings.ContainsAny(need, "\x00\r\n") {
			return nil, false // nothing pip would take for a package
		}
	}
	return needs, listed
}

// tomlStrings reads an array of TOML strings: its items, and whether it ended.
// ok is false for anything else.
func tomlStrings(text string) (items []string, closed, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "[") {
		return nil, false, false
	}
	for i := 1; i < len(text); {
		switch c := text[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',':
			i++
		case c == '#':
			for i < len(text) && text[i] != '\n' {
				i++
			}
		case c == ']':
			return items, strings.TrimSpace(strings.SplitN(text[i+1:], "#", 2)[0]) == "", strings.TrimSpace(strings.SplitN(text[i+1:], "#", 2)[0]) == ""
		case c == '\'':
			end := strings.IndexByte(text[i+1:], '\'')
			if end < 0 {
				return nil, false, false
			}
			items, i = append(items, text[i+1:i+1+end]), i+end+2
		case c == '"':
			var item strings.Builder
			j := i + 1
			for ; j < len(text) && text[j] != '"'; j++ {
				if text[j] == '\\' {
					if j++; j == len(text) || !strings.ContainsRune(`"\\`, rune(text[j])) {
						return nil, false, false // an escape this does not read
					}
				}
				item.WriteByte(text[j])
			}
			if j == len(text) {
				return nil, false, false
			}
			items, i = append(items, item.String()), j+1
		default:
			return nil, false, false
		}
	}
	return items, false, utf8.ValidString(text)
}

// needsInstall reports whether a requirements file asks for anything.
func needsInstall(data []byte) bool {
	for line := range strings.SplitSeq(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return true
		}
	}
	return false
}
