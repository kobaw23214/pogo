package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	goBuildImage   = "sha256:6060606060606060606060606060606060606060606060606060606060606060"
	javaBuildImage = "sha256:1818181818181818181818181818181818181818181818181818181818181818"
	nodeBuildImage = "sha256:2424242424242424242424242424242424242424242424242424242424242424"

	goBuildEntry   = `{"profile":"go-web","version":"1.26","build_image":"` + goBuildImage + `","run_image":"sha256:5555555555555555555555555555555555555555555555555555555555555555","supervisor_python":"/usr/bin/python3","run_commands":["{{ARTIFACT}}","./app"],"build_commands":["go","make"],"default_start":["{{ARTIFACT}}"]}`
	javaBuildEntry = `{"profile":"java-web","version":"17","build_image":"` + javaBuildImage + `","run_image":"` + registryJavaImage + `","supervisor_python":"/usr/bin/python3","run_commands":["java"],"build_commands":["mvn"],"port_env":["SERVER_PORT"],"default_pids":384}`
	nodeBuildEntry = `{"profile":"node-web","version":"24","build_image":"` + nodeBuildImage + `","supervisor_python":"/usr/bin/python3","run_commands":["node"],"build_commands":["npm"]}`
)

// fakeBuilds is a Docker that runs builds: what a step does, and what the
// helpers find, is the test's to say. Everything else is the other fake's.
type fakeBuilds struct {
	*fakeDocker
	t  *testing.T
	mu sync.Mutex // of the rest; never held while the other's is taken

	made    map[string]*fakeBuildContainer // also those that were removed
	ever    []*fakeBuildContainer          // also those whose name another took
	here    map[string]bool
	volumes map[string]map[string]string
	order   []string // creations, starts and removals

	step    func(c *fakeBuildContainer) int
	collect func(config map[string]any) (int, any)
	kept    map[string]string // the files of a result, by their names in it
	launch  func(config map[string]any) (int, any)
	reports func(config map[string]any) (map[string]string, any)
	watch   func(c *fakeBuildContainer) // writes readings until it returns

	refuse      func(method, endpoint string) int // a status that is not a success
	paths       map[string]string                 // "dir", "file", "link" inside the source
	startError  string
	putDelay    chan struct{}
	imagesGone  map[string]bool
	volumeInUse map[string]bool
	trees       map[string]*fakeTree // in volumes, as a reader finds them
	cpus        int

	networks map[string]*fakeBuildNetwork
	proxy    *fakeProxy        // the dependency proxy, by the name "deps"
	subnets  func(string) bool // whether others have taken one
}

type fakeProxy struct {
	id      string
	running bool
}

// fakeBuildNetwork is a network of a build, and the containers that are on it
// besides its steps.
type fakeBuildNetwork struct {
	id      string
	body    map[string]any
	labels  map[string]string
	members map[string]map[string]any
}

type fakeBuildContainer struct {
	f       *fakeBuilds
	name    string
	labels  map[string]string
	body    map[string]any
	started bool
	running bool
	exit    int
	oom     bool
	log     []byte
	killed  chan struct{}
	changed chan struct{}
	source  []byte            // what was put into it
	put     map[string][]byte // what was put into a step, by where
	content map[string]string
	archive map[string][]byte // of paths in a step
}

func (c *fakeBuildContainer) lock() func() { c.f.mu.Lock(); return c.f.mu.Unlock }

func (c *fakeBuildContainer) update(change func()) {
	defer c.lock()()
	change()
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *fakeBuildContainer) print(format string, args ...any) {
	c.update(func() { c.log = append(c.log, dockerFrame(1, fmt.Sprintf(format, args...))...) })
}

func (c *fakeBuildContainer) end(exit int) {
	c.update(func() {
		if c.running {
			c.running, c.exit = false, exit
		}
	})
}

func (c *fakeBuildContainer) argv() []string {
	return append(stringsOf(c.body["Entrypoint"]), stringsOf(c.body["Cmd"])...)
}

func (c *fakeBuildContainer) host() map[string]any { return c.body["HostConfig"].(map[string]any) }

// config is a helper's only argument.
func (c *fakeBuildContainer) config() map[string]any {
	var config map[string]any
	argv := c.argv()
	_ = json.Unmarshal([]byte(argv[len(argv)-1]), &config)
	return config
}

