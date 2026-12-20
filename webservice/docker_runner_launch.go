package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	serviceHost    = "0.0.0.0"
	serviceDataDir = "/data"
	serviceWorkDir = "/workspace"
	// serviceTemp is where a profile's defaults may send temporary files that
	// have to be executable; /tmp is not. The supervisor creates it on demand.
	serviceTemp = serviceDataDir + "/.tmp"

	// supervisorLabel marks, on the container only, that the service supervisor
	// runs it and keeps status.json there. It is never part of an identity.
	supervisorLabel = "pogo.web.supervisor"

	maxServiceEnv      = 256
	maxServiceEnvBytes = 512 << 10

	artifactCopySuffix = "-copy"
	// The host gives a start two minutes.
	artifactCopyTimeout = 90 * time.Second
)

// serviceRecord reports whether a record uses anything from the Web 服务
// contract. A website that uses nothing of it is run, and reported, exactly as
// it was before the contract.
func serviceRecord(rec Record) bool {
	s, c := rec.Spec, rec.Runtime
	return rec.PreviewID != "" || rec.Unit != "" || rec.Artifact != nil ||
		c.PidsLimit != 0 || c.Network != NetworkLegacy || c.Restart != RestartNone || c.Egress != "" ||
		s.Version != "" || len(s.Build) > 0 || len(s.Test) > 0 || s.Artifact != nil ||
		len(s.Env) > 0 || len(s.Secrets) > 0 || s.StartTimeoutSeconds != 0
}

// validRuntime checks the settings of a record before any use of them. Unknown
// values are refused rather than ignored: the network layout is a security
// boundary.
func validRuntime(c RuntimeConfig) error {
	if _, err := c.Normalized(); err != nil {
		return Fail("INVALID_RUNNER_CONFIG", "invalid managed application runtime settings")
	}
	if c.PidsLimit != 0 && (c.PidsLimit < minPids || c.PidsLimit > maxPids) {
		return Fail("INVALID_RUNNER_CONFIG", fmt.Sprintf("pids_limit must be between %d and %d", minPids, maxPids))
	}
	if c.Network != NetworkLegacy && c.Network != NetworkLoopback {
		return Fail("INVALID_RUNNER_CONFIG", "unknown network layout")
	}
	if c.Restart != RestartNone && c.Restart != RestartOnFailure {
		return Fail("INVALID_RUNNER_CONFIG", "unknown restart policy")
	}
	return validEgress(c)
}

// launchPlan is what a generation's container is created from, worked out and
// checked before anything is created.
type launchPlan struct {
	entry    profileEntry
	settings RuntimeConfig
	pids     int
	argv     []string
	archive  []byte            // of the source
	artifact bool              // the build result instead
	env      map[string]string // the application's, beyond the platform's
	secrets  []byte            // secrets.json, if there are any
	service  bool              // under the service supervisor
}

func (r *DockerRunner) planLaunch(ctx context.Context, l Launch) (launchPlan, error) {
	rec := l.Record
	var p launchPlan
	var err error
	if rec.Artifact == nil {
		if len(rec.Spec.BuildArgv) > 0 || len(rec.Spec.Build) > 0 {
			return p, Fail("PROFILE_UNAVAILABLE", "a service with build steps starts from its build result, not from its source")
		}
	} else if err := r.checkArtifact(ctx, rec.Owner, *rec.Artifact); err != nil {
		return p, err
	}
	p.artifact = rec.Artifact != nil
	if p.entry, err = r.findProfile(rec.Spec); err != nil {
		return p, err
	}
	programs, reason, err := r.programs(ctx, p.entry)
	if err != nil {
		reason = "its run image could not be inspected"
	}
	if reason != "" {
		return p, p.entry.unavailable(reason)
	}
	p.settings, _ = rec.Runtime.Normalized() // validate rejected invalid RPC input.
	if p.argv, err = p.entry.startArgv(programs, rec.Spec.StartArgv, p.settings.InternalPort, rec.Artifact); err != nil {
		return p, err
	}
	// A result is run as it is: what it needs was put into it when it was built.
	if !p.artifact {
		if p.archive, err = runtimeArchive(l.Archive); err != nil {
			return p, err
		}
		if err := checkSnapshot(p.entry.Profile, bytes.NewReader(p.archive)); err != nil {
			return p, err
		}
	}
	if p.env, err = p.entry.serviceEnv(rec.Spec, p.settings.InternalPort); err != nil {
		return p, err
	}
	if p.secrets, err = p.entry.secretsJSON(l.Secrets); err != nil {
		return p, err
	}
	p.pids = defaultPids
	if p.entry.DefaultPids != 0 {
		p.pids = p.entry.DefaultPids
	}
	if p.settings.PidsLimit != 0 {
		p.pids = p.settings.PidsLimit
	}
	p.service = serviceRecord(rec) || len(p.env) > 0 || p.secrets != nil
	return p, nil
}

