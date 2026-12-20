package webunit

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// registry is a platform whose toolchains run what the deployment's registry
// lets them run, with the dependency proxy or without.
func registry(proxy bool) webservice.CapabilityView {
	view := webservice.CapabilityView{Negotiated: true, Features: []string{webservice.FeatureBuild, webservice.FeatureArtifactLaunch}, Profiles: []webservice.ProfileInfo{
		{Profile: "java-web", Version: "17", Run: true, Build: true, BuildCommands: []string{"mvn"}},
		{Profile: "java-web", Version: "21", Run: true, Build: true, BuildCommands: []string{"mvn"}},
		{Profile: "go-web", Version: "1.26", Run: true, Build: true, BuildCommands: []string{"go"}},
		{Profile: "python-web", Version: "3.11", Run: true, Build: true, BuildCommands: []string{"python3", "pip3", "pip"}},
		{Profile: "node-web", Version: "24", Run: true, Build: true, BuildCommands: []string{"npm", "npx", "pnpm", "node"}},
	}}
	if proxy {
		view.Features = append(view.Features, webservice.FeatureDependencies)
	}
	return view
}

// drafted is the draft of a project with these files; a name ending in "!" is
// executable. It says the steps, the notes and what is kept.
func drafted(t *testing.T, view webservice.CapabilityView, files map[string]string) (m Manifest, steps string, notes []string) {
	t.Helper()
	tree := Tree{}
	for name, content := range files {
		name, exec := strings.CutSuffix(name, "!")
		tree = append(tree, File{Path: name, Size: int64(len(content)), Exec: exec})
	}
	tree = tree.sort()
	read := func(f File) []byte {
		for name, content := range files {
			if strings.TrimSuffix(name, "!") == f.Path {
				return []byte(content)
			}
		}
		return nil
	}
	m, warnings, ok := guess(tree, read, view)
	if !ok {
		t.Fatal("no kind was guessed")
	}
	if problems := checked(m); len(problems) > 0 {
		t.Fatalf("the draft is invalid: %+v", problems)
	}
	lines := []string{}
	for _, step := range m.Build {
		lines = append(lines, strings.Join(step.Argv, " "))
	}
	for _, w := range warnings {
		notes = append(notes, w.Code+" "+w.File)
	}
	sort.Strings(notes)
	return m, strings.Join(lines, " && "), notes
}

