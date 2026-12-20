package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// dockerRecorder keeps every request the runner sends to Docker, in order, as
// one readable line each: the method and path, then the JSON body or a listing
// of the archive. It changes nothing.
type dockerRecorder struct {
	mu    sync.Mutex
	next  http.RoundTripper
	lines []string
}

func recordDocker(r *DockerRunner) *dockerRecorder {
	recorder := &dockerRecorder{next: r.http.Transport}
	r.http.Transport = recorder
	return recorder
}

func (d *dockerRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	line := req.Method + " " + req.URL.RequestURI()
	if req.Body != nil {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
		if req.Header.Get("Content-Type") == "application/x-tar" {
			line += " " + listArchive(body)
		} else if len(body) > 0 {
			line += " " + string(body)
		}
	}
	d.mu.Lock()
	d.lines = append(d.lines, line)
	d.mu.Unlock()
	return d.next.RoundTrip(req)
}

func (d *dockerRecorder) take() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	lines := d.lines
	d.lines = nil
	return lines
}

func listArchive(data []byte) string {
	var entries []string
	reader := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "invalid archive"
		}
		content, _ := io.ReadAll(reader)
		entries = append(entries, fmt.Sprintf("%s type=%c mode=%o owner=%d:%d mtime=%d %s", h.Name, h.Typeflag, h.Mode, h.Uid, h.Gid, h.ModTime.Unix(), content))
	}
	sort.Strings(entries) // the control archive is built from a map
	return "tar[" + strings.Join(entries, "; ") + "]"
}

var volatileText = regexp.MustCompile(`"expires_at":\d+`)

// legacyText makes one recorded line comparable: the supervisor and the volume
// initializer are pinned by digest, and the lease time is blanked.
func legacyText(line string) string {
	for name, script := range map[string]string{"supervisor": pythonSupervisor, "initializer": initializeVolumeRoots, "renewal": "import os; os.replace('/run/pogo-control/lease.next', '/run/pogo-control/lease.json')"} {
		encoded, _ := json.Marshal(script)
		sum := sha256.Sum256([]byte(script))
		line = strings.ReplaceAll(line, string(encoded), `"<`+name+" "+hex.EncodeToString(sum[:])[:16]+`>"`)
	}
	return volatileText.ReplaceAllString(line, `"expires_at":<time>`)
}

// A website that uses nothing from the Web 服务 contract must be run exactly as
// before: the same Docker requests in the same order, byte for byte, with the
// same supervisor. The expectations below were recorded from r79.
func TestLegacyWebsitesSendExactlyTheSameDockerRequests(t *testing.T) {
	for _, tc := range []struct {
		name string
		rec  func(*DockerRunner, *fakeDocker) Record
		file string
		want []string
	}{
		{"python-web without runtime settings", func(*DockerRunner, *fakeDocker) Record { return runnerRecord() }, "app.py", legacyPythonRequests},
		{"node-web with runtime settings", func(r *DockerRunner, f *fakeDocker) Record {
			enableFakeNode(r, f)
			rec := runnerRecord()
			rec.ServiceID = "service-node"
			rec.Spec.Profile, rec.Spec.StartArgv = "node-web", []string{"node", "app.js", "{{HOST}}", "{{PORT}}"}
			rec.Runtime = RuntimeConfig{InternalPort: 9234, CPUs: 1.5, MemoryMiB: 768}
			return rec
		}, "app.js", legacyNodeRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, f := newFakeDocker(t)
			rec := tc.rec(r, f)
			recorder := recordDocker(r)
			var got []string
			step := func(name string) {
				got = append(got, "# "+name)
				for _, line := range recorder.take() {
					got = append(got, legacyText(line))
				}
			}
			ctx := context.Background()
			instance, err := r.Start(ctx, Launch{Record: rec, Archive: legacySnapshot(t, tc.file, "pass")})
			if err != nil {
				t.Fatal(err)
			}
			rec.Instance = instance
			step("start")
			status, err := r.Inspect(ctx, rec)
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(status)
			step("inspect")
			rec.LeaseExpiresAt = time.Now().Add(time.Hour)
			if err := r.Renew(ctx, rec); err != nil {
				t.Fatal(err)
			}
			// Renewal first measures the owner's storage in helpers whose names
			// and order vary; only the renewal itself is compared.
			var renewal []string
			for _, line := range recorder.take() {
				if strings.Contains(line, "/run/pogo-control") || strings.Contains(line, "lease.next") || strings.Contains(line, "exec-one") {
					renewal = append(renewal, legacyText(line))
				}
			}
			got = append(append(got, "# renew"), renewal...)
			if _, err := r.Logs(ctx, rec, "", 64); err != nil {
				t.Fatal(err)
			}
			step("logs")
			if err := r.Stop(ctx, rec); err != nil {
				t.Fatal(err)
			}
			step("stop")
			if text := string(encoded); text != `{"running":true,"exists":true,"exit_code":0,"instance":`+mustJSON(t, instance)+`}` {
				t.Errorf("legacy status JSON changed: %s", text)
			}
			for i := 0; i < len(got) || i < len(tc.want); i++ {
				var a, b string
				if i < len(got) {
					a = got[i]
				}
				if i < len(tc.want) {
					b = tc.want[i]
				}
				if a != b {
					t.Fatalf("legacy Docker request %d changed\n got %s\nwant %s", i, a, b)
				}
			}
		})
	}
}

