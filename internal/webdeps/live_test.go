//go:build depslive

package webdeps

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// The proxy in its container, public repositories behind it, and in front of it
// the real tools, each in a container that reaches nothing but the proxy. It
// needs Docker and the network, and nothing runs it but somebody who wants to:
//
//	go test -tags depslive ./internal/webdeps -run TestLive -count=1 -v -timeout 30m
//
// POGO_DEPS_LIVE=official or mirrors chooses the repositories. It fetches a few
// small packages, and what Maven needs to compile anything. No image is pulled,
// and all that it makes is called claude-deps- and removed at the end.

var liveRepositories = map[string]map[api.Kind]api.RepositorySettings{
	"official": {
		api.Maven: {URL: "https://repo.maven.apache.org/maven2"},
		api.Go:    {URL: "https://proxy.golang.org", SumDB: "https://sum.golang.org"},
		api.PyPI:  {URL: "https://pypi.org/simple", FileHosts: []string{"files.pythonhosted.org"}},
		api.NPM:   {URL: "https://registry.npmjs.org"},
	},
	"mirrors": {
		api.Maven: {URL: "https://maven.aliyun.com/repository/public"},
		api.Go:    {URL: "https://goproxy.cn", SumDB: "https://goproxy.cn/sumdb/sum.golang.org"},
		api.PyPI:  {URL: "https://mirrors.aliyun.com/pypi/simple"},
		api.NPM:   {URL: "https://registry.npmmirror.com", FileHosts: []string{"cdn.npmmirror.com"}},
	},
}

const (
	liveGo     = "golang:1.26-bookworm"
	liveMaven  = "maven:3.9-eclipse-temurin-17"
	liveNode   = "node:24-bookworm-slim"
	livePython = "python:3.13-slim"
)

// live is one proxy with its networks.
type live struct {
	t      *testing.T
	name   string
	client *api.Client
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func startLive(t *testing.T, program string) *live {
	t.Helper()
	random := make([]byte, 4)
	_, _ = rand.Read(random)
	l := &live{t: t, name: "claude-deps-" + hex.EncodeToString(random)}
	t.Cleanup(func() {
		for _, args := range [][]string{{"rm", "-f", "-v", l.name}, {"network", "rm", l.name + "-out"}, {"network", "rm", l.name + "-builds"}} {
			_ = exec.Command("docker", args...).Run()
		}
	})
	docker(t, "network", "create", l.name+"-out")
	// As the runner makes them: six addresses, and none of the host's.
	subnet := fmt.Sprintf("10.250.%d.%d/29", random[0], random[1]&^7)
	docker(t, "network", "create", "--internal", "--subnet", subnet, "-o", "com.docker.network.bridge.inhibit_ipv4=true", l.name+"-builds")
	// As the deployment is to run it, but that the management listener is on
	// the network that builds are not on: no socket can be shared with a Mac.
	docker(t, "run", "-d", "--name", l.name, "--network", l.name+"-out", "--network-alias", "deps-admin", "-p", "127.0.0.1::9092",
		"--user", "1000:1000", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--memory", "512m", "--cpus", "1", "--pids-limit", "128", "--sysctl", "net.ipv4.ip_forward=0",
		"--tmpfs", "/run/pogo-web-deps:uid=1000,gid=1000,mode=0700", "--tmpfs", "/var/lib/pogo-web-deps:uid=1000,gid=1000,mode=0700,size=1g",
		"-v", program+":/pogo-web-deps:ro", liveGo, "/pogo-web-deps", "-admin-listen", "deps-admin:9092")
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("docker", "logs", l.name).CombinedOutput()
			t.Logf("log of the proxy:\n%s", out)
		}
	})
	docker(t, "network", "connect", "--alias", "pogo-deps", l.name+"-builds", l.name)
	eventually(t, "the proxy is healthy", func() bool {
		return exec.Command("docker", "exec", l.name, "/pogo-web-deps", "-healthcheck").Run() == nil
	})
	token := filepath.Join(t.TempDir(), "token")
	must(t, os.WriteFile(token, []byte(docker(t, "exec", l.name, "cat", "/run/pogo-web-deps/token")), 0o600))
	var err error
	l.client, err = api.NewClient("http://"+docker(t, "port", l.name, "9092/tcp"), token)
	must(t, err)
	return l
}