// checkArtifact refuses a build result that a generation could not start from,
// before anything is made for it.
func (r *DockerRunner) checkArtifact(ctx context.Context, owner string, ref ArtifactRef) error {
	if ref.Entry != "" && (path.Clean(ref.Entry) != ref.Entry || !insideProject(ref.Entry)) {
		return Fail(CodeArtifactInvalid, "the entry of a build result is a file inside it")
	}
	saved, err := r.findArtifact(ctx, owner, ref.Digest)
	if err != nil {
		return err
	}
	// It would be stopped as soon as it is measured.
	if saved.Bytes > r.opts.RuntimeBytesLimit {
		return Fail(CodeArtifactInvalid, fmt.Sprintf("the build result has %d MiB, and a service may have %d MiB of files besides its data", saved.Bytes>>20, r.opts.RuntimeBytesLimit>>20))
	}
	return nil
}

// copyArtifact fills a generation's work volume with a copy of its build
// result, which itself is never mounted writable again.
func (r *DockerRunner) copyArtifact(ctx context.Context, rec Record, work string) error {
	// Found once more: while it is copied it is not deleted, and Docker makes
	// no empty volume of its name.
	r.builds.results.RLock()
	defer r.builds.results.RUnlock()
	saved, err := r.findArtifact(ctx, rec.Owner, rec.Artifact.Digest)
	if err != nil {
		return err
	}
	name, _, _, _, _ := r.names(rec)
	labels := r.labels(rec, true)
	labels[roleLabel] = roleArtifactCopy
	if err := r.cleanupHelper(ctx, rec, artifactCopySuffix, roleArtifactCopy); err != nil {
		return err
	}
	err = r.helper(ctx, helper{
		name: name + artifactCopySuffix, labels: labels, program: pythonLaunch, user: "1000:1000", memoryMiB: 512, timeout: artifactCopyTimeout,
		config: map[string]any{"result": "/result", "work": "/workspace", "digest": rec.Artifact.Digest, "entry": rec.Artifact.Entry},
		mounts: []any{volumeMount(saved.Volume, "/result", true), volumeMount(work, "/workspace", false)},
	}, nil, nil)
	var refused *Error
	if errors.As(err, &refused) && refused.Code != CodeArtifactInvalid {
		return Fail("START_FAILED", "the build result could not be copied: "+refused.Message)
	}
	return err
}

