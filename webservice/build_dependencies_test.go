package webservice

import (
	"archive/tar"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
)

const pythonBuildEntry = `{"profile":"python-web","version":"3.11","build_image":"` + nodeBuildImage + `","run_image":"sha256:5555555555555555555555555555555555555555555555555555555555555555","supervisor_python":"/usr/bin/python3","run_commands":["python3"],"build_commands":["pip"]}`

func TestBuildEnvironmentWithTheDependencyProxy(t *testing.T) {
	const npm = "HOME=/tmp LANG=C.UTF-8 TMPDIR=/tmp npm_config_audit=false npm_config_cache=/cache/npm npm_config_fetch_retry_maxtimeout=10000 npm_config_fetch_retry_mintimeout=1000 npm_config_fund=false npm_config_omit_lockfile_registry_resolved=true npm_config_registry=http://pogo-deps:8090/npm/ npm_config_replace_registry_host=always"
	for _, tc := range []struct{ toolchain, program, want string }{
		{"go", "go", "CGO_ENABLED=0 GOCACHE=/cache/go-build GOFLAGS=-buildvcs=false GOMODCACHE=/cache/go-mod GOPATH=/cache/go GOPROXY=http://pogo-deps:8090/go GOSUMDB=off GOTOOLCHAIN=local GOVCS=*:off HOME=/tmp LANG=C.UTF-8 TMPDIR=/tmp"},
		{"java", "mvn", "HOME=/tmp LANG=C.UTF-8 MAVEN_ARGS=-s /tmp/.pogo-maven.xml -U -Daether.enhancedLocalRepository.trackingFilename=_pogo.repositories -Dmaven.repo.local=/cache/m2 -Dstyle.color=never MAVEN_CONFIG= TMPDIR=/tmp"},
		{"node", "npm", npm + " npm_config_update_notifier=false"},
		{"node", "node", npm + " npm_config_update_notifier=false"},
		{"node", "pnpm", npm + " npm_config_store_dir=/cache/pnpm npm_config_update_notifier=false"},
		{"node", "/usr/local/bin/pnpm", npm + " npm_config_store_dir=/cache/pnpm npm_config_update_notifier=false"},
		{"python", "pip", "HOME=/tmp LANG=C.UTF-8 PIP_BREAK_SYSTEM_PACKAGES=1 PIP_CACHE_DIR=/cache/pip PIP_DEFAULT_TIMEOUT=60 PIP_DISABLE_PIP_VERSION_CHECK=1 PIP_INDEX_URL=http://pogo-deps:8090/pypi/simple/ PIP_LOG=/tmp/.pogo-pip-3.log PIP_NO_INPUT=1 PIP_TRUSTED_HOST=pogo-deps PYTHONDONTWRITEBYTECODE=1 TMPDIR=/tmp"},
		{"other", "pnpm", "HOME=/tmp LANG=C.UTF-8 TMPDIR=/tmp"},
	} {
		step := BuildStep{Toolchain: tc.toolchain, Argv: []string{tc.program}}
		if got := strings.Join(buildEnv(step, 2, false, true), " "); got != tc.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tc.program, got, tc.want)
		}
		// The site's own dependencies go with it.
		want := strings.Replace(tc.want, "never MAVEN", "never -Dmaven.repo.local.tail=/deps/maven MAVEN", 1)
		if got := strings.Join(buildEnv(step, 2, true, true), " "); got != want {
			t.Errorf("%s:\ngot  %s\nwant %s", tc.program, got, want)
		}
	}
	// Nothing of this is left for the next build that has none.
	if env := strings.Join(buildEnv(BuildStep{Toolchain: "java", Argv: []string{"mvn"}}, 0, true, false), " "); !strings.Contains(env, "MAVEN_ARGS=-o -Dmaven.repo.local=/cache/m2 -Dstyle.color=never -Dmaven.repo.local.tail=/deps/maven ") {
		t.Error(env)
	}
}