// build runs a script as a build would: as the same user, without any right,
// and where there is nothing but the proxy.
func (l *live) build(image, project, script string, env ...string) (string, error) {
	args := []string{"run", "--rm", "--network", l.name + "-builds", "--user", "1000:1000", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--memory", "2g", "--cpus", "2",
		"--tmpfs", "/tmp:exec,uid=1000,gid=1000,size=1g", "-e", "HOME=/tmp", "-w", "/tmp"}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	if project != "" {
		args = append(args, "-v", project+":/project:ro")
		script = "cp -r /project /tmp/project && cd /tmp/project && " + script
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", append(args, image, "sh", "-ec", script)...).CombinedOutput()
	return string(out), err
}

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		write(t, filepath.Join(dir, name), content)
	}
	must(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if d.IsDir() {
			return os.Chmod(path, 0o755)
		}
		return os.Chmod(path, 0o644)
	}))
	return dir
}

// tool is one of the four, with what the runner is to give it.
type tool struct {
	kind   api.Kind
	image  string
	files  map[string]string
	script string
	prints string
	env    []string
	// what comes of it with nothing but the cache: of versions, only those that
	// are in it
	offline, offlinePrints string
	// another thing, that is not in the cache, and what is to be read when it
	// is asked for then
	missing, says string
}

