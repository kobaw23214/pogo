package webdeps

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	api "github.com/yosukeno/pogo/webdeps"
)

var linuxAMD64 = api.Target{OS: "linux", Arch: "amd64"}

func paths(things []fillThing) []string {
	var out []string
	for _, t := range things {
		out = append(out, t.id())
	}
	return out
}

func TestFillKnowsItsFiles(t *testing.T) {
	for name, want := range map[string]string{
		"pogo-web-deps-missing-1.tsv": api.FormMissing, "package-lock.json": api.FormPackageLock, "npm-shrinkwrap.json": api.FormPackageLock,
		"go.sum": api.FormGoSum, "pom.xml": api.FormPOM, "requirements.txt": api.FormRequirements, "requirements-dev.txt": api.FormRequirements,
		"README.md": api.FormUnknown, "go.mod": api.FormUnknown,
	} {
		content := map[string]string{api.FormMissing: "# pogo-web-deps missing list: x\n", api.FormPOM: "<project><artifactId>a</artifactId></project>"}[want]
		if got := fillForm("some/dir/"+name, content); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	// By what is in it, whatever it is called.
	if got := fillForm("lock (1).json", `{"name":"x","lockfileVersion":3,"packages":{}}`); got != api.FormPackageLock {
		t.Errorf("a lock file of another name: %s", got)
	}
	if got := fillForm("list.txt", "# pogo-web-deps missing list: what builds did not get lately\n"); got != api.FormMissing {
		t.Errorf("a list of misses of another name: %s", got)
	}
}

func TestFillReadsAListOfMisses(t *testing.T) {
	list := "# pogo-web-deps missing list: what builds did not get lately\n# kind\tpath\n" +
		"maven\t/maven/org/x/a/1.0/a-1.0.jar\tnot-configured\t3\t2026-11-27T00:00:00Z\n" +
		"maven\t/maven/org/x/p/2/p-2.pom\tnot-configured\t1\tx\n" +
		"npm\t/npm/@s%2fb/-/b-1.0.0.tgz\tnot-configured\t1\tx\n" +
		"npm\t/npm/left-pad\tnot-configured\t1\tx\n" +
		"go\t/go/example.com/m/@v/v1.0.0.zip\tnot-configured\t1\tx\n" +
		"go\t/go/example.com/m/@v/list\tnot-configured\t1\tx\n" +
		"pypi\t/pypi/files/Six/six-1.0.tar.gz\tnot-configured\t1\tx\n" +
		"pypi\t/pypi/simple/requests/\tnot-configured\t1\tx\n" +
		"pypi\tFlask==9.9.9\tno-match\n" +
		"pypi\tflask>=9\tno-match\n" +
		"rust\t/rust/x\tnot-configured\t1\tx\n"
	things, roots, sources := readFillFiles([]api.FillFile{{Name: "missing.tsv", Content: list}}, linuxAMD64)
	want := []string{
		"maven/org/x/a/1.0/a-1.0.jar", "maven/org/x/a/1.0/a-1.0.pom", "maven/org/x/p/2/p-2.pom",
		"npm/@s/b", "npm/@s/b/-/b-1.0.0.tgz", "go/example.com/m/@v/v1.0.0.zip", "pypi/simple/six/", "pypi/files/six/six-1.0.tar.gz",
		"pypi/simple/flask/",
	}
	if got := paths(things); !slices.Equal(got, want) || len(roots) != 0 {
		t.Errorf("%q", got)
	}
	if things[1].next != nextPOM || things[2].next != nextPOM || things[0].next != nextNothing {
		t.Error("the projects of a list are not followed")
	}
	s := sources[0]
	if pick := things[len(things)-1].pick; things[len(things)-1].next != nextPyPI || pick == nil || pick.project != "flask" || pick.version != "9.9.9" {
		t.Errorf("a requirement: %+v", things[len(things)-1])
	}
	if s.Form != api.FormMissing || s.Things != 9 || s.SkippedCount != 5 {
		t.Fatalf("%+v", s)
	}
	why := map[string]string{}
	for _, skip := range s.Skipped {
		why[skip.What] = skip.Why
	}
	if why["left-pad"] != api.SkipNoVersion || why["requests"] != api.SkipNoVersion || why["example.com/m/@v/list"] != api.SkipNoVersion {
		t.Errorf("%+v", s.Skipped)
	}
	if s.Target != nil {
		t.Errorf("a list that says nothing of its machine: %+v", s.Target)
	}
	by := map[string]int{}
	for _, c := range s.SkippedBy {
		by[c.Why] = c.Count
	}
	if len(s.SkippedBy) != 2 || by[api.SkipNoVersion] != 3 || by[api.SkipUnread] != 2 {
		t.Errorf("%+v", s.SkippedBy)
	}
}

// A list says what machine it was made on, which a fill for it is for.
func TestFillReadsTheMachineOfAList(t *testing.T) {
	head := "# pogo-web-deps missing list: what builds did not get lately\n# created 2026-11-27T09:15:00Z, 1 lines\n"
	line := "maven\t/maven/org/x/a/1.0/a-1.0.jar\tnot-configured\t3\t2026-11-27T00:00:00Z\n"
	for _, c := range []struct {
		head string
		want *api.Target
	}{
		{"# platform: linux/amd64\n# python: 3.11\n", &api.Target{OS: "linux", Arch: "amd64", Python: "3.11"}},
		{"# platform: linux/arm64\n# python: 3.12.4\n", &api.Target{OS: "linux", Arch: "arm64", Python: "3.12"}},
		// Of several Pythons, files of every version.
		{"# platform: linux/amd64\n# python: 3.11 3.12\n", &api.Target{OS: "linux", Arch: "amd64"}},
		{"# platform: linux/amd64\n", &api.Target{OS: "linux", Arch: "amd64"}},
		{"# python: 3.11\n", nil},
		{"# platform: windows/amd64\n# python: 3.11\n", nil},
		{"# platform: linux/riscv64\n", nil},
	} {
		_, _, sources := readFillFiles([]api.FillFile{{Name: "missing.tsv", Content: head + c.head + "# kind\tpath\n" + line}}, linuxAMD64)
		got := sources[0].Target
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%q: %+v", c.head, got)
		}
		if sources[0].Things != 2 {
			t.Errorf("%q: %+v", c.head, sources[0])
		}
	}
}