func inArchive(t *testing.T, data []byte) (headers []tar.Header, contents []string) {
	t.Helper()
	for reader := tar.NewReader(bytes.NewReader(data)); ; {
		h, err := reader.Next()
		if err == io.EOF {
			return headers, contents
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		headers, contents = append(headers, *h), append(contents, string(content))
	}
}

// Maven takes a mirror from a file only. It is there, as it has to be, before
// each step that may run Maven, whatever the steps before did to it.
func TestMavenIsSentToTheDependencyProxy(t *testing.T) {
	steps := func(q *BuildRequest) {
		q.Profile, q.Version = "java-web", "17"
		q.Steps = []BuildStep{{Toolchain: "java", Argv: []string{"mvn", "compile"}}, {Toolchain: "go", Argv: []string{"go", "vet"}}, {Toolchain: "java", Argv: []string{"mvn", "package"}}}
	}
	r, f := proxied(t, nil)
	var put []map[string][]byte
	var env []string
	f.step = func(c *fakeBuildContainer) int {
		defer c.lock()()
		put = append(put, c.put)
		for _, e := range stringsOf(c.body["Env"]) {
			if strings.HasPrefix(e, "MAVEN_ARGS=") {
				env = append(env, e)
			}
		}
		return 0
	}
	req := buildRequestOf(steps)
	if build := buildNow(t, r, req); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}
	if len(put) != 3 || len(put[0]) != 1 || put[1] != nil || len(put[2]) != 1 || !bytes.Equal(put[0]["/tmp"], put[2]["/tmp"]) || len(env) != 2 {
		t.Fatalf("%v %v", put, env)
	}
	headers, contents := inArchive(t, put[0]["/tmp"])
	if len(headers) != 1 || headers[0].Name != ".pogo-maven.xml" || headers[0].Typeflag != tar.TypeReg || headers[0].Mode != 0644 || headers[0].Uid != 1000 || headers[0].Gid != 1000 {
		t.Fatalf("%+v", headers)
	}
	if !strings.HasPrefix(env[0], "MAVEN_ARGS=-s /tmp/"+headers[0].Name+" ") {
		t.Error(env)
	}
	var settings struct {
		XMLName xml.Name
		Mirrors []struct {
			ID  string `xml:"id"`
			Of  string `xml:"mirrorOf"`
			URL string `xml:"url"`
		} `xml:"mirrors>mirror"`
	}
	if err := xml.Unmarshal([]byte(contents[0]), &settings); err != nil || settings.XMLName.Local != "settings" || len(settings.Mirrors) != 1 || fmt.Sprint(settings.Mirrors[0]) != "{pogo * http://pogo-deps:8090/maven}" {
		t.Errorf("%v %+v", err, settings)
	}
	name := r.buildName(req.BuildID)
	f.mu.Lock()
	order := slices.DeleteFunc(slices.Clone(f.order), func(e string) bool { return !strings.Contains(e, name+"-s") || strings.HasPrefix(e, "make ") })
	f.mu.Unlock()
	want := []string{"create " + name + "-s0", "put " + name + "-s0 /tmp", "start " + name + "-s0", "remove " + name + "-s0", "create " + name + "-s1", "start " + name + "-s1", "remove " + name + "-s1", "create " + name + "-s2", "put " + name + "-s2 /tmp", "start " + name + "-s2", "remove " + name + "-s2"}
	if !slices.Equal(order, want) {
		t.Errorf("got  %v\nwant %v", order, want)
	}

	// Without it there is no file.
	r, f = newFakeBuilds(t, nil)
	f.step = func(c *fakeBuildContainer) int {
		defer c.lock()()
		if c.put != nil || slices.ContainsFunc(stringsOf(c.body["Env"]), func(e string) bool { return strings.Contains(e, "pogo") }) {
			t.Errorf("%v %v", c.put, c.body["Env"])
		}
		return 0
	}
	if build := buildNow(t, r, buildRequestOf(steps)); build.State != BuildSucceeded {
		t.Fatalf("%s", mustJSON(t, build))
	}

	// Maven without its mirror would look for the internet.
	r, f = proxied(t, nil)
	f.mu.Lock()
	f.refuse = func(method, endpoint string) int {
		if method == "PUT" && strings.Contains(endpoint, "-s0/archive") {
			return 500
		}
		return 0
	}
	f.step = func(c *fakeBuildContainer) int { t.Errorf("%s ran", c.name); return 0 }
	f.mu.Unlock()
	build := buildNow(t, r, buildRequestOf(steps))
	if build.State != BuildFailed || build.Error == nil || build.Error.Code != "RUNNER_UNAVAILABLE" || !build.Error.Retryable {
		t.Errorf("%s", mustJSON(t, build))
	}
	if containers, _ := f.present(); len(containers) != 0 {
		t.Errorf("%v", containers)
	}
}

