// Package webservice owns managed website identity and lifecycle independently
// of model runs and in-memory conversations. Runtime and gateway adapters are
// host-owned; tool arguments never contain owner identities or upstream URLs.
package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/yosukeno/pogo/webegress"
)

// Scope.Session is an opaque scope identifier: a conversation ID for a website
// started in a conversation, or "unit:<id>" for a standing service. Unit names
// the service unit that owns the record; it is set only by the trusted host.
type Scope struct {
	Owner     string `json:"owner"`
	Session   string `json:"session"`
	Workspace string `json:"-"`
	Unit      string `json:"-"`
}

type Spec struct {
	Name         string   `json:"name,omitempty"`
	DisplayName  string   `json:"display_name,omitempty"`
	ProjectRoot  string   `json:"project_root,omitempty"`
	Profile      string   `json:"profile,omitempty"`
	StartArgv    []string `json:"start_argv,omitempty"`
	BuildArgv    []string `json:"build_argv,omitempty"`
	HealthPath   string   `json:"health_path,omitempty"`
	LeaseSeconds int      `json:"lease_seconds,omitempty"`
	// Everything below is the Web 服务 contract (docs/design/web-services.md §4.1).
	// Each field must stay omitempty: an older runner and gateway decode records
	// with DisallowUnknownFields, and the digest of a Spec is a container label.
	Version             string        `json:"version,omitempty"`
	Build               []BuildStep   `json:"build,omitempty"`
	Test                []BuildStep   `json:"test,omitempty"`
	Artifact            *ArtifactSpec `json:"artifact,omitempty"`
	Env                 []EnvVar      `json:"env,omitempty"`
	Secrets             []string      `json:"secrets,omitempty"`
	StartTimeoutSeconds int           `json:"start_timeout_seconds,omitempty"`
}

// BuildStep runs one argv in one toolchain's build image. Report is only read
// on test steps: a glob, relative to Workdir, of the test report files.
type BuildStep struct {
	Toolchain string   `json:"toolchain"`
	Workdir   string   `json:"workdir,omitempty"`
	Argv      []string `json:"argv"`
	Report    string   `json:"report,omitempty"`
}

// ArtifactSpec selects what a build keeps. Include holds globs relative to the
// project root; Entry must match exactly one collected file and becomes
// {{ARTIFACT}} in the start command.
type ArtifactSpec struct {
	Include []string `json:"include"`
	Entry   string   `json:"entry,omitempty"`
}

// EnvVar is a non-secret environment variable. Secrets travel only in Launch.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ArtifactRef names the build result a generation was started from.
type ArtifactRef struct {
	BuildID string `json:"build_id"`
	Digest  string `json:"digest"`
	Entry   string `json:"entry,omitempty"`
}

type Request struct {
	Action      string `json:"action"`
	OperationID string `json:"operation_id,omitempty"`
	ServiceID   string `json:"service_id,omitempty"`
	Spec
	Replacement *Spec  `json:"replacement_spec,omitempty"`
	GrantID     string `json:"grant_id,omitempty"`
	Generation  int    `json:"generation,omitempty"`
	// Previous reads, of logs, the run before the current one.
	Previous   bool   `json:"previous,omitempty"`
	Cursor     string `json:"cursor,omitempty"`
	LimitBytes int    `json:"limit_bytes,omitempty"`
	// TailLines reads, of logs, the end of the run instead of a page from its
	// beginning (LogRead.Lines), and Before the lines before that cursor
	// (LogRead.Before). Only the owner's pages ask for them: no tool argument
	// or request body can (docs/design/web-services.md §3.11).
	TailLines int    `json:"-"`
	Before    string `json:"-"`
	// What an Agent's work on a service's source takes (docs/design/web-services.md
	// §3.7). ServiceVersion is a version of the service's source, where Version is
	// that of the runtime it runs on. Step is an index into a build's steps; the
	// first of them has no output, so zero says that none was asked for.
	BuildID        string     `json:"build_id,omitempty"`
	Step           int        `json:"step,omitempty"`
	ServiceVersion VersionRef `json:"service_version,omitzero"`
	Message        string     `json:"message,omitempty"`
	WaitSeconds    int        `json:"wait_seconds,omitempty"`
	// What an Agent asks the owner of a standing service to have done
	// (webunit.Ask): Settings is a configure's, Secret the name of the secret
	// a secret asks to be filled in. Neither ever reaches a runner.
	Settings *SettingsChange `json:"settings,omitempty"`
	Secret   string          `json:"secret,omitempty"`
	// What an Agent's management of a standing service takes
	// (webunit/asks_manage.go, webunit/agent_manage.go): the data backup a
	// restore puts back, and the kind of package an export makes. Neither
	// reaches a runner.
	BackupID string `json:"backup_id,omitempty"`
	Package  string `json:"package,omitempty"`
	// BaseVersion is what a diff compares service_version with; none is the
	// version it was made from.
	BaseVersion VersionRef `json:"base_version,omitzero"`
}

