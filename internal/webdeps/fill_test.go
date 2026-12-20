package webdeps

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

func (g *rig) fill(files ...api.FillFile) api.Fill {
	g.t.Helper()
	return g.fillFor(linuxAMD64, files...)
}

func (g *rig) fillFor(target api.Target, files ...api.FillFile) api.Fill {
	g.t.Helper()
	var started api.Fill
	if err := g.call(http.MethodPost, "/v1/fill", api.FillRequest{Files: files, Target: target}, &started); err != nil {
		g.t.Fatalf("%+v", err)
	}
	var done api.Fill
	eventually(g.t, "the fill ends", func() bool {
		done = api.Fill{} // what an answer leaves out is not what the last one said
		if err := g.call(http.MethodGet, "/v1/fill", nil, &done); err != nil {
			g.t.Fatalf("%+v", err)
		}
		return done.State != api.FillRunning
	})
	return done
}

func (g *rig) exportedFill() []string {
	g.t.Helper()
	plan, err := g.p.cache.planNames(context.Background(), g.p.fill.exportNames())
	if err != nil {
		g.t.Fatal(err)
	}
	var keys []string
	for _, name := range plan.names {
		e, _, err := g.p.cache.readEntry(name)
		if err != nil {
			g.t.Fatal(err)
		}
		keys = append(keys, e.Key)
	}
	slices.Sort(keys)
	return keys
}

func pomOf(group, artifact, version, body string) string {
	return fmt.Sprintf(`<project><groupId>%s</groupId><artifactId>%s</artifactId><version>%s</version>%s</project>`, group, artifact, version, body)
}

func dependencyXML(group, artifact, version, more string) string {
	return fmt.Sprintf(`<dependency><groupId>%s</groupId><artifactId>%s</artifactId><version>%s</version>%s</dependency>`, group, artifact, version, more)
}

