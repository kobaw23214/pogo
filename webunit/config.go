package webunit

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// Resources is what a service may use. A zero field is not set.
type Resources struct {
	CPUs                float64 `json:"cpus,omitempty"`
	MemoryMiB           int     `json:"memory_mib,omitempty"`
	Pids                int     `json:"pids,omitempty"`
	StartTimeoutSeconds int     `json:"start_timeout_seconds,omitempty"`
}

func resources(c webservice.ServiceConfig) Resources {
	return Resources{CPUs: c.CPUs, MemoryMiB: c.MemoryMiB, Pids: c.PidsLimit, StartTimeoutSeconds: c.StartTimeoutSeconds}
}

// The smallest a service may be set to; the manager's (ServiceConfig.validate).
const (
	leastCPUs   = 0.1
	leastMemory = 64
	leastPids   = 16
)

// Ignored is a resource the manifest asks for and does not get.
type Ignored struct {
	Field     string  `json:"field"`
	Requested float64 `json:"requested"`
	Limit     float64 `json:"limit"`
	Message   string  `json:"message"`
}

// settings is what a service's own settings come to: what the unit sets, else
// what the manifest asks for and may have. A value over a ceiling that was
// lowered since comes down to it.
func (h *Host) settings(u Unit, m Manifest) (webservice.ServiceConfig, []Ignored) {
	limits := h.services.Settings().Limits
	own, asked, out := u.Config.Resources, m.requested(), webservice.ServiceConfig{}
	ignored := []Ignored{}
	pick := func(field string, own, asked, least, limit float64) float64 {
		switch {
		case own > 0:
			return min(own, limit)
		case asked == 0:
			return 0
		case asked < least || asked > limit:
			ignored = append(ignored, Ignored{Field: field, Requested: asked, Limit: limit, Message: fmt.Sprintf("the manifest asks for %v, and %v to %v is allowed; the default is used", asked, least, limit)})
			return 0
		}
		return asked
	}
	out.CPUs = pick("cpus", own.CPUs, asked.CPUs, leastCPUs, limits.MaxCPUs)
	out.MemoryMiB = int(pick("memory_mib", float64(own.MemoryMiB), float64(asked.MemoryMiB), leastMemory, float64(limits.MaxMemoryMiB)))
	out.PidsLimit = int(pick("pids", float64(own.PidsLimit), float64(asked.PidsLimit), leastPids, float64(limits.MaxPidsLimit)))
	out.StartTimeoutSeconds = min(own.StartTimeoutSeconds, limits.MaxStartTimeoutSeconds)
	if m.StartTimeoutSeconds > limits.MaxStartTimeoutSeconds {
		ignored = append(ignored, Ignored{Field: "start_timeout_seconds", Requested: float64(m.StartTimeoutSeconds), Limit: float64(limits.MaxStartTimeoutSeconds), Message: fmt.Sprintf("the manifest asks for %d seconds, and at most %d are allowed; those are used", m.StartTimeoutSeconds, limits.MaxStartTimeoutSeconds)})
	}
	return out, ignored
}

// ResourcesView shows a service's resources beside what they come from.
type ResourcesView struct {
	Own       Resources `json:"own"`       // what the unit sets
	Requested Resources `json:"requested"` // what the manifest asks for
	Defaults  Resources `json:"defaults"`  // what applies to what neither sets
	Effective Resources `json:"effective"` // what the next start gets
	Running   Resources `json:"running"`   // what the running service has
	Limits    Resources `json:"limits"`    // the administrator's ceilings
	Ignored   []Ignored `json:"ignored"`   // what the manifest asks for in vain
}