// VersionRef names a version of a standing service's source: by its label,
// "v26.11.30-rc.2", which is how versions are shown, or by its number, as calls made
// before versions had labels name it. The zero value names none. Which version
// it is, and whether the label is well formed, is the service host's to say.
type VersionRef struct {
	Number int
	Label  string
}

// IsZero reports that it names no version.
func (v VersionRef) IsZero() bool { return v.Number == 0 && v.Label == "" }

func (v VersionRef) MarshalJSON() ([]byte, error) {
	if v.Label != "" {
		return json.Marshal(v.Label)
	}
	return json.Marshal(v.Number)
}

// UnmarshalJSON takes a label as a string and a number as a number.
func (v *VersionRef) UnmarshalJSON(data []byte) error {
	var label string
	if err := json.Unmarshal(data, &label); err == nil {
		*v = VersionRef{Label: label}
		return nil
	}
	var number int
	if err := json.Unmarshal(data, &number); err != nil {
		return errors.New("service_version must be a version such as v26.11.30-rc.1")
	}
	*v = VersionRef{Number: number}
	return nil
}

// SettingsChange is a change of a standing service's own settings that an
// Agent asks for: a variable with null takes the service's own value away, a
// resource with null puts it back to its default.
type SettingsChange struct {
	Env            map[string]*string  `json:"env,omitempty"`
	Resources      map[string]*float64 `json:"resources,omitempty"`
	SwapWhenTested *bool               `json:"swap_when_tested,omitempty"`
}

type Error struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Phase     string         `json:"phase,omitempty"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string        { return e.Code + ": " + e.Message }
func Fail(code, message string) error { return &Error{Code: code, Message: message} }

type Instance struct {
	ID        string `json:"id"`
	NetworkID string `json:"network_id"`
	Upstream  string `json:"upstream"`
}

type Record struct {
	SchemaVersion  int           `json:"schema_version"`
	ServiceID      string        `json:"service_id"`
	Owner          string        `json:"owner"`
	Session        string        `json:"session"`
	Installation   string        `json:"installation"`
	Spec           Spec          `json:"spec"`
	DisplayName    string        `json:"display_name,omitempty"`
	Workspace      string        `json:"workspace,omitempty"`
	LeaseID        string        `json:"lease_id,omitempty"`
	Runtime        RuntimeConfig `json:"runtime,omitempty"`
	SourceDigest   string        `json:"source_digest,omitempty"`
	SpecDigest     string        `json:"spec_digest"`
	Generation     int           `json:"generation"`
	Revision       int64         `json:"revision"`
	State          string        `json:"state"`
	Phase          string        `json:"phase,omitempty"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
	LeaseExpiresAt time.Time     `json:"lease_expires_at"`
	Instance       Instance      `json:"instance"`
	LastError      *Error        `json:"last_error,omitempty"`
	LastHealth     *Health       `json:"last_health_check,omitempty"`
	TerminalTarget string        `json:"terminal_target,omitempty"`
	OperationID    string        `json:"operation_id,omitempty"`
	ControlID      string        `json:"control_id,omitempty"`
	Storage        *StorageUsage `json:"storage,omitempty"`
	StorageWarning *Error        `json:"storage_warning,omitempty"`
	// Unit is the service unit this record belongs to; empty for a website that
	// lives and dies with its conversation. Artifact is set when this generation
	// runs a build result rather than a source snapshot.
	Unit     string       `json:"unit,omitempty"`
	Artifact *ArtifactRef `json:"artifact,omitempty"`
	// PreviewID marks a runtime that may be routed only through its private
	// working-copy viewer. Omitted from ordinary records and legacy RPCs.
	PreviewID string `json:"preview_id,omitempty"`
}