// A Maven project is followed as a build of it goes: its parent and the bom
// that it imports, what it depends on and what that depends on (but not its
// tests, nor what is optional), its plugins and theirs, and the plugins that
// Maven takes for its packaging.
func TestFillFollowsAMavenProject(t *testing.T) {
	g := newRig(t)
	files := map[string]any{}
	put := func(group, artifact, version, body string, jar bool) {
		dir := "/maven/" + strings.ReplaceAll(group, ".", "/") + "/" + artifact + "/" + version + "/" + artifact + "-" + version
		files[dir+".pom"] = pomOf(group, artifact, version, body)
		if jar {
			files[dir+".jar"] = "jar of " + artifact
		}
	}
	put("org.acme", "parent", "1", `<packaging>pom</packaging><properties><b.version>2.0</b.version></properties>
		<dependencyManagement><dependencies>`+dependencyXML("org.acme", "bom", "1", "<type>pom</type><scope>import</scope>")+`</dependencies></dependencyManagement>
		<build><pluginManagement><plugins><plugin><artifactId>maven-compiler-plugin</artifactId><version>9.9</version></plugin></plugins></pluginManagement></build>`, false)
	put("org.acme", "bom", "1", `<packaging>pom</packaging><dependencyManagement><dependencies>`+dependencyXML("org.acme", "c", "3.0", "")+dependencyXML("org.acme", "never", "1.0", "")+`</dependencies></dependencyManagement>`, false)
	put("org.acme", "b", "2.0", `<dependencies>`+dependencyXML("org.acme", "d", "1.0", "")+dependencyXML("org.acme", "e", "1.0", "<scope>test</scope>")+
		dependencyXML("org.acme", "f", "1.0", "<optional>true</optional>")+dependencyXML("org.acme", "c", "2.0", "")+`</dependencies>`, true)
	put("org.acme", "c", "3.0", "", true)
	put("org.acme", "d", "1.0", "", true)
	put("org.acme", "t", "1.0", "", true)
	put("org.acme", "tool-plugin", "1.0", `<packaging>maven-plugin</packaging><dependencies>`+dependencyXML("org.acme", "g", "1.0", "")+`</dependencies>`, true)
	put("org.acme", "g", "1.0", "", true)
	for _, plugin := range []string{"maven-resources-plugin:3.4.0", "maven-compiler-plugin:9.9", "maven-surefire-plugin:3.5.4", "maven-jar-plugin:3.5.0"} {
		name, version, _ := strings.Cut(plugin, ":")
		put("org.apache.maven.plugins", name, version, "<packaging>maven-plugin</packaging>", true)
	}
	r := newRepo(t, files)
	g.set(api.Maven, r.inside("/maven"))
	project := `<project><parent><groupId>org.acme</groupId><artifactId>parent</artifactId><version>1</version></parent><artifactId>app</artifactId>
		<dependencies>` + dependencyXML("org.acme", "b", "${b.version}", "") + dependencyXML("org.acme", "t", "1.0", "<scope>test</scope>") +
		`<dependency><groupId>org.acme</groupId><artifactId>c</artifactId></dependency></dependencies>
		<build><plugins><plugin><groupId>org.acme</groupId><artifactId>tool-plugin</artifactId><version>1.0</version></plugin></plugins></build></project>`

	var plan api.FillPlan
	if err := g.call(http.MethodPost, "/v1/fill/plan", api.FillRequest{Files: []api.FillFile{{Name: "pom.xml", Content: project}}, Target: linuxAMD64}, &plan); err != nil {
		t.Fatalf("%+v", err)
	}
	if len(plan.Sources) != 1 || plan.Sources[0].Form != api.FormPOM || plan.Sources[0].About != "org.acme:app:1" || len(plan.Unreachable) != 0 || fmt.Sprint(plan.Things) != "[{maven 0}]" {
		t.Fatalf("%+v", plan)
	}
	done := g.fill(api.FillFile{Name: "pom.xml", Content: project})
	if done.State != api.FillDone || done.Failed != 0 || done.Fetched != 22 || done.Present != 0 || done.Found != 22 || done.Done != 22 || done.Entries != 22 || len(done.Current) != 0 {
		t.Fatalf("%+v", done)
	}
	if fmt.Sprint(done.Kinds) != "[{maven 22}]" {
		t.Errorf("%+v", done.Kinds)
	}
	asked := strings.Join(r.asked(), " ")
	for _, never := range []string{"/c/2.0/", "/e/", "/f/", "/never/"} {
		if strings.Contains(asked, never) {
			t.Errorf("asked for %s: %s", never, asked)
		}
	}
	got := g.exportedFill()
	for _, want := range []string{"maven/org/acme/parent/1/parent-1.pom", "maven/org/acme/bom/1/bom-1.pom", "maven/org/acme/c/3.0/c-3.0.jar", "maven/org/acme/t/1.0/t-1.0.jar", "maven/org/acme/g/1.0/g-1.0.jar", "maven/org/apache/maven/plugins/maven-compiler-plugin/9.9/maven-compiler-plugin-9.9.jar"} {
		if !slices.Contains(got, want) {
			t.Errorf("the export has no %s: %q", want, got)
		}
	}
	// Again, it is all there; and none of it is a problem of builds.
	again := g.fill(api.FillFile{Name: "pom.xml", Content: project})
	if again.Fetched != 0 || again.Present != 22 || again.Bytes != 0 {
		t.Errorf("%+v", again)
	}
	if problems := g.problemList(); len(problems) != 0 {
		t.Errorf("%+v", problems)
	}
	// What cannot be known here is said.
	broken := `<project><groupId>x</groupId><artifactId>y</artifactId><version>1</version><dependencies>` + dependencyXML("org.acme", "z", "${from.outside}", "") + dependencyXML("org.acme", "s", "1.0-SNAPSHOT", "") + `</dependencies><packaging>pom</packaging></project>`
	odd := g.fill(api.FillFile{Name: "pom.xml", Content: broken})
	if odd.Failed != 2 || odd.Failures[0].Code != "unresolved" || odd.Failures[0].Path != "org.acme:z:${from.outside}" {
		t.Errorf("%+v", odd)
	}
}