func TestFillReadsNPMsLockFiles(t *testing.T) {
	v3 := `{"name":"app","lockfileVersion":3,"packages":{
		"":{"name":"app","version":"1.0.0"},
		"node_modules/a":{"version":"1.0.0","resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz","integrity":"sha512-x"},
		"node_modules/a/node_modules/a":{"version":"0.9.0","resolved":"https://registry.npmjs.org/a/-/a-0.9.0.tgz"},
		"node_modules/@esbuild/linux-x64":{"version":"0.21.5","resolved":"https://registry.npmjs.org/@esbuild/linux-x64/-/linux-x64-0.21.5.tgz","optional":true,"os":["linux"],"cpu":["x64"]},
		"node_modules/@esbuild/darwin-arm64":{"version":"0.21.5","resolved":"https://registry.npmjs.org/@esbuild/darwin-arm64/-/darwin-arm64-0.21.5.tgz","optional":true,"os":["darwin"],"cpu":["arm64"]},
		"node_modules/@swc/core-linux-x64-musl":{"version":"1.4.0","resolved":"https://registry.npmjs.org/@swc/core-linux-x64-musl/-/core-linux-x64-musl-1.4.0.tgz","os":["linux"],"cpu":["x64"],"libc":["musl"]},
		"node_modules/local":{"resolved":"packages/local","link":true},
		"node_modules/gitdep":{"version":"1.0.0","resolved":"git+ssh://git@github.com/x/gitdep.git#abc"},
		"node_modules/bundled":{"version":"1.0.0","inBundle":true},
		"node_modules/alias":{"name":"real","version":"2.0.0","resolved":"https://registry.npmjs.org/real/-/real-2.0.0.tgz"},
		"packages/local":{"name":"local","version":"0.0.1"}
	}}`
	things, _, sources := readFillFiles([]api.FillFile{{Name: "package-lock.json", Content: v3}}, linuxAMD64)
	want := []string{"npm/@esbuild/linux-x64", "npm/@esbuild/linux-x64/-/linux-x64-0.21.5.tgz", "npm/a", "npm/a/-/a-1.0.0.tgz", "npm/a/-/a-0.9.0.tgz", "npm/real", "npm/real/-/real-2.0.0.tgz"}
	if got := paths(things); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if s := sources[0]; s.Kind != api.NPM || s.Things != 7 || s.SkippedCount != 3 {
		t.Errorf("%+v", s)
	}
	// What is for another platform is counted last.
	if got := fmt.Sprint(sources[0].SkippedBy); got != "[{not-registry 1} {platform 2}]" {
		t.Errorf("%s", got)
	}
	arm, _, _ := readFillFiles([]api.FillFile{{Name: "package-lock.json", Content: v3}}, api.Target{OS: "linux", Arch: "arm64"})
	if got := strings.Join(paths(arm), " "); strings.Contains(got, "linux-x64") {
		t.Errorf("for arm64: %s", got)
	}
	v1 := `{"name":"app","lockfileVersion":1,"dependencies":{
		"a":{"version":"1.0.0","resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz","dependencies":{"b":{"version":"2.0.0","resolved":"https://registry.npmjs.org/b/-/b-2.0.0.tgz"}}},
		"c":{"version":"npm:@s/d@3.0.0","resolved":"https://registry.npmjs.org/@s/d/-/d-3.0.0.tgz"}}}`
	old, _, _ := readFillFiles([]api.FillFile{{Name: "package-lock.json", Content: v1}}, linuxAMD64)
	if got := strings.Join(paths(old), " "); got != "npm/a npm/a/-/a-1.0.0.tgz npm/b npm/b/-/b-2.0.0.tgz npm/@s/d npm/@s/d/-/d-3.0.0.tgz" {
		t.Errorf("version 1: %s", got)
	}
}

