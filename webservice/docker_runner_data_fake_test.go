package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// dataDocker is a Docker whose volumes are directories here, and which runs the
// runner's own programs for real. A service is whatever a test has it do.
type dataDocker struct {
	t       *testing.T
	python  string
	dir     string
	options DockerRunnerOptions

	mu         sync.Mutex
	volumes    map[string]*dataVolume
	containers map[string]*dataContainer   // by their names
	created    map[string][]map[string]any // what each name was made of
	calls      []string
	number     int

	refuse func(call string) (status int) // of calls that are not to succeed
	stall  func(call string)              // before a call has its effect
	deaf   bool                           // nobody follows what a program writes
	edit   func(program, config string) (string, string)
}

type dataVolume struct {
	labels map[string]string
	made   time.Time
}

type dataMount struct {
	volume, dir, target string
	readOnly            bool
}

type dataContainer struct {
	d      *dataDocker
	id     string
	name   string
	labels map[string]string
	body   map[string]any
	mounts []dataMount

	running, paused, restarting bool // under the Docker's lock, as is what follows
	policy                      string
	exit                        int
	log                         []byte
	changed                     chan struct{}
	command                     *exec.Cmd
	ended                       chan struct{} // of a program that was started

	step  sync.Mutex // of a service: held while it does something, and while it is paused
	files sync.Mutex // held while something is put into it, or taken out
}

func newDataDocker(t *testing.T, change func(*DockerRunnerOptions)) *dataDocker {
	t.Helper()
	python := pythonForNetworkTest(t)
	dir, err := os.MkdirTemp("", "pwd-")
	if err != nil {
		t.Fatal(err)
	}
	d := &dataDocker{t: t, python: python, dir: dir, volumes: map[string]*dataVolume{}, containers: map[string]*dataContainer{}, created: map[string][]map[string]any{}}
	d.options = DockerRunnerOptions{SocketPath: filepath.Join(dir, "d.sock"), Image: runnerTestImage, GatewayContainer: "gateway", Prefix: "qa-web", Installation: "qa-install", StateDir: filepath.Join(dir, "state")}
	if change != nil {
		change(&d.options)
	}
	listener, err := net.Listen("unix", d.options.SocketPath)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(d.serve)}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		d.mu.Lock()
		var all []*dataContainer
		for _, c := range d.containers {
			all = append(all, c)
		}
		d.mu.Unlock()
		for _, c := range all {
			c.kill()
		}
		_ = os.RemoveAll(dir)
	})
	return d
}

// runner is a process of the runner's on this Docker.
func (d *dataDocker) runner(stateDir string) *DockerRunner {
	d.t.Helper()
	options := d.options
	if stateDir != "" {
		options.StateDir = stateDir
	}
	r, err := NewDockerRunner(options)
	if err != nil {
		d.t.Fatal(err)
	}
	r.builds.grace = 50 * time.Millisecond
	d.t.Cleanup(func() { _ = r.Close() })
	return r
}

func (d *dataDocker) volumeDir(name string) string {
	return filepath.Join(d.dir, "volumes", name, "_data")
}

// makeVolume makes one, as nobody's unless it has labels.
func (d *dataDocker) makeVolume(name string, labels map[string]string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.makeVolumeLocked(name, labels)
}

func (d *dataDocker) makeVolumeLocked(name string, labels map[string]string) string {
	if d.volumes[name] == nil {
		d.volumes[name] = &dataVolume{labels: labels, made: time.Now()}
		if err := os.MkdirAll(d.volumeDir(name), 0755); err != nil {
			d.t.Error(err)
		}
	}
	return d.volumeDir(name)
}

// present are the names of what there is, but for what there was anyway.
func (d *dataDocker) present(but ...string) (containers, volumes []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for name := range d.containers {
		if !slices.Contains(but, name) {
			containers = append(containers, name)
		}
	}
	for name := range d.volumes {
		if !slices.Contains(but, name) {
			volumes = append(volumes, name)
		}
	}
	slices.Sort(containers)
	slices.Sort(volumes)
	return containers, volumes
}

// called are the calls since the last time, without those that only look.
func (d *dataDocker) called() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var calls []string
	for _, call := range d.calls {
		if method, _, _ := strings.Cut(call, " "); method != "GET" {
			calls = append(calls, call)
		}
	}
	d.calls = nil
	return calls
}