// What Maven takes beside a project's own: a plugin is resolved as a root, so
// that what it has as optional it takes (but not what that has as optional);
// tests on JUnit's platform bring surefire's launcher of their version; and
// each file comes with its checksum where the repository has one. One that it
// has not is no failure, and checksums are not counted.
func TestFillTakesWhatMavenTakesBesideTheProject(t *testing.T) {
	g := newRig(t)
	files := map[string]any{}
	put := func(group, artifact, version, body string, sums bool) {
		dir := "/maven/" + strings.ReplaceAll(group, ".", "/") + "/" + artifact + "/" + version + "/" + artifact + "-" + version
		files[dir+".pom"], files[dir+".jar"] = pomOf(group, artifact, version, body), "jar of "+artifact
		if sums {
			files[dir+".pom.sha1"], files[dir+".jar.sha1"] = "sum of the pom of "+artifact, "sum of "+artifact
		}
	}
	put("org.acme", "pack-plugin", "1.0", `<packaging>maven-plugin</packaging><dependencies>`+dependencyXML("org.acme", "shade", "1.0", "<optional>true</optional>")+`</dependencies>`, true)
	put("org.acme", "shade", "1.0", `<dependencies>`+dependencyXML("org.acme", "deep", "1.0", "<optional>true</optional>")+`</dependencies>`, true)
	put("org.acme", "deep", "1.0", "", true)
	put("org.junit.jupiter", "junit-jupiter", "5.14.4", `<dependencies>`+dependencyXML("org.junit.platform", "junit-platform-engine", "1.14.4", "")+`</dependencies>`, true)
	put("org.junit.platform", "junit-platform-engine", "1.14.4", "", true)
	put("org.junit.platform", "junit-platform-launcher", "1.14.4", `<dependencies>`+dependencyXML("org.junit.platform", "junit-platform-engine", "1.14.4", "")+`</dependencies>`, false)
	put("org.apache.maven.surefire", "surefire-junit-platform", "3.5.4", "", true)
	for _, plugin := range defaultPlugins["jar"] {
		put(plugin.GroupID, plugin.ArtifactID, plugin.Version, "<packaging>maven-plugin</packaging>", true)
	}
	r := newRepo(t, files)
	g.set(api.Maven, r.inside("/maven"))
	project := pomOf("org.acme", "app", "1", `<dependencies>`+dependencyXML("org.junit.jupiter", "junit-jupiter", "5.14.4", "<scope>test</scope>")+`</dependencies>
		<build><plugins><plugin><groupId>org.acme</groupId><artifactId>pack-plugin</artifactId><version>1.0</version></plugin></plugins></build>`)
	done := g.fill(api.FillFile{Name: "pom.xml", Content: project})
	// A pom and a jar each: junit-jupiter, its engine and the launcher; the
	// plugin and its shade; four plugins of the packaging; surefire's provider.
	if done.State != api.FillDone || done.Failed != 0 || done.Found != 20 || done.Done != 20 || done.Fetched != 20 || done.Entries != 38 {
		t.Fatalf("%+v", done)
	}
	if asked := strings.Join(r.asked(), " "); strings.Contains(asked, "/deep/") {
		t.Errorf("asked for what is optional below a plugin: %s", asked)
	}
	got := g.exportedFill()
	for _, want := range []string{"maven/org/acme/shade/1.0/shade-1.0.jar", "maven/org/acme/shade/1.0/shade-1.0.jar.sha1", "maven/org/acme/pack-plugin/1.0/pack-plugin-1.0.pom.sha1",
		"maven/org/junit/platform/junit-platform-launcher/1.14.4/junit-platform-launcher-1.14.4.jar", "maven/org/apache/maven/surefire/surefire-junit-platform/3.5.4/surefire-junit-platform-3.5.4.jar.sha1"} {
		if !slices.Contains(got, want) {
			t.Errorf("the export has no %s: %q", want, got)
		}
	}
	if slices.ContainsFunc(got, func(key string) bool { return strings.Contains(key, "launcher") && strings.HasSuffix(key, ".sha1") }) {
		t.Errorf("%q", got)
	}
	// Again: all of it is there, the checksums too.
	if again := g.fill(api.FillFile{Name: "pom.xml", Content: project}); again.Fetched != 0 || again.Present != 20 || again.Entries != 38 {
		t.Errorf("%+v", again)
	}
}

