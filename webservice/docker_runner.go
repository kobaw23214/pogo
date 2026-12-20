package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DockerRunnerOptions are exclusively administrator configuration. No image,
// Docker socket, gateway ID, mount or network option is accepted from tools.
type DockerRunnerOptions struct {
	SocketPath          string
	APIVersion          string
	Image               string
	PythonPath          string
	NodeImage           string
	NodePath            string
	NodePythonPath      string
	ProfilesFile        string
	WebsitePool         string
	GatewayContainer    string
	Prefix              string
	Installation        string
	StateDir            string
	RuntimeBytesLimit   int64
	DataBytesLimit      int64
	OwnerDataBytesLimit int64
	// Builds. What is zero gets its default; BuildLimits are what a build has
	// that names none.
	BuildConcurrency   int
	BuildLimits        BuildLimits
	BuildCacheMiB      int
	BuildSourceMiB     int
	BuildSourceFiles   int
	DependenciesVolume string // read-only to every build; its maven directory is a Maven repository
	DependencyProxy    string // the container of the dependency proxy, if there is one
	BuildPool          string // that the networks of builds and the proxy come from
	// The egress gateway (docker_runner_egress.go), if there is one: its
	// container, and the directory where its administrative socket and token
	// are.
	EgressGateway string
	EgressAdmin   string
}

type DockerRunner struct {
	opts                DockerRunnerOptions
	profiles            []profileEntry // from the registry file; nil uses the flags
	pool                websitePool
	buildPool           websitePool
	http                *http.Client
	stream              *http.Client // without a limit of its own
	mu                  sync.Mutex
	storageMu           sync.Mutex
	storagePassMu       sync.Mutex
	storageStops        map[string]bool
	storageWarnings     map[string]*Error
	storageMeters       map[string]bool
	storageMeterVolumes map[string][]string
	storageVolumes      map[string]int
	storageRetired      map[string]bool
	storageChanged      chan struct{}
	storageWG           sync.WaitGroup
	storageClosed       bool
	storageContext      context.Context
	storageCancel       context.CancelFunc
	usageMu             sync.Mutex
	cpuSamples          map[string]cpuSample // by container ID, as is downSince
	downSince           map[string]time.Time
	logged              map[string]bool // see logOnce
	data                dataLocks
	builds              builds
	egress              egressState
}

var runnerID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var pinnedImage = regexp.MustCompile(`^(?:sha256:[a-f0-9]{64}|[^\s]+@sha256:[a-f0-9]{64})$`)

const managedLabel = "pogo.web.managed"
const maxRuntimeLog = 10 << 20

func NewDockerRunner(o DockerRunnerOptions) (*DockerRunner, error) {
	if err := normalizeStorageLimits(&o); err != nil {
		return nil, err
	}
	if o.SocketPath == "" {
		o.SocketPath = "/var/run/docker.sock"
	}
	if o.APIVersion == "" {
		o.APIVersion = "1.48"
	}
	if o.PythonPath == "" {
		o.PythonPath = "/opt/venv/bin/python3"
	}
	if o.NodePath == "" {
		o.NodePath = "/usr/local/bin/node"
	}
	if o.NodePythonPath == "" {
		o.NodePythonPath = "/usr/bin/python3"
	}
	if o.Prefix == "" {
		o.Prefix = "pogo-web"
	}
	if o.StateDir == "" {
		return nil, Fail("INVALID_RUNNER_CONFIG", "private runner state directory is required")
	}
	if err := os.MkdirAll(o.StateDir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(o.StateDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, Fail("INVALID_RUNNER_CONFIG", "runner state must be a private directory")
	}
	if err := os.Chmod(o.StateDir, 0700); err != nil {
		return nil, err
	}
	if !pinnedImage.MatchString(o.Image) || !runnerID.MatchString(o.Prefix) || !runnerID.MatchString(o.Installation) || o.GatewayContainer == "" || !strings.HasPrefix(o.PythonPath, "/") {
		return nil, Fail("INVALID_RUNNER_CONFIG", "pinned image, installation, gateway and absolute Python path are required")
	}
	if o.NodeImage != "" && (!pinnedImage.MatchString(o.NodeImage) || !path.IsAbs(o.NodePath) || !path.IsAbs(o.NodePythonPath)) {
		return nil, Fail("INVALID_RUNNER_CONFIG", "node-web requires a pinned image and absolute Node and supervisor Python paths")
	}
	if ok, _ := regexp.MatchString(`^1\.\d{2,3}$`, o.APIVersion); !ok {
		return nil, Fail("INVALID_RUNNER_CONFIG", "invalid Docker API version")
	}
	profiles, err := loadProfiles(o.ProfilesFile)
	if err != nil {
		return nil, err
	}
	if o.WebsitePool == "" {
		o.WebsitePool = DefaultWebsitePool
	}
	pool, err := parseWebsitePool(o.WebsitePool)
	if err != nil {
		return nil, err
	}
	if err := normalizeBuildOptions(&o); err != nil {
		return nil, err
	}
	buildPool, err := normalizeBuildNetwork(&o, pool)
	if err != nil {
		return nil, err
	}
	if err := normalizeEgress(&o); err != nil {
		return nil, err
	}
	transport := &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", o.SocketPath)
	}}
	storageContext, storageCancel := context.WithCancel(context.Background())
	r := &DockerRunner{opts: o, profiles: profiles, pool: pool, buildPool: buildPool, http: &http.Client{Transport: transport, Timeout: 30 * time.Second}, stream: &http.Client{Transport: transport}, storageStops: map[string]bool{}, storageWarnings: map[string]*Error{}, storageMeters: map[string]bool{}, storageMeterVolumes: map[string][]string{}, storageVolumes: map[string]int{}, storageRetired: map[string]bool{}, storageChanged: make(chan struct{}), storageContext: storageContext, storageCancel: storageCancel, cpuSamples: map[string]cpuSample{}, downSince: map[string]time.Time{}, logged: map[string]bool{}, data: newDataLocks()}
	r.builds.jobs, r.builds.busy, r.builds.readers, r.builds.grace, r.builds.latePause, r.builds.patience = map[string]*buildJob{}, map[string]bool{}, map[string]bool{}, createGrace, latePause, replacePatience
	r.builds.large = make(chan struct{}, 1)
	r.builds.ctx, r.builds.cancel = context.WithCancelCause(context.Background())
	if err := r.loadRestores(); err != nil {
		return nil, err
	}
	return r, r.loadBuilds()
}

type dockerError struct {
	Status  int
	Message string
}

func (e *dockerError) Error() string {
	return fmt.Sprintf("Docker API status %d: %s", e.Status, e.Message)
}
func statusIs(err error, status int) bool {
	var e *dockerError
	return errors.As(err, &e) && e.Status == status
}

func (r *DockerRunner) request(ctx context.Context, method, endpoint string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	res, err := r.raw(ctx, method, endpoint, reader, "application/json")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	return nil
}