func TestFillReadsGoSum(t *testing.T) {
	sum := "github.com/BurntSushi/toml v1.3.2 h1:o7IhLm0Msx3BaB+n3Ag7L8EVlByGnpq14C4YWiu/gL8=\n" +
		"github.com/BurntSushi/toml v1.3.2/go.mod h1:CxXYINrC8qIiEnFrOxCa7Jy5BFHlXnUU2pbicEuybxQ=\n" +
		"golang.org/x/text v0.3.0/go.mod h1:NqM8EUOU14njkJ3fqMW+pc6Ldnwhi/IjpwHt7yyuwOQ=\n" +
		"broken line\n"
	things, _, sources := readFillFiles([]api.FillFile{{Name: "go.sum", Content: sum}}, linuxAMD64)
	want := []string{"go/github.com/!burnt!sushi/toml/@v/v1.3.2.mod", "go/github.com/!burnt!sushi/toml/@v/v1.3.2.info", "go/github.com/!burnt!sushi/toml/@v/v1.3.2.zip", "go/golang.org/x/text/@v/v0.3.0.mod"}
	if got := paths(things); !slices.Equal(got, want) || sources[0].SkippedCount != 1 {
		t.Errorf("%q %+v", got, sources[0])
	}
}

func TestFillReadsRequirements(t *testing.T) {
	requirements := "# pip-compile\n" +
		"Django==4.2.7 \\\n    --hash=sha256:" + strings.Repeat("a", 64) + " \\\n    --hash=sha256:" + strings.Repeat("B", 64) + "\n" +
		"    # via -r requirements.in\n" +
		"six==1.16.0 ; python_version >= \"3\"  # a comment\n" +
		"requests>=2.0\n" +
		"-e .\n" +
		"--index-url https://example.com/simple\n" +
		"typing_extensions[test]===4.9.0\n"
	things, _, sources := readFillFiles([]api.FillFile{{Name: "requirements.txt", Content: requirements}}, linuxAMD64)
	if got := strings.Join(paths(things), " "); got != "pypi/simple/django/ pypi/simple/six/ pypi/simple/typing-extensions/" {
		t.Fatalf("%s", got)
	}
	if pick := things[0].pick; pick.version != "4.2.7" || !slices.Equal(pick.hashes, []string{strings.Repeat("a", 64), strings.Repeat("b", 64)}) {
		t.Errorf("%+v", pick)
	}
	if things[1].pick.version != "1.16.0" || things[1].pick.hashes != nil {
		t.Errorf("%+v", things[1].pick)
	}
	if s := sources[0]; s.SkippedCount != 1 || s.Skipped[0] != (api.FillSkip{What: "requests>=2.0", Why: api.SkipNoVersion}) {
		t.Errorf("%+v", s)
	}
}