// npm's packages are got with their documents; PyPI's files are chosen for the
// target; Go's modules as go.sum names them; a list of misses as it says.
func TestFillGetsWhatLockFilesName(t *testing.T) {
	g := newRig(t)
	npm := newRepo(t, map[string]any{"/a/-/a-1.0.0.tgz": "a", "/@esbuild/linux-x64/-/linux-x64-0.21.5.tgz": "esbuild"})
	npm.put("/a", jsonType(npmDoc("a", map[string]string{"1.0.0": "a"}, func(v string) string { return npm.at("repo.test") + "/a/-/a-" + v + ".tgz" })))
	npm.put("/@esbuild%2flinux-x64", jsonType(npmDoc("@esbuild/linux-x64", map[string]string{"0.21.5": "esbuild"}, func(v string) string {
		return npm.at("repo.test") + "/@esbuild/linux-x64/-/linux-x64-" + v + ".tgz"
	})))
	g.set(api.NPM, npm.inside(""))
	goproxy := newRepo(t, map[string]any{
		"/github.com/!burnt!sushi/toml/@v/v1.3.2.mod": "module github.com/BurntSushi/toml\n", "/github.com/!burnt!sushi/toml/@v/v1.3.2.info": `{"Version":"v1.3.2"}`,
		"/github.com/!burnt!sushi/toml/@v/v1.3.2.zip": "PK", "/golang.org/x/text/@v/v0.3.0.mod": "module golang.org/x/text\n",
	})
	g.set(api.Go, goproxy.inside(""))
	wheels := []string{"six-1.0-py3-none-any.whl", "six-1.0.tar.gz", "six-1.0-cp311-cp311-macosx_11_0_arm64.whl", "six-1.0-cp311-cp311-manylinux_2_17_x86_64.whl", "six-1.1.tar.gz"}
	pypiFiles := map[string]any{}
	var listed []string
	for _, name := range wheels {
		pypiFiles["/files/"+name] = "content of " + name
		listed = append(listed, fmt.Sprintf(`{"filename":%q,"url":"%s/files/%s","hashes":{"sha256":%q}}`, name, "FILES", name, sha("content of "+name)))
	}
	pypi := newRepo(t, pypiFiles)
	page := strings.ReplaceAll(`{"meta":{"api-version":"1.1"},"name":"six","versions":["1.0","1.1"],"files":[`+strings.Join(listed, ",")+`]}`, "FILES", pypi.at("repo.test"))
	pypi.put("/simple/six/", typed(simpleJSON, page))
	g.set(api.PyPI, pypi.inside("/simple"))

	lock := `{"lockfileVersion":3,"packages":{"":{},"node_modules/a":{"version":"1.0.0","resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz"},
		"node_modules/@esbuild/linux-x64":{"version":"0.21.5","os":["linux"],"cpu":["x64"],"resolved":"https://registry.npmjs.org/@esbuild/linux-x64/-/linux-x64-0.21.5.tgz"},
		"node_modules/@esbuild/darwin-arm64":{"version":"0.21.5","os":["darwin"],"cpu":["arm64"]}}}`
	sum := "github.com/BurntSushi/toml v1.3.2 h1:x=\ngithub.com/BurntSushi/toml v1.3.2/go.mod h1:y=\ngolang.org/x/text v0.3.0/go.mod h1:z=\n"
	done := g.fill(api.FillFile{Name: "package-lock.json", Content: lock}, api.FillFile{Name: "go.sum", Content: sum}, api.FillFile{Name: "requirements.txt", Content: "six==1.0\n"})
	if done.State != api.FillDone || done.Failed != 0 || len(done.Sources) != 3 || done.Sources[0].SkippedCount != 1 {
		t.Fatalf("%+v", done)
	}
	got := strings.Join(g.exportedFill(), " ")
	want := "go/github.com/!burnt!sushi/toml/@v/v1.3.2.info go/github.com/!burnt!sushi/toml/@v/v1.3.2.mod go/github.com/!burnt!sushi/toml/@v/v1.3.2.zip go/golang.org/x/text/@v/v0.3.0.mod " +
		"npm/file/@esbuild/linux-x64/linux-x64-0.21.5.tgz npm/file/a/a-1.0.0.tgz npm/short/@esbuild/linux-x64 npm/short/a " +
		"pypi/file/six/six-1.0-cp311-cp311-manylinux_2_17_x86_64.whl pypi/file/six/six-1.0-py3-none-any.whl pypi/page/six"
	if got != want {
		t.Errorf("exported:\n%s\nwant\n%s", got, want)
	}

	// What builds of a proxy without a network missed, as the app lists it.
	list := "# pogo-web-deps missing list: what builds did not get lately\nnpm\t/npm/a/-/a-1.0.0.tgz\tnot-configured\t1\tx\npypi\t/pypi/files/six/six-1.1.tar.gz\tnot-configured\t1\tx\n"
	missed := g.fill(api.FillFile{Name: "missing.tsv", Content: list})
	if missed.Present != 3 || missed.Fetched != 1 || missed.Failed != 0 {
		t.Errorf("%+v", missed)
	}
	// What is not there is said, with why.
	notThere := g.fill(api.FillFile{Name: "requirements.txt", Content: "six==9.9\n"})
	if notThere.Failed != 1 || notThere.Failures[0].Code != "no-file" || notThere.Failures[0].Path != "six==9.9" {
		t.Errorf("%+v", notThere)
	}
}