// service is a container of a service's program, which does something over and
// over in the directory of its data.
func (d *dataDocker) service(r *DockerRunner, rec Record, does func(dir string, n int)) *dataContainer {
	name, _, _, _, data := r.names(rec)
	dir := d.makeVolume(data, r.labels(rec, false))
	d.mu.Lock()
	defer d.mu.Unlock()
	d.number++
	c := &dataContainer{d: d, id: fmt.Sprintf("%064x", d.number), name: name, labels: r.labels(rec, true), mounts: []dataMount{{volume: data, dir: dir, target: serviceDataDir}}, running: true, changed: make(chan struct{}), ended: make(chan struct{})}
	d.containers[name] = c
	go func() {
		for n := 1; ; n++ {
			c.step.Lock()
			d.mu.Lock()
			running := c.running
			d.mu.Unlock()
			if running && does != nil {
				does(dir, n)
			}
			c.step.Unlock()
			if !running {
				close(c.ended)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	return c
}

func (d *dataDocker) container(name string) *dataContainer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.containers[name]; c != nil {
		return c
	}
	for _, c := range d.containers {
		if c.id == name {
			return c
		}
	}
	return nil
}

func (c *dataContainer) is(what func() bool) bool {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	return what()
}

func (c *dataContainer) update(change func()) {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	change()
	close(c.changed)
	c.changed = make(chan struct{})
}

// Write is what its program writes.
func (c *dataContainer) Write(p []byte) (int, error) {
	c.update(func() { c.log = append(c.log, dockerFrame(1, string(p))...) })
	return len(p), nil
}

// start runs the program of a helper. All that it knows of is in its mounts.
func (c *dataContainer) start() {
	entry := stringsOf(c.body["Entrypoint"])
	// What a whole machine has to write may take it long.
	program, config := strings.ReplaceAll(entry[3], "os.sync()", "pass"), c.mapped(entry[4])
	if c.d.edit != nil {
		program, config = c.d.edit(program, config)
	}
	command := exec.Command(c.d.python, "-I", "-c", program, config)
	command.Env = []string{"LC_ALL=C"}
	command.Stdout, command.Stderr = c, c
	c.d.mu.Lock()
	c.running, c.command, c.ended = true, command, make(chan struct{})
	c.d.mu.Unlock()
	if err := command.Start(); err != nil {
		c.d.t.Error(err)
	}
	go func() {
		err := command.Wait()
		exit := 0
		var ended *exec.ExitError
		if errors.As(err, &ended) {
			if exit = ended.ExitCode(); exit < 0 {
				exit = 137
			}
		}
		c.update(func() { c.running, c.exit = false, exit })
		close(c.ended)
	}()
}

// mapped is the configuration of a program with the paths that it has here.
func (c *dataContainer) mapped(config string) string {
	decoder := json.NewDecoder(strings.NewReader(config))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		c.d.t.Error(err)
	}
	var walk func(v any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			for _, m := range c.mounts {
				if v == m.target || strings.HasPrefix(v, m.target+"/") {
					return m.dir + strings.TrimPrefix(v, m.target)
				}
			}
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
		case map[string]any:
			for key := range v {
				v[key] = walk(v[key])
				if key == "owner" {
					v[key] = []int{os.Getuid(), os.Getgid()}
				}
			}
		}
		return v
	}
	data, _ := json.Marshal(walk(value))
	return string(data)
}

// kill ends what the container runs, and waits until it has ended.
func (c *dataContainer) kill() {
	c.d.mu.Lock()
	command, ended, paused := c.command, c.ended, c.paused
	if command == nil {
		c.running = false
	}
	c.paused = false
	c.d.mu.Unlock()
	if paused {
		c.step.Unlock()
	}
	if command != nil {
		_ = command.Process.Kill()
	}
	if ended != nil {
		<-ended
	}
}

func (c *dataContainer) pause() {
	c.step.Lock()
	c.d.mu.Lock()
	c.paused = true
	c.d.mu.Unlock()
}

func (c *dataContainer) unpause() {
	c.d.mu.Lock()
	c.paused = false
	c.d.mu.Unlock()
	c.step.Unlock()
}

// file is a path in the container, here.
func (c *dataContainer) file(target string) (file string, readOnly bool) {
	for _, m := range c.mounts {
		if target == m.target || strings.HasPrefix(target, m.target+"/") {
			return m.dir + strings.TrimPrefix(target, m.target), m.readOnly
		}
	}
	return "", true
}

