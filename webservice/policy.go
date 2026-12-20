package webservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxLeaseSeconds is the largest whole-second lease representable by a Go
// time.Duration. Leases have no product-level two-hour cap.
const MaxLeaseSeconds = 9223372036

// RuntimeConfig is compared with == and its JSON digest is a container label, so
// it must stay a flat comparable struct and every later field must be omitempty.
// PidsLimit, Network and Restart belong to the Web 服务 contract
// (docs/design/web-services.md §4.1); zero values mean today's behaviour.
type RuntimeConfig struct {
	InternalPort int     `json:"internal_port"`
	CPUs         float64 `json:"cpus"`
	MemoryMiB    int     `json:"memory_mib"`
	PidsLimit    int     `json:"pids_limit,omitempty"`
	Network      string  `json:"network,omitempty"`
	Restart      string  `json:"restart,omitempty"`
	// Egress is what the service may reach outside, webegress.Policy.String(),
	// empty for nothing (docs/design/web-services-egress.md). Only with the
	// loopback layout, and only to a runner that reports FeatureEgress: one that
	// does not refuses the field (RunnerRPCClient leaves it out of what it sends
	// such a runner). No gateway is ever sent it (GatewayRecord).
	Egress string `json:"egress,omitempty"`
}

// GatewayRecord is a record as a gateway is told it: without where its service
// may reach outside, which only the runner reads. A gateway from before that
// (r85's) reads its control requests strictly, each with the whole record in
// it, and refuses a record that has the field: with it, an approved service
// would be neither applied nor revoked, and stay stopping for good.
func GatewayRecord(r Record) Record {
	r.Runtime.Egress = ""
	return r
}

func (r RuntimeConfig) Validate() error {
	if r.InternalPort < 1024 || r.InternalPort > 65535 || math.IsNaN(r.CPUs) || math.IsInf(r.CPUs, 0) || r.CPUs < .1 || r.CPUs > 64 || r.MemoryMiB < 64 || r.MemoryMiB > 65536 {
		return Fail("INVALID_SETTINGS", "website runtime requires port 1024–65535, CPU 0.1–64 and memory 64–65536 MiB")
	}
	return nil
}

func (r RuntimeConfig) Normalized() (RuntimeConfig, error) {
	if r == (RuntimeConfig{}) {
		r = DefaultPolicy().Runtime()
	}
	return r, r.Validate()
}

type Policy struct {
	DefaultLeaseSeconds int     `json:"default_lease_seconds"`
	MaxPerSession       int     `json:"max_per_session"`
	MaxPerUser          int     `json:"max_per_user"`
	MaxTotal            int     `json:"max_total"`
	InternalPort        int     `json:"internal_port"`
	CPUs                float64 `json:"cpus"`
	MemoryMiB           int     `json:"memory_mib"`
	// What one service may set for itself, and how many standing services an
	// account may have. Zero means the default (see Limits), so a registry and
	// a settings page from before these existed read exactly as they did. They
	// are kept in services.json, never in registry.json: an older host would
	// drop them when it rewrites the policy.
	MaxCPUs                float64 `json:"max_cpus,omitempty"`
	MaxMemoryMiB           int     `json:"max_memory_mib,omitempty"`
	MaxPidsLimit           int     `json:"max_pids_limit,omitempty"`
	MaxStartTimeoutSeconds int     `json:"max_start_timeout_seconds,omitempty"`
	MaxServicesPerUser     int     `json:"max_services_per_user,omitempty"`
	// MaxServiceLeaseSeconds bounds how long a standing service runs before it
	// has to be started again; zero means it does not expire.
	MaxServiceLeaseSeconds int `json:"max_service_lease_seconds,omitempty"`
	// MaxBuildsPerUser bounds how many builds of one account may be under way
	// at a time; zero means the default.
	MaxBuildsPerUser   int `json:"max_builds_per_user,omitempty"`
	MaxPreviewsPerUser int `json:"max_previews_per_user,omitempty"`
	// What one build may use: CPU, memory, time and disk. Zero means the
	// runner's own number, which is what it reports (see BuildLimits).
	BuildCPUs      float64 `json:"build_cpus,omitempty"`
	BuildMemoryMiB int     `json:"build_memory_mib,omitempty"`
	BuildSeconds   int     `json:"build_seconds,omitempty"`
	BuildDiskMiB   int     `json:"build_disk_mib,omitempty"`
}

// What every runner accepts as a build's limits, whatever it was configured
// with (build.go, the runner's side). A runner's own configuration is only what
// it uses where a request asks for nothing; it is no ceiling.
var (
	leastBuildLimits = BuildLimits{CPUs: 0.1, MemoryMiB: 64, Seconds: 1, DiskMiB: 16}
	mostBuildLimits  = BuildLimits{CPUs: 64, MemoryMiB: 256 << 10, Seconds: 24 * 3600, DiskMiB: 1 << 20}
	// What a build is held to when neither the administrator nor the runner
	// names a number.
	usualBuildLimits = BuildLimits{CPUs: 2, MemoryMiB: 2048, Seconds: 600, DiskMiB: 4096}
)

// BuildLimits resolves what one build may use on a runner that reports own: the
// administrator's number where one is set, else the runner's, else the usual
// one, each held to what a runner accepts so that no build is refused for its
// limits.
func (p Policy) BuildLimits(own *BuildLimits) BuildLimits {
	limits := usualBuildLimits
	if own != nil {
		if own.CPUs > 0 {
			limits.CPUs = own.CPUs
		}
		if own.MemoryMiB > 0 {
			limits.MemoryMiB = own.MemoryMiB
		}
		if own.Seconds > 0 {
			limits.Seconds = own.Seconds
		}
		if own.DiskMiB > 0 {
			limits.DiskMiB = own.DiskMiB
		}
	}
	if p.BuildCPUs != 0 {
		limits.CPUs = p.BuildCPUs
	}
	if p.BuildMemoryMiB != 0 {
		limits.MemoryMiB = p.BuildMemoryMiB
	}
	if p.BuildSeconds != 0 {
		limits.Seconds = p.BuildSeconds
	}
	if p.BuildDiskMiB != 0 {
		limits.DiskMiB = p.BuildDiskMiB
	}
	low, high := leastBuildLimits, mostBuildLimits
	if math.IsNaN(limits.CPUs) {
		limits.CPUs = usualBuildLimits.CPUs
	}
	limits.CPUs = min(max(limits.CPUs, low.CPUs), high.CPUs)
	limits.MemoryMiB = min(max(limits.MemoryMiB, low.MemoryMiB), high.MemoryMiB)
	limits.Seconds = min(max(limits.Seconds, low.Seconds), high.Seconds)
	limits.DiskMiB = min(max(limits.DiskMiB, low.DiskMiB), high.DiskMiB)
	return limits
}

// ServiceLimits is the policy's per-service part with every default filled in.
type ServiceLimits struct {
	MaxCPUs                float64 `json:"max_cpus"`
	MaxMemoryMiB           int     `json:"max_memory_mib"`
	MaxPidsLimit           int     `json:"max_pids_limit"`
	MaxStartTimeoutSeconds int     `json:"max_start_timeout_seconds"`
	MaxServicesPerUser     int     `json:"max_services_per_user"`
	MaxServiceLeaseSeconds int     `json:"max_service_lease_seconds"`
	MaxBuildsPerUser       int     `json:"max_builds_per_user"`
	MaxPreviewsPerUser     int     `json:"max_previews_per_user,omitempty"`
}

// Limits resolves the ceilings. The platform's own default CPU and memory are
// always within them.
func (p Policy) Limits() ServiceLimits {
	limits := ServiceLimits{MaxCPUs: 2, MaxMemoryMiB: 2048, MaxPidsLimit: 512, MaxStartTimeoutSeconds: 300, MaxServicesPerUser: 10, MaxServiceLeaseSeconds: p.MaxServiceLeaseSeconds, MaxBuildsPerUser: 4, MaxPreviewsPerUser: 2}
	if p.MaxPreviewsPerUser != 0 {
		limits.MaxPreviewsPerUser = p.MaxPreviewsPerUser
	}
	if p.MaxCPUs != 0 {
		limits.MaxCPUs = p.MaxCPUs
	}
	if p.MaxMemoryMiB != 0 {
		limits.MaxMemoryMiB = p.MaxMemoryMiB
	}
	if p.MaxPidsLimit != 0 {
		limits.MaxPidsLimit = p.MaxPidsLimit
	}
	if p.MaxStartTimeoutSeconds != 0 {
		limits.MaxStartTimeoutSeconds = p.MaxStartTimeoutSeconds
	}
	if p.MaxServicesPerUser != 0 {
		limits.MaxServicesPerUser = p.MaxServicesPerUser
	}
	if p.MaxBuildsPerUser != 0 {
		limits.MaxBuildsPerUser = p.MaxBuildsPerUser
	}
	limits.MaxCPUs, limits.MaxMemoryMiB = max(limits.MaxCPUs, p.CPUs), max(limits.MaxMemoryMiB, p.MemoryMiB)
	return limits
}