// Of a version on PyPI, a source archive is got only where pip might build
// from it: no wheel is sure to be taken in the build image, the requirements
// keep pip from the project's wheels, or their hashes name it.
func TestFillGetsSourceArchivesOnlyWherePipMightBuild(t *testing.T) {
	g := newRig(t)
	projects := map[string][]string{
		"pure": {"pure-1.0-py3-none-any.whl", "pure-1.0.tar.gz"},
		"native": {"native-2.0-cp311-cp311-manylinux_2_17_x86_64.manylinux2014_x86_64.whl", "native-2.0-cp312-cp312-manylinux_2_17_x86_64.whl",
			"native-2.0-cp311-cp311-manylinux_2_17_aarch64.whl", "native-2.0.tar.gz", "native-2.1.tar.gz"},
		"newer":  {"newer-1.0-cp311-cp311-manylinux_2_39_x86_64.whl", "newer-1.0.tar.gz"},
		"source": {"source-1.0.tar.gz"},
		"hashed": {"hashed-1.0-py3-none-any.whl", "hashed-1.0.tar.gz"},
		"nobin":  {"nobin-1.0-py3-none-any.whl", "nobin-1.0.zip"},
		"yanked": {"yanked-1.0-py3-none-any.whl", "yanked-1.0.tar.gz"},
	}
	files := map[string]any{}
	for _, names := range projects {
		for _, name := range names {
			files["/files/"+name] = "content of " + name
		}
	}
	pypi := newRepo(t, files)
	for project, names := range projects {
		var listed []string
		for _, name := range names {
			yanked := name == "yanked-1.0-py3-none-any.whl"
			listed = append(listed, fmt.Sprintf(`{"filename":%q,"url":"%s/files/%s","hashes":{"sha256":%q},"yanked":%t}`, name, pypi.at("repo.test"), name, sha("content of "+name), yanked))
		}
		pypi.put("/simple/"+project+"/", typed(simpleJSON, `{"meta":{"api-version":"1.1"},"name":"`+project+`","files":[`+strings.Join(listed, ",")+`]}`))
	}
	g.set(api.PyPI, pypi.inside("/simple"))

	requirements := "--no-binary nobin\npure==1.0\nnative==2.0\nnewer==1.0\nsource==1.0\n" +
		"hashed==1.0 --hash=sha256:" + sha("content of hashed-1.0.tar.gz") + "\nnobin==1.0\nyanked==1.0\n"
	done := g.fillFor(api.Target{OS: "linux", Arch: "amd64", Python: "3.11"}, api.FillFile{Name: "requirements.txt", Content: requirements})
	if done.State != api.FillDone || done.Failed != 0 {
		t.Fatalf("%+v", done)
	}
	var got []string
	for _, key := range g.exportedFill() {
		if name, ok := strings.CutPrefix(key, "pypi/file/"); ok {
			got = append(got, name[strings.Index(name, "/")+1:])
		}
	}
	want := []string{
		"hashed-1.0.tar.gz",
		"native-2.0-cp311-cp311-manylinux_2_17_x86_64.manylinux2014_x86_64.whl",
		// pip in the build image takes no wheel that needs a newer glibc.
		"newer-1.0-cp311-cp311-manylinux_2_39_x86_64.whl", "newer-1.0.tar.gz",
		"nobin-1.0-py3-none-any.whl", "nobin-1.0.zip",
		"pure-1.0-py3-none-any.whl",
		"source-1.0.tar.gz",
		"yanked-1.0.tar.gz",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}

	// For no Python in particular, a wheel for one is not sure to be taken.
	again := g.fill(api.FillFile{Name: "requirements.txt", Content: "native==2.0\n"})
	if again.State != api.FillDone || again.Failed != 0 || again.Fetched != 2 {
		t.Fatalf("%+v", again)
	}
	if got := strings.Join(g.exportedFill(), " "); got != "pypi/file/native/native-2.0-cp311-cp311-manylinux_2_17_x86_64.manylinux2014_x86_64.whl "+
		"pypi/file/native/native-2.0-cp312-cp312-manylinux_2_17_x86_64.whl pypi/file/native/native-2.0.tar.gz pypi/page/native" {
		t.Errorf("%s", got)
	}
}

// halfway answers with half of what it has, then breaks off: the first time,
// or each time.
type halfway struct {
	mu     sync.Mutex
	tries  int
	always bool
	whole  string
}