func (d *dataDocker) serve(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/v1.48")
	parts := strings.Split(strings.Trim(p, "/"), "/")
	body, put := r.Body, r.Method == "PUT"
	var data []byte
	if !put {
		data, _ = io.ReadAll(body)
	}
	var c *dataContainer
	if len(parts) > 1 && parts[0] == "containers" {
		if c = d.container(parts[1]); c != nil {
			parts[1] = c.name
		}
	}
	call := r.Method + " /" + strings.Join(parts, "/")
	if p == "/containers/create" {
		call += " " + r.URL.Query().Get("name")
	}
	if p == "/volumes/create" {
		var v struct{ Name string }
		_ = json.Unmarshal(data, &v)
		call += " " + v.Name
	}
	d.mu.Lock()
	d.calls = append(d.calls, call)
	refusal, stall := d.refuse, d.stall
	d.mu.Unlock()
	answer := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	refuse := func(status int, message string) {
		w.WriteHeader(status)
		answer(map[string]string{"message": message})
	}
	if refusal != nil {
		if status := refusal(call); status != 0 {
			message := "fixture failure"
			if status == 409 && r.Method == "DELETE" && parts[0] == "containers" {
				message = "removal of container " + parts[1] + " is already in progress"
			}
			refuse(status, message)
			return
		}
	}
	if stall != nil {
		stall(call)
		// What was held up finds things as they are now: a container that was
		// removed meanwhile is not there for it, whatever has its name by then.
		if c != nil && d.container(c.id) != c {
			c = nil
		}
	}
	switch {
	case p == "/volumes":
		d.mu.Lock()
		rows := []any{}
		for name, v := range d.volumes {
			if labelsMatch(v.labels, r.URL.Query().Get("filters")) {
				rows = append(rows, map[string]any{"Name": name, "Labels": v.labels})
			}
		}
		d.mu.Unlock()
		answer(map[string]any{"Volumes": rows})
	case p == "/volumes/create":
		var v struct {
			Name   string
			Labels map[string]string
		}
		_ = json.Unmarshal(data, &v)
		d.makeVolume(v.Name, v.Labels)
		answer(map[string]string{"Name": v.Name})
	case parts[0] == "volumes" && len(parts) == 2:
		d.serveVolume(r, parts[1], w, answer, refuse)
	case p == "/containers/json":
		d.mu.Lock()
		rows := []any{}
		var filters struct{ Volume []string }
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters)
		for name, c := range d.containers {
			if len(filters.Volume) > 0 && !slices.ContainsFunc(c.mounts, func(m dataMount) bool { return slices.Contains(filters.Volume, m.volume) }) {
				continue
			}
			if labelsMatch(c.labels, r.URL.Query().Get("filters")) {
				rows = append(rows, map[string]any{"Id": c.id, "Names": []string{"/" + name}, "Labels": c.labels})
			}
		}
		d.mu.Unlock()
		answer(rows)
	case p == "/containers/create":
		d.create(r.URL.Query().Get("name"), data, answer, refuse)
	case c != nil && len(parts) == 2 && r.Method == "DELETE":
		c.files.Lock()
		defer c.files.Unlock()
		c.kill()
		d.mu.Lock()
		delete(d.containers, c.name)
		d.mu.Unlock()
		w.WriteHeader(204)
	case c != nil && len(parts) == 3:
		c.serve(w, r, parts[2], body, answer, refuse)
	default:
		refuse(404, "not found: "+p)
	}
}

func (d *dataDocker) serveVolume(r *http.Request, name string, w http.ResponseWriter, answer func(any), refuse func(int, string)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v := d.volumes[name]
	if v == nil {
		refuse(404, "no such volume")
		return
	}
	if r.Method != "DELETE" {
		answer(map[string]any{"Name": name, "Driver": "local", "Labels": v.labels, "Mountpoint": d.volumeDir(name), "CreatedAt": v.made.Format(time.RFC3339)})
		return
	}
	for _, c := range d.containers {
		for _, m := range c.mounts {
			if m.volume == name {
				refuse(409, "volume is in use - ["+c.id+"]")
				return
			}
		}
	}
	delete(d.volumes, name)
	if err := os.RemoveAll(filepath.Dir(d.volumeDir(name))); err != nil {
		d.t.Error(err)
	}
	w.WriteHeader(204)
}