func readingLine(n int, source, temp, cache, free int64) string {
	data, _ := json.Marshal(watchReading{Reading: n, Used: []int64{source, temp, cache}, Free: free})
	return string(data) + "\n"
}

func newFakeBuilds(t *testing.T, change func(*DockerRunnerOptions), entries ...string) (*DockerRunner, *fakeBuilds) {
	t.Helper()
	base, f := newFakeDocker(t)
	b := &fakeBuilds{
		fakeDocker: f, t: t, made: map[string]*fakeBuildContainer{}, here: map[string]bool{}, volumes: map[string]map[string]string{}, paths: map[string]string{}, imagesGone: map[string]bool{}, volumeInUse: map[string]bool{}, trees: map[string]*fakeTree{}, cpus: 8, networks: map[string]*fakeBuildNetwork{},
		step:    func(c *fakeBuildContainer) int { c.print("%s\n", strings.Join(c.argv(), " ")); return 0 },
		collect: func(map[string]any) (int, any) { return 0, collectedResult("a") },
		launch:  func(map[string]any) (int, any) { return 0, map[string]any{"files": 1} },
		reports: func(map[string]any) (map[string]string, any) { return nil, map[string]any{"files": 0, "left": 0} },
		watch: func(c *fakeBuildContainer) {
			c.print("%s", readingLine(1, 1<<20, 0, 0, 1<<40))
			<-c.killed
		},
	}
	f.imageLabels = map[string]map[string]string{
		registryJavaImage: javaLabels(),
		"sha256:5555555555555555555555555555555555555555555555555555555555555555": {"io.pogo.web.profile": "python-web", "io.pogo.web.python": "/usr/bin/python3"},
	}
	if len(entries) == 0 {
		entries = []string{goBuildEntry, javaBuildEntry, nodeBuildEntry}
	}
	dir := filepath.Dir(base.opts.SocketPath)
	socket := filepath.Join(dir, "b.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(b.serve)}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	options := DockerRunnerOptions{SocketPath: socket, Image: runnerTestImage, GatewayContainer: "gateway", Prefix: "qa-web", Installation: "qa-install", StateDir: filepath.Join(dir, "builds-state"), ProfilesFile: writeRegistry(t, registryFile(entries...))}
	if change != nil {
		change(&options)
	}
	return b.runner(options), b
}

// runner is another process on the same Docker.
func (f *fakeBuilds) runner(options DockerRunnerOptions) *DockerRunner {
	f.t.Helper()
	r, err := NewDockerRunner(options)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = r.Close() })
	return r
}

func collectedResult(content string) map[string]any {
	return map[string]any{"digest": digestID(content), "bytes": 1234567, "files": 3, "entry": "app", "left": 0, "left_names": []string{}}
}

func (f *fakeBuilds) container(name string) *fakeBuildContainer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.made[name]
}

// helper is the last one that ran a program.
func (f *fakeBuilds) helper(program string) *fakeBuildContainer {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range slices.Backward(f.ever) {
		if argv := c.argv(); len(argv) > 3 && argv[3] == program {
			return c
		}
	}
	return nil
}

// present are the names that exist now.
func (f *fakeBuilds) present() (containers, volumes []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.here)), slices.Sorted(maps.Keys(f.volumes))
}

func labelsMatch(labels map[string]string, query string) bool {
	var filters struct{ Label []string }
	_ = json.Unmarshal([]byte(query), &filters)
	for _, want := range filters.Label {
		name, value, hasValue := strings.Cut(want, "=")
		have, ok := labels[name]
		if !ok || hasValue && have != value {
			return false
		}
	}
	return true
}