func (h *halfway) serve(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.tries++
	first := h.tries == 1
	h.mu.Unlock()
	w.Header().Set("Content-Length", strconv.Itoa(len(h.whole)))
	if !first && !h.always {
		_, _ = io.WriteString(w, h.whole)
		return
	}
	_, _ = io.WriteString(w, h.whole[:len(h.whole)/2])
	w.(http.Flusher).Flush()
	panic(http.ErrAbortHandler)
}

func (h *halfway) asked() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tries
}

// What broke off on its way is asked for once more when the rest is done; what
// comes then is no failure, and what breaks off again is one. What a repository
// has not, or gives out other than its index says, is not asked for again.
func TestFillAsksOnceMoreForWhatBrokeOff(t *testing.T) {
	g := newRig(t)
	flaky := &halfway{whole: strings.Repeat("flaky ", 40<<10)}
	broken := &halfway{whole: strings.Repeat("broken ", 40<<10), always: true}
	maven := newRepo(t, map[string]any{
		"/maven/org/acme/flaky/1.0/flaky-1.0.pom": pomOf("org.acme", "flaky", "1.0", ""), "/maven/org/acme/flaky/1.0/flaky-1.0.jar": flaky.serve,
		"/maven/org/acme/broken/1.0/broken-1.0.pom": pomOf("org.acme", "broken", "1.0", ""), "/maven/org/acme/broken/1.0/broken-1.0.jar": broken.serve,
	})
	g.set(api.Maven, maven.inside("/maven"))
	// A wheel that is not what the page says it is.
	pypi := newRepo(t, map[string]any{"/files/wrong-1.0-py3-none-any.whl": "something else"})
	pypi.put("/simple/wrong/", typed(simpleJSON, fmt.Sprintf(`{"meta":{"api-version":"1.1"},"name":"wrong","files":[{"filename":"wrong-1.0-py3-none-any.whl","url":"%s/files/wrong-1.0-py3-none-any.whl","hashes":{"sha256":%q}}]}`,
		pypi.at("repo.test"), sha("the wheel"))))
	g.set(api.PyPI, pypi.inside("/simple"))

	list := "# pogo-web-deps missing list\n" +
		"maven\t/maven/org/acme/flaky/1.0/flaky-1.0.jar\tnot-configured\t1\tx\n" +
		"maven\t/maven/org/acme/broken/1.0/broken-1.0.jar\tnot-configured\t1\tx\n" +
		"maven\t/maven/org/acme/none/1.0/none-1.0.jar\tnot-configured\t1\tx\n"
	done := g.fill(api.FillFile{Name: "missing.tsv", Content: list}, api.FillFile{Name: "requirements.txt", Content: "wrong==1.0\n"})
	if done.State != api.FillDone || done.Retried != 2 || done.Done != done.Found {
		t.Fatalf("%+v", done)
	}
	if flaky.asked() != 2 || broken.asked() != 2 {
		t.Errorf("asked for the flaky one %d times, for the broken one %d times", flaky.asked(), broken.asked())
	}
	if log := g.log.String(); !strings.Contains(log, "fill: asking once more for 2 things") || !strings.Contains(log, "maven/org/acme/flaky/1.0/flaky-1.0.jar") {
		t.Errorf("the log: %s", log)
	}
	asked := maven.asked()
	for _, path := range []string{"/maven/org/acme/none/1.0/none-1.0.jar", "/maven/org/acme/none/1.0/none-1.0.pom"} {
		if n := countOf(asked, path); n != 1 {
			t.Errorf("asked %d times for %s", n, path)
		}
	}
	if n := countOf(pypi.asked(), "/files/wrong-1.0-py3-none-any.whl"); n != 1 {
		t.Errorf("asked %d times for the wrong wheel", n)
	}
	var failed []string
	for _, f := range done.Failures {
		failed = append(failed, f.Path)
	}
	slices.Sort(failed)
	if want := []string{"/maven/org/acme/broken/1.0/broken-1.0.jar", "/maven/org/acme/none/1.0/none-1.0.jar", "/maven/org/acme/none/1.0/none-1.0.pom", "/pypi/files/wrong/wrong-1.0-py3-none-any.whl"}; done.Failed != 4 || !slices.Equal(failed, want) {
		t.Errorf("%d: %q", done.Failed, failed)
	}
	if got := g.exportedFill(); !slices.Contains(got, "maven/org/acme/flaky/1.0/flaky-1.0.jar") || slices.Contains(got, "maven/org/acme/broken/1.0/broken-1.0.jar") {
		t.Errorf("%q", got)
	}
}