// Launch carries what a start needs beyond the record. Secrets are written by
// the runner into the generation's control volume only; a runner must never
// persist them in its own state directory or put them in labels or logs.
type Launch struct {
	Record  Record            `json:"record"`
	Archive []byte            `json:"archive"`
	Secrets map[string]string `json:"secrets,omitempty"`
}

type RuntimeStatus struct {
	Running        bool          `json:"running"`
	Exists         bool          `json:"exists"`
	ExitCode       int           `json:"exit_code"`
	Instance       Instance      `json:"instance"`
	Storage        *StorageUsage `json:"storage,omitempty"`
	LastError      *Error        `json:"last_error,omitempty"`
	StorageWarning *Error        `json:"storage_warning,omitempty"`
	// Reported by runners with the "restart-loop" and "usage" features.
	Restarts   int    `json:"restarts,omitempty"`
	GaveUp     bool   `json:"gave_up,omitempty"`
	ExitReason string `json:"exit_reason,omitempty"`
	Usage      *Usage `json:"usage,omitempty"`
}

// Usage is a point-in-time reading taken by the trusted runner.
type Usage struct {
	CPUPercent       float64   `json:"cpu_percent"`
	MemoryBytes      int64     `json:"memory_bytes"`
	MemoryLimitBytes int64     `json:"memory_limit_bytes"`
	Pids             int       `json:"pids"`
	PidsLimit        int       `json:"pids_limit"`
	CheckedAt        time.Time `json:"checked_at"`
}

// StorageUsage is measured by the trusted runner. Limits are soft monitoring
// thresholds; an application cannot increase them or report its own usage.
type StorageUsage struct {
	RuntimeBytes   int64     `json:"runtime_bytes"`
	DataBytes      int64     `json:"data_bytes"`
	OwnerDataBytes int64     `json:"owner_data_bytes"`
	CheckedAt      time.Time `json:"checked_at"`
}