// sidePolicy is the part of the policy stored in services.json.
type sidePolicy struct {
	MaxCPUs                float64 `json:"max_cpus,omitempty"`
	MaxMemoryMiB           int     `json:"max_memory_mib,omitempty"`
	MaxPidsLimit           int     `json:"max_pids_limit,omitempty"`
	MaxStartTimeoutSeconds int     `json:"max_start_timeout_seconds,omitempty"`
	MaxServicesPerUser     int     `json:"max_services_per_user,omitempty"`
	MaxServiceLeaseSeconds int     `json:"max_service_lease_seconds,omitempty"`
	MaxBuildsPerUser       int     `json:"max_builds_per_user,omitempty"`
	MaxPreviewsPerUser     int     `json:"max_previews_per_user,omitempty"`
	BuildCPUs              float64 `json:"build_cpus,omitempty"`
	BuildMemoryMiB         int     `json:"build_memory_mib,omitempty"`
	BuildSeconds           int     `json:"build_seconds,omitempty"`
	BuildDiskMiB           int     `json:"build_disk_mib,omitempty"`
}

func (p Policy) side() sidePolicy {
	return sidePolicy{
		MaxCPUs: p.MaxCPUs, MaxMemoryMiB: p.MaxMemoryMiB, MaxPidsLimit: p.MaxPidsLimit, MaxStartTimeoutSeconds: p.MaxStartTimeoutSeconds,
		MaxServicesPerUser: p.MaxServicesPerUser, MaxServiceLeaseSeconds: p.MaxServiceLeaseSeconds, MaxBuildsPerUser: p.MaxBuildsPerUser, MaxPreviewsPerUser: p.MaxPreviewsPerUser,
		BuildCPUs: p.BuildCPUs, BuildMemoryMiB: p.BuildMemoryMiB, BuildSeconds: p.BuildSeconds, BuildDiskMiB: p.BuildDiskMiB,
	}
}

func (p Policy) withSide(side sidePolicy) Policy {
	p.MaxCPUs, p.MaxMemoryMiB, p.MaxPidsLimit, p.MaxStartTimeoutSeconds = side.MaxCPUs, side.MaxMemoryMiB, side.MaxPidsLimit, side.MaxStartTimeoutSeconds
	p.MaxServicesPerUser, p.MaxServiceLeaseSeconds, p.MaxBuildsPerUser = side.MaxServicesPerUser, side.MaxServiceLeaseSeconds, side.MaxBuildsPerUser
	p.MaxPreviewsPerUser = side.MaxPreviewsPerUser
	p.BuildCPUs, p.BuildMemoryMiB, p.BuildSeconds, p.BuildDiskMiB = side.BuildCPUs, side.BuildMemoryMiB, side.BuildSeconds, side.BuildDiskMiB
	return p
}

// limitRules checks each explicitly set ceiling on its own, so one that stopped
// fitting can be put back to its default without touching the others.
var limitRules = []struct {
	invalid func(Policy) bool
	message string
	reset   func(*Policy)
}{
	{func(p Policy) bool {
		return p.MaxCPUs != 0 && (math.IsNaN(p.MaxCPUs) || p.MaxCPUs < .1 || p.MaxCPUs > 64 || p.MaxCPUs < p.CPUs)
	}, "the per-service CPU ceiling must be between the default CPU and 64", func(p *Policy) { p.MaxCPUs = 0 }},
	{func(p Policy) bool {
		return p.MaxMemoryMiB != 0 && (p.MaxMemoryMiB < 64 || p.MaxMemoryMiB > 65536 || p.MaxMemoryMiB < p.MemoryMiB)
	}, "the per-service memory ceiling must be between the default memory and 65536 MiB", func(p *Policy) { p.MaxMemoryMiB = 0 }},
	{func(p Policy) bool {
		return p.MaxPidsLimit != 0 && (p.MaxPidsLimit < legacyPidsLimit || p.MaxPidsLimit > 32768)
	}, "the per-service process ceiling must be between 128 and 32768", func(p *Policy) { p.MaxPidsLimit = 0 }},
	{func(p Policy) bool {
		return p.MaxStartTimeoutSeconds != 0 && (p.MaxStartTimeoutSeconds < 60 || p.MaxStartTimeoutSeconds > 3600)
	}, "the start wait ceiling must be between 60 and 3600 seconds", func(p *Policy) { p.MaxStartTimeoutSeconds = 0 }},
	{func(p Policy) bool { return p.MaxServicesPerUser < 0 || p.MaxServicesPerUser > 10000 },
		"the number of standing services per account must be between 1 and 10000", func(p *Policy) { p.MaxServicesPerUser = 0 }},
	{func(p Policy) bool {
		return p.MaxServiceLeaseSeconds < 0 || p.MaxServiceLeaseSeconds > MaxLeaseSeconds
	}, "the longest lifetime of a standing service must be a representable number of seconds, or zero for none", func(p *Policy) { p.MaxServiceLeaseSeconds = 0 }},
	{func(p Policy) bool { return p.MaxPreviewsPerUser < 0 || p.MaxPreviewsPerUser > 10000 },
		"the number of previews per account must be between 1 and 10000", func(p *Policy) { p.MaxPreviewsPerUser = 0 }},
	// A runner holds at most 64 unfinished builds in all.
	{func(p Policy) bool { return p.MaxBuildsPerUser < 0 || p.MaxBuildsPerUser > 64 },
		"the number of builds an account may have under way must be between 1 and 64", func(p *Policy) { p.MaxBuildsPerUser = 0 }},
	{func(p Policy) bool {
		return p.BuildCPUs != 0 && !(p.BuildCPUs >= leastBuildLimits.CPUs && p.BuildCPUs <= mostBuildLimits.CPUs)
	}, "the CPU of one build must be between 0.1 and 64", func(p *Policy) { p.BuildCPUs = 0 }},
	{func(p Policy) bool {
		return p.BuildMemoryMiB != 0 && (p.BuildMemoryMiB < leastBuildLimits.MemoryMiB || p.BuildMemoryMiB > mostBuildLimits.MemoryMiB)
	}, "the memory of one build must be between 64 and 262144 MiB", func(p *Policy) { p.BuildMemoryMiB = 0 }},
	{func(p Policy) bool {
		return p.BuildSeconds != 0 && (p.BuildSeconds < leastBuildLimits.Seconds || p.BuildSeconds > mostBuildLimits.Seconds)
	}, "the time of one build must be between 1 second and 24 hours", func(p *Policy) { p.BuildSeconds = 0 }},
	{func(p Policy) bool {
		return p.BuildDiskMiB != 0 && (p.BuildDiskMiB < leastBuildLimits.DiskMiB || p.BuildDiskMiB > mostBuildLimits.DiskMiB)
	}, "the disk of one build must be between 16 and 1048576 MiB", func(p *Policy) { p.BuildDiskMiB = 0 }},
}

// validateLimits checks the ceilings an administrator set explicitly.
func (p Policy) validateLimits() error {
	for _, rule := range limitRules {
		if rule.invalid(p) {
			return Fail("INVALID_SETTINGS", rule.message)
		}
	}
	return nil
}

func DefaultPolicy() Policy {
	return Policy{DefaultLeaseSeconds: 7200, MaxPerSession: 2, MaxPerUser: 4, MaxTotal: 16, InternalPort: 8080, CPUs: 1, MemoryMiB: 512}
}

func (p Policy) Runtime() RuntimeConfig {
	return RuntimeConfig{InternalPort: p.InternalPort, CPUs: p.CPUs, MemoryMiB: p.MemoryMiB}
}