// A project whose parent broke off is read again once the parent has come, and
// followed as the parent has it then: what it seemed to lack is not said.
func TestFillFollowsAgainWhatAParentThatBrokeOffDecides(t *testing.T) {
	g := newRig(t)
	parent := &halfway{whole: pomOf("org.acme", "parent", "1", `<packaging>pom</packaging><dependencyManagement><dependencies>`+
		dependencyXML("org.acme", "lib", "2.0", "")+`</dependencies></dependencyManagement>`+strings.Repeat("<!-- of some length -->", 4<<10))}
	app := pomOf("org.acme", "app", "1.0", `<parent><groupId>org.acme</groupId><artifactId>parent</artifactId><version>1</version></parent>
		<dependencies><dependency><groupId>org.acme</groupId><artifactId>lib</artifactId></dependency></dependencies>`)
	r := newRepo(t, map[string]any{
		"/maven/org/acme/parent/1/parent-1.pom": parent.serve,
		"/maven/org/acme/app/1.0/app-1.0.pom":   app, "/maven/org/acme/app/1.0/app-1.0.jar": "app",
		"/maven/org/acme/lib/2.0/lib-2.0.pom": pomOf("org.acme", "lib", "2.0", ""), "/maven/org/acme/lib/2.0/lib-2.0.jar": "lib",
	})
	g.set(api.Maven, r.inside("/maven"))
	list := "# pogo-web-deps missing list\nmaven\t/maven/org/acme/app/1.0/app-1.0.jar\tnot-configured\t1\tx\n"
	done := g.fill(api.FillFile{Name: "missing.tsv", Content: list})
	if done.State != api.FillDone || done.Failed != 0 || done.Retried != 1 || parent.asked() != 2 {
		t.Fatalf("%+v, the parent asked for %d times", done, parent.asked())
	}
	if got := g.exportedFill(); !slices.Contains(got, "maven/org/acme/lib/2.0/lib-2.0.jar") || !slices.Contains(got, "maven/org/acme/parent/1/parent-1.pom") {
		t.Errorf("%q", got)
	}
}

// A checksum that broke off is asked for once more too.
func TestFillAsksOnceMoreForAChecksumThatBrokeOff(t *testing.T) {
	g := newRig(t)
	sum := &halfway{whole: strings.Repeat("0", 40)}
	r := newRepo(t, map[string]any{
		"/maven/org/acme/a/1.0/a-1.0.pom": pomOf("org.acme", "a", "1.0", ""), "/maven/org/acme/a/1.0/a-1.0.jar": "a",
		"/maven/org/acme/a/1.0/a-1.0.jar.sha1": sum.serve,
	})
	g.set(api.Maven, r.inside("/maven"))
	done := g.fill(api.FillFile{Name: "missing.tsv", Content: "# pogo-web-deps missing list\nmaven\t/maven/org/acme/a/1.0/a-1.0.jar\tnot-configured\t1\tx\n"})
	if done.State != api.FillDone || done.Failed != 0 || done.Retried != 0 || done.Done != 2 || sum.asked() != 2 {
		t.Fatalf("%+v, the checksum asked for %d times", done, sum.asked())
	}
	if got := g.exportedFill(); !slices.Contains(got, "maven/org/acme/a/1.0/a-1.0.jar.sha1") {
		t.Errorf("%q", got)
	}
	if n := countOf(r.asked(), "/maven/org/acme/a/1.0/a-1.0.pom"); n != 1 {
		t.Errorf("the pom asked for %d times", n)
	}
}

func countOf(list []string, one string) int {
	n := 0
	for _, x := range list {
		if x == one {
			n++
		}
	}
	return n
}