type LogPage struct {
	Generation int    `json:"generation"`
	FromCursor string `json:"from_cursor"`
	NextCursor string `json:"next_cursor"`
	Text       string `json:"text"`
	Truncated  bool   `json:"truncated"`
	EOF        bool   `json:"eof"`
	// Of a service's log, from a runner that tells its runs apart
	// (FeatureLogRuns): which run the page is of, LogRunCurrent or
	// LogRunPrevious, when that run began, where it is known, and, of the
	// current run, whether the one before it is kept.
	Run         string     `json:"run,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	HasPrevious bool       `json:"has_previous,omitempty"`
	// Of a page read from the end of a run (FeatureLogTail, LogRead.Lines):
	// Tail says it was, FromCursor is then where its text begins, and
	// BeforeCursor reads the lines before it; none where the text begins where
	// the run does, as far as it is kept (Truncated: not all of it).
	Tail         bool   `json:"tail,omitempty"`
	BeforeCursor string `json:"before_cursor,omitempty"`
}

// RunLogger reads one run of a service's output (FeatureLogRuns): which is
// LogRunCurrent, as Logs does, or LogRunPrevious.
type RunLogger interface {
	RunLogs(ctx context.Context, rec Record, which, cursor string, limit int) (LogPage, error)
}

// MaxLogTailLines is the most lines a page read from the end may ask for.
const MaxLogTailLines = 2000

// LogRead is what part of a run of a service's output a page is of. Run is
// LogRunCurrent or LogRunPrevious, Limit the most bytes of text. Without Lines
// it is a page from Cursor on, as RunLogs reads it. With Lines it is read from
// the end of the run: its last Lines lines; with Before, the Lines lines that
// end where that cursor is; with Cursor, what followed it where that fits on a
// page, else the run's last Lines lines (the page then begins elsewhere than
// Cursor). Read so, a cursor of a run that no longer begins as it did is
// refused with INVALID_LOG_CURSOR, not read again from the beginning: the
// reader reads the end again.
type LogRead struct {
	Run    string
	Cursor string
	Before string
	Lines  int
	Limit  int
}

// TailLogger reads a run of a service's output from its end
// (FeatureLogTail).
type TailLogger interface {
	ReadLogs(ctx context.Context, rec Record, read LogRead) (LogPage, error)
}

type Health struct {
	Generation     int       `json:"generation"`
	CheckedAt      time.Time `json:"checked_at"`
	RelativePath   string    `json:"relative_path"`
	UpstreamStatus int       `json:"upstream_status"`
	GatewayStatus  int       `json:"gateway_status"`
	Result         string    `json:"result"`
}

type Grant struct {
	ServiceID  string  `json:"service_id"`
	Generation int     `json:"generation"`
	GrantID    string  `json:"grant_id"`
	PreviewURL string  `json:"preview_url"`
	BrowserURL *string `json:"browser_url"`
	ServiceURL string  `json:"service_url,omitempty"`
	// Gateway-owned browser origins. These are administrator configuration,
	// never inferred from the requesting page or accepted from tool arguments.
	CanonicalOrigin      string    `json:"canonical_origin,omitempty"`
	AllowedParentOrigins []string  `json:"allowed_parent_origins,omitempty"`
	ExpiresAt            time.Time `json:"grant_expires_at"`
	LeaseExpiresAt       time.Time `json:"lease_expires_at"`
	Limitations          []string  `json:"limitations"`
}

// PreviewCacheCleaner releases the cache belonging to one private working copy.
type PreviewCacheCleaner interface {
	ClearWorkspacePreviewCache(context.Context, string, string) error
}

// Runner implementations must validate persisted identity before every effect.
// Stop confirms absence; Renew changes an independently enforced runtime lease.
type Runner interface {
	Preflight(context.Context) error
	Start(context.Context, Launch) (Instance, error)
	Inspect(context.Context, Record) (RuntimeStatus, error)
	Stop(context.Context, Record) error
	Renew(context.Context, Record) error
	Logs(context.Context, Record, string, int) (LogPage, error)
	DeleteData(context.Context, Record) error
}

type Gateway interface {
	Preflight(context.Context) error
	Apply(context.Context, Record) error
	Revoke(context.Context, Record) error
	Probe(context.Context, Record) (Health, error)
	Open(context.Context, Record) (Grant, error)
	CloseGrant(context.Context, Record, string) error
}

// Backend is always pre-bound to a trusted Scope by the Web host.
type Backend interface {
	Execute(context.Context, Request) (json.RawMessage, error)
}

// ---- Web 服务 contract: capabilities and builds (docs/design/web-services.md §4) ----
//
// The interfaces below are optional. A caller type-asserts the Runner or Gateway
// it was given; an implementation that lacks one simply does not offer that
// feature, which is how a new host keeps working with an older runner or gateway.

// RuntimeConfig.Network values. The loopback layout (a /29 from the website pool
// with no host address, and no outbound filter in the supervisor) may be
// requested only when the runner reports FeatureLoopbackNetwork and the gateway
// reports the same pool with DropsWebsitePeers.
const (
	NetworkLegacy   = ""
	NetworkLoopback = "loopback"
)

// RuntimeConfig.Restart values.
const (
	RestartNone      = ""
	RestartOnFailure = "on-failure"
)

// RuntimeStatus.ExitReason values.
const (
	ExitReasonExit   = "exit"
	ExitReasonSignal = "signal"
	ExitReasonOOM    = "oom"
)

// Capabilities.Features values.
const (
	FeatureBuild           = "build"
	FeatureArtifactLaunch  = "artifact-launch"
	FeatureLoopbackNetwork = "loopback-network"
	FeatureSecretsFile     = "secrets-file"
	FeatureRestartLoop     = "restart-loop"
	FeatureUsage           = "usage"
	// FeatureSourceArtifact: an artifact build may have no steps. Its result is
	// the source itself, and what a start from a snapshot would refuse (links,
	// dependencies that nothing installs) fails the build instead.
	FeatureSourceArtifact = "source-artifact"
	// FeatureWorkspacePreview isolates a working copy from published websites.
	FeatureWorkspacePreview = "workspace-preview"
	// FeatureArtifactList: the runner is an ArtifactLister.
	FeatureArtifactList = "artifact-list"
	// FeatureDependencies: build steps reach the deployment's dependency proxy,
	// and nothing else.
	FeatureDependencies = "dependencies"
	// FeatureArtifactContent: the runner is an ArtifactReader.
	FeatureArtifactContent = "artifact-content"
	// FeatureDataBackup: the runner is a DataBackuper.
	FeatureDataBackup = "data-backup"
	// FeatureLogRuns: a service's log is read a run at a time, and the run
	// before the current one too; the runner is a RunLogger.
	FeatureLogRuns = "log-runs"
	// FeatureLogTail: a run is also read from its end, a number of lines at a
	// time, and back from there; the runner is a TailLogger. Only a runner
	// that has it is sent lines or before, as an older one refuses them.
	FeatureLogTail = "log-tail"
	// FeatureEgress: a generation whose RuntimeConfig.Egress is set gets a
	// second network, on which the deployment's egress gateway lets it reach
	// what its policy allows (docs/design/web-services-egress.md); the runner is
	// an EgressLogger.
	FeatureEgress = "egress"
)

// Build.State values.
const (
	BuildWaitingSource = "waiting-source"
	BuildQueued        = "queued"
	BuildRunning       = "running"
	BuildSucceeded     = "succeeded"
	BuildFailed        = "failed"
	BuildTimedOut      = "timed-out"
	BuildCancelled     = "cancelled"
)

// Error codes introduced by the contract.
const (
	CodeBuildFailed          = "BUILD_FAILED"
	CodeBuildTimeout         = "BUILD_TIMEOUT"
	CodeBuildLimitExceeded   = "BUILD_LIMIT_EXCEEDED" // Details["limit"] is "memory", "disk" or "time"
	CodeBuildNotFound        = "BUILD_NOT_FOUND"
	CodeArtifactInvalid      = "ARTIFACT_INVALID"
	CodeNetworkPoolExhausted = "NETWORK_POOL_EXHAUSTED"
	CodeBackupNotFound       = "BACKUP_NOT_FOUND"
	CodeBackupInvalid        = "BACKUP_INVALID" // Details["path"] names the entry that was refused
)

// ProfileInfo is one row of the runner's profile registry. A row that cannot be
// used stays in the list with Reason set, so an administrator can see what is
// missing; only rows with Run (and Build, for profiles that build) are offered.
type ProfileInfo struct {
	Profile       string            `json:"profile"`
	Version       string            `json:"version"`
	Run           bool              `json:"run"`
	Build         bool              `json:"build"`
	Reason        string            `json:"reason,omitempty"`
	RunCommands   []string          `json:"run_commands,omitempty"`
	BuildCommands []string          `json:"build_commands,omitempty"`
	DefaultBuild  [][]string        `json:"default_build,omitempty"`
	DefaultTest   [][]string        `json:"default_test,omitempty"`
	DefaultStart  []string          `json:"default_start,omitempty"`
	DefaultEnv    map[string]string `json:"default_env,omitempty"`
	PortEnv       []string          `json:"port_env,omitempty"`
	DefaultPids   int               `json:"default_pids,omitempty"`
	Arch          string            `json:"arch,omitempty"`
}

type Capabilities struct {
	Profiles    []ProfileInfo `json:"profiles"`
	Features    []string      `json:"features"`
	WebsitePool string        `json:"website_pool,omitempty"`
	BuildLimits *BuildLimits  `json:"build_limits,omitempty"`
	// BuildConcurrency is how many builds the runner runs at the same time, to be
	// shown; it is the deployment's to change. Zero: the runner does not say.
	BuildConcurrency int `json:"build_concurrency,omitempty"`
}

// Has reports whether the runner offers a feature.
func (c Capabilities) Has(feature string) bool {
	for _, f := range c.Features {
		if f == feature {
			return true
		}
	}
	return false
}

type GatewayCapabilities struct {
	WorkspacePreview  bool   `json:"workspace_preview,omitempty"`
	WebsitePool       string `json:"website_pool,omitempty"`
	DropsWebsitePeers bool   `json:"drops_website_peers"`
	// BrowserOrigin is the canonical main origin, told only where the
	// administrator verified that the native browser reaches the gateway
	// (-browser-route-verified). A workspace preview is served there.
	BrowserOrigin string `json:"browser_origin,omitempty"`
}

type BuildLimits struct {
	CPUs      float64 `json:"cpus"`
	MemoryMiB int     `json:"memory_mib"`
	Seconds   int     `json:"seconds"`
	DiskMiB   int     `json:"disk_mib"`
}

// BuildRequest is chosen by the trusted host. Scope is the record's Session;
// together with Owner and ServiceID it labels the build's resources and selects
// the service's own cache. Purpose is "artifact" or "test". Steps may be empty
// for an artifact where the runner reports FeatureSourceArtifact.
type BuildRequest struct {
	BuildID      string        `json:"build_id"`
	Owner        string        `json:"owner"`
	Scope        string        `json:"scope"`
	ServiceID    string        `json:"service_id,omitempty"`
	Purpose      string        `json:"purpose"`
	Profile      string        `json:"profile"`
	Version      string        `json:"version,omitempty"`
	Steps        []BuildStep   `json:"steps"`
	Artifact     *ArtifactSpec `json:"artifact,omitempty"`
	SourceDigest string        `json:"source_digest"`
	Limits       BuildLimits   `json:"limits"`
}

type BuildStepState struct {
	Name       string    `json:"name"`
	Toolchain  string    `json:"toolchain"`
	State      string    `json:"state"`
	ExitCode   int       `json:"exit_code"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	LogBytes   int64     `json:"log_bytes"`
}