// startArgv replaces the program with the configured absolute path and expands
// the templates.
func (e profileEntry) startArgv(programs map[string]string, input []string, port int, artifact *ArtifactRef) ([]string, error) {
	if len(input) == 0 || len(input) > 128 {
		return nil, Fail("START_FAILED", "start_argv is required")
	}
	values := map[string]string{"{{HOST}}": serviceHost, "{{PORT}}": strconv.Itoa(port), "{{DATA_DIR}}": serviceDataDir}
	if artifact != nil && artifact.Entry != "" {
		values[artifactToken] = path.Join(serviceWorkDir, artifact.Entry)
	}
	result := make([]string, len(input))
	for i, arg := range input {
		if len(arg) > 16384 || strings.ContainsRune(arg, 0) {
			return nil, Fail("START_FAILED", "invalid argv token")
		}
		expanded, err := expandTemplates(arg, values)
		if err != nil {
			return nil, err
		}
		result[i] = expanded
	}
	if input[0] == artifactToken && slices.Contains(e.RunCommands, artifactToken) {
		return result, nil
	}
	program, ok := programs[input[0]]
	if !ok {
		return nil, Fail("PROFILE_UNAVAILABLE", e.title()+" starts with one of: "+strings.Join(e.RunCommands, ", "))
	}
	result[0] = program
	return result, nil
}

// expandTemplates replaces known templates anywhere in an argument, once: what
// a template stands for is not looked at again.
func expandTemplates(arg string, values map[string]string) (string, error) {
	var out strings.Builder
	for {
		i := strings.Index(arg, "{{")
		if i < 0 {
			out.WriteString(arg)
			return out.String(), nil
		}
		token := arg[i:]
		if end := strings.Index(token, "}}"); end >= 0 {
			token = token[:end+2]
		}
		value, ok := values[token]
		if !ok && token == artifactToken {
			return "", Fail("START_FAILED", artifactToken+" needs a build result with an entry")
		}
		if !ok {
			return "", Fail("START_FAILED", "unsupported argv template")
		}
		out.WriteString(arg[:i])
		out.WriteString(value)
		arg = arg[i+len(token):]
	}
}

// serviceEnv is the application's environment beyond the platform's variables:
// the port under the entry's other names, the entry's defaults, and the
// service's own, in this order.
func (e profileEntry) serviceEnv(spec Spec, port int) (map[string]string, error) {
	env := map[string]string{}
	for _, name := range e.PortEnv {
		env[name] = strconv.Itoa(port)
	}
	maps.Copy(env, e.DefaultEnv)
	for _, v := range spec.Env {
		if err := e.mayDefine(v.Name, v.Value); err != nil {
			return nil, err
		}
		env[v.Name] = v.Value
	}
	total := 0
	for name, value := range env {
		total += len(name) + len(value)
	}
	if len(env) > maxServiceEnv || total > maxServiceEnvBytes {
		return nil, Fail("INVALID_ARGUMENT", "too many or too large environment variables")
	}
	return env, nil
}

// mayDefine checks a variable a service wants to set. The error names the
// variable, never its value.
func (e profileEntry) mayDefine(name, value string) error {
	err := validEnv(name, value)
	if err == nil && slices.Contains(e.PortEnv, name) {
		err = fmt.Errorf("%s is set by the platform", name)
	}
	if err != nil {
		return Fail("INVALID_ARGUMENT", "environment: "+err.Error())
	}
	return nil
}

// configuration is config.json for the plan's supervisor.
func (p launchPlan) configuration(rec Record) []byte {
	if !p.service {
		config, _ := json.Marshal(map[string]any{"argv": p.argv})
		return config
	}
	config := supervisorConfig{Argv: p.argv, Env: p.env, Secrets: p.secrets != nil, Network: rec.Runtime.Network, Restart: rec.Runtime.Restart}
	for _, text := range append(slices.Collect(maps.Values(p.env)), p.argv...) {
		if strings.Contains(text, serviceTemp) {
			config.Temp = serviceTemp
		}
	}
	data, _ := json.Marshal(config)
	return data
}

// supervisorPython is the interpreter a generation was started with. It is read
// from the container itself, so that renewing or measuring a running service
// does not depend on the registry still listing its profile.
func (r *DockerRunner) supervisorPython(rec Record, c dockerContainer) string {
	if len(c.Config.Entrypoint) > 0 && path.IsAbs(c.Config.Entrypoint[0]) {
		return c.Config.Entrypoint[0]
	}
	if e, err := r.findProfile(rec.Spec); err == nil {
		return e.SupervisorPython
	}
	return r.opts.PythonPath
}