// One fill goes on at a time; it can be stopped, and nothing of what it asks
// for is a problem of builds.
func TestFillCanBeStopped(t *testing.T) {
	g := newRig(t)
	release := make(chan struct{})
	r := newRepo(t, map[string]any{"/maven/org/x/a/1.0/a-1.0.pom": pomOf("org.x", "a", "1.0", ""), "/maven/org/x/a/1.0/a-1.0.jar": func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	}})
	defer close(release)
	g.set(api.Maven, r.inside("/maven"))
	list := "# pogo-web-deps missing list\nmaven\t/maven/org/x/a/1.0/a-1.0.jar\tnot-configured\t1\tx\n"
	var started api.Fill
	if err := g.call(http.MethodPost, "/v1/fill", api.FillRequest{Files: []api.FillFile{{Name: "list.tsv", Content: list}}, Target: linuxAMD64}, &started); err != nil || started.State != api.FillRunning {
		t.Fatalf("%+v %+v", started, err)
	}
	var other api.Fill
	if err := g.call(http.MethodPost, "/v1/fill", api.FillRequest{Files: []api.FillFile{{Name: "list.tsv", Content: list}}, Target: linuxAMD64}, &other); err == nil || err.Code != api.CodeBusy {
		t.Errorf("another: %+v", err)
	}
	eventually(t, "the archive is asked for", func() bool { return slices.Contains(r.asked(), "/maven/org/x/a/1.0/a-1.0.jar") })
	var stopped api.Fill
	if err := g.call(http.MethodPost, "/v1/fill/stop", struct{}{}, &stopped); err != nil || stopped.State != api.FillStopped || stopped.Finished.IsZero() || stopped.Failed != 0 {
		t.Errorf("%+v %+v", stopped, err)
	}
	if problems := g.problemList(); len(problems) != 0 {
		t.Errorf("%+v", problems)
	}
	var none api.Fill
	if err := g.call(http.MethodPost, "/v1/fill", api.FillRequest{Files: []api.FillFile{{Name: "README.md", Content: "hello"}}, Target: linuxAMD64}, &none); err == nil || err.Code != api.CodeNothingToFill {
		t.Errorf("nothing: %+v", err)
	}
	for _, bad := range []api.FillRequest{{Target: linuxAMD64}, {Files: []api.FillFile{{Name: "a", Content: "b"}}, Target: api.Target{OS: "linux", Arch: "386"}}, {Files: []api.FillFile{{Name: "a", Content: "b"}}, Target: api.Target{OS: "linux", Arch: "amd64", Python: "three"}}} {
		if err := g.call(http.MethodPost, "/v1/fill/plan", bad, &api.FillPlan{}); err == nil || err.Code != api.CodeInvalidRequest {
			t.Errorf("%+v: %+v", bad, err)
		}
	}
}

// A proxy without a repository of a kind says so before anything is begun, and
// what builds missed is known to be there once it is.
func TestMissesThatAreThereNow(t *testing.T) {
	g := newRig(t)
	if a := g.get("/maven/org/x/a/1.0/a-1.0.jar"); a.status != http.StatusFailedDependency {
		t.Fatalf("%+v", a)
	}
	list := g.problemList()
	if len(list) != 1 || list[0].Present {
		t.Fatalf("%+v", list)
	}
	var plan api.FillPlan
	request := api.FillRequest{Files: []api.FillFile{{Name: "pom.xml", Content: pomOf("x", "y", "1", "")}, {Name: "go.sum", Content: "example.com/m v1.0.0/go.mod h1:x=\n"}}, Target: linuxAMD64}
	if err := g.call(http.MethodPost, "/v1/fill/plan", request, &plan); err != nil || fmt.Sprint(plan.Unreachable) != "[maven go]" {
		t.Errorf("%+v %+v", plan, err)
	}
	r := newRepo(t, map[string]any{"/maven/org/x/a/1.0/a-1.0.jar": "jar", "/maven/org/x/a/1.0/a-1.0.pom": pomOf("org.x", "a", "1.0", "")})
	g.set(api.Maven, r.inside("/maven"))
	done := g.fill(api.FillFile{Name: "list.tsv", Content: "# pogo-web-deps missing list\nmaven\t/maven/org/x/a/1.0/a-1.0.jar\tnot-configured\t1\tx\n"})
	if done.Fetched != 2 {
		t.Fatalf("%+v", done)
	}
	if list = g.problemList(); len(list) != 1 || !list[0].Present {
		t.Errorf("%+v", list)
	}
	_ = time.Second
}

// A file that breaks off while it comes is one that was not got: a fill does
// not end the proxy as a build's answer is ended.
func TestFillTakesAnAnswerThatBreaksOff(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/maven/org/x/b/1.0/b-1.0.jar": func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100000")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("x", 1000)))
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			conn.Close()
		}
	}})
	g.set(api.Maven, r.inside("/maven"))
	done := g.fill(api.FillFile{Name: "list.tsv", Content: "# pogo-web-deps missing list\nmaven\t/maven/org/x/b/1.0/b-1.0.jar\tnot-configured\t1\tx\n"})
	if done.State != api.FillDone || done.Fetched != 0 || done.Failed != 2 {
		t.Fatalf("%+v", done)
	}
	if g.p.cache.has("maven/org/x/b/1.0/b-1.0.jar") {
		t.Error("what broke off is kept")
	}
}