type ArtifactInfo struct {
	Digest string `json:"digest"`
	Bytes  int64  `json:"bytes"`
	Files  int    `json:"files"`
	Entry  string `json:"entry,omitempty"`
}

type Build struct {
	BuildID    string            `json:"build_id"`
	State      string            `json:"state"`
	Reused     bool              `json:"reused,omitempty"`
	Step       int               `json:"step"`
	Steps      []BuildStepState  `json:"steps"`
	Artifact   *ArtifactInfo     `json:"artifact,omitempty"`
	Error      *Error            `json:"error,omitempty"`
	Toolchains map[string]string `json:"toolchains,omitempty"`
	// StepAddress is the address of the build's steps on their network with the
	// dependency proxy, which knows what they asked for by it; empty without
	// one, and from a runner that does not say.
	StepAddress string    `json:"step_address,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type SourceReceipt struct {
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
	Digest string `json:"digest"`
}

type ReportFile struct {
	Step int    `json:"step"`
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// CapabilityRunner is implemented by runners that keep a profile registry.
type CapabilityRunner interface {
	Capabilities(context.Context) (Capabilities, error)
}

// Builder is implemented by runners with FeatureBuild. A build is a background
// job on the runner: CreateBuild returns at once, PutBuildSource streams the
// source tar (regular files and directories only, with real modification times
// and execute bits), and the rest observe or stop it. Creating a build whose ID
// already exists returns its current state.
type Builder interface {
	CreateBuild(context.Context, BuildRequest) (Build, error)
	PutBuildSource(ctx context.Context, buildID string, source io.Reader) (SourceReceipt, error)
	BuildStatus(ctx context.Context, buildID string) (Build, error)
	BuildLogs(ctx context.Context, buildID string, step int, cursor string, limit int) (LogPage, error)
	BuildReports(ctx context.Context, buildID string) ([]ReportFile, error)
	CancelBuild(ctx context.Context, buildID string) (Build, error)
	DeleteArtifact(ctx context.Context, owner, digest string) error
}

// StoredArtifact is a build result that a runner holds.
type StoredArtifact struct {
	Owner     string    `json:"owner"`
	Digest    string    `json:"digest"`
	Bytes     int64     `json:"bytes"`
	Files     int       `json:"files"`
	CreatedAt time.Time `json:"created_at"`
}

// ArtifactLister is implemented by runners with FeatureArtifactList. It lists
// the results that are stored, not those still being collected, in the order of
// owner and digest. An empty owner asks for everyone's; an empty cursor starts
// at the beginning, and an empty next says that there is no more.
type ArtifactLister interface {
	ListArtifacts(ctx context.Context, owner, cursor string, limit int) (page []StoredArtifact, next string, err error)
}

// ArtifactReader is implemented by runners with FeatureArtifactContent. It
// streams a stored result as a tar of directories and regular files in the order
// of their paths, with the execute bits that were collected. The stream ends
// with an error, never early, when it cannot be completed; the caller checks
// what it read against the digest. A result that is not stored is
// ARTIFACT_INVALID.
type ArtifactReader interface {
	ReadArtifact(ctx context.Context, owner, digest string) (io.ReadCloser, error)
}

// DataBackup is a copy of a service's data that the runner holds. Digest is that
// of its manifest, made the way a build result's is. A copy holds directories and
// regular files; Skipped counts what else there was (links, sockets, pipes), and
// SkippedNames has the paths of the first few.
type DataBackup struct {
	ID           string    `json:"id"`
	Generation   int       `json:"generation,omitempty"`
	Files        int       `json:"files"`
	Bytes        int64     `json:"bytes"`
	Digest       string    `json:"digest"`
	CreatedAt    time.Time `json:"created_at"`
	Skipped      int       `json:"skipped,omitempty"`
	SkippedNames []string  `json:"skipped_names,omitempty"`
}

// DataBackuper is implemented by runners with FeatureDataBackup. Backups belong
// to a service and go when DeleteData deletes its data. The host chooses the ID
// of a backup; making one whose ID exists returns it. What the platform keeps in
// the data directory for itself (.tmp) is no part of a backup. What does not fit
// on the disk, or would be more than the service or the account may have, is
// STORAGE_LIMIT_EXCEEDED before anything changes.
type DataBackuper interface {
	// BackupData copies the data of a service. One that runs is paused while its
	// files are copied, so that the copy is of one moment.
	BackupData(ctx context.Context, rec Record, id string) (DataBackup, error)
	// ReceiveDataBackup makes a backup from a tar, such as one that was
	// downloaded. Links, special files and paths that leave the data directory
	// refuse the whole of it.
	ReceiveDataBackup(ctx context.Context, rec Record, id string, content io.Reader) (DataBackup, error)
	DataBackups(ctx context.Context, rec Record) ([]DataBackup, error)
	// ReadDataBackup streams a backup as ReadArtifact does a result.
	ReadDataBackup(ctx context.Context, rec Record, id string) (io.ReadCloser, error)
	// RestoreData puts a backup in the place of the data of a service that does
	// not run; of one that may run it is STOP_UNCONFIRMED. It leaves either the old
	// data or all of the backup, also when the runner is killed on the way.
	RestoreData(ctx context.Context, rec Record, id string) error
	DeleteDataBackup(ctx context.Context, rec Record, id string) error
}

// CapabilityGateway is implemented by gateways that know the website pool.
// EgressLogger reads what the egress gateway logged for a service: its newest
// entries, and the last day's sums. Available is false where the gateway does
// not run, or does not answer.
type EgressLogger interface {
	EgressLog(ctx context.Context, rec Record, limit int) (EgressLog, error)
	// EgressHealth asks the egress gateway how it is; an error where it does
	// not run or answer.
	EgressHealth(ctx context.Context) (webegress.Health, error)
}

// EgressLog is EgressLogger's answer.
type EgressLog struct {
	Available bool `json:"available"`
	webegress.LogPage
}

type CapabilityGateway interface {
	Capabilities(context.Context) (GatewayCapabilities, error)
}