func (p Policy) Validate() error {
	if p.DefaultLeaseSeconds < 1 || p.DefaultLeaseSeconds > MaxLeaseSeconds {
		return Fail("INVALID_SETTINGS", "default website lifetime must be a positive representable number of seconds")
	}
	if p.MaxPerSession < 1 || p.MaxPerSession > 10000 || p.MaxPerUser < 1 || p.MaxPerUser > 10000 || p.MaxTotal < 1 || p.MaxTotal > 10000 {
		return Fail("INVALID_SETTINGS", "website concurrency limits must be between 1 and 10000")
	}
	if err := p.Runtime().Validate(); err != nil {
		return err
	}
	return p.validateLimits()
}

type PolicyUsage struct {
	Total    int            `json:"total"`
	Users    map[string]int `json:"users"`
	Sessions map[string]int `json:"sessions"`
	// Services counts each account's standing services, running or not. One
	// that runs is part of Total, and never of Users or Sessions.
	Services map[string]int `json:"services,omitempty"`
}

type SettingsEffects struct {
	Immediate       []string `json:"immediate"`
	RestartRequired []string `json:"restart_required"`
}

type SettingsRestart struct {
	ServiceID   string `json:"service_id"`
	Name        string `json:"name"`
	State       string `json:"state"`
	OperationID string `json:"operation_id,omitempty"`
	Error       *Error `json:"error,omitempty"`
	// Workspace is private recovery state, omitted from every public snapshot.
	Workspace string `json:"workspace,omitempty"`
}

type SettingsState struct {
	Settings Policy `json:"settings"`
	// Limits is the per-service part of Settings with its defaults filled in.
	Limits ServiceLimits `json:"limits"`
	// BuildLimits is what the next build may use: the build_* of Settings, and
	// the runner's own number for each that is not set. It is absent on a
	// platform whose runner does not build.
	BuildLimits *BuildLimits `json:"build_limits,omitempty"`
	// BuildConcurrency is how many builds the runner runs at a time. It is the
	// deployment's to change, and absent when the runner does not say.
	BuildConcurrency int               `json:"build_concurrency,omitempty"`
	Usage            PolicyUsage       `json:"usage"`
	Profiles         []string          `json:"profiles"`
	Restarting       []SettingsRestart `json:"restarting"`
}

type SettingsUpdate struct {
	Settings  Policy            `json:"settings"`
	Effects   SettingsEffects   `json:"effects"`
	Restarted []SettingsRestart `json:"restarted"`
}

func displayName(r Record) string {
	if r.DisplayName != "" {
		return r.DisplayName
	}
	if r.Spec.DisplayName != "" {
		return r.Spec.DisplayName
	}
	return r.Spec.Name
}

func normalizeDisplayName(name string) (string, error) {
	for _, c := range name {
		if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' {
			return "", Fail("INVALID_ARGUMENT", "website name cannot contain line breaks or control characters")
		}
	}
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 80 {
		return "", Fail("INVALID_ARGUMENT", "website name must contain 1–80 characters")
	}
	return name, nil
}

func (m *Manager) policyLocked() Policy {
	if m.disk.Policy == nil {
		return DefaultPolicy()
	}
	return *m.disk.Policy
}

// SetWorkspaceResolver supplies the host-owned directory lookup for records
// created before private workspace recovery metadata was persisted.
func (m *Manager) SetWorkspaceResolver(resolve func(owner, session string) (string, error)) {
	m.mu.Lock()
	m.workspaceResolver = resolve
	m.mu.Unlock()
}

func (m *Manager) Profiles() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.profiles...)
}

func (b *boundBackend) Profiles() []string { return b.manager.Profiles() }

// legacyProfile is what a runner that reports nothing can run, and what a
// request that names no profile gets. legacyPidsLimit is the process limit a
// runner applies when RuntimeConfig.PidsLimit is zero.
const (
	legacyProfile   = "python-web"
	legacyPidsLimit = 128
)

// DefaultProfile is the profile of a platform that reports none.
const DefaultProfile = legacyProfile

var (
	viewProfileName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	viewVersionName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
)

// CapabilityView is the host's merged picture of what the runner and the
// gateway offer. It is rebuilt by every Preflight and at intervals after it,
// and it only ever decides what the next generation of a service gets: a
// generation that is already running is never changed by it. A view is not
// modified once built.
type CapabilityView struct {
	// Profiles holds every row the runner knows. Run is set on the rows a
	// service can be started with on this platform now; the others stay in the
	// list with Reason, so an administrator can see what is missing.
	Profiles []ProfileInfo `json:"profiles"`
	// Features is empty unless Negotiated.
	Features []string `json:"features"`
	// Negotiated reports that the runner and the gateway both answered
	// capabilities. Only then may a record carry a field of the Web 服务
	// contract: an older peer decodes records strictly and rejects them.
	Negotiated bool `json:"negotiated"`
	// Loopback reports the network layout a new generation gets.
	Loopback       bool         `json:"loopback"`
	LoopbackReason string       `json:"loopback_reason,omitempty"`
	WebsitePool    string       `json:"website_pool,omitempty"`
	BuildLimits    *BuildLimits `json:"build_limits,omitempty"`
	// BuildConcurrency is how many builds the runner runs at a time; zero when
	// it does not say.
	BuildConcurrency int      `json:"build_concurrency,omitempty"`
	Notes            []string `json:"notes,omitempty"`
	// BrowserOrigin is where the native browser reaches the gateway's main
	// host, as the gateway tells it; empty where that was not verified or
	// there are no workspace previews.
	BrowserOrigin string `json:"browser_origin,omitempty"`
}

// Has reports whether a feature can be used on this platform.
func (v CapabilityView) Has(feature string) bool {
	for _, f := range v.Features {
		if f == feature {
			return true
		}
	}
	return false
}

// SourceArtifacts reports that a standing service without build steps has a
// result of its source: the runner takes an artifact build without steps and
// starts services from results.
func (v CapabilityView) SourceArtifacts() bool {
	return v.Negotiated && v.Has(FeatureBuild) && v.Has(FeatureArtifactLaunch) && v.Has(FeatureSourceArtifact)
}

// Available lists the profiles a service can be started with, in the runner's
// order.
func (v CapabilityView) Available() []string {
	names := []string{}
	for _, row := range v.Profiles {
		if row.Run && !slices.Contains(names, row.Profile) {
			names = append(names, row.Profile)
		}
	}
	return names
}

// Versions lists the usable versions of a profile. A runner that keeps no
// registry has one unnamed version per profile, so the list is empty.
func (v CapabilityView) Versions(profile string) []string {
	versions := []string{}
	for _, row := range v.Profiles {
		if row.Run && row.Profile == profile && row.Version != "" {
			versions = append(versions, row.Version)
		}
	}
	return versions
}

// Profile returns the usable row for a profile and version. An empty version
// selects the first usable row. A specification for a profile with several
// versions is pinned to that row's version when it is normalized, so that the
// host and the runner cannot disagree about which one a record means.
func (v CapabilityView) Profile(profile, version string) (ProfileInfo, bool) {
	for _, row := range v.Profiles {
		if row.Run && row.Profile == profile && (version == "" || row.Version == version) {
			return row, true
		}
	}
	return ProfileInfo{}, false
}

// unavailable explains why a profile or version cannot be used, naming what is
// missing when the runner said so.
func (v CapabilityView) unavailable(profile, version string) *Error {
	available := v.Available()
	details := map[string]any{"available": available}
	if versions := v.Versions(profile); len(versions) > 0 {
		details["versions"] = versions
		if version != "" {
			return &Error{Code: "PROFILE_UNAVAILABLE", Message: profile + " " + version + " is not available on this platform; usable versions: " + strings.Join(versions, ", "), Details: details}
		}
	}
	for _, row := range v.Profiles {
		if row.Profile == profile && (version == "" || row.Version == version) && row.Reason != "" {
			details["reason"] = row.Reason
			return &Error{Code: "PROFILE_UNAVAILABLE", Message: strings.TrimSpace(profile+" "+row.Version) + " is not available on this platform: " + row.Reason, Details: details}
		}
	}
	return &Error{Code: "PROFILE_UNAVAILABLE", Message: "the selected website runtime profile is not installed on this platform; available: " + strings.Join(available, ", "), Details: details}
}

// contractUnavailable is the answer to a request that would put a contract
// field on the wire while a peer is an older build.
func contractUnavailable(what string) *Error {
	return &Error{Code: "FEATURE_UNAVAILABLE", Message: what + " needs a runner and a gateway that both support Web services; this platform's have not both been upgraded"}
}