func (f *fakeBuilds) serve(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/v1.48")
	parts := strings.Split(strings.Trim(p, "/"), "/")
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	refuse := func(status int, message string) {
		w.WriteHeader(status)
		answer(map[string]string{"message": message})
	}
	f.mu.Lock()
	if f.refuse != nil {
		if status := f.refuse(r.Method, p); status != 0 {
			f.mu.Unlock()
			refuse(status, "fixture failure")
			return
		}
	}
	f.mu.Unlock()
	switch {
	case p == "/info":
		f.mu.Lock()
		defer f.mu.Unlock()
		answer(map[string]any{"NCPU": f.cpus})
		return
	case p == "/volumes" && r.Method == "GET":
		f.mu.Lock()
		defer f.mu.Unlock()
		rows := []any{}
		for name, labels := range f.volumes {
			if labelsMatch(labels, r.URL.Query().Get("filters")) {
				rows = append(rows, map[string]any{"Name": name, "Labels": labels})
			}
		}
		answer(map[string]any{"Volumes": rows})
		return
	case p == "/containers/json":
		f.mu.Lock()
		rows := []any{}
		for name := range f.here {
			if c := f.made[name]; labelsMatch(c.labels, r.URL.Query().Get("filters")) {
				rows = append(rows, map[string]any{"Names": []string{"/" + name}, "Labels": c.labels})
			}
		}
		f.mu.Unlock()
		if filters := r.URL.Query().Get("filters"); len(rows) > 0 || strings.Contains(filters, buildLabel) || strings.Contains(filters, roleTreeRead) {
			answer(rows)
			return
		}
	case p == "/volumes/create":
		data, _ := io.ReadAll(r.Body)
		var v struct {
			Name   string
			Labels map[string]string
		}
		_ = json.Unmarshal(data, &v)
		if strings.HasPrefix(v.Labels[roleLabel], roleBuild) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.volumes[v.Name] = v.Labels
			f.order = append(f.order, "make volume "+v.Name)
			answer(map[string]string{"Name": v.Name})
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
	case len(parts) == 2 && parts[0] == "volumes":
		f.mu.Lock()
		labels, ok := f.volumes[parts[1]]
		if ok && r.Method == "DELETE" {
			defer f.mu.Unlock()
			if f.volumeInUse[parts[1]] || f.readLocked(parts[1]) {
				refuse(409, "volume is in use")
				return
			}
			delete(f.volumes, parts[1])
			w.WriteHeader(204)
			return
		}
		f.mu.Unlock()
		if ok {
			answer(map[string]any{"Name": parts[1], "Driver": "local", "Labels": labels, "Mountpoint": "/var/lib/docker/volumes/" + parts[1] + "/_data"})
			return
		}
	case parts[0] == "networks":
		if f.serveNetwork(w, r, parts[1:], answer, refuse) {
			return
		}
	case p == "/containers/deps/json":
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.proxy == nil {
			refuse(404, "no such container")
			return
		}
		answer(map[string]any{"Id": f.proxy.id, "State": map[string]any{"Running": f.proxy.running}})
		return
	case parts[0] == "images":
		f.mu.Lock()
		gone := f.imagesGone[strings.TrimSuffix(strings.TrimPrefix(p, "/images/"), "/json")]
		f.mu.Unlock()
		if gone {
			refuse(404, "no such image")
			return
		}
	case p == "/containers/create":
		data, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(data, &body)
		labels := stringMap(body["Labels"])
		if role := labels[roleLabel]; strings.HasPrefix(role, roleBuild) || role == roleArtifactCopy || role == roleTreeRead {
			f.mu.Lock()
			defer f.mu.Unlock()
			name := r.URL.Query().Get("name")
			if f.here[name] {
				refuse(409, "the name is in use")
				return
			}
			if f.imagesGone[fmt.Sprint(body["Image"])] {
				refuse(404, "no such image")
				return
			}
			f.made[name] = &fakeBuildContainer{f: f, name: name, labels: labels, body: body, killed: make(chan struct{}), changed: make(chan struct{})}
			f.ever = append(f.ever, f.made[name])
			f.here[name] = true
			f.order = append(f.order, "create "+name)
			answer(map[string]string{"Id": "id-" + name})
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
	case len(parts) >= 2 && parts[0] == "containers":
		f.mu.Lock()
		c, ok := f.made[parts[1]]
		ok = ok && f.here[parts[1]]
		f.mu.Unlock()
		if ok {
			f.serveContainer(w, r, c, parts[2:], answer, refuse)
			return
		}
		// Containers of builds are not the other fake's to know.
		if strings.Contains(parts[1], "-build-") || strings.Contains(parts[1], "-read-") {
			refuse(404, "no such container")
			return
		}
	}
	f.fakeDocker.serve(w, r)
}

// serveNetwork answers for the networks of builds. Others are the other fake's.
func (f *fakeBuilds) serveNetwork(w http.ResponseWriter, r *http.Request, parts []string, answer func(any), refuse func(int, string)) bool {
	data, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(data))
	var body map[string]any
	_ = json.Unmarshal(data, &body)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(parts) == 0 {
		rows := []any{}
		for name, n := range f.networks {
			if labelsMatch(n.labels, r.URL.Query().Get("filters")) {
				rows = append(rows, map[string]any{"Id": n.id, "Name": name, "Labels": n.labels})
			}
		}
		answer(rows)
		return true
	}
	if parts[0] == "create" {
		labels := stringMap(body["Labels"])
		if !strings.HasPrefix(labels[roleLabel], roleBuild) {
			return false
		}
		subnet := fmt.Sprint(fakeSubnet(body))
		if f.subnets != nil && f.subnets(subnet) {
			refuse(403, "invalid pool request: Pool overlaps with other one on this address space")
			return true
		}
		name := body["Name"].(string)
		f.networks[name] = &fakeBuildNetwork{id: "net-" + name, body: body, labels: labels, members: map[string]map[string]any{}}
		f.order = append(f.order, "make network "+name)
		answer(map[string]string{"Id": "net-" + name})
		return true
	}
	name := strings.TrimPrefix(parts[0], "net-")
	n := f.networks[name]
	if n == nil {
		if !strings.Contains(name, "-build-") {
			return false
		}
		refuse(404, "network "+name+" not found")
		return true
	}
	switch {
	case len(parts) == 2 && parts[1] == "connect":
		n.members[body["Container"].(string)] = body["EndpointConfig"].(map[string]any)
		f.order = append(f.order, "connect "+body["Container"].(string)+" "+name)
		answer(map[string]any{})
	case len(parts) == 2 && parts[1] == "disconnect":
		member := body["Container"].(string)
		if n.members[member] == nil {
			refuse(500, "container "+member+" is not connected to network "+name)
			return true
		}
		delete(n.members, member)
		f.order = append(f.order, "disconnect "+member+" "+name)
		answer(map[string]any{})
	case r.Method == "DELETE":
		if len(n.members) > 0 {
			refuse(403, "network "+name+" has active endpoints")
			return true
		}
		for _, c := range f.made {
			if f.here[c.name] && c.running && c.host()["NetworkMode"] == name {
				refuse(403, "network "+name+" has active endpoints")
				return true
			}
		}
		delete(f.networks, name)
		f.order = append(f.order, "remove network "+name)
		w.WriteHeader(204)
	default:
		members := map[string]any{}
		for id := range n.members {
			members[id] = map[string]any{"Name": id}
		}
		answer(map[string]any{"Id": n.id, "Name": name, "Driver": n.body["Driver"], "Internal": n.body["Internal"], "EnableIPv6": n.body["EnableIPv6"] == true, "Labels": n.labels, "Options": n.body["Options"], "IPAM": n.body["IPAM"], "Containers": members})
	}
	return true
}