// ConfigView is a service's settings. No field of it is a secret's value.
type ConfigView struct {
	Name string `json:"name"`
	// Version is the version whose manifest the rest is seen against, and
	// VersionLabel what it is called.
	Version      int           `json:"version"`
	VersionLabel string        `json:"version_label,omitempty"`
	Health       string        `json:"health"`
	Env          []Variable    `json:"env"`
	Secrets      []Secret      `json:"secrets"`
	Platform     []string      `json:"platform_env"`
	Resources    ResourcesView `json:"resources"`
	Egress       []string      `json:"egress_requested"`
	Notes        []Problem     `json:"notes"`
	// RestartRequired reports that the running service was started with other
	// settings than these.
	RestartRequired bool `json:"restart_required"`
	// SwapWhenTested: a version an Agent proposes is put into use without asking
	// when tests of exactly that source ran and all passed.
	SwapWhenTested bool `json:"swap_when_tested"`
	// AgentRestart: the service's Agent restarts it without asking.
	AgentRestart bool `json:"agent_restart"`
	// WakeAgent: the Agent on it is asked to look into what went wrong with it,
	// at most WakesPerDay times in a day (wake.go).
	WakeAgent   bool `json:"wake_agent"`
	WakesPerDay int  `json:"wakes_per_day"`
	// WakesUsed is how often it was asked in the last 24 hours, and NextWakeAt,
	// where that used up the day's, when it may be asked again.
	WakesUsed  int        `json:"wakes_used"`
	NextWakeAt *time.Time `json:"next_wake_at,omitempty"`
}

// Config reads a service's settings.
func (h *Host) Config(ctx context.Context, owner, id string) (ConfigView, error) {
	u, err := h.unit(ctx, owner, id)
	if err != nil {
		return ConfigView{}, err
	}
	return h.configOf(ctx, u)
}

func (h *Host) configOf(ctx context.Context, u Unit) (ConfigView, error) {
	view := ConfigView{Name: u.Name, SwapWhenTested: u.Config.SwapWhenTested, AgentRestart: u.Config.AgentRestart, WakeAgent: !u.Config.NoWake, WakesPerDay: wakesFor(u.Config), Env: []Variable{}, Secrets: []Secret{}, Egress: []string{}, Notes: []Problem{}}
	use, err := h.wakeUse(ctx, u)
	if err != nil {
		return ConfigView{}, err
	}
	view.WakesUsed, view.NextWakeAt = use.Used, use.Next
	m := Manifest{}
	if number := cmpOr(u.Current, u.Last); number > 0 {
		v, err := h.version(ctx, u.ID, number)
		if err != nil {
			return view, err
		}
		m, view.Version, view.VersionLabel = v.Manifest, v.Number, v.Label
	}
	view.Health = m.Health
	secrets, err := h.secrets(ctx, u)
	if err != nil {
		return view, err
	}
	declared := m.secretNames()
	names := slices.Clone(declared)
	for _, secret := range secrets {
		secret.Declared = slices.Contains(declared, secret.Name)
		view.Secrets = append(view.Secrets, secret)
		if !secret.Declared {
			names = append(names, secret.Name)
		}
	}
	for _, name := range declared {
		if !slices.ContainsFunc(view.Secrets, func(s Secret) bool { return s.Name == name }) {
			view.Secrets = append(view.Secrets, Secret{Name: name, Declared: true})
		}
	}
	sort.Slice(view.Secrets, func(i, j int) bool { return view.Secrets[i].Name < view.Secrets[j].Name })
	view.Env = h.variables(u, m, names)
	view.Platform = append([]string{"HOST", "PORT", "POGO_DATA_DIR"}, h.portNames(m)...)
	for _, v := range m.Env {
		if reservedEnv(v.Name) {
			view.Notes = append(view.Notes, Problem{Code: "ENV_RESERVED", File: ManifestFile, Message: "env " + v.Name + " is set by the platform; the manifest's is ignored"})
		}
	}
	if m.Network != nil {
		view.Egress = append(view.Egress, m.Network.Egress...)
	}
	st, err := h.status(ctx, u)
	if err != nil {
		return view, err
	}
	view.Resources = h.resourcesOf(u, m, st)
	if st.running() {
		spec, err := h.spec(ctx, u, m, false)
		if err != nil {
			return view, err
		}
		running := view.Resources.Running
		effective := view.Resources.Effective
		effective.StartTimeoutSeconds, running.StartTimeoutSeconds = 0, 0
		view.RestartRequired = effective != running || !sameEnvironment(spec, st.Spec)
		started, err := h.startedAt(ctx, u.ID, st.Generation)
		if err != nil {
			return view, err
		}
		for _, secret := range secrets {
			// A value that changed since is not what the program was given.
			if !started.IsZero() && secret.UpdatedAt.After(started) {
				view.RestartRequired = true
			}
		}
	}
	return view, nil
}