func archiveOf(t *testing.T, headers ...tar.Header) []byte {
	t.Helper()
	var data bytes.Buffer
	w := tar.NewWriter(&data)
	for _, h := range headers {
		content := h.PAXRecords["POGO.content"]
		h.PAXRecords = nil
		h.Size = int64(len(content))
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

// pipLogOf is Docker's archive of a log of pip's.
func pipLogOf(t *testing.T, text string) []byte {
	return archiveOf(t, tar.Header{Name: ".pogo-pip-1.log", Typeflag: tar.TypeReg, Mode: 0644, PAXRecords: map[string]string{"POGO.content": text}})
}

// pip writes why an index did not give it something nowhere but in its own log.
func TestWhyPipGotNothingIsInTheOutput(t *testing.T) {
	const failed = "pogo: step 1 ended with exit code 1\n"
	reason := func(name string) string {
		return "Could not fetch URL http://pogo-deps:8090/pypi/simple/" + name + "/: 424 Client Error: no PyPI repository is configured, and this is not in the cache for url: http://pogo-deps:8090/pypi/simple/" + name + "/ - skipping"
	}
	stamped := func(name string) string { return "2026-11-26T01:02:03,004 " + reason(name) + "\n" }
	long := "Could not fetch URL " + strings.Repeat("x", 5000)
	many, lastOfMany := "", ""
	for i := range 30 {
		many += stamped(fmt.Sprint("p", i))
		if i >= 30-maxPipReasons {
			lastOfMany += "pogo: " + reason(fmt.Sprint("p", i)) + "\n"
		}
	}
	for name, tc := range map[string]struct {
		archive []byte
		want    string
	}{
		"one":               {pipLogOf(t, "2026-11-26T01:02:03,000 Looking in indexes: x\n"+stamped("toml")+"2026-11-26T01:02:03,005 ERROR: No matching distribution\n"), "pogo: " + reason("toml") + "\n"},
		"the same twice":    {pipLogOf(t, stamped("a")+stamped("b")+stamped("a")), "pogo: " + reason("a") + "\npogo: " + reason("b") + "\n"},
		"many":              {pipLogOf(t, many), lastOfMany},
		"not ended":         {pipLogOf(t, strings.TrimSuffix(stamped("a"), "\n")), "pogo: " + reason("a") + "\n"},
		"a long one":        {pipLogOf(t, long+"\n"), "pogo: " + long[:maxPipReason] + "…\n"},
		"a very long one":   {pipLogOf(t, strings.Repeat(" ", 1<<20)+reason("late")+"\n"+stamped("a")), "pogo: " + reason("a") + "\n"},
		"not text":          {pipLogOf(t, "Could not fetch URL \x1b[31mred\xff\r\x00\u2028 end\n"), "pogo: Could not fetch URL [31mred\uFFFD end\n"},
		"nothing":           {pipLogOf(t, "2026-11-26T01:02:03,005 ERROR: something else\n"), ""},
		"empty":             {pipLogOf(t, ""), ""},
		"no log":            {nil, ""},
		"a link":            {archiveOf(t, tar.Header{Name: ".pogo-pip-1.log", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}), ""},
		"a directory":       {archiveOf(t, tar.Header{Name: ".pogo-pip-1.log/", Typeflag: tar.TypeDir, Mode: 0755}, tar.Header{Name: ".pogo-pip-1.log/x", Typeflag: tar.TypeReg, Mode: 0644, PAXRecords: map[string]string{"POGO.content": stamped("inside")}}), ""},
		"no archive":        {[]byte(stamped("a")), ""},
		"an archive cut":    {pipLogOf(t, stamped("a")+stamped("b"))[:512+200], "pogo: " + reason("a")[:min(len(reason("a")), 200-24)] + "\n"},
		"more than is read": {pipLogOf(t, stamped("a")+strings.Repeat(strings.Repeat(".", 1023)+"\n", maxPipLog>>10)+stamped("z")), "pogo: " + reason("a") + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r, f := proxied(t, nil, pythonBuildEntry)
			f.step = func(c *fakeBuildContainer) int {
				c.print("ERROR: no\n")
				if tc.archive != nil {
					c.update(func() { c.archive = map[string][]byte{"/tmp/.pogo-pip-1.log": tc.archive} })
				}
				return 1
			}
			req := buildRequestOf(func(q *BuildRequest) {
				q.Profile, q.Version, q.Steps = "python-web", "3.11", []BuildStep{{Toolchain: "python", Argv: []string{"pip", "install", "toml"}}}
			})
			build := buildNow(t, r, req)
			if build.State != BuildFailed || build.Error.Code != "BUILD_FAILED" || mustJSON(t, build.Error.Details) != `{"exit_code":1,"reason":"step","step":0}` {
				t.Fatalf("%s", mustJSON(t, build))
			}
			if got, want := buildLogText(t, r, req, 0), "ERROR: no\n"+tc.want+failed; got != want {
				t.Errorf("got  %.1000q\nwant %.1000q", got, want)
			}
		})
	}
}

// Nobody looks for it but after a step of pip's that failed by itself.
func TestNothingElseIsAskedForThePipLog(t *testing.T) {
	pip := []BuildStep{{Toolchain: "python", Argv: []string{"pip", "install", "x"}}}
	both := []string{goBuildEntry, pythonBuildEntry}
	for name, tc := range map[string]struct {
		proxy bool
		steps []BuildStep
		limit int
		exit  int
		asked string
	}{
		"it went well":   {true, pip, 0, 0, ""},
		"it failed":      {true, pip, 0, 1, "/tmp/.pogo-pip-1.log"},
		"no proxy":       {false, pip, 0, 1, ""},
		"not pip's":      {true, []BuildStep{{Toolchain: "go", Argv: []string{"go", "build"}}}, 0, 1, ""},
		"it was stopped": {true, pip, 1, 137, ""},
		"the second":     {true, append([]BuildStep{{Toolchain: "python", Argv: []string{"pip", "--version"}}}, pip...), 0, 1, "/tmp/.pogo-pip-2.log"},
	} {
		t.Run(name, func(t *testing.T) {
			var r *DockerRunner
			var f *fakeBuilds
			if tc.proxy {
				r, f = proxied(t, nil, both...)
			} else {
				r, f = newFakeBuilds(t, nil, both...)
			}
			written := ""
			f.step = func(c *fakeBuildContainer) int {
				if tc.limit > 0 {
					<-c.killed
				}
				if !strings.HasSuffix(c.name, fmt.Sprint("-s", len(tc.steps)-1)) {
					return 0
				}
				for _, e := range stringsOf(c.body["Env"]) {
					if log, ok := strings.CutPrefix(e, "PIP_LOG="); ok {
						written = log
					}
				}
				return tc.exit
			}
			req := buildRequestOf(func(q *BuildRequest) {
				q.Profile, q.Version, q.Steps, q.Limits.Seconds = "python-web", "3.11", tc.steps, tc.limit
			})
			buildNow(t, r, req)
			f.mu.Lock()
			defer f.mu.Unlock()
			asked := ""
			for _, e := range f.order {
				if strings.HasPrefix(e, "get ") {
					asked += e[strings.LastIndexByte(e, ' ')+1:]
				}
			}
			if asked != tc.asked || asked != "" && asked != written {
				t.Errorf("asked for %q, it is %q", asked, written)
			}
		})
	}
}

func TestDependenciesAreAFeatureOfTheProxy(t *testing.T) {
	for _, proxy := range []string{"", "deps"} {
		r, _ := newFakeBuilds(t, func(o *DockerRunnerOptions) { o.DependencyProxy = proxy })
		c, err := r.Capabilities(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(c.Features, FeatureDependencies) != (proxy != "") || len(c.Features) != len(runnerFeatures)+len(proxy)/4 {
			t.Errorf("%q: %v", proxy, c.Features)
		}
	}
}
