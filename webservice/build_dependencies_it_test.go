//go:build dockerit

package webservice

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// itProxyProgram is the dependency proxy itself, where it is in this tree.
const itProxyProgram = "../cmd/pogo-web-deps"

// itRepositories answers for the repositories behind the proxy.
const itRepositories = `
import base64, http.server, json
files = {name: base64.b64decode(data) for name, data in json.load(open('/files.json')).items()}
class Answer(http.server.BaseHTTPRequestHandler):
    protocol_version = 'HTTP/1.1'
    def do_GET(self):
        body = files.get(self.path.split('?')[0])
        self.send_response(404 if body is None else 200)
        self.send_header('Content-Type', 'text/html' if '/simple/' in self.path else 'application/octet-stream')
        self.send_header('Content-Length', str(len(body or b'')))
        self.end_headers()
        if self.command == 'GET':
            self.wfile.write(body or b'')
    do_HEAD = do_GET
    def log_message(self, *args):
        print(self.command, self.path, flush=True)
http.server.ThreadingHTTPServer(('0.0.0.0', 8000), Answer).serve_forever()
`

// itManage is a request to the proxy's management, from where it is to be had.
const itManage = `
import http.client, socket, sys
class Management(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.connect('/run/pogo-web-deps/admin.sock')
management = Management('management')
management.request('PUT', sys.argv[1], sys.argv[2], {'Authorization': 'Bearer ' + open('/run/pogo-web-deps/token').read().strip(), 'Content-Type': 'application/json'})
answer = management.getresponse()
print(answer.status, answer.read().decode())
sys.exit(answer.status != 200)
`