// sameEnvironment compares what two starts give the program.
func sameEnvironment(a, b webservice.Spec) bool {
	ordered := func(s webservice.Spec) (env []webservice.EnvVar, secrets []string) {
		env, secrets = slices.Clone(s.Env), slices.Clone(s.Secrets)
		slices.SortFunc(env, func(a, b webservice.EnvVar) int { return strings.Compare(a.Name, b.Name) })
		slices.Sort(secrets)
		return env, secrets
	}
	envA, secretsA := ordered(a)
	envB, secretsB := ordered(b)
	return slices.Equal(envA, envB) && slices.Equal(secretsA, secretsB)
}

func cmpOr(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

func (h *Host) resourcesOf(u Unit, m Manifest, st *status) ResourcesView {
	policy := h.services.Settings()
	limits := policy.Limits
	view := ResourcesView{
		Own:    resources(u.Config.Resources),
		Limits: Resources{CPUs: limits.MaxCPUs, MemoryMiB: limits.MaxMemoryMiB, Pids: limits.MaxPidsLimit, StartTimeoutSeconds: limits.MaxStartTimeoutSeconds},
	}
	view.Requested = resources(m.requested())
	view.Requested.StartTimeoutSeconds = m.StartTimeoutSeconds
	next, ignored := h.settings(u, m)
	view.Ignored = ignored
	view.Defaults = Resources{CPUs: policy.Settings.CPUs, MemoryMiB: policy.Settings.MemoryMiB, Pids: defaultPids, StartTimeoutSeconds: defaultStartTimeout}
	if row, ok := h.services.Capabilities().Profile(m.Profile, m.Version); ok && row.DefaultPids > 0 {
		view.Defaults.Pids = row.DefaultPids
	}
	if st != nil {
		if state, err := h.services.ServiceConfig(h.scope(u), u.Service); err == nil {
			view.Defaults = resources(state.Defaults)
			if st.running() {
				view.Running = resources(state.Running)
			}
		}
	}
	if m.StartTimeoutSeconds > 0 {
		view.Defaults.StartTimeoutSeconds = min(m.StartTimeoutSeconds, limits.MaxStartTimeoutSeconds)
	}
	view.Effective = view.Defaults
	if next.CPUs > 0 {
		view.Effective.CPUs = next.CPUs
	}
	if next.MemoryMiB > 0 {
		view.Effective.MemoryMiB = next.MemoryMiB
	}
	if next.PidsLimit > 0 {
		view.Effective.Pids = next.PidsLimit
	}
	if next.StartTimeoutSeconds > 0 {
		view.Effective.StartTimeoutSeconds = next.StartTimeoutSeconds
	}
	return view
}

// What a service gets that nobody set anything for, before it has a record
// that says so itself.
const (
	defaultPids         = 128
	defaultStartTimeout = 60
)

// ConfigPatch is a change of a service's settings. What is absent stays.
type ConfigPatch struct {
	Name *string
	// Env sets a variable, or with nil takes the unit's own value away.
	Env map[string]*string
	// Resources sets one of cpus, memory_mib, pids and start_timeout_seconds,
	// or with nil takes the unit's own value away.
	Resources map[string]*float64
	// Later saves without restarting a running service.
	Later          bool
	SwapWhenTested *bool
	AgentRestart   *bool
	WakeAgent      *bool
	WakesPerDay    *int
	By             string
}

// ConfigUpdate is the settings after a change. Restarted is set when the
// running service is being restarted with them; Error says why it is not, with
// the settings saved all the same.
type ConfigUpdate struct {
	ConfigView
	Restarted bool              `json:"restarted"`
	Error     *webservice.Error `json:"restart_error,omitempty"`
}

// SetConfig changes a service's settings. A service that is running is
// restarted, that one only, when the change makes a difference to it.
func (h *Host) SetConfig(ctx context.Context, owner, id string, patch ConfigPatch) (ConfigUpdate, error) {
	u, unlock, err := h.turn(ctx, owner, id)
	if err != nil {
		return ConfigUpdate{}, err
	}
	defer unlock()
	next, err := h.patched(ctx, u, patch)
	if err != nil {
		return ConfigUpdate{}, err
	}
	renamed := next.Name != u.Name
	differs := next.Config.Resources != u.Config.Resources || !maps.Equal(next.Config.Env, u.Config.Env)
	asking := next.Config.NoWake != u.Config.NoWake || next.Config.WakesPerDay != u.Config.WakesPerDay
	if renamed || differs || asking || next.Config.SwapWhenTested != u.Config.SwapWhenTested || next.Config.AgentRestart != u.Config.AgentRestart {
		if u, err = h.update(ctx, id, func(u *Unit) error { u.Name, u.Config = next.Name, next.Config; return nil }); err != nil {
			return ConfigUpdate{}, err
		}
		if err = h.record(context.WithoutCancel(ctx), owner, id, patch.By, "config", patch.describe()); err != nil {
			return ConfigUpdate{}, err
		}
		h.changed(u)
	}
	update := ConfigUpdate{}
	if renamed && u.Service != "" {
		// The record's title is what the manager's own listings show.
		if _, err = h.services.Execute(ctx, h.scope(u), webservice.Request{Action: "rename", OperationID: randomID("unit-"), ServiceID: u.Service, Spec: webservice.Spec{DisplayName: u.Name}}); err != nil {
			update.Error = asError(err)
		}
	}
	if differs && !patch.Later {
		st, err := h.status(ctx, u)
		if err != nil {
			return ConfigUpdate{}, err
		}
		if st.running() {
			view, err := h.configOf(ctx, u)
			if err != nil {
				return ConfigUpdate{}, err
			}
			if view.RestartRequired {
				if u, err = h.begin(ctx, u, u.wanted(), patch.By); err != nil {
					update.Error = asError(err)
				} else {
					update.Restarted = true
				}
			}
		}
	}
	if update.ConfigView, err = h.configOf(context.WithoutCancel(ctx), u); err != nil {
		return ConfigUpdate{}, err
	}
	return update, nil
}

// describe names what a patch touches, for the audit trail.
func (p ConfigPatch) describe() string {
	names := []string{}
	if p.Name != nil {
		names = append(names, "name")
	}
	if p.SwapWhenTested != nil {
		names = append(names, fmt.Sprintf("swap_when_tested=%v", *p.SwapWhenTested))
	}
	if p.AgentRestart != nil {
		names = append(names, fmt.Sprintf("agent_restart=%v", *p.AgentRestart))
	}
	if p.WakeAgent != nil {
		names = append(names, fmt.Sprintf("wake_agent=%v", *p.WakeAgent))
	}
	if p.WakesPerDay != nil {
		names = append(names, fmt.Sprintf("wakes_per_day=%d", *p.WakesPerDay))
	}
	for name := range p.Env {
		names = append(names, "env "+name)
	}
	for name := range p.Resources {
		names = append(names, name)
	}
	sort.Strings(names)
	return clip(strings.Join(names, ", "), 1000)
}

// patched is a unit with a change of its settings, or why it cannot be made.
func (h *Host) patched(ctx context.Context, u Unit, patch ConfigPatch) (Unit, error) {
	var err error
	if patch.Name != nil {
		if u.Name, err = cleanName(*patch.Name); err != nil {
			return u, err
		}
	}
	if patch.SwapWhenTested != nil {
		u.Config.SwapWhenTested = *patch.SwapWhenTested
	}
	if patch.AgentRestart != nil {
		u.Config.AgentRestart = *patch.AgentRestart
	}
	if patch.WakeAgent != nil {
		u.Config.NoWake = !*patch.WakeAgent
	}
	if patch.WakesPerDay != nil {
		n := *patch.WakesPerDay
		if n < 1 || n > MaxWakesPerDay {
			return u, failWith(CodeInvalidSettings, fmt.Sprintf("wakes_per_day must be between 1 and %d", MaxWakesPerDay), map[string]any{"field": "wakes_per_day", "limit": MaxWakesPerDay})
		}
		// The default is kept as none, so that it follows the default.
		u.Config.WakesPerDay = n
		if n == DefaultWakesPerDay {
			u.Config.WakesPerDay = 0
		}
	}
	limits := h.services.Settings().Limits
	refuse := func(field string, low, high any) error {
		return failWith(CodeInvalidSettings, fmt.Sprintf("%s must be between %v and %v, the administrator's ceiling", field, low, high), map[string]any{"field": field, "limit": high})
	}
	for field, value := range patch.Resources {
		n := 0.0
		if value != nil {
			n = *value
		}
		whole := n == math.Trunc(n) && math.Abs(n) < 1<<31
		own := &u.Config.Resources
		switch field {
		case "cpus":
			if n != 0 && (math.IsNaN(n) || n < leastCPUs || n > limits.MaxCPUs) {
				return u, refuse(field, leastCPUs, limits.MaxCPUs)
			}
			own.CPUs = n
		case "memory_mib":
			if n != 0 && (!whole || n < leastMemory || n > float64(limits.MaxMemoryMiB)) {
				return u, refuse(field, leastMemory, limits.MaxMemoryMiB)
			}
			own.MemoryMiB = int(n)
		case "pids":
			if n != 0 && (!whole || n < leastPids || n > float64(limits.MaxPidsLimit)) {
				return u, refuse(field, leastPids, limits.MaxPidsLimit)
			}
			own.PidsLimit = int(n)
		case "start_timeout_seconds":
			if n != 0 && (!whole || n < 1 || n > float64(limits.MaxStartTimeoutSeconds)) {
				return u, refuse(field, 1, limits.MaxStartTimeoutSeconds)
			}
			own.StartTimeoutSeconds = int(n)
		default:
			return u, fail(CodeInvalidArgument, "unknown resource "+strconv.Quote(clip(field, 64)))
		}
	}
	if len(patch.Env) == 0 {
		return u, nil
	}
	m := Manifest{}
	if number := cmpOr(u.Current, u.Last); number > 0 {
		v, err := h.version(ctx, u.ID, number)
		if err != nil {
			return u, err
		}
		m = v.Manifest
	}
	secrets, err := h.secrets(ctx, u)
	if err != nil {
		return u, err
	}
	ports := h.portNames(m)
	env := maps.Clone(u.Config.Env)
	if env == nil {
		env = map[string]string{}
	}
	for name, value := range patch.Env {
		if value == nil {
			delete(env, name)
			continue
		}
		switch {
		case !envName.MatchString(name):
			return u, fail(CodeInvalidArgument, "a variable's name must be letters, digits and underscores, not starting with a digit")
		case reservedEnv(name) || slices.Contains(ports, name):
			return u, failWith(CodeInvalidArgument, name+" is set by the platform and cannot be changed", map[string]any{"name": name})
		case slices.Contains(m.secretNames(), name) || slices.ContainsFunc(secrets, func(s Secret) bool { return s.Name == name }):
			return u, failWith(CodeInvalidArgument, name+" is a secret; set its value as one", map[string]any{"name": name})
		case len(*value) > maxEnvValue || strings.ContainsRune(*value, 0) || !utf8.ValidString(*value):
			return u, failWith(CodeInvalidArgument, "the value of "+name+" must be text of at most "+strconv.Itoa(maxEnvValue)+" bytes", map[string]any{"name": name, "limit": maxEnvValue})
		}
		env[name] = *value
	}
	u.Config.Env = env
	if len(env) == 0 {
		u.Config.Env = nil
	}
	total := 0
	all := h.variables(u, m, m.secretNames())
	for _, v := range all {
		total += len(v.Name) + len(v.Value)
	}
	if len(all) > maxEnv || total > maxEnvBytes {
		return u, failWith(CodeInvalidArgument, "a service can have at most "+strconv.Itoa(maxEnv)+" variables, of "+size(maxEnvBytes)+" together", map[string]any{"limit": maxEnv})
	}
	return u, nil
}

// SecretUpdate is a secret after a change of its value.
type SecretUpdate struct {
	Secret
	// RestartRequired reports that the service is running: it has what it was
	// started with until it is restarted.
	RestartRequired bool `json:"restart_required"`
}

// SetSecret gives a secret its value. It takes effect at the next start.
func (h *Host) SetSecret(ctx context.Context, owner, id, name, value, by string) (SecretUpdate, error) {
	u, unlock, err := h.turn(ctx, owner, id)
	if err != nil {
		return SecretUpdate{}, err
	}
	defer unlock()
	m, err := h.currentManifest(ctx, u)
	if err != nil {
		return SecretUpdate{}, err
	}
	if slices.Contains(h.portNames(m), name) {
		return SecretUpdate{}, fail(CodeInvalidArgument, name+" is set by the platform and cannot be a secret")
	}
	if _, plain := u.Config.Env[name]; plain {
		return SecretUpdate{}, failWith(CodeInvalidArgument, name+" is a plain variable of this service; take that away first", map[string]any{"name": name})
	}
	if err = h.putSecret(ctx, u, name, value, by); err != nil {
		return SecretUpdate{}, err
	}
	h.changed(u)
	return h.secretUpdate(ctx, u, m, name)
}

// DeleteSecret takes a secret's value away.
func (h *Host) DeleteSecret(ctx context.Context, owner, id, name, by string) (SecretUpdate, error) {
	u, unlock, err := h.turn(ctx, owner, id)
	if err != nil {
		return SecretUpdate{}, err
	}
	defer unlock()
	m, err := h.currentManifest(ctx, u)
	if err != nil {
		return SecretUpdate{}, err
	}
	if err = h.deleteSecret(ctx, u, name, by); err != nil {
		return SecretUpdate{}, err
	}
	h.changed(u)
	return h.secretUpdate(ctx, u, m, name)
}

func (h *Host) currentManifest(ctx context.Context, u Unit) (Manifest, error) {
	number := cmpOr(u.Current, u.Last)
	if number == 0 {
		return Manifest{}, nil
	}
	v, err := h.version(ctx, u.ID, number)
	return v.Manifest, err
}

func (h *Host) secretUpdate(ctx context.Context, u Unit, m Manifest, name string) (SecretUpdate, error) {
	ctx = context.WithoutCancel(ctx)
	update := SecretUpdate{Secret: Secret{Name: name}}
	secrets, err := h.secrets(ctx, u)
	if err != nil {
		return update, err
	}
	for _, secret := range secrets {
		if secret.Name == name {
			update.Secret = secret
		}
	}
	update.Declared = slices.Contains(m.secretNames(), name)
	st, err := h.status(ctx, u)
	update.RestartRequired = st.running()
	return update, err
}