func (r *DockerRunner) raw(ctx context.Context, method, endpoint string, body io.Reader, content string) (*http.Response, error) {
	return r.rawWith(r.http, ctx, method, endpoint, body, content)
}

func (r *DockerRunner) rawWith(client *http.Client, ctx context.Context, method, endpoint string, body io.Reader, content string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker/v"+r.opts.APIVersion+endpoint, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", content)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		var v struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&v)
		return nil, &dockerError{Status: res.StatusCode, Message: v.Message}
	}
	return res, nil
}

func (r *DockerRunner) Preflight(ctx context.Context) error {
	var image map[string]any
	if err := r.request(ctx, "GET", "/images/"+url.PathEscape(r.opts.Image)+"/json", nil, &image); err != nil {
		return Fail("PROFILE_UNAVAILABLE", "configured Python image is unavailable")
	}
	_, err := r.configuredGateway(ctx)
	return err
}

// The gateway is an administrator-configured container name/ID, never an
// application resource. Resolve its current ID so name replacement cannot
// redirect an in-flight connect to a different container.
func (r *DockerRunner) configuredGateway(ctx context.Context) (dockerContainer, error) {
	var gateway dockerContainer
	if err := r.request(ctx, "GET", "/containers/"+url.PathEscape(r.opts.GatewayContainer)+"/json", nil, &gateway); err != nil || gateway.ID == "" || !gateway.State.Running {
		return gateway, Fail("GATEWAY_UNAVAILABLE", "configured gateway container is not running")
	}
	if !r.gatewayPriority() {
		return gateway, r.soleWayOut(ctx, gateway)
	}
	for _, endpoint := range gateway.NetworkSettings.Networks {
		var network struct{ Internal bool }
		if endpoint.GwPriority > 0 && r.request(ctx, "GET", "/networks/"+url.PathEscape(endpoint.NetworkID), nil, &network) == nil && !network.Internal {
			return gateway, nil
		}
	}
	return gateway, Fail("GATEWAY_UNAVAILABLE", "gateway needs a normal edge network with positive gateway priority")
}

// gatewayPriority is whether this Docker lets a container's networks say which
// of them is its way out (API 1.48, Docker 28). The runner is told the API
// version it speaks; one below 1.48 is a Docker before 28.
func (r *DockerRunner) gatewayPriority() bool { return r.apiAtLeast(48) }

// apiAtLeast is whether the API version the runner speaks is 1.minor or later.
func (r *DockerRunner) apiAtLeast(minor int) bool {
	major, text, ok := strings.Cut(r.opts.APIVersion, ".")
	n, err := strconv.Atoi(text)
	return !ok || major != "1" || err != nil || n >= minor
}

// soleWayOut checks the gateway where Docker has no gateway priority. Such a
// Docker takes a container's default route from a network that is not internal
// and never from an internal one, and every network the runner puts the gateway
// on (the websites', the builds') is internal. So exactly one network of the
// gateway that is not internal is its way out, the edge, and nothing the runner
// joins it to can take that place.
func (r *DockerRunner) soleWayOut(ctx context.Context, gateway dockerContainer) error {
	outside := 0
	for _, endpoint := range gateway.NetworkSettings.Networks {
		var network struct{ Internal bool }
		if endpoint.NetworkID == "" || r.request(ctx, "GET", "/networks/"+url.PathEscape(endpoint.NetworkID), nil, &network) != nil {
			return Fail("GATEWAY_UNAVAILABLE", "the gateway's networks cannot be read")
		}
		if !network.Internal {
			outside++
		}
	}
	if outside != 1 {
		return Fail("GATEWAY_UNAVAILABLE", "before Docker 28 the gateway needs exactly one network that is not internal, the edge")
	}
	return nil
}

type dockerContainer struct {
	ID     string `json:"Id"`
	Image  string // the ID of its image
	Args   []string
	Config struct {
		Labels     map[string]string
		Entrypoint []string
		User       string
	}
	HostConfig struct {
		Memory        int64
		PidsLimit     int64
		RestartPolicy struct{ Name string }
		// Looked at of the egress gateway (egressUnsafe).
		Privileged  bool
		CapAdd      []string
		Sysctls     map[string]string
		NetworkMode string
	}
	State struct {
		Running    bool
		Paused     bool
		Restarting bool
		OOMKilled  bool
		Status     string
		ExitCode   int
		StartedAt  string
	}
	NetworkSettings struct {
		Networks map[string]struct {
			NetworkID, IPAddress string
			Gateway              string
			GwPriority           int
			IPAMConfig           *struct{ IPv4Address string }
		}
	}
}

// restarted says whether Docker starts it again when it ends.
func (c dockerContainer) restarted() bool {
	return c.HostConfig.RestartPolicy.Name != "" && c.HostConfig.RestartPolicy.Name != "no"
}

type dockerGenerationNetwork struct {
	ID         string `json:"Id"`
	Name       string
	Driver     string
	Internal   bool
	EnableIPv6 bool
	Labels     map[string]string
	Options    map[string]string
	IPAM       struct{ Config []struct{ Subnet string } }
}

func (r *DockerRunner) gatewayAttachment(ctx context.Context, rec Record, c dockerContainer) (dockerGenerationNetwork, dockerContainer, bool, error) {
	_, name, _, _, _ := r.names(rec)
	var network dockerGenerationNetwork
	if err := r.request(ctx, "GET", "/networks/"+url.PathEscape(name), nil, &network); err != nil {
		return network, dockerContainer{}, false, err
	}
	endpoint := c.NetworkSettings.Networks[name]
	if network.Name != name || network.ID == "" || network.Driver != "bridge" || !network.Internal || !matchLabels(network.Labels, r.labels(rec, true)) || endpoint.NetworkID != network.ID || rec.Instance.NetworkID != "" && rec.Instance.NetworkID != network.ID {
		return network, dockerContainer{}, false, Fail("PERMISSION_DENIED", "runtime network identity mismatch")
	}
	gateway, err := r.configuredGateway(ctx)
	if err != nil {
		return network, gateway, false, err
	}
	attached, exists := gateway.NetworkSettings.Networks[name]
	if exists && (attached.NetworkID != network.ID || attached.GwPriority != 0) {
		return network, gateway, false, Fail("PERMISSION_DENIED", "gateway application endpoint identity mismatch")
	}
	if !exists && rec.Runtime.Network == NetworkLoopback {
		if err := r.mayRejoin(network, gateway); err != nil {
			return network, gateway, false, err
		}
	}
	return network, gateway, exists, nil
}