func (f *fakeBuilds) serveContainer(w http.ResponseWriter, r *http.Request, c *fakeBuildContainer, action []string, answer func(any), refuse func(int, string)) {
	if len(action) == 0 {
		f.mu.Lock()
		delete(f.here, c.name)
		f.order = append(f.order, "remove "+c.name)
		f.mu.Unlock()
		c.kill()
		w.WriteHeader(204)
		return
	}
	flush := func() { w.(http.Flusher).Flush() }
	switch action[0] {
	case "json":
		defer c.lock()()
		answer(map[string]any{"Id": "id-" + c.name, "Config": map[string]any{"Labels": c.labels}, "State": map[string]any{"Running": c.running, "ExitCode": c.exit, "OOMKilled": c.oom}})
	case "start":
		f.mu.Lock()
		if f.startError != "" && c.labels[roleLabel] == roleBuildStep {
			message := f.startError
			f.mu.Unlock()
			refuse(400, message)
			return
		}
		c.started, c.running = true, true
		f.order = append(f.order, "start "+c.name)
		f.mu.Unlock()
		go c.run()
		w.WriteHeader(204)
	case "wait":
		for {
			f.mu.Lock()
			running, exit, changed := c.running, c.exit, c.changed
			f.mu.Unlock()
			if !running {
				answer(map[string]any{"StatusCode": exit})
				return
			}
			select {
			case <-changed:
			case <-r.Context().Done():
				return
			}
		}
	case "logs":
		sent := 0
		for {
			f.mu.Lock()
			data, running, changed := c.log[sent:], c.running, c.changed
			f.mu.Unlock()
			_, _ = w.Write(data)
			flush()
			sent += len(data)
			if !running || r.URL.Query().Get("follow") == "" {
				return
			}
			select {
			case <-changed:
			case <-r.Context().Done():
				return
			}
		}
	case "kill":
		c.kill()
		w.WriteHeader(204)
	case "archive":
		target := r.URL.Query().Get("path")
		switch r.Method {
		case "HEAD":
			f.mu.Lock()
			kind := f.paths[target]
			f.mu.Unlock()
			mode := map[string]uint32{"dir": 1<<31 | 0755, "file": 0644, "link": 1<<27 | 0777}[kind]
			if kind == "" {
				w.WriteHeader(404)
				return
			}
			data, _ := json.Marshal(map[string]any{"name": target, "mode": mode})
			w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString(data))
		case "GET":
			if c.labels[roleLabel] == roleTreeRead {
				f.serveTree(w, r, c, target, refuse)
				return
			}
			if c.labels[roleLabel] == roleBuildStep {
				f.mu.Lock()
				data, ok := c.archive[target]
				f.order = append(f.order, "get "+c.name+" "+target)
				f.mu.Unlock()
				if !ok {
					refuse(404, "Could not find the file "+target+" in container "+c.name)
					return
				}
				_, _ = w.Write(data)
				return
			}
			tw := tar.NewWriter(w)
			_ = tw.WriteHeader(&tar.Header{Name: "out/", Typeflag: tar.TypeDir, Mode: 0755})
			for name, content := range c.content {
				_ = tw.WriteHeader(&tar.Header{Name: "out/" + name, Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(content))})
				_, _ = io.WriteString(tw, content)
			}
			_ = tw.Close()
		case "PUT":
			if r.URL.Query().Get("copyUIDGID") != "false" {
				refuse(400, "the archive's own owners are to be kept")
				return
			}
			f.mu.Lock()
			delay := f.putDelay
			f.mu.Unlock()
			data, err := io.ReadAll(r.Body)
			if err != nil {
				refuse(500, "the stream broke")
				return
			}
			if delay != nil {
				<-delay
			}
			c.update(func() {
				if c.labels[roleLabel] != roleBuildStep {
					c.source = data
					return
				}
				if c.put == nil {
					c.put = map[string][]byte{}
				}
				c.put[target] = data
				f.order = append(f.order, "put "+c.name+" "+target)
			})
		}
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		refuse(404, "not found")
	}
}