// legacySnapshot is a snapshot as r79 wrote it: plain 0644 files without dates.
func legacySnapshot(t *testing.T, name, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(content))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var legacyPythonRequests = strings.Split(strings.TrimSpace(`
# start
GET /v1.48/images/sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/json
GET /v1.48/containers/gateway/json
GET /v1.48/networks/edge-id
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1/json
GET /v1.48/networks/qa-web-e10118310087f7abba06-g1-net
POST /v1.48/networks/create {"Driver":"bridge","Internal":true,"Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.service":"service-one","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"Name":"qa-web-e10118310087f7abba06-g1-net"}
GET /v1.48/volumes/qa-web-e10118310087f7abba06-g1-work
POST /v1.48/volumes/create {"Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.service":"service-one","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"Name":"qa-web-e10118310087f7abba06-g1-work"}
GET /v1.48/volumes/qa-web-e10118310087f7abba06-g1-ctl
POST /v1.48/volumes/create {"Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.service":"service-one","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"Name":"qa-web-e10118310087f7abba06-g1-ctl"}
GET /v1.48/volumes/qa-web-e10118310087f7abba06-data
POST /v1.48/volumes/create {"Labels":{"pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.service":"service-one","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d"},"Name":"qa-web-e10118310087f7abba06-data"}
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1-init/json
POST /v1.48/containers/create?name=qa-web-e10118310087f7abba06-g1-init {"Cmd":[],"Entrypoint":["/opt/venv/bin/python3","-I","-c","<initializer 4b0b14874ffb6360>"],"HostConfig":{"CapAdd":["CHOWN"],"CapDrop":["ALL"],"LogConfig":{"Config":{"max-file":"1","max-size":"64k"},"Type":"json-file"},"Memory":67108864,"Mounts":[{"ReadOnly":false,"Source":"qa-web-e10118310087f7abba06-g1-work","Target":"/workspace","Type":"volume","VolumeOptions":{"NoCopy":true}},{"ReadOnly":false,"Source":"qa-web-e10118310087f7abba06-data","Target":"/data","Type":"volume","VolumeOptions":{"NoCopy":true}}],"NanoCpus":1000000000,"NetworkMode":"none","PidsLimit":16,"ReadonlyRootfs":true,"SecurityOpt":["no-new-privileges:true"]},"Image":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.role":"volume-init","pogo.web.service":"service-one","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"User":"0:0","WorkingDir":"/"}
POST /v1.48/containers/qa-web-e10118310087f7abba06-g1-init/start
POST /v1.48/containers/qa-web-e10118310087f7abba06-g1-init/wait?condition=not-running
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1-init/json
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1-init/json
DELETE /v1.48/containers/qa-web-e10118310087f7abba06-g1-init?v=false
POST /v1.48/networks/qa-web-e10118310087f7abba06-g1-net/connect {"Container":"gateway","EndpointConfig":{"GwPriority":0}}
POST /v1.48/containers/create?name=qa-web-e10118310087f7abba06-g1 {"Cmd":[],"Entrypoint":["/opt/venv/bin/python3","-I","-c","<supervisor 2dd2312c5fe9c4b4>"],"Env":["HOST=0.0.0.0","PORT=8080","HOME=/tmp","PYTHONUNBUFFERED=1","POGO_DATA_DIR=/data","PATH=/opt/venv/bin:/usr/local/bin:/usr/bin:/bin"],"HostConfig":{"CapAdd":["SETUID","SETGID"],"CapDrop":["ALL"],"LogConfig":{"Config":{"max-file":"1","max-size":"10m"},"Type":"json-file"},"Memory":536870912,"Mounts":[{"ReadOnly":false,"Source":"qa-web-e10118310087f7abba06-g1-work","Target":"/workspace","Type":"volume","VolumeOptions":{"NoCopy":true}},{"ReadOnly":false,"Source":"qa-web-e10118310087f7abba06-g1-ctl","Target":"/run/pogo-control","Type":"volume","VolumeOptions":{"NoCopy":true}},{"ReadOnly":false,"Source":"qa-web-e10118310087f7abba06-data","Target":"/data","Type":"volume","VolumeOptions":{"NoCopy":true}}],"NanoCpus":1000000000,"NetworkMode":"qa-web-e10118310087f7abba06-g1-net","PidsLimit":128,"ReadonlyRootfs":true,"SecurityOpt":["no-new-privileges:true"],"Tmpfs":{"/tmp":"rw,nosuid,nodev,size=1g,mode=1777"}},"Image":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.service":"service-one","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"NetworkingConfig":{"EndpointsConfig":{"qa-web-e10118310087f7abba06-g1-net":{"GwPriority":0}}},"User":"0:0","WorkingDir":"/workspace"}
PUT /v1.48/containers/qa-web-e10118310087f7abba06-g1/archive?copyUIDGID=false&path=%2Fworkspace tar[. type=5 mode=755 owner=1000:1000 mtime=0 ; app.py type=0 mode=644 owner=1000:1000 mtime=0 pass]
PUT /v1.48/containers/qa-web-e10118310087f7abba06-g1/archive?copyUIDGID=false&path=%2Fdata tar[. type=5 mode=755 owner=1000:1000 mtime=0 ]
PUT /v1.48/containers/qa-web-e10118310087f7abba06-g1/archive?copyUIDGID=false&path=%2Frun%2Fpogo-control tar[. type=5 mode=755 owner=0:0 mtime=0 ; config.json type=0 mode=444 owner=0:0 mtime=0 {"argv":["/opt/venv/bin/python3","app.py"]}; lease.json type=0 mode=444 owner=0:0 mtime=0 {"expires_at":<time>}]
POST /v1.48/containers/qa-web-e10118310087f7abba06-g1/start
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1/json
# inspect
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1/json
GET /v1.48/networks/qa-web-e10118310087f7abba06-g1-net
GET /v1.48/containers/gateway/json
GET /v1.48/networks/edge-id
# renew
PUT /v1.48/containers/qa-web-e10118310087f7abba06-g1/archive?copyUIDGID=false&path=%2Frun%2Fpogo-control tar[. type=5 mode=755 owner=0:0 mtime=0 ; lease.next type=0 mode=444 owner=0:0 mtime=0 {"expires_at":<time>}]
POST /v1.48/containers/qa-web-e10118310087f7abba06-g1/exec {"AttachStderr":true,"AttachStdout":true,"Cmd":["/opt/venv/bin/python3","-I","-c","<renewal b3ec53413f4e242b>"],"User":"0:0"}
POST /v1.48/exec/exec-one/start {"Detach":false,"Tty":false}
GET /v1.48/exec/exec-one/json
# logs
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1/json
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1/logs?stdout=1&stderr=1&tail=all
# stop
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1-init/json
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1/json
POST /v1.48/containers/qa-web-e10118310087f7abba06-g1/stop?t=10
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1/json
GET /v1.48/containers/qa-web-e10118310087f7abba06-g1/logs?stdout=1&stderr=1&tail=all
DELETE /v1.48/containers/qa-web-e10118310087f7abba06-g1?v=false
GET /v1.48/networks/qa-web-e10118310087f7abba06-g1-net
POST /v1.48/networks/qa-web-e10118310087f7abba06-g1-net/disconnect {"Container":"gateway","Force":true}
DELETE /v1.48/networks/qa-web-e10118310087f7abba06-g1-net
GET /v1.48/volumes/qa-web-e10118310087f7abba06-g1-work
DELETE /v1.48/volumes/qa-web-e10118310087f7abba06-g1-work
GET /v1.48/volumes/qa-web-e10118310087f7abba06-g1-ctl
DELETE /v1.48/volumes/qa-web-e10118310087f7abba06-g1-ctl
`), "\n")