func (d *dataDocker) create(name string, data []byte, answer func(any), refuse func(int, string)) {
	var body map[string]any
	_ = json.Unmarshal(data, &body)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.containers[name] != nil {
		refuse(409, "the name is in use")
		return
	}
	d.number++
	c := &dataContainer{d: d, id: fmt.Sprintf("%064x", d.number), name: name, labels: stringMap(body["Labels"]), body: body, changed: make(chan struct{})}
	mounts, _ := body["HostConfig"].(map[string]any)["Mounts"].([]any)
	for _, item := range mounts {
		m := item.(map[string]any)
		mount := dataMount{dir: m["Source"].(string), target: m["Target"].(string), readOnly: m["ReadOnly"] == true}
		if m["Type"] == "volume" {
			mount.volume = mount.dir
			// As Docker does, whoever asked for it.
			mount.dir = d.makeVolumeLocked(mount.volume, nil)
		} else if _, err := os.Stat(mount.dir); err != nil {
			refuse(400, "bind source path does not exist")
			return
		}
		c.mounts = append(c.mounts, mount)
	}
	d.containers[name] = c
	d.created[name] = append(d.created[name], body)
	answer(map[string]string{"Id": c.id})
}

// helperOf says what a helper of that name was last made with: its capabilities,
// and its mounts as "volume:target:ro|rw".
func (d *dataDocker) helperOf(name string) (capabilities []string, mounts []string) {
	_, capabilities, mounts = d.helperDoing(name, "")
	return capabilities, mounts
}

// helperDoing is what the last helper of that name that did this was made with.
func (d *dataDocker) helperDoing(name, action string) (config map[string]any, capabilities []string, mounts []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var body map[string]any
	for _, made := range d.created[name] {
		var said map[string]any
		entry := anySlice(made["Entrypoint"])
		_ = json.Unmarshal([]byte(fmt.Sprint(entry[len(entry)-1])), &said)
		if action == "" || said["action"] == action {
			body, config = made, said
		}
	}
	if body == nil {
		return nil, nil, nil
	}
	host, _ := body["HostConfig"].(map[string]any)
	for _, c := range anySlice(host["CapAdd"]) {
		capabilities = append(capabilities, fmt.Sprint(c))
	}
	for _, item := range anySlice(host["Mounts"]) {
		m := item.(map[string]any)
		mode := "rw"
		if m["ReadOnly"] == true {
			mode = "ro"
		}
		mounts = append(mounts, fmt.Sprint(m["Source"], ":", m["Target"], ":", mode))
	}
	return config, capabilities, mounts
}

func anySlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func (c *dataContainer) serve(w http.ResponseWriter, r *http.Request, action string, body io.Reader, answer func(any), refuse func(int, string)) {
	d := c.d
	switch action {
	case "json":
		d.mu.Lock()
		defer d.mu.Unlock()
		mounts := []any{}
		for _, m := range c.mounts {
			if m.volume != "" {
				mounts = append(mounts, map[string]any{"Type": "volume", "Name": m.volume, "Destination": m.target})
			}
		}
		answer(map[string]any{"Id": c.id, "Config": map[string]any{"Labels": c.labels}, "HostConfig": map[string]any{"RestartPolicy": map[string]any{"Name": c.policy}}, "Mounts": mounts,
			"State": map[string]any{"Running": c.running, "Paused": c.paused, "Restarting": c.restarting, "ExitCode": c.exit}})
	case "start":
		if c.is(func() bool { return c.running || c.command != nil }) {
			w.WriteHeader(304) // as Docker says of one that was started
			return
		}
		c.start()
		w.WriteHeader(204)
	case "stop":
		c.kill()
		w.WriteHeader(204)
	case "pause", "unpause":
		d.mu.Lock()
		running, paused := c.running, c.paused
		d.mu.Unlock()
		switch {
		case action == "unpause" && !paused:
			refuse(500, "Container "+c.id+" is not paused")
			return
		case !running:
			refuse(409, "Container "+c.id+" is not running")
			return
		case action == "pause" && paused:
			refuse(409, "Container "+c.id+" is already paused")
			return
		}
		if action == "pause" {
			c.pause()
		} else {
			c.unpause()
		}
		w.WriteHeader(204)
	case "wait":
		for {
			d.mu.Lock()
			running, exit, changed := c.running, c.exit, c.changed
			d.mu.Unlock()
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
		d.mu.Lock()
		deaf := d.deaf
		d.mu.Unlock()
		if deaf && r.URL.Query().Get("follow") != "" {
			return
		}
		for sent := 0; ; {
			d.mu.Lock()
			data, running, changed := c.log[sent:], c.running, c.changed
			d.mu.Unlock()
			_, _ = w.Write(data)
			w.(http.Flusher).Flush()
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
	case "archive":
		file, readOnly := c.file(r.URL.Query().Get("path"))
		if r.Method == "PUT" {
			if readOnly || r.URL.Query().Get("copyUIDGID") != "false" {
				refuse(403, "mounted volume is marked read-only")
				return
			}
			c.files.Lock()
			defer c.files.Unlock()
			if err := unpackHere(body, file); err != nil {
				refuse(500, err.Error())
				return
			}
			answer(map[string]any{})
			return
		}
		if _, err := os.Lstat(file); err != nil {
			refuse(404, "Could not find the file")
			return
		}
		if err := packHere(w, file); err != nil {
			panic(http.ErrAbortHandler)
		}
	default:
		d.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		refuse(404, "not found")
	}
}

func unpackHere(from io.Reader, dir string) error {
	counted := &countedReader{r: from}
	archive := tar.NewReader(counted)
	for {
		before := counted.n
		h, err := archive.Next()
		if err == io.EOF {
			// Docker would take one without its end too; what the runner sends is whole.
			if counted.n-before < 1024 {
				return errors.New("the archive has no end")
			}
			_, err = io.Copy(io.Discard, from) // as Docker does
			return err
		}
		if err != nil {
			return err
		}
		name := filepath.Join(dir, path.Clean("/"+h.Name))
		if h.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(name, 0755); err != nil {
				return err
			}
			continue
		}
		file, err := os.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(h.Mode))
		if err != nil {
			return err
		}
		_, err = io.Copy(file, archive)
		if err := errors.Join(err, file.Close(), os.Chtimes(name, h.ModTime, h.ModTime)); err != nil {
			return err
		}
	}
}