// fakeTree is a stored tree, as Docker's archives of it are.
type fakeTree struct {
	manifest string
	files    []tar.Header                                               // with their content in a PAX record, see archiveOf
	write    func(w http.ResponseWriter, r *http.Request, files []byte) // the archive of the files, in another way
}

// volumeOf is the volume that a reader has.
func (c *fakeBuildContainer) volumeOf() string {
	mounts, _ := c.host()["Mounts"].([]any)
	if len(mounts) != 1 {
		return ""
	}
	mount, _ := mounts[0].(map[string]any)
	if mount["Target"] != resultDir || mount["ReadOnly"] != true {
		return ""
	}
	return fmt.Sprint(mount["Source"])
}

// readLocked: Docker does not remove the volume of a container that is there.
func (f *fakeBuilds) readLocked(volume string) bool {
	for name := range f.here {
		if c := f.made[name]; c.labels[roleLabel] == roleTreeRead && c.volumeOf() == volume {
			return true
		}
	}
	return false
}

func (f *fakeBuilds) serveTree(w http.ResponseWriter, r *http.Request, c *fakeBuildContainer, target string, refuse func(int, string)) {
	f.mu.Lock()
	tree := f.trees[c.volumeOf()]
	f.order = append(f.order, "get "+c.name+" "+target)
	f.mu.Unlock()
	switch {
	case tree == nil:
	case target == "/out/manifest.json" && tree.manifest != "":
		_, _ = w.Write(archiveOf(f.t, tar.Header{Name: "manifest.json", Typeflag: tar.TypeReg, Mode: 0644, PAXRecords: map[string]string{"POGO.content": tree.manifest}}))
		return
	case target == "/out/files" && tree.files != nil:
		data := archiveOf(f.t, append([]tar.Header{{Name: "files/", Typeflag: tar.TypeDir, Mode: 0755}}, tree.files...)...)
		if tree.write != nil {
			tree.write(w, r, data)
			return
		}
		_, _ = w.Write(data)
		return
	}
	refuse(404, "Could not find the file "+target+" in container "+c.name)
}