// olderPeer reports whether a capabilities request failed because the peer does
// not know the question at all, which is how an older build answers.
func olderPeer(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Code == "NOT_FOUND" || e.Code == "INVALID_REQUEST")
}

// buildCapabilityView merges the two answers. runner or gateway is nil when
// that peer does not report capabilities; names is the runner's plain profile
// list, used only then.
func buildCapabilityView(runner *Capabilities, names []string, gateway *GatewayCapabilities, notes []string) CapabilityView {
	view := CapabilityView{Profiles: []ProfileInfo{}, Features: []string{}, Negotiated: runner != nil && gateway != nil, Notes: notes}
	seen := map[string]bool{}
	if runner == nil {
		view.Notes = append(view.Notes, "the runner does not report capabilities; only its profile list is used")
		for _, name := range names {
			if viewProfileName.MatchString(name) && !seen[name] {
				seen[name] = true
				view.Profiles = append(view.Profiles, ProfileInfo{Profile: name, Run: true})
			}
		}
	} else {
		for _, row := range runner.Profiles {
			key := row.Profile + "\x00" + row.Version
			if !viewProfileName.MatchString(row.Profile) || row.Version != "" && !viewVersionName.MatchString(row.Version) || seen[key] {
				continue
			}
			seen[key] = true
			// A row whose defaults need a contract field cannot be started while
			// the gateway would reject the record.
			if row.Run && !view.Negotiated && row.DefaultPids != 0 && row.DefaultPids != legacyPidsLimit {
				row.Run, row.Reason = false, "it needs a gateway that supports Web services"
			}
			if !row.Run && row.Reason == "" {
				row.Reason = "it is not installed on the runner"
			}
			view.Profiles = append(view.Profiles, row)
		}
	}
	if gateway == nil {
		view.Notes = append(view.Notes, "the gateway does not report capabilities; Web services features stay off until it does")
	}
	if view.Negotiated {
		for _, feature := range runner.Features {
			if feature == FeatureWorkspacePreview && !gateway.WorkspacePreview {
				continue
			}
			if !slices.Contains(view.Features, feature) {
				view.Features = append(view.Features, feature)
			}
		}
		view.BuildLimits, view.BuildConcurrency = runner.BuildLimits, max(runner.BuildConcurrency, 0)
		if view.Has(FeatureWorkspacePreview) {
			view.BrowserOrigin = browserOrigin(gateway.BrowserOrigin)
		}
	}
	switch {
	case runner == nil:
		view.LoopbackReason = "the runner does not report capabilities"
	case gateway == nil:
		view.LoopbackReason = "the gateway does not report capabilities"
	case !runner.Has(FeatureLoopbackNetwork):
		view.LoopbackReason = "the runner does not offer the loopback network layout"
	case !gateway.DropsWebsitePeers:
		view.LoopbackReason = "the gateway does not drop connections from the website pool"
	case runner.WebsitePool == "" || gateway.WebsitePool == "":
		view.LoopbackReason = "the runner and the gateway must both name the website pool"
	default:
		ours, runnerErr := netip.ParsePrefix(runner.WebsitePool)
		theirs, gatewayErr := netip.ParsePrefix(gateway.WebsitePool)
		switch {
		case runnerErr != nil || gatewayErr != nil:
			view.LoopbackReason = "the website pool is not a network: runner " + strconv.Quote(runner.WebsitePool) + ", gateway " + strconv.Quote(gateway.WebsitePool)
		case ours.Masked() != theirs.Masked():
			view.LoopbackReason = "the runner and the gateway name different website pools: " + ours.Masked().String() + " and " + theirs.Masked().String()
		default:
			view.Loopback, view.WebsitePool = true, ours.Masked().String()
		}
	}
	return view
}

// Capabilities returns the current view.
func (m *Manager) Capabilities() CapabilityView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.view
}

func (b *boundBackend) Capabilities() CapabilityView { return b.manager.Capabilities() }

// askCapabilities reads what the runner and the gateway offer and rebuilds the
// view. A peer that does not know the question is an older build and offers
// nothing. Any other failure keeps that peer's last answer, so one lost request
// does not switch a platform's features off. strict is set by Preflight, where
// a runner that cannot even list its profiles is an error, as it always was.
func (m *Manager) askCapabilities(ctx context.Context, runner, gateway, strict bool) error {
	m.capabilityMu.Lock()
	defer m.capabilityMu.Unlock()
	m.mu.Lock()
	runnerCaps, gatewayCaps, names := m.runnerCaps, m.gatewayCaps, m.profileNames
	m.mu.Unlock()
	notes := []string{}
	if runner {
		source, reports := m.options.Runner.(CapabilityRunner)
		if !reports {
			runnerCaps = nil
		} else if caps, err := source.Capabilities(ctx); err == nil {
			runnerCaps = &caps
		} else if olderPeer(err) {
			runnerCaps = nil
		} else {
			notes = append(notes, "the runner's capabilities could not be read; its last answer is kept")
		}
		if lister, lists := m.options.Runner.(interface {
			Profiles(context.Context) ([]string, error)
		}); lists && runnerCaps == nil {
			listed, err := lister.Profiles(ctx)
			if err != nil && strict {
				return err
			}
			if err == nil {
				names = listed
			}
		}
	}
	if gateway {
		source, reports := m.options.Gateway.(CapabilityGateway)
		if !reports {
			gatewayCaps = nil
		} else if caps, err := source.Capabilities(ctx); err == nil {
			gatewayCaps = &caps
		} else if olderPeer(err) {
			gatewayCaps = nil
		} else {
			notes = append(notes, "the gateway's capabilities could not be read; its last answer is kept")
		}
	}
	view := buildCapabilityView(runnerCaps, names, gatewayCaps, notes)
	m.mu.Lock()
	m.runnerCaps, m.gatewayCaps, m.profileNames, m.view, m.profiles = runnerCaps, gatewayCaps, names, view, view.Available()
	m.mu.Unlock()
	return nil
}

// ServiceConfig is what one service sets for itself. A zero field is not set:
// CPU and memory then follow the policy, processes the profile's default, and
// the start wait the manifest and then the platform default.
type ServiceConfig struct {
	CPUs                float64 `json:"cpus,omitempty"`
	MemoryMiB           int     `json:"memory_mib,omitempty"`
	PidsLimit           int     `json:"pids_limit,omitempty"`
	StartTimeoutSeconds int     `json:"start_timeout_seconds,omitempty"`
}

// validate checks a service's own settings against the administrator's
// ceilings and says which one is over, and by what limit.
func (c ServiceConfig) validate(limits ServiceLimits) error {
	refuse := func(field, unit string, low, high any) error {
		return &Error{Code: "INVALID_SETTINGS", Message: fmt.Sprintf("%s must be between %v and %v%s, the administrator's ceiling", field, low, high, unit), Details: map[string]any{"field": field, "limit": high}}
	}
	switch {
	case c.CPUs != 0 && (math.IsNaN(c.CPUs) || c.CPUs < .1 || c.CPUs > limits.MaxCPUs):
		return refuse("cpus", "", 0.1, limits.MaxCPUs)
	case c.MemoryMiB != 0 && (c.MemoryMiB < 64 || c.MemoryMiB > limits.MaxMemoryMiB):
		return refuse("memory_mib", " MiB", 64, limits.MaxMemoryMiB)
	case c.PidsLimit != 0 && (c.PidsLimit < 16 || c.PidsLimit > limits.MaxPidsLimit):
		return refuse("pids_limit", "", 16, limits.MaxPidsLimit)
	case c.StartTimeoutSeconds < 0 || c.StartTimeoutSeconds > limits.MaxStartTimeoutSeconds:
		return refuse("start_timeout_seconds", " seconds", 1, limits.MaxStartTimeoutSeconds)
	}
	return nil
}

// ServiceConfigState shows one service's settings beside what they resolve to.
type ServiceConfigState struct {
	ServiceID string `json:"service_id"`
	// Config is what the service set for itself. Defaults is what an unset
	// field falls back to, Effective what the next start gets, and Running
	// what the current generation was started with.
	Config    ServiceConfig `json:"config"`
	Defaults  ServiceConfig `json:"defaults"`
	Effective ServiceConfig `json:"effective"`
	Running   ServiceConfig `json:"running"`
	Limits    ServiceLimits `json:"limits"`
	// RestartRequired reports that a running generation differs from Effective.
	RestartRequired bool `json:"restart_required"`
}