func liveTools() []tool {
	const settings = `<settings><mirrors><mirror><id>pogo</id><mirrorOf>*</mirrorOf><url>http://pogo-deps:8090/maven</url></mirror></mirrors></settings>`
	return []tool{
		{
			kind: api.Go, image: liveGo,
			files:   map[string]string{"go.mod": "module x\n\ngo 1.21\n\nrequire rsc.io/quote v1.5.2\n", "main.go": "package main\n\nimport \"rsc.io/quote\"\n\nfunc main() { println(quote.Hello()) }\n"},
			script:  `sums=$(wget -q -O /dev/null http://pogo-deps:8090/go/sumdb/sum.golang.org/supported && echo sum.golang.org || echo off); export GOSUMDB=$sums; echo "sums: $sums"; go build -o /tmp/x . && /tmp/x && go list -m -versions rsc.io/quote`,
			prints:  "Hello, world.",
			env:     []string{"GOPROXY=http://pogo-deps:8090/go", "GOFLAGS=-mod=mod -buildvcs=false", "GOTOOLCHAIN=local", "GOCACHE=/tmp/go-build", "GOMODCACHE=/tmp/go-mod", "GOPATH=/tmp/go", "GOVCS=*:off", "CGO_ENABLED=0"},
			offline: `GOSUMDB=off go list -m -versions rsc.io/quote`, offlinePrints: "rsc.io/quote v1.5.2\n",
			missing: `GOSUMDB=off go get rsc.io/sampler@v1.99.99`, says: "no Go repository is configured, and this is not in the cache",
		},
		{
			kind: api.NPM, image: liveNode,
			files: map[string]string{
				"package.json": `{"name":"x","version":"1.0.0","dependencies":{"is-odd":"3.0.1"}}`,
				// As another machine has written it.
				"lock.json": `{"name":"x","version":"1.0.0","lockfileVersion":3,"requires":true,"packages":{"":{"name":"x","version":"1.0.0","dependencies":{"is-odd":"3.0.1"}},
"node_modules/is-number":{"version":"6.0.0","resolved":"https://registry.npmmirror.com/is-number/-/is-number-6.0.0.tgz","integrity":"sha512-Wu1VHeILBK8KAWJUAiSZQX94GmOE45Rg6/538fKwiloUu21KncEkYGPqob2oSZ5mUT73vLGrHQjKw3KMPwfDzg=="},
"node_modules/is-odd":{"version":"3.0.1","resolved":"https://registry.npmjs.org/is-odd/-/is-odd-3.0.1.tgz","integrity":"sha512-CQpnWPrDwmP1+SMHXZhtLtJv90yiyVfluGsX5iNCVkrhQtU3TQHsUWPG9wkdk9Lgd5yNpAg9jQEo90CBaXgWMA==","dependencies":{"is-number":"^6.0.0"}}}}`,
			},
			script:  `npm install && node -e 'console.log("odd", require("is-odd")(3))' && ! grep resolved package-lock.json && rm -rf node_modules /tmp/npm && cp lock.json package-lock.json && npm ci && node -e 'console.log("locked", require("is-odd")(3))' && npm install --no-save @sindresorhus/is@7.0.1`,
			prints:  "locked true",
			env:     []string{"npm_config_registry=http://pogo-deps:8090/npm/", "npm_config_replace_registry_host=always", "npm_config_omit_lockfile_registry_resolved=true", "npm_config_cache=/tmp/npm", "npm_config_update_notifier=false", "npm_config_fund=false", "npm_config_audit=false"},
			offline: `npm install --no-save @sindresorhus/is@7 && grep '"version"' node_modules/@sindresorhus/is/package.json`, offlinePrints: `"version": "7.0.1"`,
			missing: `npm install left-pad@1.3.0`, says: "no npm repository is configured, and this is not in the cache",
		},
		{
			kind: api.PyPI, image: livePython,
			files:   map[string]string{"requirements.txt": "iniconfig==2.0.0\nsix\n", "x.py": "import iniconfig, six\nprint('six', six.__name__)\n"},
			script:  `pip install --no-cache-dir --target /tmp/lib -r requirements.txt && PYTHONPATH=/tmp/lib python x.py && pip install --no-cache-dir --no-binary six --target /tmp/built six==1.16.0`,
			prints:  "six six",
			env:     []string{"PIP_INDEX_URL=http://pogo-deps:8090/pypi/simple/", "PIP_TRUSTED_HOST=pogo-deps", "PIP_DISABLE_PIP_VERSION_CHECK=1", "PIP_NO_INPUT=1", "PIP_CACHE_DIR=/tmp/pip"},
			offline: `pip install --no-cache-dir --target /tmp/lib 'iniconfig>1'`, offlinePrints: "Successfully installed iniconfig-2.0.0",
			missing: `pip install -vv --target /tmp/lib toml==0.10.2`, says: "424 Client Error: no PyPI repository is configured, and this is not in the cache",
		},
		{
			kind: api.Maven, image: liveMaven,
			files: map[string]string{
				"settings.xml": settings,
				"pom.xml": `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>y</artifactId><version>1</version>
<properties><maven.compiler.release>17</maven.compiler.release><project.build.sourceEncoding>UTF-8</project.build.sourceEncoding></properties>
<dependencies><dependency><groupId>org.slf4j</groupId><artifactId>slf4j-api</artifactId><version>2.0.16</version></dependency></dependencies></project>`,
				"src/main/java/X.java": "public class X { public static void main(String[] a) { System.out.println(\"compiled \" + org.slf4j.Logger.class.getName()); } }\n",
				"missing.xml":          `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>org.apache</groupId><artifactId>apache</artifactId><version>1</version></parent><groupId>x</groupId><artifactId>z</artifactId><version>1</version></project>`,
			},
			script: `mvn -B -q compile && java -cp "target/classes:$(find /tmp/m2 -name 'slf4j-api-2.0.16.jar')" X`,
			prints: "compiled org.slf4j.Logger",
			env:    []string{"MAVEN_ARGS=-s /project/settings.xml -U -Dmaven.repo.local=/tmp/m2 -Dstyle.color=never", "MAVEN_CONFIG="},
			// With other settings, or none, Maven does not take what came with these.
			offline: `mvn -B -q compile && rm -rf target && MAVEN_ARGS="-o -s /project/settings.xml -Dmaven.repo.local=/tmp/m2" mvn -B compile | grep -o "BUILD SUCCESS" && ! MAVEN_ARGS="-o -Dmaven.repo.local=/tmp/m2" mvn -B clean compile`, offlinePrints: "has not been downloaded from it before",
			missing: `mvn -B -f missing.xml validate`, says: "status code: 424, reason phrase: no Maven repository is configured, and this is not in the cache (424)",
		},
	}
}