// itPorts says on which of all ports somebody answers, and what is said there.
const itPorts = `package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

func main() {
	var wait sync.WaitGroup
	slots := make(chan bool, 256)
	for port := 1; port < 65536; port++ {
		slots <- true
		wait.Go(func() {
			defer func() { <-slots }()
			c, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", os.Args[1], port), 2*time.Second)
			if err == nil {
				c.Close()
				fmt.Println("open:", port)
			} else if e, ok := err.(net.Error); ok && e.Timeout() {
				fmt.Println("silent:", port)
			}
		})
	}
	wait.Wait()
	for _, path := range []string{"/", "/v1/state", "/v1/problems", "/v1/cache/export"} {
		res, err := http.Get("http://" + os.Args[1] + ":8090" + path)
		if err != nil {
			fmt.Println(path, err)
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		fmt.Printf("%s %d %.60q\n", path, res.StatusCode, body)
	}
	for _, name := range []string{"example.com", "host.docker.internal", "metadata.google.internal"} {
		began := time.Now()
		addresses, err := net.LookupHost(name)
		fmt.Printf("%s: %v, %t, in time: %t\n", name, addresses, err != nil, time.Since(began) < 5*time.Second)
	}
}
`

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	for name, content := range files {
		f, err := w.Create(name)
		if err == nil {
			_, err = f.Write([]byte(content))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

// itRepositoryFiles are a package called greet for each tool.
func itRepositoryFiles(t *testing.T, host string) (files map[string]string, integrity string) {
	t.Helper()
	const mod = "module example.com/greet\n\ngo 1.21\n"
	info := `{"Version":"v1.0.0","Time":"2026-01-02T03:04:05Z"}`
	files = map[string]string{
		"/go/example.com/greet/@v/list": "v1.0.0\n", "/go/example.com/greet/@latest": info, "/go/example.com/greet/@v/v1.0.0.info": info, "/go/example.com/greet/@v/v1.0.0.mod": mod,
		"/go/example.com/greet/@v/v1.0.0.zip": string(zipOf(t, map[string]string{"example.com/greet@v1.0.0/go.mod": mod, "example.com/greet@v1.0.0/greet.go": "package greet\n\nfunc Hello() string { return \"go greets\" }\n"})),
	}
	var packed bytes.Buffer
	compressed := gzip.NewWriter(&packed)
	w := tar.NewWriter(compressed)
	for name, content := range map[string]string{"package/package.json": `{"name":"greet","version":"1.0.0","main":"index.js"}`, "package/index.js": "module.exports = () => 'node greets'\n"} {
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha512.Sum512(packed.Bytes())
	integrity = "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	files["/npm/greet/-/greet-1.0.0.tgz"] = packed.String()
	files["/npm/greet"] = mustJSON(t, map[string]any{"name": "greet", "dist-tags": map[string]string{"latest": "1.0.0"}, "versions": map[string]any{"1.0.0": map[string]any{
		"name": "greet", "version": "1.0.0", "main": "index.js", "dist": map[string]string{"tarball": "http://" + host + "/npm/greet/-/greet-1.0.0.tgz", "integrity": integrity},
	}}})
	wheel := zipOf(t, map[string]string{
		"greet/__init__.py": "def hello():\n    return 'python greets'\n", "greet-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: greet\nVersion: 1.0.0\n",
		"greet-1.0.0.dist-info/WHEEL": "Wheel-Version: 1.0\nGenerator: test\nRoot-Is-Purelib: true\nTag: py3-none-any\n", "greet-1.0.0.dist-info/RECORD": "greet/__init__.py,,\ngreet-1.0.0.dist-info/METADATA,,\ngreet-1.0.0.dist-info/WHEEL,,\ngreet-1.0.0.dist-info/RECORD,,\n",
	})
	wheelSum := sha256.Sum256(wheel)
	files["/pypi/files/greet-1.0.0-py3-none-any.whl"] = string(wheel)
	files["/pypi/simple/greet/"] = `<!DOCTYPE html><html><body><a href="/pypi/files/greet-1.0.0-py3-none-any.whl#sha256=` + hex.EncodeToString(wheelSum[:]) + `">greet-1.0.0-py3-none-any.whl</a></body></html>`
	const at = "/maven/com/example/greet/1.0.0/greet-1.0.0"
	files[at+".pom"] = `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>com.example</groupId><artifactId>greet</artifactId><version>1.0.0</version></project>`
	files[at+".jar"] = string(zipOf(t, map[string]string{"greet.txt": "java greets"}))
	for _, kind := range []string{".pom", ".jar"} {
		sum := sha1.Sum([]byte(files[at+kind]))
		files[at+kind+".sha1"] = hex.EncodeToString(sum[:])
	}
	return files, integrity
}

// The proxy itself, as it is deployed, and the real tools of each toolchain.
func (d *itBuilds) testDependencies(t *testing.T) {
	if _, err := os.Stat(itProxyProgram); err != nil {
		t.Skip(itProxyProgram + " is not in this tree")
	}
	images := map[string]string{"python": itEnv("POGO_IT_PIP_IMAGE", "python:3.13-slim"), "node": itEnv("POGO_IT_NPM_IMAGE", "node:24-bookworm-slim"), "node-web": itEnv("POGO_IT_NODE_IMAGE", itNode)}
	for _, image := range images {
		if _, err := dockerTry("image", "inspect", image); err != nil {
			t.Skipf("%s is not here", image)
		}
	}
	dir := t.TempDir()
	build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", filepath.Join(dir, "pogo-web-deps"), itProxyProgram)
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM "+itEnv("POGO_IT_PYTHON_IMAGE", itPython)+"\nCOPY --chmod=0755 pogo-web-deps /usr/local/bin/pogo-web-deps\n"), 0644); err != nil {
		t.Fatal(err)
	}
	dockerDo(t, "build", "-q", "--network", "none", "--pull=false", "-t", itPrefix+"-deps:proxy", dir)

	proxy, edge, repositories := itPrefix+"-deps", itPrefix+"-deps-edge", itPrefix+"-deps-repositories"
	t.Cleanup(func() {
		_, _ = dockerTry("rm", "-f", "-v", proxy, repositories)
		_, _ = dockerTry("network", "rm", edge)
	})
	dockerDo(t, "network", "create", "--internal", edge)
	files, integrity := itRepositoryFiles(t, repositories+":8000")
	encoded := map[string]string{}
	for name, content := range files {
		encoded[name] = base64.StdEncoding.EncodeToString([]byte(content))
	}
	if err := os.WriteFile(filepath.Join(dir, "files.json"), []byte(mustJSON(t, encoded)), 0644); err != nil {
		t.Fatal(err)
	}
	dockerDo(t, "create", "--name", repositories, "--network", edge, "--user", "1000:1000", "--entrypoint", "/usr/bin/python3", d.image, "-I", "-c", itRepositories)
	dockerDo(t, "cp", filepath.Join(dir, "files.json"), repositories+":/files.json")
	dockerDo(t, "start", repositories)
	pool := itNet + ".64.0/24"
	dockerDo(t, "run", "-d", "--name", proxy, "--network", "name="+edge+",gw-priority=100", "--user", "1000:1000", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--memory", "512m", "--cpus", "1", "--pids-limit", "128",
		"--sysctl", "net.ipv4.ip_forward=0", "--init", "--tmpfs", "/run/pogo-web-deps:uid=1000,gid=1000,mode=0700", "--tmpfs", "/var/lib/pogo-web-deps:uid=1000,gid=1000,mode=0700,size=1g", "--entrypoint", "pogo-web-deps", itPrefix+"-deps:proxy", "-forbid", itPool+","+pool)
	soon(t, "answered by the proxy", func() bool {
		_, err := dockerTry("exec", proxy, "pogo-web-deps", "-healthcheck")
		return err == nil
	})
	manage := func(kind, url string) {
		t.Helper()
		settings := map[string]any{"url": url}
		if url != "" {
			settings["allow_private"] = true
		}
		dockerDo(t, "exec", proxy, "/usr/bin/python3", "-I", "-c", itManage, "/v1/repositories/"+kind, mustJSON(t, settings))
	}
	kinds := map[string]string{"go": "/go", "npm": "/npm", "pypi": "/pypi/simple", "maven": "/maven"}
	for kind, path := range kinds {
		manage(kind, "http://"+repositories+":8000"+path)
	}

	entries := []string{d.goBuildEntry(),
		`{"profile":"python-web","version":"3.11","build_image":"` + itImageID(t, images["python"]) + `","run_image":"` + d.image + `","supervisor_python":"/usr/bin/python3","run_commands":["python3"],"build_commands":["pip","python3","sh"]}`,
		`{"profile":"node-web","version":"24","build_image":"` + itImageID(t, images["node"]) + `","run_image":"` + itImageID(t, images["node-web"]) + `","supervisor_python":"/usr/bin/python3","run_commands":["node"],"build_commands":["npm","node","sh"]}`}
	volume := itPrefix + "-maven-tail"
	repository, noMaven := d.maven(t)
	if noMaven == "" {
		d.mavenTail(t, volume, repository)
		entries = append(entries, d.java...)
	}
	r := d.runner(t, func(o *DockerRunnerOptions) {
		o.DependencyProxy, o.BuildPool = proxy, pool
		if noMaven == "" {
			o.DependenciesVolume = volume
		}
	}, entries...)
	caps, err := r.Capabilities(context.Background())
	if err != nil || !caps.Has(FeatureDependencies) {
		t.Fatalf("%+v %v", caps, err)
	}

	tools := map[string]struct {
		files   []tarEntry
		steps   []BuildStep
		prints  string
		missing []BuildStep // of something that nobody has
		says    string      // without a repository
	}{
		"go": {
			[]tarEntry{tarFile("go.mod", "module svc\n\ngo 1.26\n\nrequire example.com/greet v1.0.0\n"), tarFile("main.go", "package main\n\nimport \"example.com/greet\"\n\nfunc main() { println(greet.Hello()) }\n")},
			[]BuildStep{{Toolchain: "go", Argv: []string{"go", "mod", "tidy"}}, {Toolchain: "go", Argv: []string{"go", "run", "."}}}, "go greets",
			[]BuildStep{{Toolchain: "go", Argv: []string{"go", "get", "example.com/absent@v1.0.0"}}}, "no Go repository is configured",
		},
		"node": {
			[]tarEntry{tarFile("package-lock.json", mustJSON(t, map[string]any{"name": "svc", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": map[string]any{
				"":                   map[string]any{"name": "svc", "version": "1.0.0", "dependencies": map[string]string{"greet": "1.0.0"}},
				"node_modules/greet": map[string]string{"version": "1.0.0", "resolved": "https://registry.npmjs.org/greet/-/greet-1.0.0.tgz", "integrity": integrity},
			}})), tarFile("package.json", `{"name":"svc","version":"1.0.0","dependencies":{"greet":"1.0.0"}}`)},
			[]BuildStep{{Toolchain: "node", Argv: []string{"npm", "ci"}}, {Toolchain: "node", Argv: []string{"node", "-e", "console.log(require('greet')())"}},
				// What is not locked, and what is written of it.
				{Toolchain: "node", Argv: []string{"sh", "-ec", "rm -rf node_modules package-lock.json; npm install; ! grep -e pogo-deps -e resolved package-lock.json; node -e \"console.log(require('greet')(), 'again')\""}}}, "node greets again",
			[]BuildStep{{Toolchain: "node", Argv: []string{"npm", "install", "absent@1.0.0"}}}, "no npm repository is configured",
		},
		"python": {
			[]tarEntry{tarFile("app.py", "import sys\nsys.path.insert(0, 'lib')\nimport greet\nprint(greet.hello())\n"), tarFile("requirements.txt", "greet==1.0.0\n")},
			[]BuildStep{{Toolchain: "python", Argv: []string{"pip", "install", "--target", "lib", "-r", "requirements.txt"}}, {Toolchain: "python", Argv: []string{"python3", "app.py"}}}, "python greets",
			[]BuildStep{{Toolchain: "python", Argv: []string{"pip", "install", "absent==1.0.0"}}}, "pogo: Could not fetch URL http://pogo-deps:8090/pypi/simple/absent/: 424 Client Error: no PyPI repository is configured",
		},
	}
	if noMaven == "" {
		project := itTree(t, itJavaSample, tarFile("absent.xml", `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>com.example</groupId><artifactId>absent</artifactId><version>1.0.0</version></parent><artifactId>svc</artifactId></project>`),
			tarFile("brought.xml", `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>com.example</groupId><artifactId>brought</artifactId><version>1</version><relativePath/></parent><artifactId>svc</artifactId><packaging>pom</packaging></project>`),
			tarFile("brought/com/example/brought/1/brought-1.pom", `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>com.example</groupId><artifactId>brought</artifactId><version>1</version><packaging>pom</packaging></project>`),
			tarFile("brought/com/example/brought/1/_remote.repositories", "#\nbrought-1.pom>central=\n"))
		for i, e := range project {
			if e.name == "pom.xml" {
				project[i].content = strings.Replace(e.content, "<dependencies>", "<dependencies><dependency><groupId>com.example</groupId><artifactId>greet</artifactId><version>1.0.0</version></dependency>", 1)
			}
		}
		tool := tools["java"]
		tool.files, tool.steps = project, []BuildStep{
			// What a step before left there is not what Maven is given.
			{Toolchain: "go", Argv: []string{"sh", "-ec", "mkdir /tmp/.pogo-maven.xml; touch /tmp/.pogo-maven.xml/x"}},
			{Toolchain: "java", Argv: []string{"mvn", "-B", "-DskipTests", "package"}},
			{Toolchain: "go", Argv: []string{"sh", "-ec", "ls -ln /tmp/.pogo-maven.xml; cat /tmp/.pogo-maven.xml /cache/m2/com/example/greet/1.0.0/_pogo.repositories"}},
			// A repository that the project brings with it, from before there was a
			// proxy, is as good as it was.
			{Toolchain: "java", Argv: []string{"mvn", "-B", "-o", "-Dmaven.repo.local=brought", "-f", "brought.xml", "validate"}},
			{Toolchain: "java", Argv: []string{"mvn", "-B", "-Dmaven.repo.local=brought", "-f", "brought.xml", "validate"}},
		}
		tool.prints = "greet-1.0.0.jar>pogo="
		tool.missing = []BuildStep{{Toolchain: "java", Argv: []string{"mvn", "-B", "-f", "absent.xml", "validate"}}}
		tool.says = "reason phrase: no Maven repository is configured"
		tools["java"] = tool
	}
	logs := func(id string, steps int) (text string) {
		for i := range steps {
			text += itLog(t, r, id, i)
		}
		return text
	}
	for _, where := range []string{"repositories", "cache"} {
		if where == "cache" {
			for kind := range kinds {
				manage(kind, "")
			}
		}
		for name, tool := range tools {
			t.Run("from the "+where+"/"+name, func(t *testing.T) {
				// A service of its own has nothing but what the proxy gives it.
				req := d.request(tool.files, func(q *BuildRequest) {
					q.ServiceID, q.Steps, q.Artifact = name+"-"+where, tool.steps, &ArtifactSpec{Include: []string{tool.files[0].name}}
				})
				build := d.build(t, r, req, tool.files)
				if text := logs(req.BuildID, len(tool.steps)); build.State != BuildSucceeded || !strings.Contains(text, tool.prints) {
					t.Fatalf("%s", text)
				}
				missing := d.request(tool.files, func(q *BuildRequest) {
					q.ServiceID, q.Steps, q.Artifact = name+"-"+where, tool.missing, &ArtifactSpec{Include: []string{tool.files[0].name}}
				})
				itFailed(t, d.build(t, r, missing, tool.files), BuildFailed, "BUILD_FAILED")
				text := itLog(t, r, missing.BuildID, 0)
				t.Logf("%s", text)
				if where == "cache" && !strings.Contains(text, tool.says) {
					t.Errorf("it does not say %q", tool.says)
				}
			})
		}
	}

	// What a service has got from the proxy it keeps when there is none any more.
	t.Run("without the proxy", func(t *testing.T) {
		if noMaven != "" {
			t.Skip(noMaven)
		}
		alone := d.runner(t, func(o *DockerRunnerOptions) { o.DependenciesVolume = volume }, entries...)
		req := d.request(tools["java"].files, func(q *BuildRequest) {
			q.ServiceID, q.Steps, q.Artifact = "java-cache", []BuildStep{{Toolchain: "java", Argv: []string{"mvn", "-B", "-DskipTests", "package"}}}, &ArtifactSpec{Include: []string{"pom.xml"}}
		})
		if build := d.build(t, alone, req, tools["java"].files); build.State != BuildSucceeded {
			t.Error(itLog(t, alone, req.BuildID, 0))
		}
	})
	t.Run("nothing else", func(t *testing.T) {
		scan := []tarEntry{tarFile("go.mod", "module scan\n\ngo 1.26\n"), tarFile("main.go", itPorts)}
		req := d.request(scan, func(q *BuildRequest) {
			q.ServiceID, q.Artifact = "scan", &ArtifactSpec{Include: []string{"go.mod"}}
			q.Steps = append(q.Steps, BuildStep{Toolchain: "go", Argv: []string{"sh", "-c", "cat /etc/hosts /etc/resolv.conf"}})
		}, "go", "run", ".", "pogo-deps")
		if build := d.build(t, r, req, scan); build.State != BuildSucceeded {
			t.Fatal(itLog(t, r, req.BuildID, 0))
		}
		text := itLog(t, r, req.BuildID, 0)
		t.Logf("%s\n%s", text, itLog(t, r, req.BuildID, 1))
		var open []string
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, "open:") || strings.HasPrefix(line, "silent:") {
				open = append(open, line)
			}
		}
		if !slices.Equal(open, []string{"open: 8090"}) {
			t.Errorf("%v", open)
		}
		for _, line := range []string{"/ 200 ", "/v1/state 404 ", "/v1/problems 404 ", "/v1/cache/export 404 ", "example.com: [], true, in time: true", "host.docker.internal: [], true, in time: true", "metadata.google.internal: [], true, in time: true"} {
			if !strings.Contains(text, "\n"+line) {
				t.Errorf("not %q", line)
			}
		}
		if hosts := itLog(t, r, req.BuildID, 1); !strings.Contains(hosts, "\tpogo-deps\n") || !strings.Contains(hosts, "nameserver 127.0.0.11") {
			t.Error(hosts)
		}
	})
	t.Run("the proxy is restarted", func(t *testing.T) {
		dockerDo(t, "restart", "-t", "0", proxy)
		soon(t, "answered by the proxy", func() bool {
			_, err := dockerTry("exec", proxy, "pogo-web-deps", "-healthcheck")
			return err == nil
		})
		tool := tools["go"]
		req := d.request(tool.files, func(q *BuildRequest) {
			q.ServiceID, q.Steps, q.Artifact = "restarted", []BuildStep{{Toolchain: "go", Argv: []string{"sh", "-c", "wget -q -O - http://pogo-deps:8090/ && cat /etc/hosts"}}}, &ArtifactSpec{Include: []string{"go.mod"}}
		})
		if build := d.build(t, r, req, tool.files); build.State != BuildSucceeded {
			t.Fatal(itLog(t, r, req.BuildID, 0))
		}
	})
	if got := dockerDo(t, "inspect", "-f", "{{range $name, $_ := .NetworkSettings.Networks}}{{$name}} {{end}}", proxy); strings.TrimSpace(got) != edge {
		t.Errorf("the proxy is on %s", got)
	}
	if got := itBuildNetworks(t); got != "" {
		t.Errorf("networks %q", got)
	}
	t.Logf("what the repositories were asked:\n%s", dockerDo(t, "logs", repositories))
}