var legacyNodeRequests = strings.Split(strings.TrimSpace(`
# start
GET /v1.48/images/sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/json
GET /v1.48/images/sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/json
GET /v1.48/containers/gateway/json
GET /v1.48/networks/edge-id
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/json
GET /v1.48/networks/qa-web-2b7df53715d7f88a7769-g1-net
POST /v1.48/networks/create {"Driver":"bridge","Internal":true,"Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.runtime":"8ad7d34a1e571f6ab99b0d54f336fc48cd336c8fcc9b982b007ca8cec3e4c7cd","pogo.web.service":"service-node","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"Name":"qa-web-2b7df53715d7f88a7769-g1-net"}
GET /v1.48/volumes/qa-web-2b7df53715d7f88a7769-g1-work
POST /v1.48/volumes/create {"Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.runtime":"8ad7d34a1e571f6ab99b0d54f336fc48cd336c8fcc9b982b007ca8cec3e4c7cd","pogo.web.service":"service-node","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"Name":"qa-web-2b7df53715d7f88a7769-g1-work"}
GET /v1.48/volumes/qa-web-2b7df53715d7f88a7769-g1-ctl
POST /v1.48/volumes/create {"Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.runtime":"8ad7d34a1e571f6ab99b0d54f336fc48cd336c8fcc9b982b007ca8cec3e4c7cd","pogo.web.service":"service-node","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"Name":"qa-web-2b7df53715d7f88a7769-g1-ctl"}
GET /v1.48/volumes/qa-web-2b7df53715d7f88a7769-data
POST /v1.48/volumes/create {"Labels":{"pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.service":"service-node","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d"},"Name":"qa-web-2b7df53715d7f88a7769-data"}
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1-init/json
POST /v1.48/containers/create?name=qa-web-2b7df53715d7f88a7769-g1-init {"Cmd":[],"Entrypoint":["/opt/venv/bin/python3","-I","-c","<initializer 4b0b14874ffb6360>"],"HostConfig":{"CapAdd":["CHOWN"],"CapDrop":["ALL"],"LogConfig":{"Config":{"max-file":"1","max-size":"64k"},"Type":"json-file"},"Memory":67108864,"Mounts":[{"ReadOnly":false,"Source":"qa-web-2b7df53715d7f88a7769-g1-work","Target":"/workspace","Type":"volume","VolumeOptions":{"NoCopy":true}},{"ReadOnly":false,"Source":"qa-web-2b7df53715d7f88a7769-data","Target":"/data","Type":"volume","VolumeOptions":{"NoCopy":true}}],"NanoCpus":1000000000,"NetworkMode":"none","PidsLimit":16,"ReadonlyRootfs":true,"SecurityOpt":["no-new-privileges:true"]},"Image":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.role":"volume-init","pogo.web.runtime":"8ad7d34a1e571f6ab99b0d54f336fc48cd336c8fcc9b982b007ca8cec3e4c7cd","pogo.web.service":"service-node","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"User":"0:0","WorkingDir":"/"}
POST /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1-init/start
POST /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1-init/wait?condition=not-running
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1-init/json
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1-init/json
DELETE /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1-init?v=false
POST /v1.48/networks/qa-web-2b7df53715d7f88a7769-g1-net/connect {"Container":"gateway","EndpointConfig":{"GwPriority":0}}
POST /v1.48/containers/create?name=qa-web-2b7df53715d7f88a7769-g1 {"Cmd":[],"Entrypoint":["/usr/bin/python3","-I","-c","<supervisor 2dd2312c5fe9c4b4>"],"Env":["HOST=0.0.0.0","PORT=9234","HOME=/tmp","PYTHONUNBUFFERED=1","POGO_DATA_DIR=/data","PATH=/opt/venv/bin:/usr/local/bin:/usr/bin:/bin"],"HostConfig":{"CapAdd":["SETUID","SETGID"],"CapDrop":["ALL"],"LogConfig":{"Config":{"max-file":"1","max-size":"10m"},"Type":"json-file"},"Memory":805306368,"Mounts":[{"ReadOnly":false,"Source":"qa-web-2b7df53715d7f88a7769-g1-work","Target":"/workspace","Type":"volume","VolumeOptions":{"NoCopy":true}},{"ReadOnly":false,"Source":"qa-web-2b7df53715d7f88a7769-g1-ctl","Target":"/run/pogo-control","Type":"volume","VolumeOptions":{"NoCopy":true}},{"ReadOnly":false,"Source":"qa-web-2b7df53715d7f88a7769-data","Target":"/data","Type":"volume","VolumeOptions":{"NoCopy":true}}],"NanoCpus":1500000000,"NetworkMode":"qa-web-2b7df53715d7f88a7769-g1-net","PidsLimit":128,"ReadonlyRootfs":true,"SecurityOpt":["no-new-privileges:true"],"Tmpfs":{"/tmp":"rw,nosuid,nodev,size=1g,mode=1777"}},"Image":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","Labels":{"pogo.web.generation":"1","pogo.web.installation":"qa-install","pogo.web.managed":"true","pogo.web.owner":"708647270d38e25a28b336575c03d3ef39c1c85f4fe15c98c9695a163368d183","pogo.web.runtime":"8ad7d34a1e571f6ab99b0d54f336fc48cd336c8fcc9b982b007ca8cec3e4c7cd","pogo.web.service":"service-node","pogo.web.session":"d93472bc657326043d08050922cf2bae9dcef4f7f38f23a7da2f2e46f878ab9d","pogo.web.spec":"spec-one"},"NetworkingConfig":{"EndpointsConfig":{"qa-web-2b7df53715d7f88a7769-g1-net":{"GwPriority":0}}},"User":"0:0","WorkingDir":"/workspace"}
PUT /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/archive?copyUIDGID=false&path=%2Fworkspace tar[. type=5 mode=755 owner=1000:1000 mtime=0 ; app.js type=0 mode=644 owner=1000:1000 mtime=0 pass]
PUT /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/archive?copyUIDGID=false&path=%2Fdata tar[. type=5 mode=755 owner=1000:1000 mtime=0 ]
PUT /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/archive?copyUIDGID=false&path=%2Frun%2Fpogo-control tar[. type=5 mode=755 owner=0:0 mtime=0 ; config.json type=0 mode=444 owner=0:0 mtime=0 {"argv":["/usr/local/bin/node","app.js","0.0.0.0","9234"]}; lease.json type=0 mode=444 owner=0:0 mtime=0 {"expires_at":<time>}]
POST /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/start
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/json
# inspect
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/json
GET /v1.48/networks/qa-web-2b7df53715d7f88a7769-g1-net
GET /v1.48/containers/gateway/json
GET /v1.48/networks/edge-id
# renew
PUT /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/archive?copyUIDGID=false&path=%2Frun%2Fpogo-control tar[. type=5 mode=755 owner=0:0 mtime=0 ; lease.next type=0 mode=444 owner=0:0 mtime=0 {"expires_at":<time>}]
POST /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/exec {"AttachStderr":true,"AttachStdout":true,"Cmd":["/usr/bin/python3","-I","-c","<renewal b3ec53413f4e242b>"],"User":"0:0"}
POST /v1.48/exec/exec-one/start {"Detach":false,"Tty":false}
GET /v1.48/exec/exec-one/json
# logs
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/json
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/logs?stdout=1&stderr=1&tail=all
# stop
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1-init/json
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/json
POST /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/stop?t=10
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/json
GET /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1/logs?stdout=1&stderr=1&tail=all
DELETE /v1.48/containers/qa-web-2b7df53715d7f88a7769-g1?v=false
GET /v1.48/networks/qa-web-2b7df53715d7f88a7769-g1-net
POST /v1.48/networks/qa-web-2b7df53715d7f88a7769-g1-net/disconnect {"Container":"gateway","Force":true}
DELETE /v1.48/networks/qa-web-2b7df53715d7f88a7769-g1-net
GET /v1.48/volumes/qa-web-2b7df53715d7f88a7769-g1-work
DELETE /v1.48/volumes/qa-web-2b7df53715d7f88a7769-g1-work
GET /v1.48/volumes/qa-web-2b7df53715d7f88a7769-g1-ctl
DELETE /v1.48/volumes/qa-web-2b7df53715d7f88a7769-g1-ctl
`), "\n")