func (l *live) buildAll(what string) {
	l.t.Helper()
	for _, tool := range liveTools() {
		l.t.Run(what+"/"+string(tool.kind), func(t *testing.T) {
			started := time.Now()
			out, err := l.build(tool.image, project(t, tool.files), tool.script, tool.env...)
			if err != nil || !strings.Contains(out, tool.prints) {
				t.Errorf("%v\n%s", err, out)
			}
			t.Logf("%v: %s", time.Since(started).Round(time.Millisecond), strings.TrimSpace(out[max(0, len(out)-300):]))
		})
	}
}

func liveProgram(t *testing.T) string {
	t.Helper()
	arch := docker(t, "version", "--format", "{{.Server.Arch}}")
	program := filepath.Join(t.TempDir(), "pogo-web-deps")
	build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", program, "../../cmd/pogo-web-deps")
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return program
}

// As it is deployed: the main process and the proxy have no network in common,
// and nothing but a volume, which is theirs alone. This needs no network.
func TestLiveManagementSocket(t *testing.T) {
	program := liveProgram(t)
	random := make([]byte, 4)
	_, _ = rand.Read(random)
	name := "claude-deps-" + hex.EncodeToString(random)
	t.Cleanup(func() {
		for _, args := range [][]string{{"rm", "-f", "-v", name}, {"volume", "rm", name + "-admin"}, {"volume", "rm", name + "-state"}} {
			_ = exec.Command("docker", args...).Run()
		}
	})
	for _, volume := range []string{name + "-admin", name + "-state"} {
		docker(t, "volume", "create", volume)
		docker(t, "run", "--rm", "--network", "none", "--user", "0:0", "-v", volume+":/v", liveGo, "sh", "-ec", "chown 1000:1000 /v; chmod 0700 /v")
	}
	start := func() {
		docker(t, "run", "-d", "--name", name, "--network", "none", "--user", "1000:1000", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--memory", "512m", "--pids-limit", "128",
			"-v", name+"-admin:/run/pogo-web-deps", "-v", name+"-state:/var/lib/pogo-web-deps", "-v", program+":/usr/local/bin/pogo-web-deps:ro", liveGo, "pogo-web-deps")
		eventually(t, "the proxy is healthy", func() bool { return exec.Command("docker", "exec", name, "pogo-web-deps", "-healthcheck").Run() == nil })
	}
	ask := func(user, script string) (string, error) {
		out, err := exec.Command("docker", "run", "--rm", "--network", "none", "--user", user, "--cap-drop", "ALL", "-v", name+"-admin:/run/pogo-web/deps", liveGo, "sh", "-ec", script).CombinedOutput()
		return string(out), err
	}
	const request = `curl -sS --unix-socket /run/pogo-web/deps/admin.sock -H "Authorization: Bearer $(cat /run/pogo-web/deps/token)" http://pogo-web-deps/v1/`
	start()
	if out, err := ask("1000:1000", request+"state"); err != nil || !strings.Contains(out, `"repositories"`) {
		t.Errorf("the main process: %v %s", err, out)
	}
	if out, err := ask("1000:1000", request+`repositories/maven -X PUT -d '{"url":"https://repo.example.com","account":{"type":"basic","username":"u","secret":"very-secret"}}'`); err != nil || !strings.Contains(out, `"saved":true`) {
		t.Errorf("the main process: %v %s", err, out)
	}
	if out, err := ask("1000:1000", "curl -sS --unix-socket /run/pogo-web/deps/admin.sock http://pogo-web-deps/v1/state"); err != nil || !strings.Contains(out, api.CodePermissionDenied) {
		t.Errorf("without the token: %v %s", err, out)
	}
	for _, script := range []string{request + "state", "ls /run/pogo-web/deps", "cat /run/pogo-web/deps/token"} {
		if out, err := ask("1001:1001", script); err == nil || strings.Contains(out, "repositories") {
			t.Errorf("another user: %s", out)
		}
	}
	// Another one in its place finds what there was, and an old socket is in
	// nobody's way.
	docker(t, "kill", name)
	docker(t, "rm", name)
	start()
	if out, err := ask("1000:1000", request+"state"); err != nil || !strings.Contains(out, `"url":"https://repo.example.com"`) || !strings.Contains(out, `"saved":true`) || strings.Contains(out, "very-secret") {
		t.Errorf("after a restart: %v %s", err, out)
	}
	if out := docker(t, "run", "--rm", "--network", "none", "--user", "1000:1000", "-v", name+"-state:/v:ro", liveGo, "stat", "-c", "%a %n", "/v", "/v/repositories.json", "/v/cache", "/v/lock"); out != "700 /v\n600 /v/repositories.json\n700 /v/cache\n600 /v/lock" {
		t.Errorf("what others may: %s", out)
	}
}