func TestDraftsWithTheDependencyProxy(t *testing.T) {
	online, offline, npmOnly, unbuilt := registry(true), registry(false), registry(true), registry(false)
	unbuilt.Features = nil
	for i := range npmOnly.Profiles {
		if npmOnly.Profiles[i].Profile == "node-web" {
			npmOnly.Profiles[i].BuildCommands = []string{"npm"}
		}
	}
	for _, c := range []struct {
		name   string
		view   webservice.CapabilityView
		files  map[string]string
		steps  string
		notes  string
		start  string
		python string // PYTHONPATH
	}{
		// Python: what requirements.txt or pyproject.toml lists is installed beside it.
		{"requirements", online, map[string]string{"app.py": "x", "requirements.txt": "flask==3.0.0 --hash=sha256:aa\n"},
			"python3 -m pip install --no-compile --target deps -r requirements.txt", "[]", "python3 {{ARTIFACT}}", "deps"},
		{"requirements where nothing can be downloaded", offline, map[string]string{"app.py": "x", "requirements.txt": "flask==3.0.0 --hash=sha256:aa\n"},
			"python3 -m pip install --no-compile --target deps -r requirements.txt", "[DEPENDENCIES_OFFLINE requirements.txt]", "python3 {{ARTIFACT}}", "deps"},
		{"requirements where nothing is built", unbuilt, map[string]string{"app.py": "x", "requirements.txt": "flask==3.0.0 --hash=sha256:aa\n"},
			"python3 -m pip install --no-compile --target deps -r requirements.txt", "[]", "python3 {{ARTIFACT}}", "deps"},
		{"requirements and wheels", offline, map[string]string{"app.py": "x", "requirements.txt": "flask\n", "wheels/flask-3.0.0-py3-none-any.whl": "w"},
			"python3 -m pip install --no-compile --no-index --find-links wheels --target deps -r requirements.txt", "[NO_LOCK_FILE requirements.txt]", "python3 {{ARTIFACT}}", "deps"},
		{"pyproject", online, map[string]string{"main.py": "x", "pyproject.toml": "[build-system]\nrequires = [\"hatchling\"]\n\n[project]\nname = \"svc\"  # the service\ndependencies = [\n  \"fastapi==0.115.0\",  # the web part\n  'uvicorn[standard]==0.30.0',\n]\n\n[project.optional-dependencies]\ntest = [\"pytest\"]\n"},
			"python3 -m pip install --no-compile --target deps fastapi==0.115.0 uvicorn[standard]==0.30.0", "[]", "python3 {{ARTIFACT}}", "deps"},
		{"pyproject, one line, not pinned", online, map[string]string{"main.py": "x", "pyproject.toml": "[project]\ndependencies = [\"flask>=3\"]\n"},
			"python3 -m pip install --no-compile --target deps flask>=3", "[NO_LOCK_FILE pyproject.toml]", "python3 {{ARTIFACT}}", "deps"},
		{"pyproject one directory down", online, map[string]string{"README.md": "x", "svc/app.py": "x", "svc/pyproject.toml": "[project]\ndependencies = [\"flask==3.0.0\"]\n"},
			"python3 -m pip install --no-compile --target deps flask==3.0.0", "[]", "python3 {{ARTIFACT}}", "svc/deps"},
		{"pyproject that needs nothing", online, map[string]string{"main.py": "x", "pyproject.toml": "[project]\nname = \"svc\"\ndependencies = []\n"},
			"", "[]", "python3 main.py", ""},
		{"pyproject where nothing can be downloaded", offline, map[string]string{"main.py": "x", "pyproject.toml": "[project]\ndependencies = [\"flask==3.0.0\"]\n"},
			"", "[DEPENDENCIES_NOT_INSTALLED pyproject.toml DEPENDENCIES_OFFLINE pyproject.toml]", "python3 main.py", ""},
		{"pyproject and wheels where nothing can be downloaded", offline, map[string]string{"main.py": "x", "pyproject.toml": "[project]\ndependencies = [\"flask==3.0.0\"]\n", "wheelhouse/flask-3.0.0-py3-none-any.whl": "w"},
			"python3 -m pip install --no-compile --no-index --find-links wheelhouse --target deps flask==3.0.0", "[]", "python3 {{ARTIFACT}}", "deps"},
		{"pyproject that lists more than a step can name", online, map[string]string{"main.py": "x", "pyproject.toml": "[project]\ndependencies = [" + strings.Repeat("\"a==1\",", maxListedDependencies+1) + "]\n"},
			"", "[DEPENDENCIES_UNCLEAR pyproject.toml]", "python3 main.py", ""},
		{"poetry", online, map[string]string{"main.py": "x", "pyproject.toml": "[tool.poetry.dependencies]\npython = \"^3.11\"\nflask = \"^3\"\n"},
			"", "[DEPENDENCIES_UNCLEAR pyproject.toml]", "python3 main.py", ""},
		{"computed dependencies", online, map[string]string{"main.py": "x", "pyproject.toml": "[project]\nname = \"svc\"\ndynamic = [\"version\", \"dependencies\"]\n"},
			"", "[DEPENDENCIES_UNCLEAR pyproject.toml]", "python3 main.py", ""},
		{"a dependency that is an option", online, map[string]string{"main.py": "x", "pyproject.toml": "[project]\ndependencies = [\"--index-url=http://elsewhere\"]\n"},
			"", "[DEPENDENCIES_UNCLEAR pyproject.toml]", "python3 main.py", ""},
		// JavaScript: npm ci with its lock, the build script, and what runs without what built it.
		{"npm", online, map[string]string{"package.json": `{"scripts":{"build":"tsc","start":"node dist/server.js"},"dependencies":{"express":"4"},"devDependencies":{"typescript":"5"}}`, "package-lock.json": "{}"},
			"npm ci && npm run build && npm prune --omit=dev", "[]", "node {{ARTIFACT}}", ""},
		{"npm where nothing can be downloaded", offline, map[string]string{"package.json": `{"dependencies":{"express":"4"}}`, "package-lock.json": "{}", "server.js": "x"},
			"npm ci", "[DEPENDENCIES_OFFLINE package.json]", "node {{ARTIFACT}}", ""},
		{"pnpm", online, map[string]string{"package.json": `{"scripts":{"build":"vite build"},"dependencies":{"express":"4"},"devDependencies":{"vite":"5"}}`, "pnpm-lock.yaml": "x", "server.js": "x"},
			"pnpm install --frozen-lockfile && pnpm run build && pnpm prune --prod", "[]", "node {{ARTIFACT}}", ""},
		{"pnpm where the platform runs npm only", npmOnly, map[string]string{"package.json": `{"dependencies":{"express":"4"}}`, "pnpm-lock.yaml": "x", "server.js": "x"},
			"npm install", "[LOCK_FILE_UNUSED pnpm-lock.yaml]", "node {{ARTIFACT}}", ""},
		{"yarn", online, map[string]string{"package.json": `{"dependencies":{"express":"4"}}`, "yarn.lock": "x", "server.js": "x"},
			"npm install", "[LOCK_FILE_UNUSED yarn.lock]", "node {{ARTIFACT}}", ""},
		// Go: modules through the proxy, or vendored.
		{"go", online, map[string]string{"go.mod": "module svc\n\nrequire github.com/x/y v1.0.0\n", "go.sum": "x", "main.go": "package main\n"},
			"go build -trimpath -o app .", "[]", "{{ARTIFACT}}", ""},
		{"go without go.sum", online, map[string]string{"go.mod": "module svc\n\nrequire (\n\tgithub.com/x/y v1.0.0\n)\n", "main.go": "package main\n"},
			"go build -trimpath -o app .", "[NO_LOCK_FILE go.mod]", "{{ARTIFACT}}", ""},
		{"go where nothing can be downloaded", offline, map[string]string{"go.mod": "module svc\n\nrequire github.com/x/y v1.0.0\n", "go.sum": "x", "main.go": "package main\n"},
			"go build -trimpath -o app .", "[DEPENDENCIES_OFFLINE go.mod]", "{{ARTIFACT}}", ""},
		{"go vendored", offline, map[string]string{"go.mod": "module svc\n\nrequire github.com/x/y v1.0.0\n", "go.sum": "x", "vendor/modules.txt": "x", "main.go": "package main\n"},
			"go build -trimpath -o app .", "[]", "{{ARTIFACT}}", ""},
		{"go that needs nothing", offline, map[string]string{"go.mod": "module svc\n", "main.go": "package main\n"},
			"go build -trimpath -o app .", "[]", "{{ARTIFACT}}", ""},
		// Java: Maven, and Gradle with its wrapper where the platform runs it.
		{"maven", online, map[string]string{"pom.xml": "<project><artifactId>svc</artifactId><version>1</version></project>"},
			"mvn -B -DskipTests package", "[]", "java -jar {{ARTIFACT}}", ""},
		{"maven where nothing can be downloaded", offline, map[string]string{"pom.xml": "<project><artifactId>svc</artifactId><version>1</version></project>"},
			"mvn -B -DskipTests package", "[DEPENDENCIES_OFFLINE pom.xml]", "java -jar {{ARTIFACT}}", ""},
		{"gradle wrapper of Spring Boot", online, map[string]string{"build.gradle": "plugins { id 'org.springframework.boot' version '3.4.3' }\njava { toolchain { languageVersion = JavaLanguageVersion.of(21) } }\n", "gradlew!": "#!/bin/sh\n", "settings.gradle": "rootProject.name = 'orders'\n"},
			"./gradlew --no-daemon --console=plain bootJar", "[GRADLE_UNSUPPORTED build.gradle]", "java -jar {{ARTIFACT}}", ""},
		{"gradle without a wrapper", online, map[string]string{"build.gradle.kts": "plugins { java }\n"},
			"gradle --no-daemon --console=plain -x test assemble", "[GRADLE_UNSUPPORTED build.gradle.kts]", "java -jar {{ARTIFACT}}", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, steps, notes := drafted(t, c.view, c.files)
			python := ""
			for _, e := range m.Env {
				if e.Name == "PYTHONPATH" {
					python = e.Value
				}
			}
			if steps != c.steps || fmt.Sprint(notes) != c.notes || strings.Join(m.Start, " ") != c.start || python != c.python {
				t.Fatalf("steps %q\nnotes %v\nstart %q, PYTHONPATH %q", steps, notes, strings.Join(m.Start, " "), python)
			}
		})
	}
}