// A recreated fixed-name gateway loses Docker's dynamically attached app
// networks. Repair only an existing generation; never create a network or
// restart application code. Caller holds the lifecycle mutex against Stop.
func (r *DockerRunner) restoreGatewayLocked(ctx context.Context, rec Record, c dockerContainer) error {
	saved, exists, err := r.savedLaunch(rec)
	if err != nil {
		return err
	}
	if !exists || !active(saved.State) || saved.State == "stopping" || !time.Now().Before(saved.LeaseExpiresAt) || storageFailure(saved.LastError) {
		return nil
	}
	snapshot, err := r.loadStorageSnapshot(saved)
	if err != nil {
		return err
	}
	if snapshot != nil && storageFailure(snapshot.Issue) {
		return nil
	}
	// Launch records saved before create may lack Instance. Pin the observed
	// runtime ID as well as its full generation labels on the final reread.
	if c.ID == "" || saved.Instance.ID != "" && saved.Instance.ID != c.ID {
		return Fail("PERMISSION_DENIED", "persisted runtime identity mismatch")
	}
	saved.Instance.ID = c.ID
	current, err := r.inspect(ctx, saved)
	if err != nil || !current.State.Running {
		return err
	}
	network, gateway, attached, err := r.gatewayAttachment(ctx, saved, current)
	if errors.Is(err, errGatewayWithheld) {
		return nil
	}
	if err != nil || attached {
		return err
	}
	err = r.request(ctx, "POST", "/networks/"+url.PathEscape(network.ID)+"/connect", map[string]any{"Container": gateway.ID, "EndpointConfig": map[string]any{"GwPriority": 0}}, nil)
	if err != nil && !statusIs(err, 403) && !statusIs(err, 409) {
		return err
	}
	_, after, attached, verifyErr := r.gatewayAttachment(ctx, saved, current)
	if verifyErr != nil {
		return verifyErr
	}
	if after.ID != gateway.ID || !attached {
		return Fail("GATEWAY_UNAVAILABLE", "gateway network recovery was not confirmed")
	}
	return nil
}