// ServiceConfigUpdate is the result of saving. The settings are saved even
// when Error says the restart that would apply them could not be started.
type ServiceConfigUpdate struct {
	ServiceConfigState
	Restarted   bool   `json:"restarted"`
	OperationID string `json:"operation_id,omitempty"`
	Error       *Error `json:"error,omitempty"`
}

// samePolicyFields compares the part a change of the platform defaults can
// move: the port, and CPU and memory where the service set none of its own.
// The network layout and the restart mode are chosen when a generation is
// created and are never a reason to restart one.
func samePolicyFields(a, b RuntimeConfig) bool {
	return a.InternalPort == b.InternalPort && a.CPUs == b.CPUs && a.MemoryMiB == b.MemoryMiB
}

// runtimeForLocked is the runtime a new generation of r gets under a policy:
// the service's own settings where it has them, held to the ceilings as they
// are now, and otherwise the defaults. Nothing of the contract is set unless
// both peers negotiated it.
func (m *Manager) runtimeForLocked(policy Policy, r Record) RuntimeConfig {
	return m.runtimeWithLocked(policy, r, m.disk.Configs[r.ServiceID])
}

func (m *Manager) runtimeWithLocked(policy Policy, r Record, config ServiceConfig) RuntimeConfig {
	runtime, limits := policy.Runtime(), policy.Limits()
	if config.CPUs > 0 {
		runtime.CPUs = min(config.CPUs, limits.MaxCPUs)
	}
	if config.MemoryMiB > 0 {
		runtime.MemoryMiB = min(config.MemoryMiB, limits.MaxMemoryMiB)
	}
	if !m.view.Negotiated {
		return runtime
	}
	// usual is what a runner gives this profile when the record names no limit.
	usual := legacyPidsLimit
	if row, usable := m.view.Profile(r.Spec.Profile, r.Spec.Version); usable && row.DefaultPids != 0 {
		usual = row.DefaultPids
	}
	processes := min(config.PidsLimit, limits.MaxPidsLimit)
	if processes == 0 {
		processes = usual
	}
	// The limit is written out, so that it does not depend on which side fills
	// in a profile's default, except for the one case every runner agrees on: a
	// profile with no default of its own running with 128. A website that
	// changes nothing keeps its runtime label that way.
	if processes != legacyPidsLimit || usual != legacyPidsLimit {
		runtime.PidsLimit = processes
	}
	if m.view.Loopback {
		runtime.Network = NetworkLoopback
	}
	// A standing service is brought back by its supervisor when its process
	// exits; a conversation's website is not.
	if r.Unit != "" && m.view.Has(FeatureRestartLoop) {
		runtime.Restart = RestartOnFailure
	}
	// What it may reach outside, where the runner has an egress gateway.
	if runtime.Network == NetworkLoopback && m.view.Has(FeatureEgress) {
		runtime.Egress = m.egressPolicyLocked(r)
	}
	return runtime
}

func (m *Manager) runtimeLocked(r Record) RuntimeConfig {
	return m.runtimeForLocked(m.policyLocked(), r)
}

// startWaitLocked is how long a generation may take to answer its first health
// check: the service's own setting, else what its manifest asked for, both
// within the ceiling as it is now, else the platform default.
func (m *Manager) startWaitLocked(r Record) time.Duration {
	return m.startWaitWithLocked(r, m.disk.Configs[r.ServiceID])
}

func (m *Manager) startWaitWithLocked(r Record, config ServiceConfig) time.Duration {
	seconds := config.StartTimeoutSeconds
	if seconds == 0 {
		seconds = r.Spec.StartTimeoutSeconds
	}
	if seconds = min(seconds, m.policyLocked().Limits().MaxStartTimeoutSeconds); seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	return m.options.StartTimeout
}

func (m *Manager) startWait(r Record) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.startWaitLocked(r)
}

func (m *Manager) configStateLocked(r Record) ServiceConfigState {
	policy := m.policyLocked()
	processes := func(runtime RuntimeConfig) int {
		if runtime.PidsLimit == 0 {
			return legacyPidsLimit
		}
		return runtime.PidsLimit
	}
	seconds := func(wait time.Duration) int { return int(math.Ceil(wait.Seconds())) }
	config := m.disk.Configs[r.ServiceID]
	state := ServiceConfigState{ServiceID: r.ServiceID, Config: config, Limits: policy.Limits()}
	// The defaults are what the service would get with no settings of its own.
	plain := m.runtimeWithLocked(policy, r, ServiceConfig{})
	state.Defaults = ServiceConfig{CPUs: plain.CPUs, MemoryMiB: plain.MemoryMiB, PidsLimit: processes(plain), StartTimeoutSeconds: seconds(m.startWaitWithLocked(r, ServiceConfig{}))}
	next := m.runtimeWithLocked(policy, r, config)
	state.Effective = ServiceConfig{CPUs: next.CPUs, MemoryMiB: next.MemoryMiB, PidsLimit: processes(next), StartTimeoutSeconds: seconds(m.startWaitWithLocked(r, config))}
	current, _ := r.Runtime.Normalized()
	state.Running = ServiceConfig{CPUs: current.CPUs, MemoryMiB: current.MemoryMiB, PidsLimit: processes(current)}
	state.RestartRequired = active(r.State) && (!samePolicyFields(current, next) || processes(current) != processes(next))
	return state
}