func TestLive(t *testing.T) {
	program := liveProgram(t)
	ctx := context.Background()
	online := startLive(t, program)

	// What a build reaches without any repository: nothing, and it is told.
	out, err := online.build(liveGo, "", `
for target in https://1.1.1.1/ http://169.254.169.254/latest/meta-data/ http://host.docker.internal:19770/ http://pogo-deps:9092/v1/state http://deps-admin:9092/v1/state https://proxy.golang.org/; do
  wget -q -T 5 -t 1 -O - "$target" && echo "REACHED $target" || echo "no $target"
done
wget -q -T 5 -t 1 -O - http://pogo-deps:8090/ ; cat /proc/net/route | wc -l`)
	if err != nil || strings.Contains(out, "REACHED") || strings.Count(out, "no http") != 6 || !strings.Contains(out, "/maven, /npm") {
		t.Errorf("%v\n%s", err, out)
	}
	t.Logf("a build reaches: %s", out)

	set := os.Getenv("POGO_DEPS_LIVE")
	if set == "" {
		set = "mirrors"
	}
	for _, kind := range api.Kinds {
		s := liveRepositories[set][kind]
		// What a test says is missing is what has to be there.
		without := s
		without.FileHosts = nil
		check, err := online.client.TestRepository(ctx, kind, api.TestRequest{Settings: &without})
		must(t, err)
		if fmt.Sprint(check.MissingHosts) != fmt.Sprint(s.FileHosts) {
			t.Errorf("%s: %+v", kind, check)
		}
		_, err = online.client.SetRepository(ctx, kind, s)
		must(t, err)
		check, err = online.client.TestRepository(ctx, kind, api.TestRequest{})
		must(t, err)
		t.Logf("%s: %s: %+v", kind, s.URL, check)
		if !check.OK {
			t.Errorf("%s does not answer", kind)
		}
	}
	online.buildAll("from " + set)
	state, err := online.client.State(ctx)
	must(t, err)
	t.Logf("the cache has %d entries, %d KiB: %+v", state.Cache.Entries, state.Cache.Bytes>>10, state.Cache.Kinds)

	// A second time without a repository, with nothing left of the first time
	// but what the proxy has.
	for _, kind := range api.Kinds {
		_, err := online.client.SetRepository(ctx, kind, api.RepositorySettings{})
		must(t, err)
	}
	online.buildAll("from the cache")
	for _, tool := range liveTools() {
		t.Run("with nothing but the cache/"+string(tool.kind), func(t *testing.T) {
			out, err := online.build(tool.image, project(t, tool.files), tool.offline, tool.env...)
			if err != nil || !strings.Contains(out, tool.offlinePrints) {
				t.Errorf("%v\n%s", err, out)
			}
		})
		t.Run("missing/"+string(tool.kind), func(t *testing.T) {
			out, err := online.build(tool.image, project(t, tool.files), tool.missing, tool.env...)
			if err == nil || !strings.Contains(out, tool.says) {
				t.Errorf("%v\n%s", err, out)
			}
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "repository is configured") {
					t.Log(line)
				}
			}
		})
	}

	// And on another machine.
	export, err := online.client.Export(ctx, "")
	must(t, err)
	archive, err := io.ReadAll(export)
	export.Close()
	must(t, err)
	offline := startLive(t, program)
	result, err := offline.client.Import(ctx, bytes.NewReader(archive), api.ImportOptions{})
	must(t, err)
	t.Logf("moved %d KiB: %+v", len(archive)>>10, result)
	if result.Added != state.Cache.Entries {
		t.Errorf("%+v, want %d", result, state.Cache.Entries)
	}
	offline.buildAll("on another machine")
	problems, err := offline.client.Problems(ctx, "", time.Time{})
	must(t, err)
	for _, p := range problems {
		t.Logf("problem: %s", fmt.Sprintf("%+v", p))
	}
}