func TestFillChoosesWheelsForTheTarget(t *testing.T) {
	names := []string{
		"six-1.0-py3-none-any.whl", "six-1.0.tar.gz", "six-1.0-cp311-cp311-macosx_11_0_arm64.whl",
		"six-1.0-cp311-cp311-manylinux_2_17_x86_64.manylinux2014_x86_64.whl", "six-1.0-cp311-cp311-manylinux_2_17_aarch64.whl",
		"six-1.0-cp311-cp311-musllinux_1_1_x86_64.whl", "six-1.0-cp312-cp312-manylinux_2_17_x86_64.whl", "six-1.0-cp38-abi3-manylinux_2_17_x86_64.whl",
		"six-1.0-cp311-cp311-win_amd64.whl",
	}
	for target, want := range map[api.Target][]string{
		{OS: "linux", Arch: "amd64"}:                 {names[0], names[1], names[3], names[6], names[7]},
		{OS: "linux", Arch: "amd64", Python: "3.11"}: {names[0], names[1], names[3], names[7]},
		{OS: "linux", Arch: "arm64", Python: "3.11"}: {names[0], names[1], names[4]},
	} {
		var got []string
		for _, name := range names {
			if pypiForTarget(name, target) {
				got = append(got, name)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%+v: %q", target, got)
		}
	}
	for name, want := range map[string]string{"python_dateutil-2.9.0.post0-py2.py3-none-any.whl": "2.9.0.post0", "python-dateutil-2.9.0.post0.tar.gz": "2.9.0.post0", "x-1.0.zip": "1.0"} {
		if got, ok := pypiFileVersion(name); !ok || got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
	if !pep440Same("1.0", "1.0.0") || !pep440Same("V2.0", "2") || pep440Same("1.0.1", "1.0") {
		t.Error("versions")
	}
}

// A wheel stands in for the source archive of its version where pip in the
// build image of the target is sure to take it.
func TestFillIsSureOfTheWheelsThatPipTakes(t *testing.T) {
	py311 := api.Target{OS: "linux", Arch: "amd64", Python: "3.11"}
	arm311 := api.Target{OS: "linux", Arch: "arm64", Python: "3.11"}
	for _, c := range []struct {
		name   string
		target api.Target
		sure   bool
	}{
		{"six-1.0-py3-none-any.whl", linuxAMD64, true},
		{"python_dateutil-2.9.0.post0-py2.py3-none-any.whl", linuxAMD64, true},
		{"six-1.0-py3-none-any.whl", py311, true},
		{"x-1.0-cp311-cp311-manylinux_2_17_x86_64.manylinux2014_x86_64.whl", py311, true},
		{"x-1.0-cp38-abi3-manylinux_2_28_aarch64.whl", arm311, true},
		{"x-1.0-cp311-cp311-manylinux1_x86_64.whl", py311, true},
		{"x-1.0-cp311-cp311-manylinux_2_36_x86_64.whl", py311, true},
		{"x-1.0-cp311-cp311-linux_x86_64.whl", py311, true},
		// Which Python builds have is not known.
		{"x-1.0-cp311-cp311-manylinux_2_17_x86_64.whl", linuxAMD64, false},
		{"x-1.0-cp38-abi3-manylinux_2_17_x86_64.whl", linuxAMD64, false},
		// A newer glibc than the build images have.
		{"x-1.0-cp311-cp311-manylinux_2_39_x86_64.whl", py311, false},
		{"x-1.0-cp311-cp311-manylinux_3_0_x86_64.whl", py311, false},
		{"x-1.0-cp311-cp311-manylinux_2_17_aarch64.whl", py311, false},
		{"x-1.0-cp311-cp311-musllinux_1_2_x86_64.whl", py311, false},
		{"x-1.0-cp312-cp312-manylinux_2_17_x86_64.whl", py311, false},
		{"x-1.0.tar.gz", py311, false},
	} {
		if got := pypiWheelSure(c.name, c.target); got != c.sure {
			t.Errorf("%s for %+v: %v", c.name, c.target, got)
		}
	}
	for platform, want := range map[string][]int{"manylinux_2_28_x86_64": {2, 28}, "manylinux2014_x86_64": {2, 17}, "manylinux_2_28_aarch64": nil, "manylinux_x_28_x86_64": nil, "linux_x86_64": nil} {
		if got := manylinuxGlibc(platform, "x86_64"); !slices.Equal(got, want) {
			t.Errorf("%s: %v", platform, got)
		}
	}
}

// pip's --no-binary and --only-binary are of the whole file, each over what
// was before it, as pip takes them.
func TestFillReadsWhichWheelsPipIsKeptFrom(t *testing.T) {
	for requirements, want := range map[string][]bool{
		"six==1.0\nflask==3.0\n":                                                            {false, false},
		"six==1.0\n--no-binary=:all:\nflask==3.0\n":                                         {true, true},
		"--no-binary :all:\n--only-binary Six\nsix==1.0\nflask==3.0\n":                      {false, true},
		"--no-binary psycopg,Flask\nsix==1.0\nflask==3.0\n":                                 {false, true},
		"--no-binary :all:\n--no-binary :none:\nsix==1.0\nflask==3.0\n":                     {false, false},
		"--no-binary flask\n--only-binary :all:\nsix==1.0\nflask==3.0\n":                    {false, false},
		"--no-binary :all: --only-binary six --index-url https://x\nsix==1.0\nflask==3.0\n": {false, true},
		"--no-binary :all:,:none:,six\nsix==1.0\nflask==3.0\n":                              {true, false},
	} {
		things, _, _ := readFillFiles([]api.FillFile{{Name: "requirements.txt", Content: requirements}}, linuxAMD64)
		var got []bool
		for _, thing := range things {
			got = append(got, thing.pick.noBinary)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: %v", requirements, got)
		}
	}
}

func TestMavenProjectsInheritAndImport(t *testing.T) {
	parent, _ := parsePOM([]byte(`<project><groupId>org.acme</groupId><artifactId>parent</artifactId><version>1</version>
		<properties><b.version>2.0</b.version><lib>acme-lib</lib></properties>
		<dependencyManagement><dependencies><dependency><groupId>org.acme</groupId><artifactId>c</artifactId><version>1.5</version></dependency></dependencies></dependencyManagement>
		<dependencies><dependency><groupId>org.acme</groupId><artifactId>everywhere</artifactId><version>1</version></dependency></dependencies>
		<build><pluginManagement><plugins><plugin><artifactId>maven-compiler-plugin</artifactId><version>9.9</version></plugin></plugins></pluginManagement></build></project>`))
	parent.resolve(nil, nil)
	bom, _ := parsePOM([]byte(`<project><groupId>org.acme</groupId><artifactId>bom</artifactId><version>1</version>
		<dependencyManagement><dependencies><dependency><groupId>org.acme</groupId><artifactId>c</artifactId><version>3.0</version></dependency>
		<dependency><groupId>org.acme</groupId><artifactId>d</artifactId><version>4.0</version></dependency></dependencies></dependencyManagement></project>`))
	bom.resolve(nil, nil)
	m, err := parsePOM([]byte(`<?xml version="1.0" encoding="ISO-8859-1"?><project xmlns="http://maven.apache.org/POM/4.0.0">
		<parent><groupId>org.acme</groupId><artifactId>parent</artifactId><version>1</version></parent>
		<artifactId>app</artifactId>
		<dependencyManagement><dependencies><dependency><groupId>org.acme</groupId><artifactId>bom</artifactId><version>${project.parent.version}</version><type>pom</type><scope>import</scope></dependency></dependencies></dependencyManagement>
		<dependencies>
			<dependency><groupId>org.acme</groupId><artifactId>b</artifactId><version>${b.version}</version></dependency>
			<dependency><groupId>org.acme</groupId><artifactId>c</artifactId></dependency>
			<dependency><groupId>org.acme</groupId><artifactId>d</artifactId><scope>test</scope></dependency>
			<dependency><groupId>${project.groupId}</groupId><artifactId>${lib}</artifactId><version>${project.version}</version><classifier>tests</classifier><type>test-jar</type></dependency>
		</dependencies>
		<build><plugins><plugin><artifactId>maven-compiler-plugin</artifactId></plugin></plugins></build></project>`))
	if err != nil {
		t.Fatal(err)
	}
	var imported []string
	m.resolve(parent, func(d pomDependency) *pomModel {
		imported = append(imported, d.GroupID+":"+d.ArtifactID+":"+d.Version)
		return bom
	})
	if m.coordinates() != "org.acme:app:1" || fmt.Sprint(imported) != "[org.acme:bom:1]" {
		t.Errorf("%s %v", m.coordinates(), imported)
	}
	var deps []string
	for _, d := range m.deps {
		deps = append(deps, d.GroupID+":"+d.ArtifactID+":"+d.Version+":"+d.Scope)
	}
	// What the parent manages itself wins over the bom.
	if got := strings.Join(deps, " "); got != "org.acme:everywhere:1: org.acme:b:2.0: org.acme:c:1.5: org.acme:d:4.0:test org.acme:acme-lib:1:" {
		t.Errorf("%s", got)
	}
	if len(m.plugins) != 1 || m.plugins[0].GroupID != "org.apache.maven.plugins" || m.plugins[0].Version != "9.9" {
		t.Errorf("%+v", m.plugins)
	}
	pom, file := mavenFiles("org.acme", "acme-lib", "1", "test-jar", "")
	if pom != "org/acme/acme-lib/1/acme-lib-1.pom" || file != "org/acme/acme-lib/1/acme-lib-1-tests.jar" {
		t.Errorf("%s %s", pom, file)
	}
	if g, a, v, ok := mavenCoordinates("org/acme/acme-lib/1/acme-lib-1.pom"); !ok || g != "org.acme" || a != "acme-lib" || v != "1" {
		t.Errorf("%s %s %s", g, a, v)
	}
	for version, usable := range map[string]bool{"1.0": true, "${x}": false, "[1.0,2.0)": false, "1.0-SNAPSHOT": false, "": false, "2.0.0.RELEASE": true} {
		if mavenVersionUsable(version) != usable {
			t.Errorf("%q", version)
		}
	}
}

// A file says how much it names, whatever the other files name; each thing is
// got once.
func TestFillCountsEachFileOnItsOwn(t *testing.T) {
	list := "# pogo-web-deps missing list\ngo\t/go/example.com/m/@v/v1.0.0.zip\tnot-configured\t1\tx\n"
	sum := "example.com/m v1.0.0 h1:x=\n"
	things, _, sources := readFillFiles([]api.FillFile{{Name: "list.tsv", Content: list}, {Name: "go.sum", Content: sum}}, linuxAMD64)
	if len(things) != 3 || sources[0].Things != 1 || sources[1].Things != 3 {
		t.Errorf("%q %+v", paths(things), sources)
	}
}