// packHere writes the archive that Docker does of a path.
func packHere(to io.Writer, file string) error {
	archive := tar.NewWriter(to)
	err := filepath.WalkDir(file, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		target := ""
		if info.Mode()&os.ModeSymlink != 0 {
			target, _ = os.Readlink(p)
		}
		h, err := tar.FileInfoHeader(info, target)
		if err != nil {
			return err
		}
		below, _ := filepath.Rel(filepath.Dir(file), p)
		h.Name = filepath.ToSlash(below)
		if entry.IsDir() {
			h.Name += "/"
		}
		h.Uid, h.Gid, h.Uname, h.Gname = 0, 0, "", ""
		if err := archive.WriteHeader(h); err != nil || !info.Mode().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		if err == nil {
			_, err = archive.Write(data)
		}
		return err
	})
	if err != nil {
		return err
	}
	return archive.Close()
}

// dataRecord is a service of an account's.
func dataRecord(service string) Record {
	return Record{Installation: "qa-install", ServiceID: service, Owner: "owner-one", Session: "session-one", Generation: 3, SpecDigest: "spec", LeaseExpiresAt: time.Now().Add(time.Hour), State: "running"}
}

// setData gives a service data, as it would have been left there.
func (d *dataDocker) setData(r *DockerRunner, rec Record, tree map[string]string) (dir string) {
	d.t.Helper()
	_, _, _, _, data := r.names(rec)
	dir = d.makeVolume(data, r.labels(rec, false))
	entries, err := os.ReadDir(dir)
	if err != nil {
		d.t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			d.t.Fatal(err)
		}
	}
	buildTree(d.t, dir, tree)
	return dir
}

// backupTree is what can be read of a backup.
func backupTree(t *testing.T, from DataBackuper, rec Record, id string) (map[string]string, error) {
	t.Helper()
	content, err := from.ReadDataBackup(context.Background(), rec, id)
	if err != nil {
		return nil, err
	}
	return unpackedTree(t, content)
}

func unpackedTree(t *testing.T, content io.ReadCloser) (map[string]string, error) {
	t.Helper()
	data, err := io.ReadAll(content)
	if closed := content.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return nil, err
	}
	dir := t.TempDir()
	if err := unpackHere(bytes.NewReader(data), dir); err != nil {
		t.Fatal(err)
	}
	return treeOf(t, dir), nil
}

// backupRecords are the records that there are about backups.
func backupRecords(t *testing.T, r *DockerRunner) []string {
	t.Helper()
	entries, err := os.ReadDir(r.backupState(""))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
