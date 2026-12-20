package webdeps

import (
	"os"
	"slices"
	"strings"
	"testing"

	api "github.com/yosukeno/pogo/webdeps"
)

func pnpmLock(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/pnpm-lock/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// What every one of the lock files of testdata has from the registry, besides
// rollup's packages for platforms.
var pnpmEverywhere = []string{
	"@types/estree@1.0.6", "@types/ms@0.7.34", "debug@4.3.4", "is-number@6.0.0", "is-number@7.0.0", "is-odd@3.0.1",
	"js-tokens@4.0.0", "loose-envify@1.4.0", "ms@2.1.2", "ms@2.1.3", "react-dom@18.3.1", "react@18.3.1", "rollup@4.30.1", "scheduler@0.23.2",
}

// npmThings is what a fill gets of packages, as name@version: their files, and
// the documents of their names, sorted.
func npmThings(packages ...string) []string {
	var out []string
	for _, p := range packages {
		at := strings.LastIndexByte(p, '@')
		name, version := p[:at], p[at+1:]
		out = append(out, "npm/"+name, "npm/"+name+"/-/"+npmUsualFile(name, version))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func skipLines(s api.FillSource) []string {
	var out []string
	for _, skip := range s.Skipped {
		out = append(out, skip.What+" "+skip.Why)
	}
	return out
}

func TestFillKnowsPNPMsLockFile(t *testing.T) {
	for name, content := range map[string]string{
		"pnpm-lock.yaml":     "",
		"some/dir/lock.yaml": "lockfileVersion: '9.0'\n",
		"lock (1).yaml":      "---\nlockfileVersion: '9.0'\n\nimporters:\n",
		"lock.txt":           "\ufefflockfileVersion: 5.4\n",
	} {
		if got := fillForm(name, content); got != api.FormPNPMLock {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := fillForm("pnpm-workspace.yaml", "packages:\n  - 'packages/*'\n"); got != api.FormUnknown {
		t.Errorf("a workspace's file: %s", got)
	}
	// What is called so and is none is not used.
	_, _, sources := readFillFiles([]api.FillFile{{Name: "pnpm-lock.yaml", Content: "importers: {}\n"}}, linuxAMD64)
	if s := sources[0]; s.Form != api.FormUnknown || s.Kind != "" {
		t.Errorf("%+v", s)
	}
}

// The lock files that pnpm 8, 9 and 10 wrote for one project.
func TestFillReadsPNPMsLockFiles(t *testing.T) {
	arm64 := api.Target{OS: "linux", Arch: "arm64"}
	for _, c := range []struct {
		file   string
		target api.Target
		// Of rollup's packages for platforms: pnpm 10 says which C library each
		// is for; before, nothing tells them apart, and npm's way is to take
		// what may be needed.
		platform []string
		// What is from elsewhere, in the order of the file.
		elsewhere []string
	}{
		{"pnpm8.yaml", linuxAMD64, []string{"@rollup/rollup-linux-x64-gnu@4.30.1", "@rollup/rollup-linux-x64-musl@4.30.1"}, []string{"git-dep", "url-tgz", "is-positive"}},
		{"pnpm9.yaml", linuxAMD64, []string{"@rollup/rollup-linux-x64-gnu@4.30.1", "@rollup/rollup-linux-x64-musl@4.30.1"}, []string{"git-dep", "is-positive", "url-tgz"}},
		{"pnpm10.yaml", linuxAMD64, []string{"@rollup/rollup-linux-x64-gnu@4.30.1"}, []string{"git-dep", "is-positive", "url-tgz"}},
		{"pnpm8.yaml", arm64, []string{"@rollup/rollup-linux-arm64-gnu@4.30.1", "@rollup/rollup-linux-arm64-musl@4.30.1"}, []string{"git-dep", "url-tgz", "is-positive"}},
		{"pnpm9.yaml", arm64, []string{"@rollup/rollup-linux-arm64-gnu@4.30.1", "@rollup/rollup-linux-arm64-musl@4.30.1"}, []string{"git-dep", "is-positive", "url-tgz"}},
		{"pnpm10.yaml", arm64, []string{"@rollup/rollup-linux-arm64-gnu@4.30.1"}, []string{"git-dep", "is-positive", "url-tgz"}},
	} {
		name := c.file + " for " + c.target.Arch
		things, roots, sources := readFillFiles([]api.FillFile{{Name: "pnpm-lock.yaml", Content: pnpmLock(t, c.file)}}, c.target)
		got := paths(things)
		slices.Sort(got)
		want := npmThings(append(slices.Clone(pnpmEverywhere), c.platform...)...)
		if !slices.Equal(got, want) || len(roots) != 0 {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
		for _, thing := range things {
			if thing.next != nextNothing || thing.kind != api.NPM {
				t.Errorf("%s: %+v", name, thing)
			}
		}
		// Not for the target: of rollup's 19 and fsevents, those that are not
		// taken. From elsewhere: git-dep (git), is-positive (GitHub's archive)
		// and url-tgz (an archive at an address). local-lib and local-tgz are
		// the project's own, and b and linked are links: nothing is said of
		// them.
		// pnpm 8's is got all the same, and said to be as it is: the build
		// image's pnpm does not read it.
		form := api.FormPNPMLock
		if c.file == "pnpm8.yaml" {
			form = api.FormPNPMLock6
		}
		s := sources[0]
		if s.Form != form || s.Kind != api.NPM || s.Things != len(want) || s.SkippedCount != 20-len(c.platform)+3 {
			t.Errorf("%s: %+v", name, s)
		}
		// What cannot be got comes before what is not needed.
		lines := skipLines(s)
		var head []string
		for _, what := range c.elsewhere {
			head = append(head, what+"@"+map[string]string{"git-dep": "1.2.0", "url-tgz": "1.0.0", "is-positive": "3.1.0"}[what]+" not-registry")
		}
		if len(lines) != maxSkips || !slices.Equal(lines[:3], head) {
			t.Errorf("%s: %q", name, lines)
		}
		for _, line := range lines[3:] {
			if !strings.HasSuffix(line, " platform") || !strings.HasPrefix(line, "@rollup/rollup-") {
				t.Errorf("%s: %q", name, line)
			}
		}
		if musl := "@rollup/rollup-linux-x64-musl@4.30.1 platform"; c.file == "pnpm10.yaml" && c.target == linuxAMD64 && !slices.Contains(lines, musl) {
			t.Errorf("%s: %q", name, lines)
		}
	}
}

// A lock file of pnpm's that names the address of each package's archive
// (lockfile-include-tarball-url, or a registry that has them elsewhere): pnpm
// downloads them from there, so that the proxy is of no use to it.
func TestFillSaysPNPMGoesToTheAddressesOfItsLockFile(t *testing.T) {
	things, _, sources := readFillFiles([]api.FillFile{{Name: "pnpm-lock.yaml", Content: pnpmLock(t, "pnpm10-tarball-url.yaml")}}, linuxAMD64)
	want := []string{"@types/ms@0.7.34 tarball-url", "debug@4.3.4 tarball-url", "ms@2.1.2 tarball-url"}
	if s := sources[0]; len(things) != 0 || s.Things != 0 || s.SkippedCount != 3 || !slices.Equal(skipLines(s), want) {
		t.Errorf("%q %+v", paths(things), s)
	}
}

// Other ways of writing what pnpm writes in one way, and what it wrote before.
func TestFillReadsPNPMsLockFileWhateverTheLines(t *testing.T) {
	lock := "\ufeff---\r\nlockfileVersion: '9.0'\r\n\r\nimporters:\r\n\r\n  .:\r\n    configDependencies: {}\r\n\r\npackages:\r\n\r\n" +
		"  '@pnpm/config.x@1.0.0':\r\n    resolution: {integrity: sha512-x}\r\n\r\n" +
		"---\r\nlockfileVersion: '9.0'\r\n\r\npackages:\r\n\r\n" +
		// A list a line at a time, and a "not" of npm's.
		"  unix-only@1.0.0:\r\n    resolution: {integrity: sha512-a}\r\n    os:\r\n      - '!win32'\r\n    cpu:\r\n    - x64\r\n\r\n" +
		"  windows-only@1.0.0:\r\n    resolution:\r\n      integrity: \"sha512-b\"\r\n    os: ['win32']\r\n\r\n" +
		// A name of a package of a scope, and a version that is not plain.
		"  '@a/b-c@2.0.0-rc.1+build.5(peer@1.0.0)(other@2.0.0)':\r\n    resolution: {integrity: sha512-c}\r\n\r\n" +
		// Node.js as pnpm 10 gets it for a project, from nodejs.org.
		"  node@runtime:24.6.0:\r\n    hasBin: true\r\n    resolution:\r\n      type: variations\r\n      variants:\r\n        - resolution:\r\n            archive: tarball\r\n" +
		"            integrity: sha256-x\r\n            type: binary\r\n            url: https://nodejs.org/download/release/v24.6.0/node-v24.6.0-linux-x64.tar.gz\r\n          targets:\r\n            - cpu: x64\r\n              os: linux\r\n\r\n" +
		// A package without a resolution, and one whose name is no npm name.
		"  noresolution@1.0.0:\r\n    engines: {node: '>=12'}\r\n\r\n  Bad Name@1.0.0:\r\n    resolution: {integrity: sha512-d}\r\n\r\n" +
		"  nameless:\r\n    resolution: {integrity: sha512-e}\r\n\r\n" +
		// An archive's address below the registry's, which pnpm asks the proxy
		// for; one at the root of the host, which pnpm 10 refuses.
		"  '@s/rel@1.0.0':\r\n    resolution: {integrity: sha512-f, tarball: '@s/rel/-/@s/rel-1.0.0.tgz'}\r\n\r\n" +
		"  rooted@1.0.0:\r\n    resolution: {integrity: sha512-g, tarball: /rooted/-/rooted-1.0.0.tgz}\r\n\r\n" +
		"snapshots:\r\n\r\n  unix-only@1.0.0: {}\r\n"
	things, _, sources := readFillFiles([]api.FillFile{{Name: "pnpm-lock.yaml", Content: lock}}, linuxAMD64)
	got := paths(things)
	slices.Sort(got)
	if want := npmThings("@pnpm/config.x@1.0.0", "unix-only@1.0.0", "@a/b-c@2.0.0-rc.1+build.5", "@s/rel@1.0.0"); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	want := []string{"node@runtime:24.6.0 not-registry", "noresolution@1.0.0 unreadable", "Bad Name@1.0.0 unreadable", "nameless unreadable", "rooted@1.0.0 tarball-url", "windows-only@1.0.0 platform"}
	if s := sources[0]; s.Form != api.FormPNPMLock || !slices.Equal(skipLines(s), want) {
		t.Errorf("%+v", s)
	}
	// Version 5 of pnpm 7 names packages otherwise, and pnpm 10 does not read
	// it.
	old := "lockfileVersion: 5.4\n\npackages:\n\n  /ms/2.1.3:\n    resolution: {integrity: sha512-x}\n"
	things, _, sources = readFillFiles([]api.FillFile{{Name: "pnpm-lock.yaml", Content: old}}, linuxAMD64)
	if s := sources[0]; len(things) != 0 || s.Form != api.FormPNPMLock || !slices.Equal(skipLines(s), []string{"lockfileVersion: 5.4 unreadable"}) {
		t.Errorf("%q %+v", paths(things), s)
	}
}

func TestYAMLOfPNPMsWriting(t *testing.T) {
	for line, want := range map[string][2]string{
		"'it''s@1.0.0':":                       {"it's@1.0.0", ""},
		`"a\"b": x`:                            {`a"b`, "x"},
		"key: {a: b}":                          {"key", "{a: b}"},
		"git-dep@git+http://h:1/r.git#abc:":    {"git-dep@git+http://h:1/r.git#abc", ""},
		"repo: http://127.0.0.1:5741/x.git":    {"repo", "http://127.0.0.1:5741/x.git"},
		"is-positive@https://codeload/x: {}":   {"is-positive@https://codeload/x", "{}"},
		"'@types/ms@0.7.34':":                  {"@types/ms@0.7.34", ""},
		"lockfileVersion: '6.0'":               {"lockfileVersion", "'6.0'"},
		"tarball: 'https://x/a, b.tgz'":        {"tarball", "'https://x/a, b.tgz'"},
		"engines: {node: ^8.16.0 || >=11.0.0}": {"engines", "{node: ^8.16.0 || >=11.0.0}"},
	} {
		if key, value, ok := yamlEntry(line); !ok || key != want[0] || value != want[1] {
			t.Errorf("%s: %q %q %v", line, key, value, ok)
		}
	}
	for _, bad := range []string{"'unclosed:", "'a'b: c", "no colon", ":"} {
		if key, _, ok := yamlEntry(bad); ok {
			t.Errorf("%s: %q", bad, key)
		}
	}
	if got := yamlFlow("{integrity: sha512-x==, tarball: 'https://x/a, b.tgz', gitHosted: true}", '{', '}'); !slices.Equal(got, []string{"integrity: sha512-x==", "tarball: 'https://x/a, b.tgz'", "gitHosted: true"}) {
		t.Errorf("%q", got)
	}
	if got := yamlList("[x64, '!arm', \"ia32\"]"); !slices.Equal(got, []string{"x64", "!arm", "ia32"}) {
		t.Errorf("%q", got)
	}
	if got := yamlList("linux"); !slices.Equal(got, []string{"linux"}) {
		t.Errorf("%q", got)
	}
	if got := yamlFlow("{a: 'b}", '{', '}'); got != nil {
		t.Errorf("%q", got)
	}
}

// A fill of pnpm's lock files gets what pnpm asks the proxy for: each
// package's file at the usual address, and its document.
func TestFillGetsWhatPNPMsLockFileNames(t *testing.T) {
	g := newRig(t)
	npm := newRepo(t, map[string]any{"/a/-/a-1.0.0.tgz": "a", "/@esbuild/linux-x64/-/linux-x64-0.21.5.tgz": "esbuild"})
	npm.put("/a", jsonType(npmDoc("a", map[string]string{"1.0.0": "a"}, func(v string) string { return npm.at("repo.test") + "/a/-/a-" + v + ".tgz" })))
	npm.put("/@esbuild%2flinux-x64", jsonType(npmDoc("@esbuild/linux-x64", map[string]string{"0.21.5": "esbuild"}, func(v string) string {
		return npm.at("repo.test") + "/@esbuild/linux-x64/-/linux-x64-" + v + ".tgz"
	})))
	g.set(api.NPM, npm.inside(""))
	v9 := "lockfileVersion: '9.0'\n\nimporters:\n\n  .:\n    dependencies:\n      a:\n        specifier: ^1.0.0\n        version: 1.0.0(peer@2.0.0)\n\npackages:\n\n" +
		"  '@esbuild/darwin-arm64@0.21.5':\n    resolution: {integrity: sha512-x}\n    cpu: [arm64]\n    os: [darwin]\n\n" +
		"  '@esbuild/linux-x64@0.21.5':\n    resolution: {integrity: sha512-y}\n    cpu: [x64]\n    os: [linux]\n\n" +
		"  a@1.0.0:\n    resolution: {integrity: sha512-z}\n    peerDependencies:\n      peer: '*'\n\n" +
		"snapshots:\n\n  '@esbuild/darwin-arm64@0.21.5':\n    optional: true\n\n  a@1.0.0(peer@2.0.0): {}\n"
	done := g.fill(api.FillFile{Name: "pnpm-lock.yaml", Content: v9})
	if done.State != api.FillDone || done.Failed != 0 || done.Fetched != 4 || len(done.Sources) != 1 || done.Sources[0].SkippedCount != 1 {
		t.Fatalf("%+v", done)
	}
	want := "npm/file/@esbuild/linux-x64/linux-x64-0.21.5.tgz npm/file/a/a-1.0.0.tgz npm/short/@esbuild/linux-x64 npm/short/a"
	if got := strings.Join(g.exportedFill(), " "); got != want {
		t.Errorf("exported:\n%s\nwant\n%s", got, want)
	}
	// pnpm 8's names the same.
	v6 := "lockfileVersion: '6.0'\n\npackages:\n\n  /@esbuild/linux-x64@0.21.5:\n    resolution: {integrity: sha512-y}\n    cpu: [x64]\n    os: [linux]\n    dev: true\n\n" +
		"  /a@1.0.0(peer@2.0.0):\n    resolution: {integrity: sha512-z}\n    dev: false\n"
	if again := g.fill(api.FillFile{Name: "pnpm-lock.yaml", Content: v6}); again.Failed != 0 || again.Present != 4 || again.Fetched != 0 || again.Sources[0].Form != api.FormPNPMLock6 {
		t.Errorf("%+v", again)
	}
}