// Gradle is drafted as the platform would run it, and what keeps it from
// running is said.
func TestGradleDrafts(t *testing.T) {
	view := registry(true)
	for i := range view.Profiles {
		if view.Profiles[i].Profile == "java-web" {
			view.Profiles[i].BuildCommands = []string{"mvn", "./gradlew"}
		}
	}
	boot := map[string]string{"build.gradle": "plugins { id 'org.springframework.boot' version '3.4.3' }\nsourceCompatibility = '21'\n", "gradlew!": "#!/bin/sh\n", "settings.gradle": "rootProject.name = 'orders'\n"}
	m, steps, notes := drafted(t, view, boot)
	if steps != "./gradlew --no-daemon --console=plain bootJar" || len(notes) != 0 || m.Version != "21" || m.Name != "orders" || m.Artifact.Entry != "build/libs/*.jar" ||
		len(m.Test) != 1 || strings.Join(m.Test[0].Argv, " ") != "./gradlew --no-daemon --console=plain test" || m.Test[0].Report != "build/test-results/test/*.xml" {
		t.Fatalf("%+v %q %v", m, steps, notes)
	}
	// A wrapper that cannot be run as it came.
	delete(boot, "gradlew!")
	boot["gradlew"] = "#!/bin/sh\n"
	if _, _, notes = drafted(t, view, boot); fmt.Sprint(notes) != "[WRAPPER_NOT_EXECUTABLE gradlew]" {
		t.Fatal(notes)
	}
	// Another build does not say which jar runs.
	if _, steps, notes = drafted(t, view, map[string]string{"build.gradle": "plugins { id 'application' }\n", "gradlew!": "#!/bin/sh\n"}); steps != "./gradlew --no-daemon --console=plain -x test assemble" || fmt.Sprint(notes) != "[ENTRY_UNCLEAR build.gradle]" {
		t.Fatalf("%q %v", steps, notes)
	}
}