func (c *fakeBuildContainer) kill() {
	c.update(func() {
		select {
		case <-c.killed:
		default:
			close(c.killed)
		}
		if c.running {
			c.running, c.exit = false, 137
		}
	})
}

// run is what the container does.
func (c *fakeBuildContainer) run() {
	f := c.f
	if c.labels[roleLabel] == roleBuildStep {
		f.mu.Lock()
		step := f.step
		f.mu.Unlock()
		c.end(step(c))
		return
	}
	f.mu.Lock()
	collect, launch, reports, watch := f.collect, f.launch, f.reports, f.watch
	f.mu.Unlock()
	finish := func(exit int, out any) {
		data, _ := json.Marshal(out)
		c.print("%s\n", data)
		c.end(exit)
	}
	switch argv := c.argv(); argv[3] {
	case pythonOwnVolumes:
		c.end(0)
	case pythonCollect:
		exit, out := collect(c.config())
		f.mu.Lock()
		c.content = map[string]string{"manifest.json": `{"directories":[],"files":[]}`}
		for name, content := range f.kept {
			c.content[name] = content
		}
		f.mu.Unlock()
		finish(exit, out)
	case pythonLaunch:
		finish(launch(c.config()))
	case pythonReports:
		files, summary := reports(c.config())
		c.update(func() { c.content = files })
		finish(0, summary)
	case pythonWatch:
		watch(c)
		c.end(1)
	default:
		f.t.Errorf("unknown helper: %.60s", argv[3])
		c.end(1)
	}
}

// ---- what the tests do with it ----

var builtSource = []tarEntry{tarFile("go.mod", "module app\n"), tarFile("main.go", "package main\n")}

var buildCount struct {
	sync.Mutex
	n int
}

func buildRequestOf(change func(*BuildRequest), argv ...string) BuildRequest {
	buildCount.Lock()
	buildCount.n++
	n := buildCount.n
	buildCount.Unlock()
	if len(argv) == 0 {
		argv = []string{"go", "build", "-o", "app", "."}
	}
	req := BuildRequest{
		BuildID: fmt.Sprintf("bld_%d", n), Owner: "owner-one", Scope: "session-one", ServiceID: "service-one", Purpose: "artifact", Profile: "go-web", Version: "1.26",
		Steps: []BuildStep{{Toolchain: "go", Argv: argv}}, Artifact: &ArtifactSpec{Include: []string{"app"}, Entry: "app"}, SourceDigest: entriesDigest(builtSource...),
	}
	if change != nil {
		change(&req)
	}
	return req
}

func createBuild(t *testing.T, r *DockerRunner, req BuildRequest) Build {
	t.Helper()
	build, err := r.CreateBuild(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return build
}

func sendSource(t *testing.T, r *DockerRunner, req BuildRequest) {
	t.Helper()
	if _, err := r.PutBuildSource(context.Background(), req.BuildID, bytes.NewReader(entriesTar(t, builtSource...))); err != nil {
		t.Fatal(err)
	}
}

func buildNow(t *testing.T, r *DockerRunner, req BuildRequest) Build {
	t.Helper()
	build := createBuild(t, r, req)
	if build.State == BuildWaitingSource {
		sendSource(t, r, req)
	}
	return buildIs(t, r, req)
}

// buildIs waits for one of the states, or for the end.
func buildIs(t *testing.T, r *DockerRunner, req BuildRequest, states ...string) Build {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		build, err := r.BuildStatus(context.Background(), req.BuildID)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(states, build.State) || len(states) == 0 && buildOver(build.State) {
			return build
		}
		if time.Now().After(deadline) || buildOver(build.State) {
			t.Fatalf("not %v: %s", states, mustJSON(t, build))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func soon(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !done(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not %s", what)
		}
	}
}

func buildLogText(t *testing.T, r *DockerRunner, req BuildRequest, step int) string {
	t.Helper()
	text, cursor := "", ""
	for {
		page, err := r.BuildLogs(context.Background(), req.BuildID, step, cursor, 0)
		if err != nil {
			t.Fatal(err)
		}
		text += page.Text
		if page.EOF || page.NextCursor == cursor {
			return text
		}
		cursor = page.NextCursor
	}
}