func (r *DockerRunner) restoreGateway(ctx context.Context, rec Record, c dockerContainer) error {
	if !c.State.Running || !active(rec.State) || rec.State == "stopping" {
		return nil
	}
	bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, _, attached, err := r.gatewayAttachment(bounded, rec, c)
	if errors.Is(err, errGatewayWithheld) {
		return nil
	}
	if err != nil || attached {
		return err
	}
	// Healthy inspections take no lifecycle lock. Repair has its own bound,
	// including lock acquisition, so long preparation cannot block Inspect.
	for !r.mu.TryLock() {
		select {
		case <-bounded.Done():
			return bounded.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer r.mu.Unlock()
	return r.restoreGatewayLocked(bounded, rec, c)
}

func digestID(s string) string { d := sha256.Sum256([]byte(s)); return hex.EncodeToString(d[:]) }
func (r *DockerRunner) names(rec Record) (container, network, workspace, control, data string) {
	base := r.opts.Prefix + "-" + digestID(rec.Installation + "\x00" + rec.Owner + "\x00" + rec.Session + "\x00" + rec.ServiceID)[:20]
	container = base + "-g" + strconv.Itoa(rec.Generation)
	return container, container + "-net", container + "-work", container + "-ctl", base + "-data"
}

func (r *DockerRunner) labels(rec Record, generation bool) map[string]string {
	m := map[string]string{managedLabel: "true", "pogo.web.installation": r.opts.Installation, "pogo.web.owner": digestID(rec.Owner), "pogo.web.session": digestID(rec.Session), "pogo.web.service": rec.ServiceID}
	if generation {
		m["pogo.web.generation"] = strconv.Itoa(rec.Generation)
		m["pogo.web.spec"] = rec.SpecDigest
		if rec.Runtime != (RuntimeConfig{}) {
			config, _ := json.Marshal(rec.Runtime)
			m["pogo.web.runtime"] = digestID(string(config))
		}
	}
	return m
}

func (r *DockerRunner) validate(rec Record) error {
	if rec.PreviewID != "" && (!previewIDForm.MatchString(rec.PreviewID) || rec.Unit != rec.PreviewID || rec.Session != unitSessionPrefix+rec.PreviewID || len(rec.Spec.Secrets) > 0) {
		return Fail("PERMISSION_DENIED", "invalid isolated preview identity")
	}
	if rec.Installation != r.opts.Installation || !runnerID.MatchString(rec.ServiceID) || rec.Owner == "" || rec.Session == "" || rec.Generation < 1 || rec.SpecDigest == "" || rec.LeaseExpiresAt.IsZero() {
		return Fail("PERMISSION_DENIED", "invalid runner ownership or generation")
	}
	return validRuntime(rec.Runtime)
}

func matchLabels(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}
func (r *DockerRunner) inspect(ctx context.Context, rec Record) (dockerContainer, error) {
	if err := r.validate(rec); err != nil {
		return dockerContainer{}, err
	}
	name, _, _, _, _ := r.names(rec)
	var c dockerContainer
	if err := r.request(ctx, "GET", "/containers/"+name+"/json", nil, &c); err != nil {
		return c, err
	}
	if !matchLabels(c.Config.Labels, r.labels(rec, true)) || rec.Instance.ID != "" && rec.Instance.ID != c.ID {
		return c, Fail("PERMISSION_DENIED", "runtime identity does not match persisted service")
	}
	return c, nil
}

func (r *DockerRunner) ensureVolume(ctx context.Context, name string, labels map[string]string) error {
	var v struct{ Labels map[string]string }
	err := r.request(ctx, "GET", "/volumes/"+name, nil, &v)
	if err == nil {
		if !matchLabels(v.Labels, labels) {
			return Fail("PERMISSION_DENIED", "volume identity mismatch")
		}
		return nil
	}
	if !statusIs(err, 404) {
		return err
	}
	return r.request(ctx, "POST", "/volumes/create", map[string]any{"Name": name, "Labels": labels}, nil)
}

// Start is idempotent for the exact persisted service/generation/spec identity.
// Failures deliberately leave discoverable labelled resources for Stop/reconcile.
func (r *DockerRunner) Start(ctx context.Context, l Launch) (Instance, error) {
	if l.Record.PreviewID != "" && len(l.Secrets) > 0 {
		return Instance{}, Fail("PERMISSION_DENIED", "workspace previews cannot receive service secrets")
	}
	rec := l.Record
	if err := r.validate(rec); err != nil {
		return Instance{}, err
	}
	// Not while its data is copied or replaced, nor with data that is neither the
	// one nor the other.
	unlock, err := r.lockData(ctx, r.dataBase(rec))
	if err != nil {
		return Instance{}, err
	}
	defer unlock()
	if err := r.finishRestore(ctx, r.dataBase(rec)); err != nil {
		return Instance{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _, retiredWork, _, _ := r.names(rec)
	if r.runtimeStorageRetired(retiredWork) {
		return Instance{}, Fail("SERVICE_EXITED", "generation storage was retired; use a new generation")
	}
	if err := r.storageAdmissionLocked(ctx, rec.Owner); err != nil {
		return Instance{}, err
	}
	if err := r.saveLaunch(rec, false); err != nil {
		return Instance{}, err
	}
	if !time.Now().Before(rec.LeaseExpiresAt) {
		return Instance{}, Fail("LEASE_EXPIRED", "service lease has expired")
	}
	// Of earlier generations only the last run may still be the one before.
	if err := r.pruneRunLogs(rec, false); err != nil {
		r.logOnce("prune runs "+rec.ServiceID, "web runner: earlier logs of %s were not removed: %v", rec.ServiceID, err)
	}
	plan, err := r.planLaunch(ctx, l)
	if err != nil {
		return Instance{}, err
	}
	if err := r.Preflight(ctx); err != nil {
		return Instance{}, err
	}
	gateway := r.opts.GatewayContainer
	if rec.Runtime.Network == NetworkLoopback {
		guarding, err := r.guardingGateway(ctx)
		if err != nil {
			return Instance{}, err
		}
		gateway = guarding.ID // and no other that takes its name meanwhile
	}
	name, network, work, ctl, data := r.names(rec)
	if c, err := r.inspect(ctx, rec); err == nil {
		if c.State.Running {
			if err := r.restoreGatewayLocked(ctx, rec, c); err != nil {
				return Instance{}, err
			}
			return r.instance(rec, c), nil
		}
		return Instance{}, Fail("SERVICE_EXITED", "existing generation is not running; use a new generation")
	} else if !statusIs(err, 404) {
		return Instance{}, err
	}
	labels := r.labels(rec, true)
	networkID, endpoint, err := r.ensureNetwork(ctx, rec, network, labels)
	if err != nil {
		return Instance{}, err
	}
	for _, v := range []struct {
		name   string
		labels map[string]string
	}{{work, labels}, {ctl, labels}, {data, r.labels(rec, false)}} {
		if err := r.ensureVolume(ctx, v.name, v.labels); err != nil {
			return Instance{}, err
		}
	}
	if err := r.initializeVolumes(ctx, rec, work, data); err != nil {
		return Instance{}, err
	}
	if plan.artifact {
		if err := r.copyArtifact(ctx, rec, work); err != nil {
			return Instance{}, err
		}
	}
	var egress egressOpening
	if rec.Runtime.Egress != "" {
		if r.opts.EgressGateway == "" {
			return Instance{}, Fail("FEATURE_UNAVAILABLE", "this runner has no egress gateway; the service cannot reach outside")
		}
		if egress, err = r.openEgress(ctx, rec); err != nil {
			return Instance{}, err
		}
	}
	// Connect only the trusted gateway; its normal edge remains higher priority.
	if err := r.request(ctx, "POST", "/networks/"+network+"/connect", map[string]any{"Container": gateway, "EndpointConfig": map[string]any{"GwPriority": 0}}, nil); err != nil {
		var attached dockerContainer
		if !statusIs(err, 403) || r.request(ctx, "GET", "/containers/"+url.PathEscape(gateway)+"/json", nil, &attached) != nil || attached.NetworkSettings.Networks[network].NetworkID != networkID {
			return Instance{}, err
		}
	}
	mount := func(source, target string) map[string]any {
		return map[string]any{"Type": "volume", "Source": source, "Target": target, "ReadOnly": false, "VolumeOptions": map[string]any{"NoCopy": true}}
	}
	supervisor := pythonSupervisor
	containerLabels := r.labels(rec, true)
	if plan.service {
		supervisor = pythonServiceSupervisor
		containerLabels[supervisorLabel] = "service"
	}
	if plan.secrets != nil {
		containerLabels[secretsLabel] = "true"
	}
	settings := plan.settings
	// Env is the platform's alone. It is also the environment of the root
	// supervisor and of administrator execs; see supervisorConfig.Env.
	body := map[string]any{
		"Image": plan.entry.RunImage, "Entrypoint": []string{plan.entry.SupervisorPython, "-I", "-c", supervisor}, "Cmd": []string{}, "User": "0:0", "WorkingDir": "/workspace", "Labels": containerLabels,
		"Env":              []string{"HOST=" + serviceHost, "PORT=" + strconv.Itoa(settings.InternalPort), "HOME=/tmp", "PYTHONUNBUFFERED=1", "POGO_DATA_DIR=" + serviceDataDir, "PATH=/opt/venv/bin:/usr/local/bin:/usr/bin:/bin"},
		"HostConfig":       map[string]any{"NetworkMode": network, "ReadonlyRootfs": true, "CapDrop": []string{"ALL"}, "CapAdd": []string{"SETUID", "SETGID"}, "SecurityOpt": []string{"no-new-privileges:true"}, "Memory": int64(settings.MemoryMiB) << 20, "NanoCpus": int64(settings.CPUs * 1_000_000_000), "PidsLimit": plan.pids, "Mounts": []any{mount(work, "/workspace"), mount(ctl, controlDir), mount(data, serviceDataDir)}, "Tmpfs": map[string]string{"/tmp": "rw,nosuid,nodev,size=1g,mode=1777"}, "LogConfig": map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "10m", "max-file": "1"}}},
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{network: endpoint}},
	}
	if rec.Runtime.Restart == RestartOnFailure {
		// The supervisor brings the application back. Docker brings the
		// container back, after a restart of its own or of the host, unless it
		// was stopped.
		body["HostConfig"].(map[string]any)["RestartPolicy"] = map[string]any{"Name": "unless-stopped"}
	}
	if egress.id != "" {
		// Docker's own resolver passes on what it does not know to the egress
		// gateway, which answers for the names the service may reach.
		body["HostConfig"].(map[string]any)["Dns"] = []string{egress.block.gateway.String()}
		// Its second network, and its only way out, made with it where Docker
		// takes two (API 1.44): only then does its hardware address there stay
		// the same when Docker starts it again (egressMAC).
		if r.apiAtLeast(44) {
			body["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)[r.egressNetworkName(rec)] = egressEndpoint(egress.block)
		}
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := r.request(ctx, "POST", "/containers/create?name="+name, body, &created); err != nil {
		return Instance{}, err
	}
	if egress.id != "" && !r.apiAtLeast(44) {
		// An older Docker takes one network at creation: the second is joined
		// before it starts.
		err := r.request(ctx, "POST", "/networks/"+egress.id+"/connect", map[string]any{"Container": created.ID, "EndpointConfig": egressEndpoint(egress.block)}, nil)
		if err != nil && !statusIs(err, 403) && !statusIs(err, 409) {
			return Instance{}, err
		}
	}
	if !plan.artifact {
		if err := r.putArchive(ctx, name, serviceWorkDir, plan.archive); err != nil {
			return Instance{}, err
		}
	}
	if err := r.putArchive(ctx, name, "/data", directoryArchive(1000)); err != nil {
		return Instance{}, err
	}
	config := plan.configuration(rec)
	lease, _ := json.Marshal(map[string]any{"expires_at": rec.LeaseExpiresAt.UnixMilli()})
	if err := r.putArchive(ctx, name, controlDir, controlArchive(map[string][]byte{"config.json": config, "lease.json": lease})); err != nil {
		return Instance{}, err
	}
	if plan.secrets != nil {
		if err := r.putArchive(ctx, name, controlDir, secretArchive(map[string][]byte{secretsFile: plan.secrets})); err != nil {
			return Instance{}, err
		}
	}
	if !time.Now().Before(rec.LeaseExpiresAt) {
		return Instance{}, Fail("LEASE_EXPIRED", "service lease expired while preparing its runtime")
	}
	if err := r.request(ctx, "POST", "/containers/"+name+"/start", nil, nil); err != nil {
		return Instance{}, err
	}
	c, err := r.inspect(ctx, rec)
	if err != nil {
		return Instance{}, err
	}
	if !c.State.Running || c.State.Restarting {
		return Instance{}, Fail("START_FAILED", "application supervisor exited before startup")
	}
	return r.instance(rec, c), nil
}

// ensureNetwork makes the generation's network, or continues on the one an
// earlier attempt made, and returns its ID and the application's endpoint.
func (r *DockerRunner) ensureNetwork(ctx context.Context, rec Record, name string, labels map[string]string) (string, map[string]any, error) {
	endpoint := map[string]any{"GwPriority": 0}
	var n dockerGenerationNetwork
	err := r.request(ctx, "GET", "/networks/"+name, nil, &n)
	if err == nil && !matchLabels(n.Labels, labels) {
		return "", nil, Fail("PERMISSION_DENIED", "network identity mismatch")
	}
	if rec.Runtime.Network == NetworkLoopback {
		var block websiteBlock
		if statusIs(err, 404) {
			block, n.ID, err = r.createLoopbackNetwork(ctx, name, labels)
		} else if err == nil {
			block, err = r.loopbackBlock(n)
		}
		endpoint["IPAMConfig"] = map[string]any{"IPv4Address": block.website.String()}
		return n.ID, endpoint, err
	}
	if statusIs(err, 404) {
		err = r.request(ctx, "POST", "/networks/create", map[string]any{"Name": name, "Driver": "bridge", "Internal": true, "Labels": labels}, &n)
	}
	return n.ID, endpoint, err
}

func (r *DockerRunner) instance(rec Record, c dockerContainer) Instance {
	_, network, _, _, _ := r.names(rec)
	endpoint := c.NetworkSettings.Networks[network]
	address := endpoint.IPAddress
	// While Docker brings a container back it has no address, but a fixed one
	// will be its again.
	if address == "" && endpoint.IPAMConfig != nil {
		address = endpoint.IPAMConfig.IPv4Address
	}
	settings, _ := rec.Runtime.Normalized()
	return Instance{ID: c.ID, NetworkID: endpoint.NetworkID, Upstream: net.JoinHostPort(address, strconv.Itoa(settings.InternalPort))}
}

func (r *DockerRunner) Inspect(ctx context.Context, rec Record) (RuntimeStatus, error) {
	if err := r.validate(rec); err != nil {
		return RuntimeStatus{}, err
	}
	snapshot, err := r.loadStorageSnapshot(rec)
	if err != nil {
		return RuntimeStatus{}, err
	}
	result := RuntimeStatus{}
	if snapshot != nil {
		result.Storage = snapshot.Usage
		result.LastError = snapshot.Issue
		result.StorageWarning = snapshot.Warning
	}
	name, _, _, _, _ := r.names(rec)
	r.storageMu.Lock()
	if warning := r.storageWarnings[name]; warning != nil {
		result.StorageWarning = warning
	}
	r.storageMu.Unlock()
	c, err := r.inspect(ctx, rec)
	if statusIs(err, 404) {
		r.forgetService(rec.Instance.ID)
		return result, nil
	}
	if err != nil {
		return RuntimeStatus{}, err
	}
	result.Exists, result.Running, result.ExitCode, result.Instance = true, c.State.Running, c.State.ExitCode, r.instance(rec, c)
	r.reportService(ctx, rec, c, &result)
	if c.State.Running && snapshot != nil && time.Since(snapshot.CheckedAt) > storageSnapshotStaleAfter && !storageFailure(result.LastError) {
		result.StorageWarning = storageUnavailable()
		result.StorageWarning.Phase = "stale_snapshot"
	}
	if c.State.Running && snapshot == nil {
		if info, err := os.Stat(r.launchPath(rec)); err != nil || time.Since(info.ModTime()) > storageSnapshotStaleAfter {
			result.StorageWarning = storageUnavailable()
			result.StorageWarning.Phase = "missing_snapshot"
		}
	}
	if !storageFailure(result.LastError) {
		if err := r.restoreGateway(ctx, rec, c); err != nil {
			return result, err
		}
	}
	return result, nil
}

func (r *DockerRunner) ownedResource(ctx context.Context, endpoint string, labels map[string]string) error {
	var v struct{ Labels map[string]string }
	if err := r.request(ctx, "GET", endpoint, nil, &v); err != nil {
		return err
	}
	if !matchLabels(v.Labels, labels) {
		return Fail("PERMISSION_DENIED", "resource identity mismatch")
	}
	return nil
}

func (r *DockerRunner) Stop(ctx context.Context, rec Record) error {
	if err := r.validate(rec); err != nil {
		return err
	}
	// Not while its data is copied: it would go on writing.
	unlock, err := r.lockData(ctx, r.dataBase(rec))
	if err != nil {
		return err
	}
	defer unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopLocked(ctx, rec)
}

func (r *DockerRunner) stopLocked(ctx context.Context, rec Record) error {
	if err := r.validate(rec); err != nil {
		return err
	}
	if snapshot, err := r.loadStorageSnapshot(rec); err != nil {
		return err
	} else if snapshot != nil {
		rec.Storage = snapshot.Usage
		if storageFailure(snapshot.Issue) {
			rec.LastError = snapshot.Issue
		}
	}
	if err := r.cleanupInitializer(ctx, rec); err != nil {
		return err
	}
	name, network, work, ctl, _ := r.names(rec)
	c, err := r.inspect(ctx, rec)
	if err != nil && !statusIs(err, 404) {
		return err
	}
	if err == nil {
		defer r.forgetService(c.ID)
		if c.State.Running {
			grace := "10"
			if storageFailure(rec.LastError) {
				grace = "1"
			}
			if err := r.request(ctx, "POST", "/containers/"+name+"/stop?t="+grace, nil, nil); err != nil && !statusIs(err, 304) {
				return err
			}
		}
		c, err = r.inspect(ctx, rec)
		if err != nil && !statusIs(err, 404) {
			return err
		}
		if err == nil && c.State.Running {
			return Fail("STOP_UNCONFIRMED", "runtime still running")
		}
		if err == nil {
			runs, logErr := r.containerRuns(ctx, rec, c)
			if errors.Is(logErr, errSecretsUnreadable) {
				// Not a reason to leave a service running.
				runs, logErr = []logRun{{Text: []byte("log withheld: the values to hide in it could not be read\n"), StartedAt: containerStarted(c)}}, nil
			}
			if logErr != nil {
				return logErr
			}
			if err := r.saveStoppedRuns(rec, runs); err != nil {
				return err
			}
			// Nor a reason to leave it running that older logs stay.
			if err := r.pruneRunLogs(rec, len(runs) > 1); err != nil {
				r.logOnce("prune runs "+rec.ServiceID, "web runner: earlier logs of %s were not removed: %v", rec.ServiceID, err)
			}
		}
		if err := r.request(ctx, "DELETE", "/containers/"+name+"?v=false", nil, nil); err != nil && !statusIs(err, 404) {
			return err
		}
	}
	// The writer is now confirmed absent. Fence only this generation's
	// disposable volumes, then let existing meters drain before deleting them.
	// Retained data and other generations remain measurable throughout.
	if err := r.retireRuntimeStorage(ctx, []string{work, ctl}); err != nil {
		return err
	}
	if err := r.ownedResource(ctx, "/networks/"+network, r.labels(rec, true)); err == nil {
		if err := r.request(ctx, "POST", "/networks/"+network+"/disconnect", map[string]any{"Container": r.opts.GatewayContainer, "Force": true}, nil); err != nil && !statusIs(err, 404) && !statusIs(err, 403) && !notConnected(err) {
			return err
		}
		if err := r.request(ctx, "DELETE", "/networks/"+network, nil, nil); err != nil && !statusIs(err, 404) {
			return err
		}
	} else if !statusIs(err, 404) {
		return err
	}
	// Only a generation that was started to reach outside has an egress
	// network; any other is stopped with exactly the requests it always was.
	if rec.Runtime.Egress != "" {
		if err := r.closeEgress(ctx, rec); err != nil {
			return err
		}
	}
	for _, v := range []string{work, ctl} {
		if err := r.deleteVolume(ctx, v, r.labels(rec, true)); err != nil {
			return err
		}
	}
	rec.State = "stopped"
	if storageFailure(rec.LastError) {
		rec.State = "failed"
	} else if !time.Now().Before(rec.LeaseExpiresAt) {
		rec.State = "expired"
	}
	rec.UpdatedAt = time.Now().UTC()
	return r.saveLaunch(rec, true)
}

// notConnected: a gateway that was recreated, or withheld, is not on the network.
func notConnected(err error) bool {
	var refused *dockerError
	return errors.As(err, &refused) && strings.Contains(refused.Message, "is not connected to")
}

func (r *DockerRunner) deleteVolume(ctx context.Context, name string, labels map[string]string) error {
	if err := r.ownedResource(ctx, "/volumes/"+name, labels); err != nil {
		if statusIs(err, 404) {
			return nil
		}
		return err
	}
	err := r.request(ctx, "DELETE", "/volumes/"+name, nil, nil)
	if statusIs(err, 404) {
		return nil
	}
	return err
}

func (r *DockerRunner) DeleteData(ctx context.Context, rec Record) error {
	if err := r.validate(rec); err != nil {
		return err
	}
	unlock, err := r.lockData(ctx, r.dataBase(rec))
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.endData(ctx, rec); err != nil {
		return err
	}
	if err := r.deleteDataLocked(ctx, rec); err != nil {
		return err
	}
	return r.deleteBackups(ctx, rec)
}

func (r *DockerRunner) deleteDataLocked(ctx context.Context, rec Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _, _, _, data := r.names(rec)
	if r.storageVolumeBusy(data) {
		return Fail("STOP_UNCONFIRMED", "storage meter still uses the retained data volume")
	}
	if err := r.deleteBuilds(ctx, rec); err != nil {
		return err
	}
	if err := r.deleteVolume(ctx, data, r.labels(rec, false)); err != nil {
		return err
	}
	name, _, _, _, _ := r.names(rec)
	prefix := strings.TrimSuffix(name, "-g"+strconv.Itoa(rec.Generation)) + "-g"
	files, err := os.ReadDir(r.opts.StateDir)
	if err != nil {
		return err
	}
	for _, entry := range files {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		p := filepath.Join(r.opts.StateDir, entry.Name())
		if isLaunchFile(entry.Name()) {
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			var old Record
			err = json.NewDecoder(io.LimitReader(f, 16<<20)).Decode(&old)
			f.Close()
			if err != nil || r.validate(old) != nil || !matchLabels(r.labels(old, false), r.labels(rec, false)) || filepath.Base(r.launchPath(old)) != entry.Name() {
				return Fail("PERMISSION_DENIED", "runner metadata identity mismatch")
			}
		} else if strings.HasSuffix(entry.Name(), ".log.json") {
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			var log stoppedLog
			err = json.NewDecoder(io.LimitReader(f, 15<<20)).Decode(&log)
			f.Close()
			if err != nil || !matchLabels(log.Labels, r.labels(rec, false)) {
				return Fail("PERMISSION_DENIED", "runner log identity mismatch")
			}
		} else if strings.HasSuffix(entry.Name(), ".storage.json") {
			var snapshot storageSnapshot
			data, err := os.ReadFile(p)
			if err != nil || json.Unmarshal(data, &snapshot) != nil || !matchLabels(snapshot.Labels, r.labels(rec, false)) {
				return Fail("PERMISSION_DENIED", "runner storage snapshot identity mismatch")
			}
		} else {
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (r *DockerRunner) Renew(ctx context.Context, rec Record) error {
	if err := r.validate(rec); err != nil {
		return err
	}
	// Nothing can be done in a container that is paused.
	unlock, err := r.lockData(ctx, r.dataBase(rec))
	if err != nil {
		return err
	}
	defer unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if snapshot, err := r.loadStorageSnapshot(rec); err != nil {
		return err
	} else if snapshot != nil && storageFailure(snapshot.Issue) {
		return snapshot.Issue
	}
	if err := r.storageAdmissionLocked(ctx, rec.Owner); err != nil {
		return err
	}
	c, err := r.inspect(ctx, rec)
	if err != nil {
		return err
	}
	if !c.State.Running {
		return Fail("SERVICE_EXITED", "cannot renew stopped runtime")
	}
	now := time.Now()
	if !rec.LeaseExpiresAt.After(now) || rec.LeaseExpiresAt.After(now.Add(time.Duration(MaxLeaseSeconds)*time.Second)) {
		return Fail("LEASE_EXPIRED", "invalid runtime lease")
	}
	data, _ := json.Marshal(map[string]any{"expires_at": rec.LeaseExpiresAt.UnixMilli()})
	name, _, _, _, _ := r.names(rec)
	if err := r.putArchive(ctx, name, controlDir, controlArchive(map[string][]byte{"lease.next": data})); err != nil {
		return err
	}
	if err := r.atomicLease(ctx, name, r.supervisorPython(rec, c)); err != nil {
		return err
	}
	return r.saveLaunch(rec, true)
}

func (r *DockerRunner) atomicLease(ctx context.Context, name, python string) error {
	var created struct {
		ID string `json:"Id"`
	}
	command := []string{python, "-I", "-c", "import os; os.replace('/run/pogo-control/lease.next', '/run/pogo-control/lease.json')"}
	if err := r.request(ctx, "POST", "/containers/"+name+"/exec", map[string]any{"User": "0:0", "Cmd": command, "AttachStdout": true, "AttachStderr": true}, &created); err != nil {
		return err
	}
	if err := r.request(ctx, "POST", "/exec/"+created.ID+"/start", map[string]any{"Detach": false, "Tty": false}, nil); err != nil {
		return err
	}
	var state struct {
		Running  bool
		ExitCode int
	}
	if err := r.request(ctx, "GET", "/exec/"+created.ID+"/json", nil, &state); err != nil {
		return err
	}
	if state.Running || state.ExitCode != 0 {
		return Fail("LEASE_UPDATE_FAILED", "runtime lease update was not confirmed")
	}
	return nil
}

func (r *DockerRunner) putArchive(ctx context.Context, name, target string, data []byte) error {
	// false preserves the archive's sanitized UID/GID. Despite its name, true
	// invokes Moby's container-user copy override (User=0 here), which would
	// incorrectly make the application's workspace/data root-owned as well.
	// Workspace/data use UID 1000; supervisor control files stay root-owned.
	res, err := r.raw(ctx, "PUT", "/containers/"+name+"/archive?copyUIDGID=false&path="+url.QueryEscape(target), bytes.NewReader(data), "application/x-tar")
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

func directoryArchive(uid int) []byte               { return controlTar(uid, 0444, nil) }
func controlArchive(files map[string][]byte) []byte { return controlTar(0, 0444, files) }
func secretArchive(files map[string][]byte) []byte  { return controlTar(0, 0400, files) }
func controlTar(uid int, mode int64, files map[string][]byte) []byte {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	_ = w.WriteHeader(&tar.Header{Name: ".", Typeflag: tar.TypeDir, Mode: 0755, Uid: uid, Gid: uid})
	for name, data := range files {
		_ = w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: mode, Uid: 0, Gid: 0, Size: int64(len(data))})
		_, _ = w.Write(data)
	}
	_ = w.Close()
	return out.Bytes()
}

func runtimeArchive(input []byte) ([]byte, error) {
	if len(input) > 55<<20 {
		return nil, Fail("SNAPSHOT_LIMIT_EXCEEDED", "snapshot archive too large")
	}
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	_ = w.WriteHeader(&tar.Header{Name: ".", Typeflag: tar.TypeDir, Mode: 0755, Uid: 1000, Gid: 1000})
	reader := tar.NewReader(bytes.NewReader(input))
	files := 0
	var total int64
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, Fail("INVALID_PROJECT_ROOT", "invalid snapshot archive")
		}
		name := path.Clean(h.Name)
		if name == "." {
			continue
		}
		if name == ".." || strings.HasPrefix(name, "../") || path.IsAbs(name) || strings.Contains(name, "\\") {
			return nil, Fail("INVALID_PROJECT_ROOT", "unsafe snapshot path")
		}
		if err := privatePath(name); err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA && h.Typeflag != tar.TypeDir {
			return nil, Fail("INVALID_PROJECT_ROOT", "snapshot may contain only regular files and directories")
		}
		if h.Size < 0 || h.Size > 50<<20 {
			return nil, Fail("SNAPSHOT_LIMIT_EXCEEDED", "snapshot file too large")
		}
		if err := needsInstaller(name, h.Size); err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeDir {
			files++
			total += h.Size
		}
		if files > 5000 || total > 50<<20 {
			return nil, Fail("SNAPSHOT_LIMIT_EXCEEDED", "snapshot limit exceeded")
		}
		// A fresh header: of everything the sender wrote about a file only its
		// execute bit and its modification time, to the second, are kept.
		clean := &tar.Header{Name: name, Typeflag: tar.TypeReg, Size: h.Size, Mode: 0644, Uid: 1000, Gid: 1000, ModTime: h.ModTime.Truncate(time.Second)}
		if h.Typeflag == tar.TypeDir {
			clean.Typeflag, clean.Size, clean.Mode = tar.TypeDir, 0, 0755
		} else if h.Mode&0111 != 0 {
			clean.Mode = 0755
		}
		if err := w.WriteHeader(clean); err != nil {
			return nil, err
		}
		if _, err := io.Copy(w, reader); err != nil {
			return nil, err
		}
	}
	if files == 0 {
		return nil, Fail("INVALID_PROJECT_ROOT", "project snapshot contains no files")
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (r *DockerRunner) readDockerLog(ctx context.Context, rec Record) ([]byte, error) {
	name, _, _, _, _ := r.names(rec)
	res, err := r.raw(ctx, "GET", "/containers/"+name+"/logs?stdout=1&stderr=1&tail=all", nil, "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 12<<20))
	if err != nil {
		return nil, err
	}
	var decoded bytes.Buffer
	for len(raw) > 0 {
		if len(raw) < 8 {
			return nil, Fail("LOG_UNAVAILABLE", "invalid Docker log stream")
		}
		n := int(binary.BigEndian.Uint32(raw[4:8]))
		if n < 0 || n > len(raw)-8 {
			return nil, Fail("LOG_UNAVAILABLE", "invalid Docker log frame")
		}
		decoded.Write(raw[8 : 8+n])
		raw = raw[8+n:]
	}
	return decoded.Bytes(), nil
}

const (
	launchSuffix        = ".launch.json"
	serviceLaunchSuffix = ".service.json"
)

func isLaunchFile(name string) bool {
	return strings.HasSuffix(name, launchSuffix) || strings.HasSuffix(name, serviceLaunchSuffix)
}

// launchPath is where a generation's launch record is kept. That of a service
// has another name, at which a runner from before the contract does not look:
// without the fields it does not know, every label of the generation is a
// mismatch to it. It would write files that this runner cannot accept later,
// and refuse the owner any new website because it cannot measure this one.
//
// The name is settled when the generation starts. A website that is adopted by
// a service unit keeps its record, and a service's tombstone its.
func (r *DockerRunner) launchPath(rec Record) string {
	name, _, _, _, _ := r.names(rec)
	paths := []string{filepath.Join(r.opts.StateDir, name+launchSuffix), filepath.Join(r.opts.StateDir, name+serviceLaunchSuffix)}
	if serviceRecord(rec) {
		slices.Reverse(paths)
	}
	for _, p := range paths {
		if _, err := os.Lstat(p); err == nil {
			return p
		}
	}
	return paths[0]
}
func (r *DockerRunner) saveLaunch(rec Record, replace bool) error {
	if !replace {
		if b, err := os.ReadFile(r.launchPath(rec)); err == nil {
			var old Record
			if json.Unmarshal(b, &old) != nil || !matchLabels(r.labels(old, true), r.labels(rec, true)) {
				return Fail("PERMISSION_DENIED", "runner launch identity mismatch")
			}
			if old.State == "stopped" || old.State == "expired" || old.State == "failed" || old.State == "interrupted" {
				return Fail("SERVICE_EXITED", "a completed generation cannot be executed again")
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(r.opts.StateDir, ".launch-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, r.launchPath(rec))
}

// ReconcileOwned restores fixed-gateway membership and cleans expired resources
// only when full persisted identity matches Docker labels. It never restarts
// exited applications and does not
// infer ownership from container names. The runtime PID1 also enforces leases
// while this daemon is unavailable.
func (r *DockerRunner) ReconcileOwned(ctx context.Context) error {
	files, err := os.ReadDir(r.opts.StateDir)
	if err != nil {
		return err
	}
	var failures []error
	for _, f := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !f.Type().IsRegular() || !isLaunchFile(f.Name()) {
			continue
		}
		file, err := os.Open(filepath.Join(r.opts.StateDir, f.Name()))
		if err != nil {
			failures = append(failures, err)
			continue
		}
		var rec Record
		err = json.NewDecoder(io.LimitReader(file, 16<<20)).Decode(&rec)
		file.Close()
		if err != nil || r.validate(rec) != nil || filepath.Base(r.launchPath(rec)) != f.Name() {
			failures = append(failures, Fail("PERMISSION_DENIED", "invalid persisted runner identity"))
			continue
		}
		if rec.State == "stopped" || rec.State == "expired" || rec.State == "failed" || rec.State == "interrupted" {
			r.mu.Lock()
			var current Record
			file, err := os.Open(r.launchPath(rec))
			if err == nil {
				err = json.NewDecoder(io.LimitReader(file, 16<<20)).Decode(&current)
				file.Close()
			}
			terminal := current.State == "stopped" || current.State == "expired" || current.State == "failed" || current.State == "interrupted"
			if err == nil && terminal && r.validate(current) == nil && !current.UpdatedAt.IsZero() && time.Since(current.UpdatedAt) > 7*24*time.Hour {
				if err := os.Remove(r.logPath(current)); err != nil && !errors.Is(err, os.ErrNotExist) {
					failures = append(failures, err)
				}
				if len(current.Spec.StartArgv) > 0 || current.SourceDigest != "" {
					current.Spec = Spec{}
					current.SourceDigest = ""
					if err := r.saveLaunch(current, true); err != nil {
						failures = append(failures, err)
					}
				}
			}
			r.mu.Unlock()
			continue
		}
		r.mu.Lock()
		cleanupErr := r.cleanupInitializer(ctx, rec)
		r.mu.Unlock()
		if cleanupErr != nil {
			failures = append(failures, cleanupErr)
			continue
		}
		if !time.Now().Before(rec.LeaseExpiresAt) {
			// Its data is being copied. It is stopped when that is over.
			unlock, free := r.tryLockData(r.dataBase(rec))
			if !free {
				continue
			}
			// Renew may have committed while this scan waited. Decide expiry
			// again under the same mutex as Renew, not from a stale snapshot.
			r.mu.Lock()
			var current Record
			f, openErr := os.Open(r.launchPath(rec))
			if openErr == nil {
				openErr = json.NewDecoder(io.LimitReader(f, 16<<20)).Decode(&current)
				f.Close()
			}
			if openErr == nil && r.validate(current) == nil && matchLabels(r.labels(current, true), r.labels(rec, true)) && !time.Now().Before(current.LeaseExpiresAt) {
				if err := r.stopLocked(ctx, current); err != nil {
					failures = append(failures, err)
				}
			} else if openErr != nil && !errors.Is(openErr, os.ErrNotExist) {
				failures = append(failures, openErr)
			}
			r.mu.Unlock()
			unlock()
		} else if c, err := r.inspect(ctx, rec); err == nil {
			if err := r.restoreGateway(ctx, rec, c); err != nil {
				failures = append(failures, err)
			}
			if err := r.restoreEgress(ctx, rec, c); err != nil {
				failures = append(failures, err)
			}
		} else if !statusIs(err, 404) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// Close releases idle Docker HTTP connections. Running services keep their
// root-owned, independently supervised lease; daemon shutdown is not stop-all.
func (r *DockerRunner) Close() error {
	r.builds.mu.Lock()
	r.builds.closed = true
	r.builds.mu.Unlock()
	r.builds.cancel(errRunnerStopping)
	r.builds.wg.Wait()
	r.storageMu.Lock()
	r.storageClosed = true
	r.storageCancel()
	r.storageMu.Unlock()
	r.storageWG.Wait()
	r.http.CloseIdleConnections()
	return nil
}

const pythonSupervisor = pythonNetworkGuard + `
import json, os, signal, subprocess, sys, time
with open('/run/pogo-control/config.json') as f:
    argv = json.load(f)['argv']
try:
    with open('/run/pogo-control/lease.json') as f:
        initial_deadline = int(json.load(f)['expires_at'])
except (OSError, ValueError, KeyError):
    sys.exit(124)
if time.time() * 1000 >= initial_deadline:
    sys.exit(124)
def drop():
    os.setgroups([])
    os.setgid(1000)
    os.setuid(1000)
    _deny_outbound()
child = subprocess.Popen(argv, cwd='/workspace', preexec_fn=drop, start_new_session=True)
stopping = False
def stop(signum=None, frame=None):
    global stopping
    stopping = True
signal.signal(signal.SIGTERM, stop)
signal.signal(signal.SIGINT, stop)
def signal_child(signum):
    # The trusted supervisor keeps real/saved root identity, but has no KILL
    # capability. Signal its permanently UID 1000 application as that user.
    previous = os.geteuid()
    try:
        os.seteuid(1000)
        os.killpg(child.pid, signum)
    except ProcessLookupError:
        pass
    finally:
        os.seteuid(previous)
while child.poll() is None and not stopping:
    try:
        with open('/run/pogo-control/lease.json') as f:
            deadline = int(json.load(f)['expires_at'])
        if time.time() * 1000 >= deadline:
            stopping = True
            break
    except (OSError, ValueError, KeyError):
        stopping = True
        break
    time.sleep(0.25)
if child.poll() is None:
    signal_child(signal.SIGTERM)
    try: child.wait(timeout=10)
    except subprocess.TimeoutExpired:
        signal_child(signal.SIGKILL)
        child.wait()
sys.exit(child.returncode if child.returncode is not None and child.returncode >= 0 else 1)
`