func TestPyprojectDependencies(t *testing.T) {
	for _, c := range []struct {
		text   string
		needs  []string
		listed bool
	}{
		{"[project]\ndependencies = [\"a==1\", 'b>=2']\n", []string{"a==1", "b>=2"}, true},
		{"[project]\nname = \"x\"\n", nil, true},
		{"[project]\ndependencies = [ # what it needs\n  \"a==1\", # one\n  \"b\\\"c\",\n]  # done\n", []string{"a==1", "b\"c"}, true},
		{"[project]\ndependencies = [\"a\" \"b\"]\n", []string{"a", "b"}, true},
		{"[tool.poetry.dependencies]\na = \"1\"\n", nil, false},
		{"[project]\ndependencies = [\"a\\u0041\"]\n", nil, false},
		{"[project]\ndependencies = [\"a\"\n", nil, false},
		{"[project]\ndependencies = [\"a\"] trailing\n", nil, false},
		{"[project]\ndependencies = [{name = \"a\"}]\n", nil, false},
		{"[project]\ndependencies = [\"\"]\n", nil, false},
		{"[project]\ndynamic = ['dependencies']\n", nil, false},
		{"[project.optional-dependencies]\ndependencies = [\"a\"]\n", nil, false},
		{"[[project]]\ndependencies = [\"a\"]\n", nil, false},
		{"[project]\n\"dependencies\" = [\"a\"]\n[tool.x]\ndependencies = [\"b\"]\n", []string{"a"}, true},
	} {
		needs, listed := projectDependencies([]byte(c.text))
		if !slices.Equal(needs, c.needs) || listed != c.listed {
			t.Errorf("%q: %q %v", c.text, needs, listed)
		}
	}
}

// A manifest that builds nothing, beside a list of what the service needs.
func TestAManifestThatInstallsNothingOfWhatIsListed(t *testing.T) {
	f := newFixture(t)
	python := `{"schema":1,"profile":"python-web","version":"3.11","start":["python3","app.py"],"health":"/"}`
	node := `{"schema":1,"profile":"node-web","version":"24","start":["node","app.js"],"health":"/"}`
	for _, c := range []struct {
		files map[string]string
		want  string
	}{
		{map[string]string{ManifestFile: python, "app.py": "x", "requirements.txt": "flask\n"}, "requirements.txt"},
		{map[string]string{ManifestFile: python, "app.py": "x", "pyproject.toml": "[project]\ndependencies = [\"flask\"]\n"}, "pyproject.toml"},
		{map[string]string{ManifestFile: python, "app.py": "x", "pyproject.toml": "[project]\ndependencies = []\n"}, ""},
		{map[string]string{ManifestFile: python, "app.py": "x", "requirements.txt": "# nothing\n"}, ""},
		{map[string]string{ManifestFile: node, "app.js": "x", "package.json": `{"dependencies":{"express":"4"}}`}, "package.json"},
		{map[string]string{ManifestFile: node, "app.js": "x", "package.json": `{"name":"x"}`}, ""},
	} {
		imp := f.check(alice, zipped(t, c.files))
		got := ""
		for _, w := range imp.Warnings {
			if w.Code == "DEPENDENCIES_NOT_INSTALLED" {
				got = w.File
			}
		}
		if got != c.want {
			t.Errorf("%v: %q, want %q", slices.Sorted(maps.Keys(c.files)), got, c.want)
		}
	}
}