func (m *Manager) configTargetLocked(scope Scope, id string) (Record, error) {
	if m.closed {
		return Record{}, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	if m.fencedLocked(scope) {
		return Record{}, Fail("NOT_FOUND", "conversation not found")
	}
	r, err := m.ownedLocked(scope, id)
	if err == nil && m.disk.DeletingServices[id] {
		err = deletionPending()
	}
	return r, err
}

// ServiceConfig reports one service's own settings and what they resolve to.
func (m *Manager) ServiceConfig(scope Scope, id string) (ServiceConfigState, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return ServiceConfigState{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := m.configTargetLocked(scope, id)
	if err != nil {
		return ServiceConfigState{}, err
	}
	return m.configStateLocked(r), nil
}

// checkConfigLocked says whether a service may have these settings of its own.
func (m *Manager) checkConfigLocked(config ServiceConfig) error {
	if err := config.validate(m.policyLocked().Limits()); err != nil {
		return err
	}
	if config.PidsLimit != 0 && !m.view.Negotiated {
		return contractUnavailable("a process limit")
	}
	return nil
}

// orderedConfigLocked is what a service's own settings are once an order for it
// is accepted: the order's, or the ones it has.
func (m *Manager) orderedConfigLocked(id string, plan *deployment) ServiceConfig {
	if plan != nil && plan.Config != nil {
		return *plan.Config
	}
	return m.disk.Configs[id]
}

// saveConfig stores the settings that come with an order.
func (p *deployment) saveConfig(d *diskState, id string) {
	if p != nil && p.Config != nil {
		putConfig(d, id, *p.Config)
	}
}

func putConfig(d *diskState, id string, config ServiceConfig) {
	if config == (ServiceConfig{}) {
		delete(d.Configs, id)
		return
	}
	if d.Configs == nil {
		d.Configs = map[string]ServiceConfig{}
	}
	d.Configs[id] = config
}

// saveConfigLocked replaces a service's own settings.
func (m *Manager) saveConfigLocked(scope Scope, id string, config ServiceConfig) (Record, error) {
	r, err := m.configTargetLocked(scope, id)
	if err == nil {
		err = m.checkConfigLocked(config)
	}
	if err == nil && m.disk.Configs[id] != config {
		err = m.commitLocked(func(d *diskState) { putConfig(d, id, config) })
	}
	return r, err
}

// SaveServiceConfig replaces one service's own settings and restarts nothing:
// its next start has them. SetServiceConfig also restarts the service.
func (m *Manager) SaveServiceConfig(ctx context.Context, scope Scope, id string, config ServiceConfig) (ServiceConfigState, error) {
	if err := ctx.Err(); err != nil {
		return ServiceConfigState{}, err
	}
	scope, err := checkScope(scope)
	if err != nil || !operationName.MatchString(id) {
		return ServiceConfigState{}, Fail("INVALID_ARGUMENT", "a trusted scope and service ID are required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := m.saveConfigLocked(scope, id, config)
	if err != nil {
		return ServiceConfigState{}, err
	}
	return m.configStateLocked(r), nil
}

// SetServiceConfig replaces one service's own settings and, when its running
// generation would be different with them, restarts that service and no other.
// The lease and the address are kept, as with any restart. It is an owner and
// host entry: the Agent tool has no action that reaches it.
func (m *Manager) SetServiceConfig(ctx context.Context, scope Scope, id string, config ServiceConfig) (ServiceConfigUpdate, error) {
	if err := ctx.Err(); err != nil {
		return ServiceConfigUpdate{}, err
	}
	scope, err := checkScope(scope)
	if err != nil || !operationName.MatchString(id) {
		return ServiceConfigUpdate{}, Fail("INVALID_ARGUMENT", "a trusted scope and service ID are required")
	}
	m.mu.Lock()
	r, err := m.saveConfigLocked(scope, id, config)
	if err != nil {
		m.mu.Unlock()
		return ServiceConfigUpdate{}, err
	}
	update := ServiceConfigUpdate{ServiceConfigState: m.configStateLocked(r)}
	restart := update.RestartRequired && r.State != "stopping" && m.now().Before(r.LeaseExpiresAt)
	if restart && contractRecord(r) && !m.view.Negotiated {
		// It cannot be restarted until the platform speaks the contract again;
		// the settings wait for that.
		restart = false
	}
	workspace, resolve := scope.Workspace, m.workspaceResolver
	if workspace == "" {
		workspace = r.Workspace
	}
	// A standing service is restarted from the result it runs, which reads no
	// source, unless the unit says where its source is.
	fromResult := scope.Unit != "" && scope.Workspace == "" && m.runsKeptResultLocked(r)
	m.mu.Unlock()
	if !restart {
		return update, nil
	}
	if fromResult {
		operation := randomID("config_")
		if _, err = m.Execute(ctx, scope, Request{Action: "restart", OperationID: operation, ServiceID: id}); err != nil {
			update.Error = asError(err)
			return update, nil
		}
		update.Restarted, update.OperationID = true, operation
		return update, nil
	}
	// As with a change of the platform defaults, the source is checked before
	// a healthy generation is stopped for a restart that could not complete.
	if workspace == "" && resolve != nil {
		workspace, err = resolve(r.Owner, r.Session)
	}
	if err == nil {
		workspace, err = restartWorkspace(workspace, r.Spec.ProjectRoot, m.options.Root)
	}
	if err != nil {
		update.Error = &Error{Code: "WORKSPACE_UNAVAILABLE", Message: "the settings were saved, but the service's project directory is unavailable, so it was not restarted; the running generation was kept", Retryable: true}
		return update, nil
	}
	scope.Workspace = workspace
	operation := randomID("config_")
	if _, err = m.Execute(ctx, scope, Request{Action: "restart", OperationID: operation, ServiceID: id}); err != nil {
		update.Error = asError(err)
		return update, nil
	}
	update.Restarted, update.OperationID = true, operation
	return update, nil
}

func (m *Manager) lifecycleURLs() bool {
	g, ok := m.options.Gateway.(interface{ LifecycleURLs() bool })
	return ok && g.LifecycleURLs()
}

func (m *Manager) countsActiveLocked(r Record) bool {
	if active(r.State) {
		return true
	}
	if restart, ok := m.disk.PolicyRestarts[r.ServiceID]; ok && (restart.State == "accepted" || restart.State == "running") && m.now().Before(r.LeaseExpiresAt) {
		return true
	}
	if op, ok := m.disk.Operations[r.ControlID]; ok && op.Action == "restart" && (op.Status == "accepted" || op.Status == "running") && m.busy[r.ServiceID] > 0 {
		return true
	}
	return false
}

// buildLimitsShownLocked is what a build may use under a policy, for a
// settings page: nothing on a platform whose runner does not build.
func (m *Manager) buildLimitsShownLocked(policy Policy) *BuildLimits {
	if !m.view.Has(FeatureBuild) {
		return nil
	}
	limits := policy.BuildLimits(m.view.BuildLimits)
	return &limits
}

func (m *Manager) Settings() SettingsState {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := SettingsState{Settings: m.policyLocked(), Limits: m.policyLocked().Limits(), Profiles: append([]string(nil), m.profiles...), Usage: PolicyUsage{Users: map[string]int{}, Sessions: map[string]int{}}, Restarting: []SettingsRestart{}}
	if !m.view.Has(FeatureWorkspacePreview) {
		s.Limits.MaxPreviewsPerUser = 0
	}
	s.BuildLimits = m.buildLimitsShownLocked(m.policyLocked())
	if s.BuildLimits != nil {
		s.BuildConcurrency = m.view.BuildConcurrency
	}
	for _, p := range m.disk.Previews {
		s.Usage.Total++
		s.Usage.Users[p.Owner]++
	}
	for _, r := range m.disk.Records {
		if r.PreviewID != "" {
			continue
		}
		running := m.countsActiveLocked(r)
		if running {
			s.Usage.Total++
		}
		if r.Unit != "" {
			if s.Usage.Services == nil {
				s.Usage.Services = map[string]int{}
			}
			s.Usage.Services[r.Owner]++
		} else if running {
			s.Usage.Users[r.Owner]++
			s.Usage.Sessions[r.Session]++
		}
	}
	for _, restart := range m.disk.PolicyRestarts {
		restart.Workspace = ""
		if r, ok := m.disk.Records[restart.ServiceID]; ok {
			restart.Name = displayName(r)
		}
		s.Restarting = append(s.Restarting, restart)
	}
	sort.Slice(s.Restarting, func(i, j int) bool { return s.Restarting[i].ServiceID < s.Restarting[j].ServiceID })
	return s
}

func policyEffects(old, next Policy) SettingsEffects {
	e := SettingsEffects{Immediate: []string{}, RestartRequired: []string{}}
	if old.DefaultLeaseSeconds != next.DefaultLeaseSeconds {
		e.Immediate = append(e.Immediate, "default_lease_seconds")
	}
	if old.MaxPerSession != next.MaxPerSession {
		e.Immediate = append(e.Immediate, "max_per_session")
	}
	if old.MaxPerUser != next.MaxPerUser {
		e.Immediate = append(e.Immediate, "max_per_user")
	}
	if old.MaxTotal != next.MaxTotal {
		e.Immediate = append(e.Immediate, "max_total")
	}
	if old.InternalPort != next.InternalPort {
		e.RestartRequired = append(e.RestartRequired, "internal_port")
	}
	if old.CPUs != next.CPUs {
		e.RestartRequired = append(e.RestartRequired, "cpus")
	}
	if old.MemoryMiB != next.MemoryMiB {
		e.RestartRequired = append(e.RestartRequired, "memory_mib")
	}
	// A ceiling bounds what a service asks for next; it restarts nothing.
	before, after := old.Limits(), next.Limits()
	for _, limit := range []struct {
		name    string
		changed bool
	}{
		{"max_cpus", before.MaxCPUs != after.MaxCPUs},
		{"max_memory_mib", before.MaxMemoryMiB != after.MaxMemoryMiB},
		{"max_pids_limit", before.MaxPidsLimit != after.MaxPidsLimit},
		{"max_start_timeout_seconds", before.MaxStartTimeoutSeconds != after.MaxStartTimeoutSeconds},
		{"max_services_per_user", before.MaxServicesPerUser != after.MaxServicesPerUser},
		{"max_service_lease_seconds", before.MaxServiceLeaseSeconds != after.MaxServiceLeaseSeconds},
		{"max_builds_per_user", before.MaxBuildsPerUser != after.MaxBuildsPerUser},
		{"max_previews_per_user", before.MaxPreviewsPerUser != after.MaxPreviewsPerUser},
		// What a build may use is read when the build is created.
		{"build_cpus", old.BuildCPUs != next.BuildCPUs},
		{"build_memory_mib", old.BuildMemoryMiB != next.BuildMemoryMiB},
		{"build_seconds", old.BuildSeconds != next.BuildSeconds},
		{"build_disk_mib", old.BuildDiskMiB != next.BuildDiskMiB},
	} {
		if limit.changed {
			e.Immediate = append(e.Immediate, limit.name)
		}
	}
	return e
}

// Resolve and check source access before a settings change stops a healthy
// runtime. The running container can still serve its own snapshot when its
// original host directory was removed, made unreadable, or replaced by a link.
func restartWorkspace(workspace, project, private string) (string, error) {
	workspace, err := canonicalWorkspace(workspace, private)
	if err != nil {
		return "", err
	}
	project, err = projectRelative(project)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	part := ""
	for _, component := range strings.Split(filepath.ToSlash(project), "/") {
		part = filepath.Join(part, component)
		info, err := root.Lstat(part)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", Fail("INVALID_PROJECT_ROOT", "website project directory is unavailable")
		}
	}
	dir, err := root.Open(project)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if _, err := dir.Readdirnames(1); err != nil && err != io.EOF {
		return "", err
	}
	return workspace, nil
}

// settingsPlan is what saving a policy does to the services that run. A save
// and its preview work it out with the same code, so that what the preview
// lists is what the save restarts.
type settingsPlan struct {
	effects SettingsEffects
	// restarts are the generations the save restarts, as they are now. Where
	// one cannot be restarted, failures says why and it is left running.
	restarts   []Record
	workspaces map[string]string
	failures   map[string]*Error
}

// restartableLocked reports whether a change of the platform defaults may
// restart a service at once. A standing service gets new defaults at its next
// start: its source is a stored version, not a directory this restart could
// read. So does a service whose next generation a build run is about to start.
func (m *Manager) restartableLocked(r Record) bool {
	return r.Unit == "" && m.pending[r.ServiceID] == "" && active(r.State) && r.State != "stopping" && m.now().Before(r.LeaseExpiresAt)
}

// planSettings works out the plan for a policy. It takes mu, lets go of it
// while it looks for source directories, and on success returns with mu held,
// so that a save commits against the generations it planned for; the caller
// unlocks. On an error mu is not held.
func (m *Manager) planSettings(policy Policy) (settingsPlan, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return settingsPlan{}, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	plan := settingsPlan{effects: policyEffects(m.policyLocked(), policy), workspaces: map[string]string{}, failures: map[string]*Error{}}
	resolve := m.workspaceResolver
	candidates := []Record{}
	if len(plan.effects.RestartRequired) > 0 {
		for _, r := range m.disk.Records {
			if m.restartableLocked(r) {
				candidates = append(candidates, r)
			}
		}
	}
	m.mu.Unlock()
	workspaces, failures := plan.workspaces, plan.failures
	for _, r := range candidates {
		workspace := r.Workspace
		var err error
		if workspace == "" && resolve != nil {
			workspace, err = resolve(r.Owner, r.Session)
		}
		if err == nil {
			workspace, err = restartWorkspace(workspace, r.Spec.ProjectRoot, m.options.Root)
		}
		if err != nil {
			failures[r.ServiceID] = &Error{Code: "WORKSPACE_UNAVAILABLE", Message: "website settings were saved, but its original project directory could not be resolved for restart", Retryable: true}
		} else {
			workspaces[r.ServiceID] = workspace
		}
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return settingsPlan{}, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	// Starts and ordinary restarts may have completed while legacy workspace
	// lookups ran. Include every current eligible generation in this one plan.
	if len(plan.effects.RestartRequired) > 0 {
		for _, r := range m.disk.Records {
			if m.restartableLocked(r) && !samePolicyFields(r.Runtime, m.runtimeForLocked(policy, r)) {
				plan.restarts = append(plan.restarts, r)
				workspace := r.Workspace
				if workspace == "" {
					workspace = workspaces[r.ServiceID]
				}
				if workspace != "" {
					// Recheck the current generation, including starts accepted while
					// legacy lookups ran. A nonempty persisted path is not evidence
					// that it remains safe or readable.
					validated, err := restartWorkspace(workspace, r.Spec.ProjectRoot, m.options.Root)
					if err != nil {
						workspaces[r.ServiceID] = ""
						failures[r.ServiceID] = &Error{Code: "WORKSPACE_UNAVAILABLE", Message: "website settings were saved, but its original project directory is unavailable for restart; the running website was preserved", Retryable: true}
					} else {
						workspaces[r.ServiceID] = validated
						delete(failures, r.ServiceID)
					}
				}
				if workspaces[r.ServiceID] == "" && failures[r.ServiceID] == nil {
					failures[r.ServiceID] = &Error{Code: "WORKSPACE_UNAVAILABLE", Message: "website settings were saved, but its project directory could not be resolved for restart", Retryable: true}
				}
				if contractRecord(r) && !m.view.Negotiated {
					// An older peer could not confirm that this generation stopped
					// (see the restart action). It keeps running as it is.
					failures[r.ServiceID] = contractUnavailable("restarting this service")
				}
			}
		}
	}
	return plan, nil
}

// UpdateSettings persists policy and each restart intent together. Runtime
// changes enqueue managed website restarts; the returned accepted states and
// Settings().Restarting expose progress without tying recovery to an HTTP call.
// PreviewSettings says beforehand what a save would do.
func (m *Manager) UpdateSettings(ctx context.Context, policy Policy) (SettingsUpdate, error) {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	if err := ctx.Err(); err != nil {
		return SettingsUpdate{}, err
	}
	if err := policy.Validate(); err != nil {
		return SettingsUpdate{}, err
	}
	plan, err := m.planSettings(policy)
	if err != nil {
		return SettingsUpdate{}, err
	}
	workspaces, failures := plan.workspaces, plan.failures
	update := SettingsUpdate{Settings: policy, Effects: plan.effects, Restarted: []SettingsRestart{}}
	queued := []SettingsRestart{}
	changed := []Record{}
	if err := m.commitLocked(func(d *diskState) {
		d.Policy = &policy
		for _, previous := range plan.restarts {
			r, ok := d.Records[previous.ServiceID]
			if !ok || r.Generation != previous.Generation || r.ControlID != previous.ControlID || !active(r.State) || r.State == "stopping" || !m.now().Before(r.LeaseExpiresAt) {
				continue
			}
			restart := SettingsRestart{ServiceID: r.ServiceID, Name: displayName(r), State: "accepted", OperationID: randomID("settings_"), Workspace: workspaces[r.ServiceID]}
			if failure := failures[r.ServiceID]; failure != nil {
				restart.State = "failed"
				restart.Error = failure
			} else {
				r.Workspace = restart.Workspace
				r.ControlID = "settings:" + restart.OperationID
				r.State = "stopping"
				r.TerminalTarget = "stopped"
				r.Revision++
				r.UpdatedAt = m.now()
				d.Records[r.ServiceID] = r
				d.Operations[r.ControlID] = operation{Action: "restart", Digest: digest(policy), ServiceID: r.ServiceID, Generation: r.Generation + 1, Status: "accepted", Created: m.now()}
				queued = append(queued, restart)
				changed = append(changed, r)
			}
			d.PolicyRestarts[r.ServiceID] = restart
			public := restart
			public.Workspace = ""
			update.Restarted = append(update.Restarted, public)
		}
	}); err != nil {
		m.mu.Unlock()
		return SettingsUpdate{}, err
	}
	for _, restart := range queued {
		if cancel := m.launchCancel[restart.ServiceID]; cancel != nil {
			cancel()
		}
		id, key := restart.ServiceID, "settings:"+restart.OperationID
		m.queueLocked(id, func() { m.runSettingsRestart(id, key) })
	}
	m.mu.Unlock()
	for _, r := range changed {
		m.notify(r)
	}
	return update, nil
}

// SettingsPreview is what saving a policy would do, worked out and not saved.
type SettingsPreview struct {
	// Settings is the policy as it would be saved; Limits and BuildLimits are
	// what it resolves to, as in SettingsState.
	Settings    Policy          `json:"settings"`
	Limits      ServiceLimits   `json:"limits"`
	BuildLimits *BuildLimits    `json:"build_limits,omitempty"`
	Effects     SettingsEffects `json:"effects"`
	// Restarts are the services the save restarts at once: the conversations'
	// websites that run and whose port, CPU or memory the policy changes. A
	// standing service is never among them; it gets new values at its next
	// start.
	Restarts []SettingsPreviewRestart `json:"restarts"`
	// OverLimit are the services a ceiling this save lowers gets in the way of:
	// those that ask for more than it, and those that run with more than it
	// and are not restarted by the save. The ceiling reaches each at its next
	// start, which is now only for those the save also restarts.
	OverLimit []SettingsPreviewOverLimit `json:"over_limit"`
}

// SettingsPreviewService names a service in a preview. It is for an
// administrator: Owner is the account's key, as in PolicyUsage, and Account its
// name, which the manager does not know; who answers fills it in.
type SettingsPreviewService struct {
	ServiceID string `json:"service_id"`
	Name      string `json:"name"`
	Owner     string `json:"owner"`
	Account   string `json:"account,omitempty"`
	// Session is set for a conversation's website and Unit for a standing service.
	Session string `json:"session,omitempty"`
	Unit    string `json:"unit,omitempty"`
	State   string `json:"state"`
}

// SettingsPreviewRestart is a service the save would restart, with what its
// running generation has and what the next one gets.
type SettingsPreviewRestart struct {
	SettingsPreviewService
	Changes []SettingsPreviewChange `json:"changes"`
	// Error is set when the save could not restart the service; it would then
	// keep running as it is, and the save would report the same.
	Error *Error `json:"error,omitempty"`
}

// SettingsPreviewChange is one of internal_port, cpus and memory_mib.
type SettingsPreviewChange struct {
	Field string  `json:"field"`
	From  float64 `json:"from"`
	To    float64 `json:"to"`
}

// SettingsPreviewOverLimit is a service over a ceiling the save lowers.
type SettingsPreviewOverLimit struct {
	SettingsPreviewService
	Excess []SettingsPreviewExcess `json:"excess"`
	// Restarted reports that the save restarts the service, so the ceiling
	// holds for it at once.
	Restarted bool `json:"restarted"`
}

// SettingsPreviewExcess is one ceiling a service is over. Field is cpus,
// memory_mib, pids_limit or start_timeout_seconds. Own is what the service
// asks for itself (its own settings, or for the start wait its manifest), zero
// when it asks for nothing; Running is what its running generation has, zero
// when it does not run or the field is the start wait; Limit is the ceiling
// after the save.
type SettingsPreviewExcess struct {
	Field   string  `json:"field"`
	Own     float64 `json:"own"`
	Running float64 `json:"running"`
	Limit   float64 `json:"limit"`
}

func previewService(r Record) SettingsPreviewService {
	service := SettingsPreviewService{ServiceID: r.ServiceID, Name: displayName(r), Owner: r.Owner, State: r.State}
	if r.Unit != "" {
		service.Unit = r.Unit
	} else {
		service.Session = r.Session
	}
	return service
}

// PreviewSettings works out what UpdateSettings would do with a policy and
// saves nothing: which services the save restarts at once, and which services
// ask for, or go on using, more than a ceiling it lowers. The policy has to be
// one that could be saved. A save that follows may differ where services were
// started or stopped in between.
func (m *Manager) PreviewSettings(ctx context.Context, policy Policy) (SettingsPreview, error) {
	if err := ctx.Err(); err != nil {
		return SettingsPreview{}, err
	}
	if err := policy.Validate(); err != nil {
		return SettingsPreview{}, err
	}
	plan, err := m.planSettings(policy)
	if err != nil {
		return SettingsPreview{}, err
	}
	defer m.mu.Unlock()
	preview := SettingsPreview{Settings: policy, Limits: policy.Limits(), BuildLimits: m.buildLimitsShownLocked(policy), Effects: plan.effects, Restarts: []SettingsPreviewRestart{}, OverLimit: []SettingsPreviewOverLimit{}}
	restarted := map[string]bool{}
	for _, r := range plan.restarts {
		row := SettingsPreviewRestart{SettingsPreviewService: previewService(r), Changes: []SettingsPreviewChange{}}
		next := m.runtimeForLocked(policy, r)
		for _, field := range []struct {
			name     string
			from, to float64
		}{
			{"internal_port", float64(r.Runtime.InternalPort), float64(next.InternalPort)},
			{"cpus", r.Runtime.CPUs, next.CPUs},
			{"memory_mib", float64(r.Runtime.MemoryMiB), float64(next.MemoryMiB)},
		} {
			if field.from != field.to {
				row.Changes = append(row.Changes, SettingsPreviewChange{Field: field.name, From: field.from, To: field.to})
			}
		}
		if failure := plan.failures[r.ServiceID]; failure != nil {
			copied := *failure
			if copied.Code == "WORKSPACE_UNAVAILABLE" {
				copied.Message = "the service's project directory is unavailable, so a save would not restart it; it would keep running as it is"
			}
			row.Error = &copied
		}
		restarted[r.ServiceID] = row.Error == nil
		preview.Restarts = append(preview.Restarts, row)
	}
	before, after := m.policyLocked().Limits(), policy.Limits()
	for id, r := range m.disk.Records {
		if m.disk.DeletingServices[id] || m.fencedLocked(scopeOf(r)) {
			continue
		}
		config := m.disk.Configs[id]
		running := RuntimeConfig{}
		processes := 0
		if active(r.State) {
			running = r.Runtime
			if processes = running.PidsLimit; processes == 0 {
				processes = legacyPidsLimit
			}
		}
		wait := config.StartTimeoutSeconds
		if wait == 0 {
			wait = r.Spec.StartTimeoutSeconds
		}
		excess := []SettingsPreviewExcess{}
		for _, ceiling := range []struct {
			name         string
			own, running float64
			was, limit   float64
		}{
			{name: "cpus", own: config.CPUs, running: running.CPUs, was: before.MaxCPUs, limit: after.MaxCPUs},
			{name: "memory_mib", own: float64(config.MemoryMiB), running: float64(running.MemoryMiB), was: float64(before.MaxMemoryMiB), limit: float64(after.MaxMemoryMiB)},
			{name: "pids_limit", own: float64(config.PidsLimit), running: float64(processes), was: float64(before.MaxPidsLimit), limit: float64(after.MaxPidsLimit)},
			{name: "start_timeout_seconds", own: float64(wait), was: float64(before.MaxStartTimeoutSeconds), limit: float64(after.MaxStartTimeoutSeconds)},
		} {
			// A service the save restarts with what it asks for, or with a default,
			// is under the ceiling the moment the save is done.
			if ceiling.limit < ceiling.was && (ceiling.own > ceiling.limit || ceiling.running > ceiling.limit && !restarted[id]) {
				excess = append(excess, SettingsPreviewExcess{Field: ceiling.name, Own: ceiling.own, Running: ceiling.running, Limit: ceiling.limit})
			}
		}
		if len(excess) > 0 {
			preview.OverLimit = append(preview.OverLimit, SettingsPreviewOverLimit{SettingsPreviewService: previewService(r), Excess: excess, Restarted: restarted[id]})
		}
	}
	sort.Slice(preview.Restarts, func(i, j int) bool {
		a, b := preview.Restarts[i], preview.Restarts[j]
		return a.Name < b.Name || a.Name == b.Name && a.ServiceID < b.ServiceID
	})
	sort.Slice(preview.OverLimit, func(i, j int) bool {
		a, b := preview.OverLimit[i], preview.OverLimit[j]
		return a.Name < b.Name || a.Name == b.Name && a.ServiceID < b.ServiceID
	})
	return preview, nil
}

func (m *Manager) runSettingsRestart(id, key string) {
	m.mu.Lock()
	r, ok := m.disk.Records[id]
	restart, pending := m.disk.PolicyRestarts[id]
	if !ok || !pending || "settings:"+restart.OperationID != key || r.ControlID != key {
		m.mu.Unlock()
		return
	}
	restart.State = "running"
	if err := m.commitLocked(func(d *diskState) { d.PolicyRestarts[id] = restart }); err != nil {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	// A crash can occur after a successful launch but before this progress row
	// was finalized. Recover that row without restarting the website again.
	m.mu.Lock()
	op := m.disk.Operations[key]
	applied := samePolicyFields(r.Runtime, m.runtimeLocked(r))
	m.mu.Unlock()
	scope := scopeOf(r)
	scope.Workspace = restart.Workspace
	if !(op.Status == "completed" && applied && (r.State == "ready" || r.State == "reconciling")) {
		m.restart(scope, r, key, nil)
	} else if r.State == "reconciling" {
		m.check(r)
	}
	current, exists := m.current(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	latest, ok := m.disk.PolicyRestarts[id]
	if !ok || latest.OperationID != restart.OperationID {
		return
	}
	latest.State = "failed"
	if exists && current.ControlID == key && current.State == "ready" {
		latest.State = "completed"
		latest.Error = nil
	} else if exists {
		latest.Error = current.LastError
	}
	if latest.State == "failed" && latest.Error == nil {
		latest.Error = &Error{Code: "SETTINGS_RESTART_FAILED", Message: "website restart did not complete; check its status and logs", Retryable: true}
	}
	_ = m.commitLocked(func(d *diskState) { d.PolicyRestarts[id] = latest })
}
