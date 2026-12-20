package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

const WebServiceName = "web_service"

const webServiceDescription = "Start and manage an isolated website using one of the configured Python or Node.js profiles. Only standard-library applications are supported; dependency installation and build steps are unavailable. Applications accept incoming HTTP but cannot initiate TCP, UDP or Unix connections. " + webServiceURLs

// What a conversation that can work on standing services is told instead of
// the sentence on profiles and builds. Changing any of it, or the schema for
// standing services, changes what a model reads: walk through it with a real
// model before it is released.
const webServiceStandingDescription = "Manage this conversation's websites and this Agent's standing services. For a change to a named service, first match its name in list.standing_services. A kept website moves there; kept_from is its old ID. " +
	"To configure a password, token or API key, use checkout and edit pogo-web.json in the working copy to declare the secret by name. Only the owner enters its value, via secret. " +
	"status, logs and open inspect the running service. build and test run the manifest steps on the copy; read their results. " +
	"preview runs the copy privately, rebuilt on change, until 30 minutes after last use; try it before propose. " +
	"propose stores a version and asks the owner to switch. " +
	"Conversation websites run directly from source with a configured profile, without installs or builds. "

// What an application can reach, by the platform's network layout.
const (
	webServiceIsolated    = "Applications accept incoming HTTP but cannot initiate TCP, UDP or Unix connections. "
	webServiceOwnLoopback = "Applications accept incoming HTTP and can connect to themselves, but reach nothing outside their own container. "
)

// Placement and addresses are the same for every conversation.
const webServiceURLs = "Static HTML and local assets use HTML Preview instead. Set a stable internal name and an optional human-readable display_name. Omit lease_seconds to use the platform default; the website stops at its deadline. Reading status/logs/open does not renew it. Rename does not restart the website. start returns acceptance, not readiness: inspect status, then open when ready. The returned website address stays valid for its service lease, including renewals and restarts. Source changes need restart. Use only returned service IDs and URLs; never guess localhost or change Docker ports. service_url opens the authenticated owner service card; preview_url is for the current client's iframe preview; the native browser tool must use only a non-null browser_url. If browser_url is null, do not fall back to preview_url or service_url for native browser navigation, rewrite their host or port, or guess an internal address. Keep the client iframe preview available and report that the native route is unverified. After the platform fixes and verifies the route, open again to obtain a non-null browser_url before native browser validation; existing browser availability and task authorization still apply."

// WebService only contains a host-bound backend: callers cannot choose an
// owner, conversation, Docker image, network, credentials or upstream URL.
type WebService struct{ Backend webservice.Backend }

func (*WebService) Name() string { return WebServiceName }
func (t *WebService) Description() string {
	if !t.Standing() {
		return webServiceDescription
	}
	reach := webServiceIsolated
	if view, ok := t.capabilities(); ok && view.Loopback {
		reach = webServiceOwnLoopback
	}
	return webServiceStandingDescription + reach + webServiceURLs
}
func (*WebService) ExecutionMode() ExecutionMode { return Sequential }
func (*WebService) ExecutionModeForArgs(raw json.RawMessage) ExecutionMode {
	if WebServiceReadOnly(raw) {
		return Parallel
	}
	return Sequential
}
func (t *WebService) InputSchema() map[string]any {
	profiles := t.profiles()
	spec := map[string]any{
		"name":          prop("string", "start only: stable lowercase slot, 1-48 letters/digits/hyphens. Reuse an existing slot via its returned service_id; use rename for its display name"),
		"display_name":  prop("string", "start or rename: human-readable website name, 1-80 characters; supports Chinese"),
		"project_root":  prop("string", "start, or inside restart.replacement_spec: project directory relative to this conversation's workspace"),
		"profile":       map[string]any{"type": "string", "enum": profiles, "description": "start, or inside restart.replacement_spec: an available standard-library runtime"},
		"start_argv":    map[string]any{"type": "array", "items": map[string]any{"type": "string", "maxLength": 8192}, "minItems": 1, "maxItems": 64, "description": "start, or inside restart.replacement_spec: executable and arguments; complete tokens {{HOST}} and {{PORT}} are substituted by the platform"},
		"build_argv":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 0, "description": "Build steps are unavailable in these profiles; omit this field"},
		"health_path":   prop("string", "start, or inside restart.replacement_spec: local HTTP health path, default /; must return HTTP 2xx. It is not a general HTTP test tool"),
		"lease_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": webservice.MaxLeaseSeconds, "description": "Service lifetime in seconds; omitted on start uses the platform default. Renewal is explicit."},
	}
	// The startup fields of the Web 服务 contract are advertised only where the
	// platform can honour them; elsewhere the schema is what it always was.
	if view, ok := t.capabilities(); ok && view.Negotiated {
		// Only a profile with a choice of versions is worth the bytes.
		choices := []string{}
		for _, profile := range profiles {
			if usable := view.Versions(profile); len(usable) > 1 {
				choices = append(choices, profile+": "+strings.Join(usable, ", "))
			}
		}
		version := "start, or inside restart.replacement_spec: runtime version of the profile, omit for its default"
		if len(choices) > 0 {
			version += " (" + strings.Join(choices, "; ") + ")"
		}
		text := map[string]any{"type": "string"}
		spec["version"] = prop("string", version)
		spec["env"] = map[string]any{"type": "array", "maxItems": webServiceEnvCount, "items": object([]string{"name", "value"}, map[string]any{"name": text, "value": text}),
			"description": "start, or inside restart.replacement_spec: non-secret environment variables; names the platform sets, such as HOST and PORT, are refused"}
		spec["start_timeout_seconds"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 3600, "description": "start, or inside restart.replacement_spec: seconds to wait for the first successful health check, omit for the default"}
	}
	p := map[string]any{
		"action":       map[string]any{"type": "string", "enum": slices.Clone(webServiceActions), "description": webServiceActionText},
		"operation_id": prop("string", "Unique request ID for mutating actions; reuse unchanged after a lost response"),
		"service_id":   prop("string", "Exact service ID returned by this tool"),
		"generation":   prop("integer", "Optional historical generation for logs"),
		"cursor":       prop("string", "Opaque pagination cursor returned by this tool"),
		"limit_bytes":  map[string]any{"type": "integer", "minimum": 1, "maximum": 65536},
	}
	// Where the runner keeps a service's log a run at a time, logs reads the
	// current run or the one before it; the earlier ones, which a generation
	// named, are not kept. Elsewhere the schema stays what it was.
	if view, ok := t.capabilities(); ok && view.Has(webservice.FeatureLogRuns) {
		delete(p, "generation")
		p["previous"] = prop("boolean", "logs: true reads the run before the current one. A run lasts from a start until the service stops or starts again, also when it is brought back after a crash; older runs are not kept")
	}
	for k, v := range spec {
		p[k] = v
	}
	replacement := map[string]any{}
	for k, v := range spec {
		if k != "lease_seconds" && k != "name" && k != "display_name" {
			replacement[k] = v
		}
	}
	if t.Standing() {
		p["action"] = map[string]any{"type": "string", "enum": append(slices.Clone(webServiceActions), webServiceStandingActions...), "description": webServiceActionText + ". status/logs/open take a standing service too. For standing services: checkout: service_id; build/test/preview: project_root; builds: service_id for the latest, build_id for one, build_id + step for a step's output; cancel_build: build_id; propose: project_root + message; backups, backup, export (package, service_version), versions, diff (service_version, base_version): service_id; requests: what you asked the owner" + webServiceAskActionText}
		p["package"] = map[string]any{"type": "string", "enum": []string{"source", "delivery"}, "description": "export: the files, or with what was built to run elsewhere; written to the workspace"}
		p["base_version"] = prop("string", "diff: the version to compare with, by default the one it was made from")
		p["service_id"] = prop("string", "Exact ID this tool returned, never a name: website ws_, standing service wu_ or preview_id wp_ (status/logs/open/stop). build, test, preview and propose may omit it")
		p["project_root"] = prop("string", spec["project_root"].(map[string]any)["description"].(string)+". checkout: the folder to put the copy in, omit for the service's own name. build/test/propose: the copy's folder")
		p["build_id"] = prop("string", "builds, cancel_build: a build's ID")
		p["step"] = map[string]any{"type": "integer", "minimum": 1, "description": "builds: the number of a build or test step in build.steps, to read all it printed; continue with cursor"}
		p["service_version"] = prop("string", "A version, like v26.11.30-rc.2: the day it was stored and, after rc, which version of that day it is. checkout: omit for the newest; activate: the one to use; propose: omit, and it is called after today")
		p["message"] = prop("string", "propose: one line for the owner on what changed; a request: why")
		webServiceAskParameters(p)
		p["wait_seconds"] = map[string]any{"type": "integer", "minimum": 1, "maximum": int(webservice.MaxBuildWait.Seconds()), "description": "build/test: how long to wait for the end, 120 by default; propose: the same once the owner accepted; builds with build_id: how long to wait, by default not at all"}
	}
	p["replacement_spec"] = object([]string{"project_root", "profile", "start_argv"}, replacement)
	p["replacement_spec"].(map[string]any)["description"] = "restart only: complete replacement startup settings, not a partial patch. Include project_root, profile and start_argv; retain unchanged values from status.spec. Source-only restart omits this object. name and lease are changed separately with rename/renew"
	schema := object([]string{"action"}, p)
	schema["additionalProperties"] = false
	p["replacement_spec"].(map[string]any)["additionalProperties"] = false
	return schema
}

// profiles lists what the bound platform can start. A tool with no backend, or
// one that cannot say, has the one profile every platform has.
func (t *WebService) profiles() []string {
	if source, ok := t.Backend.(interface{ Profiles() []string }); ok {
		return source.Profiles()
	}
	return []string{webservice.DefaultProfile}
}

// Standing reports that this conversation can work on standing services: the
// platform negotiated what they need, and the host offers the actions to this
// conversation. Without it the model is shown exactly what it
// was before there were standing services, and the host adds none of their
// rules to its prompt.
func (t *WebService) Standing() bool {
	if t == nil {
		return false
	}
	source, ok := t.Backend.(interface{ StandingServices() bool })
	view, known := t.capabilities()
	return ok && known && view.Negotiated && source.StandingServices()
}

// confirms reports that the host asks the owner about a proposal, on a card of
// its own, before anything comes of it. The gate shows no card for such a call
// (WebServiceProposes), so without this the tool makes none.
func (t *WebService) confirms() bool {
	source, ok := t.Backend.(interface{ ConfirmsProposals() bool })
	return ok && source.ConfirmsProposals()
}

// decode reads one call as this conversation may make it.
func (t *WebService) decode(raw json.RawMessage) (webservice.Request, error) {
	standing := t.Standing()
	req, err := decodeWebService(raw, standing)
	if standing {
		// A website that was kept as a standing service is no website any more:
		// whatever the call, it is told which service it became, before anyone
		// is asked about a call that cannot succeed.
		if kept := t.keptWebsite(req); kept != nil {
			return req, kept
		}
	}
	if err == nil && req.Action == webServicePropose && !t.confirms() {
		err = errors.New("propose is not available here: nothing asks the owner whether to put a version into use, so nothing was stored. Say in your answer what you changed, and that it is not in use")
	}
	return req, err
}

// WebsiteUnit is the standing service a website's ID belongs to: the website
// was kept as one (Kept), or the ID is the record the service runs as.
type WebsiteUnit struct {
	ID, Name string
	Kept     bool
}

// webServiceWebsites is a backend that can say which of this Agent's standing
// services, of this conversation's account, a website's ID belongs to. It
// answers for no other account's and no other Agent's.
type webServiceWebsites interface {
	WebsiteUnit(ctx context.Context, website string) (WebsiteUnit, bool)
}

// keptWebsite is the refusal of a call that names a website by an ID that now
// belongs to one of this Agent's standing services, with the call to make
// instead; nil for any other call.
func (t *WebService) keptWebsite(req webservice.Request) error {
	if !strings.HasPrefix(req.ServiceID, webServiceRecordPrefix) || !webServiceID.MatchString(req.ServiceID) {
		return nil
	}
	source, ok := t.Backend.(webServiceWebsites)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	unit, found := source.WebsiteUnit(ctx, req.ServiceID)
	if !found || unit.ID == "" {
		return nil
	}
	text := fmt.Sprintf("%s is no website of a conversation any more: it belongs to the standing service “%s”, service_id %s. ", req.ServiceID, unit.Name, unit.ID)
	if unit.Kept {
		text = fmt.Sprintf("%s is no website of a conversation any more: it was kept as the standing service “%s”, service_id %s, which list shows under standing_services. ", req.ServiceID, unit.Name, unit.ID)
	}
	switch {
	case req.Action == "create":
		text += "It is a standing service already: there is nothing to keep."
	case req.Action == "renew":
		text += "A standing service has no lease to renew; read it with status and service_id " + unit.ID + "."
	case slices.Contains(webServiceUnitRequests, req.Action):
		text += fmt.Sprintf("Call %s with service_id %s: its owner is asked.", req.Action, unit.ID)
	default:
		text += fmt.Sprintf("Call %s with service_id %s.", req.Action, unit.ID)
	}
	return errors.New(text)
}

func (t *WebService) capabilities() (webservice.CapabilityView, bool) {
	if source, ok := t.Backend.(interface {
		Capabilities() webservice.CapabilityView
	}); ok {
		return source.Capabilities(), true
	}
	return webservice.CapabilityView{}, false
}

var webServiceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var webServiceSlot = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
var webServiceProfile = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
var webServiceVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)

// webServiceLabel is how a version of a standing service is written: v, the
// day it was stored and after -rc. which version of that day it is,
// v26.11.30-rc.2; or a label from before, v2.0.0. The host decides which
// labels a service has (webunit/label.go).
var webServiceLabel = regexp.MustCompile(`^[vV]?[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}(-[rR][cC]\.?[0-9]{1,9})?$`)

// checkServiceVersion is the shape check of service_version: a label, or the
// number of a version as calls named it before versions had labels.
func checkServiceVersion(v webservice.VersionRef) error {
	if v.Number < 0 || v.Label != "" && !webServiceLabel.MatchString(strings.TrimSpace(v.Label)) {
		return errors.New("service_version is a version written like v26.11.30-rc.1: v, the day it was stored and, after -rc., which version of that day it is")
	}
	return nil
}

const webServiceEnvCount = 64

// The actions for this conversation's websites, and the ones for standing
// services.
var (
	webServiceActions         = []string{"start", "list", "status", "logs", "open", "stop", "restart", "renew", "rename"}
	webServiceStandingActions = []string{"checkout", "build", "test", webServicePreview, "builds", "cancel_build", webServicePropose, "create", "activate", "configure", "secret",
		"backups", "backup", "export", "requests", "restore", "delete", "unset_secret", "versions", "diff"}
)

// webServicePreview runs a working copy in a private sandbox for the Agent to
// try before it proposes the copy. Its ID is a preview_id.
const (
	webServicePreview       = "preview"
	webServicePreviewPrefix = "wp_"
)

// webServiceReadingActions read a website and a standing service alike.
var webServiceReadingActions = []string{"status", "logs", "open"}

// webServiceReads change nothing anywhere: they run without asking, side by
// side, and need no operation_id (one that comes along is let go of).
var webServiceReads = []string{"list", "status", "logs", "builds", "backups", "requests", "versions", "diff"}

// webServiceTakes is what each action of a conversation's websites takes
// besides action. start takes the startup fields (webServiceStartup) as well,
// and restart the same inside replacement_spec.
var webServiceTakes = map[string][]string{
	"start":   {"operation_id", "name", "display_name", "lease_seconds"},
	"list":    {"cursor"},
	"status":  {"service_id"},
	"logs":    {"service_id", "generation", "previous", "cursor", "limit_bytes"},
	"open":    {"service_id", "operation_id"},
	"stop":    {"service_id", "operation_id"},
	"restart": {"service_id", "operation_id", "replacement_spec"},
	"renew":   {"service_id", "operation_id", "lease_seconds"},
	"rename":  {"service_id", "operation_id", "display_name"},
}

// webServicePropose is the one action that asks the owner whether a new version
// of a standing service is put into use.
const webServicePropose = "propose"

const webServiceActionText = "start: top-level startup fields for a new lease; restart: existing service_id, optionally a complete replacement_spec; renew: active service_id + lease_seconds; rename: service_id + display_name. list/status/logs observe, open returns the address, stop ends execution"

var webServiceBuildID = regexp.MustCompile(`^bld_[0-9a-f]{32}$`)

// A website's record and a service unit are told apart by their IDs.
const (
	webServiceRecordPrefix = "ws_"
	webServiceUnitPrefix   = "wu_"
)

// webServiceStartup names what a start and a replacement_spec may both carry.
var webServiceStartup = []string{"project_root", "profile", "start_argv", "build_argv", "health_path", "version", "env", "start_timeout_seconds"}

// checkWebServiceStartup is the shape check for the contract's startup fields.
// Which profile, version, names and limits are acceptable is decided by the
// platform when the request is executed.
func checkWebServiceStartup(s webservice.Spec) error {
	if s.Version != "" && !webServiceVersion.MatchString(s.Version) {
		return errors.New("version must be a runtime version such as 17 or 1.26")
	}
	if len(s.Env) > webServiceEnvCount {
		return fmt.Errorf("env accepts at most %d variables", webServiceEnvCount)
	}
	for _, variable := range s.Env {
		if variable.Name == "" || len(variable.Name) > 128 || len(variable.Value) > 8192 || strings.ContainsRune(variable.Name+variable.Value, 0) {
			return errors.New("env entries need a name of 1-128 characters and a value of at most 8192 bytes, without NUL")
		}
	}
	if s.StartTimeoutSeconds < 0 || s.StartTimeoutSeconds > 3600 {
		return errors.New("start_timeout_seconds must be between 1 and 3600")
	}
	return nil
}

// decodeWebService reads one call and checks its shape. standing says whether
// the actions for standing services are among the ones there are.
func decodeWebService(raw json.RawMessage, standing bool) (webservice.Request, error) {
	var req webservice.Request
	if len(raw) > 64<<10 {
		return req, errors.New("web_service arguments exceed 64 KiB")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&req); err != nil {
		return req, webServiceDecodeError(raw, err, standing)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return req, errors.New("expected one JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return req, errors.New("expected a JSON object")
	}
	// A read changes nothing, so an operation_id has nothing to make happen
	// once: one that comes along is let go of rather than refused. Models send
	// it with every call.
	if slices.Contains(webServiceReads, req.Action) {
		delete(fields, "operation_id")
		req.OperationID = ""
	}
	allowed := map[string]bool{"action": true}
	if slices.Contains(webServiceStandingActions, req.Action) {
		if !standing {
			return req, errors.New("unknown web_service action")
		}
		if webServiceAsks(req) {
			return req, checkAskCall(req, fields)
		}
		return req, checkStandingCall(req, fields)
	}
	// start, stop, restart and rename of a standing service are requests for its owner.
	if standing && webServiceAsks(req) {
		return req, checkAskCall(req, fields)
	}
	takes, known := webServiceTakes[req.Action]
	if !known {
		return req, errors.New("unknown web_service action")
	}
	for _, name := range takes {
		allowed[name] = true
	}
	switch req.Action {
	case "logs":
		if req.Previous && req.Generation != 0 {
			return req, errors.New("previous reads the run before the current one: leave out generation")
		}
	case "start":
		for _, name := range webServiceStartup {
			allowed[name] = true
		}
		if !webServiceSlot.MatchString(req.Name) || strings.TrimSpace(req.ProjectRoot) == "" || !webServiceProfile.MatchString(req.Profile) || len(req.StartArgv) == 0 {
			return req, errors.New("start requires a valid name, project_root, supported profile and start_argv")
		}
	case "restart":
		if rawReplacement, ok := fields["replacement_spec"]; ok {
			var nested map[string]json.RawMessage
			if err := json.Unmarshal(rawReplacement, &nested); err != nil || nested == nil {
				return req, errors.New("replacement_spec must be an object")
			}
			for key := range nested {
				if !slices.Contains(webServiceStartup, key) {
					return req, webServiceFieldError("replacement_spec", key, webServiceStartup)
				}
			}
		}
		if req.Replacement != nil && (req.Replacement.ProjectRoot == "" || !webServiceProfile.MatchString(req.Replacement.Profile) || len(req.Replacement.StartArgv) == 0 || req.Replacement.Name != "" || req.Replacement.LeaseSeconds != 0) {
			return req, errors.New("replacement_spec requires project_root, supported profile and start_argv; name/lease are not replaceable")
		}
	case "renew":
		if req.LeaseSeconds < 1 {
			return req, errors.New("renew requires lease_seconds")
		}
	case "rename":
		if strings.TrimSpace(req.DisplayName) == "" {
			return req, errors.New("rename requires display_name")
		}
	}
	for k := range fields {
		if !allowed[k] {
			return req, webServiceFieldError(req.Action, k, takes)
		}
	}
	if len(req.BuildArgv) > 0 || req.Replacement != nil && len(req.Replacement.BuildArgv) > 0 {
		return req, errors.New("build_argv is unavailable: these profiles run standard-library applications without installation or build steps; omit build_argv")
	}
	if err := checkWebServiceStartup(req.Spec); err != nil {
		return req, err
	}
	if req.Replacement != nil {
		if err := checkWebServiceStartup(*req.Replacement); err != nil {
			return req, err
		}
	}
	if req.Action != "start" && req.Action != "list" && !webServiceID.MatchString(req.ServiceID) {
		return req, fmt.Errorf("service_id must be an ID returned by this tool, never a name: %s needs one, and list gives each website's and service's service_id next to its name", req.Action)
	}
	if standing && strings.HasPrefix(req.ServiceID, webServiceUnitPrefix) && !slices.Contains(webServiceReadingActions, req.Action) {
		return req, fmt.Errorf("%s is for this conversation's websites. A standing service is read with status, logs, open and builds, changed with checkout and propose, and the rest is asked of its owner: start, stop, restart, activate, rename, configure, secret", req.Action)
	}
	if standing && strings.HasPrefix(req.ServiceID, webServicePreviewPrefix) && !slices.Contains(webServiceReadingActions, req.Action) && req.Action != "stop" {
		return req, fmt.Errorf("%s is for this conversation's websites. A preview is built again whenever its copy changes; read it with status, logs and open, and end it with stop", req.Action)
	}
	if req.Action != "list" && req.Action != "status" && req.Action != "logs" && !webServiceID.MatchString(req.OperationID) {
		return req, errors.New("operation_id must be 1-128 letters, digits, hyphens or underscores")
	}
	if req.LeaseSeconds < 0 || req.LeaseSeconds > webservice.MaxLeaseSeconds || req.LimitBytes < 0 || req.LimitBytes > 65536 || req.Generation < 0 {
		return req, errors.New("web_service numeric limit is out of range")
	}
	for _, argv := range [][]string{req.StartArgv, req.BuildArgv} {
		if len(argv) > 64 {
			return req, errors.New("argv contains more than 64 tokens")
		}
		for _, arg := range argv {
			if arg == "" || len(arg) > 8192 || strings.ContainsRune(arg, 0) {
				return req, errors.New("argv entries must be nonempty strings without NUL")
			}
		}
	}
	return req, nil
}

// webServiceStandingTakes is what one of the actions for standing services
// takes besides action, and whether it needs an operation_id.
func webServiceStandingTakes(action string) (accepts []string, needsOperation bool) {
	accepts, needsOperation = []string{"operation_id", "service_id"}, true
	switch action {
	case "checkout":
		accepts = append(accepts, "service_version", "project_root")
	case "build", "test", webServicePreview:
		accepts = append(accepts, "project_root", "wait_seconds")
	case webServicePropose:
		accepts = append(accepts, "project_root", "message", "wait_seconds", "service_version")
	case "builds":
		accepts, needsOperation = []string{"service_id", "build_id", "step", "cursor", "limit_bytes", "wait_seconds"}, false
	case "cancel_build":
		accepts, needsOperation = []string{"build_id", "operation_id"}, false
	case "backups", "versions":
		accepts, needsOperation = []string{"service_id"}, false
	case "requests":
		accepts, needsOperation = nil, false
	case "export":
		accepts, needsOperation = []string{"service_id", "service_version", "package"}, false
	case "diff":
		accepts, needsOperation = []string{"service_id", "service_version", "base_version"}, false
	}
	return accepts, needsOperation
}

// webServiceCallTakes is what a call of its action takes besides action, as
// far as the action alone says; nil for an action there is not.
func webServiceCallTakes(action, serviceID string, standing bool) ([]string, bool) {
	req := webservice.Request{Action: action, ServiceID: serviceID}
	switch {
	case standing && webServiceAsks(req):
		return webServiceAskTakes(action), true
	case standing && slices.Contains(webServiceStandingActions, action):
		accepts, _ := webServiceStandingTakes(action)
		return accepts, true
	}
	takes, ok := webServiceTakes[action]
	return takes, ok
}

// webServiceDecodeError says in the tool's words what the decoder could not
// read: a field the tool has none of, or one of the wrong kind, as an action
// that does not take it (with what the action takes), or as the kind it is.
func webServiceDecodeError(raw json.RawMessage, err error, standing bool) error {
	var typed *json.UnmarshalTypeError
	field, unknown := strings.CutPrefix(err.Error(), `json: unknown field "`)
	switch {
	case unknown:
		field = strings.TrimSuffix(field, `"`)
	case errors.As(err, &typed) && typed.Field != "":
		// An embedded field is named after the struct it is in.
		field = strings.TrimPrefix(typed.Field, "Spec.")
	default:
		return err
	}
	var call struct {
		Action    string `json:"action"`
		ServiceID string `json:"service_id"`
	}
	_ = json.Unmarshal(raw, &call)
	takes, known := webServiceCallTakes(call.Action, call.ServiceID, standing)
	if !known {
		return errors.New("unknown web_service action")
	}
	top, _, _ := strings.Cut(field, ".")
	if call.Action == "start" {
		takes = append(slices.Clone(takes), webServiceStartup...)
	}
	if unknown || !slices.Contains(takes, top) {
		if standing && webServiceAsks(webservice.Request{Action: call.Action, ServiceID: call.ServiceID}) {
			return webServiceAskFieldError(call.Action, top)
		}
		return webServiceFieldError(call.Action, top, takes)
	}
	return fmt.Errorf("%s has %s where %s belongs", field, webServiceJSONKind(typed.Value), webServiceGoKind(typed.Type))
}

// webServiceJSONKind is a JSON value's kind as the decoder names it, in words.
func webServiceJSONKind(value string) string {
	switch value {
	case "object", "array":
		return "an " + value
	case "bool":
		return "true or false"
	}
	return "a " + value
}

// webServiceGoKind is what a field holds, in the words of JSON.
func webServiceGoKind(t reflect.Type) string {
	if t == nil {
		return "something else"
	}
	switch t.Kind() {
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "true or false"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a whole number"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Slice, reflect.Array:
		return "an array"
	}
	return "an object"
}

// checkStandingCall checks a call of one of the actions for standing services.
func checkStandingCall(req webservice.Request, fields map[string]json.RawMessage) error {
	accepts, needsOperation := webServiceStandingTakes(req.Action)
	for field := range fields {
		if field != "action" && !slices.Contains(accepts, field) {
			return webServiceFieldError(req.Action, field, accepts)
		}
	}
	if needsOperation && !webServiceID.MatchString(req.OperationID) || req.OperationID != "" && !webServiceID.MatchString(req.OperationID) {
		return errors.New("operation_id must be 1-128 letters, digits, hyphens or underscores")
	}
	if strings.HasPrefix(req.ServiceID, webServiceRecordPrefix) {
		return fmt.Errorf("%s takes a standing service's ID (wu_…), as list gives it under standing_services; %s is a website's ID, and a website is read with status, logs and open", req.Action, req.ServiceID)
	}
	if req.ServiceID != "" && !webServiceID.MatchString(req.ServiceID) || req.Action == "checkout" && req.ServiceID == "" {
		return errors.New("service_id must be a standing service's ID, as list gives it under standing_services")
	}
	if err := checkServiceVersion(req.ServiceVersion); err != nil {
		return err
	}
	if err := checkServiceVersion(req.BaseVersion); err != nil {
		return errors.New("base_version is a version written like v26.11.30-rc.1: v, the day it was stored and, after -rc., which version of that day it is")
	}
	if req.Action == webServicePropose && req.ServiceVersion.Number != 0 {
		return errors.New("propose takes service_version as what to call the new version, such as v26.11.30-rc.1; omit it, and it is called after today")
	}
	if most := int(webservice.MaxBuildWait.Seconds()); req.WaitSeconds < 0 || req.WaitSeconds > most {
		return fmt.Errorf("wait_seconds must be between 1 and %d", most)
	}
	switch req.Action {
	case "requests":
		return nil
	case "backups", "backup", "export", "versions", "diff":
		if req.ServiceID == "" {
			return fmt.Errorf("%s takes a standing service's service_id, as list gives it under standing_services", req.Action)
		}
		if req.Action == "export" && req.Package != "" && req.Package != "source" && req.Package != "delivery" {
			return errors.New("package is source (the version's files) or delivery (with what was built, to run without this platform)")
		}
		return nil
	case "builds":
		_, stepped := fields["step"]
		switch {
		case (req.ServiceID == "") == (req.BuildID == ""):
			return errors.New("builds takes exactly one of service_id, for a service's latest builds, and build_id, for one build")
		case req.BuildID == "" && (stepped || req.WaitSeconds != 0):
			return errors.New("step and wait_seconds are about one build: give its build_id instead of service_id")
		case stepped && req.Step < 1:
			return errors.New("step must be the number of a build or test step in build.steps, 1 or more; the source step prints nothing")
		case !stepped && (req.Cursor != "" || req.LimitBytes != 0):
			return errors.New("cursor and limit_bytes read a step's output: give step as well")
		case stepped && req.WaitSeconds != 0:
			return errors.New("wait_seconds waits for the end of a build: leave it out when reading a step's output")
		case req.LimitBytes < 0 || req.LimitBytes > 65536:
			return errors.New("limit_bytes must be between 1 and 65536")
		}
		if req.BuildID == "" {
			return nil
		}
		fallthrough
	case "cancel_build":
		if !webServiceBuildID.MatchString(req.BuildID) {
			return errors.New("build_id must be a build's ID, as build, test and builds give it")
		}
		return nil
	case webServicePropose:
		message := strings.TrimSpace(req.Message)
		if message == "" {
			return errors.New("propose needs a message: one line for the owner on what changed")
		}
		if strings.ContainsAny(message, "\r\n") {
			return errors.New("message must be one line")
		}
		if utf8.RuneCountInString(message) > 500 {
			return errors.New("message must be at most 500 characters")
		}
	}
	// What is left names a working copy; a checkout may leave its folder out.
	if _, given := fields["project_root"]; !given && req.Action == "checkout" {
		return nil
	}
	return checkWorkingCopy(req.Action, req.ProjectRoot)
}

// checkWorkingCopy checks the folder of a working copy as it is written; the
// host checks the folder itself.
func checkWorkingCopy(action, folder string) error {
	if strings.TrimSpace(folder) == "" || len(folder) > 512 || strings.HasPrefix(folder, "/") || strings.ContainsAny(folder, "\\\x00") || slices.Contains(strings.Split(folder, "/"), "..") {
		return errors.New("project_root must be the working copy's folder, relative to this conversation's workspace")
	}
	if action == "checkout" && path.Clean(folder) == "." {
		return errors.New("checkout needs a folder of its own: give project_root as a folder inside the workspace, or leave it out for the service's own name")
	}
	return nil
}

// WebServiceProposes reports a call that asks the owner whether to put a new
// version of a standing service into use. The host asks that when it carries
// the call out, in every mode and once, so the gate need not ask as well. Only
// a call the tool itself would take for one counts: what it would refuse stays
// with the calls that are asked about.
func WebServiceProposes(raw json.RawMessage) bool {
	req, err := decodeWebService(raw, true)
	return err == nil && req.Action == webServicePropose
}

// webServiceFieldError refuses a field an action does not take, with what it
// takes instead.
func webServiceFieldError(action, field string, takes []string) error {
	return errors.New(webServiceFieldHint(action, field) + webServiceTakesText(action, field, takes))
}

// webServiceNaming are the actions whose service_id says which website or
// service they look at or stop: a name or a folder in its place is a slip.
var webServiceNaming = []string{"status", "logs", "open", "stop", "checkout", "builds", "backups", "backup", "export", "versions", "diff", "delete"}

// webServiceTakesText is what an action takes, said after a field it does not
// take. A name or a folder where an ID belongs is the usual slip, and is
// answered with where the ID is.
func webServiceTakesText(action, field string, takes []string) string {
	if action == "start" {
		return ""
	}
	text := ". " + action + " takes no other field"
	switch len(takes) {
	case 0:
	case 1:
		text = ". " + action + " takes only " + takes[0]
	default:
		text = ". " + action + " takes " + strings.Join(takes, ", ")
	}
	if slices.Contains(webServiceNaming, action) && (field == "name" || field == "display_name" || field == "project_root" || field == "service_name") {
		text += ". A website or a service is named by its service_id, never by its name or folder: list gives each one's service_id next to its name"
	}
	return text
}

// webServiceFieldHint is the refusal of a field, with where what it says goes
// instead, as far as that is somewhere else.
func webServiceFieldHint(action, field string) string {
	message := fmt.Sprintf("%s does not accept %s", action, field)
	if slices.Contains(webServiceStandingActions, action) {
		switch field {
		case "version", "label":
			if action == webServicePropose {
				return message + "; a new version is called after today, or as service_version says, such as v26.11.30-rc.1"
			}
			if field == "version" {
				message += "; how a standing service is built, tested and started is in the pogo-web.json of its working copy: edit that file"
			}
		case "build", "test", "artifact", "start_argv", "build_argv", "profile", "health_path", "env", "replacement_spec":
			message += "; how a standing service is built, tested and started is in the pogo-web.json of its working copy: edit that file"
		case "secrets":
			message += "; name a secret in pogo-web.json, and the owner gives it its value in the service's settings"
		}
		return message
	}
	switch {
	case field == "build" || field == "test" || field == "artifact":
		message += "; build steps, test steps and build results are not available yet. A website is started from its source as it is"
	case field == "secrets":
		message += "; a secret is named and given its value by the owner in the service's settings, never through this tool"
	case action == "restart" && (field == "health_path" || field == "project_root" || field == "profile" || field == "start_argv" || field == "build_argv"):
		message += "; put startup changes inside replacement_spec with project_root, profile and start_argv. Copy unchanged settings from status.spec; source-only restart needs service_id and operation_id only"
	case action == "start" && field == "replacement_spec":
		message += "; new starts take project_root, profile, start_argv and optional health_path at top level. Existing websites use restart with their returned service_id and a complete replacement_spec"
	case action == "restart" && field == "lease_seconds":
		message += "; restart preserves the current deadline. Use renew with lease_seconds before the website expires"
	}
	return message
}

// ValidateArgs checks the shape of a call and, where the tool is bound to a
// platform, that the profile it names is one the platform offers, so that a
// call that cannot succeed is turned away before the user is asked about it.
func (t *WebService) ValidateArgs(raw json.RawMessage) error {
	req, err := t.decode(raw)
	if err != nil || t == nil {
		return err
	}
	source, known := t.Backend.(interface{ Profiles() []string })
	if !known || webServiceAsks(req) || req.Action != "start" && req.Replacement == nil {
		return nil
	}
	profile := req.Profile
	if req.Replacement != nil {
		profile = req.Replacement.Profile
	}
	if available := source.Profiles(); !slices.Contains(available, profile) {
		return fmt.Errorf("profile %s is not available on this platform; available: %s", profile, strings.Join(available, ", "))
	}
	return nil
}

// WebServiceOpensStanding reports a call that hands the Agent the address of a
// standing service. Whoever has the address can open the service whenever it
// runs, until it is deleted: the address comes of the service's lease, which a
// standing service keeps however often it is restarted or changed.
func WebServiceOpensStanding(raw json.RawMessage) bool {
	req, err := decodeWebService(raw, true)
	return err == nil && req.Action == "open" && strings.HasPrefix(req.ServiceID, webServiceUnitPrefix)
}

func WebServiceReadOnly(raw json.RawMessage) bool {
	req, err := decodeWebService(raw, true)
	return err == nil && slices.Contains(webServiceReads, req.Action)
}
func (t *WebService) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	req, err := t.decode(raw)
	if err != nil {
		return Result{}, err
	}
	if t.Backend == nil {
		return Result{}, webservice.Fail("FEATURE_DISABLED", "managed Web services are not configured")
	}
	data, err := t.Backend.Execute(ctx, req)
	if err != nil {
		var execution *webservice.Error
		if errors.As(err, &execution) {
			text := err.Error()
			switch execution.Code {
			case "SERVICE_ALREADY_EXISTS":
				text += "\nRecovery: use list/status to obtain this website's service_id. Apply saved source with restart; change startup settings with restart.replacement_spec including project_root, profile and start_argv. Keep the existing website identity."
			case "LEASE_EXPIRED":
				text += "\nRecovery: read status.spec, then start the same slot with its name, project_root, profile and start_argv to begin a new lease. Retained /data is preserved. An expired service cannot be renewed or restarted."
			case "NOT_FOUND", "SERVICE_NOT_FOUND":
				text += notFoundRecovery(req, execution, t.Standing())
			}
			switch {
			case webServiceAsks(req):
				text += refusalDetails(execution) + askRefusal(execution)
			case slices.Contains(webServiceStandingActions, req.Action):
				text += standingRefusal(execution)
			}
			return Result{Text: text, Details: map[string]any{"error": execution}}, err
		}
		return Result{}, err
	}
	if !slices.Contains(webServiceStandingActions, req.Action) && !webServiceAsks(req) {
		data = trimBuild(data)
	}
	var details any
	if err := json.Unmarshal(data, &details); err != nil {
		return Result{}, errors.New("invalid managed service response")
	}
	return Result{Text: string(data), Details: details}, nil
}

// standingRefusal is what follows a refusal of one of the actions for standing
// services: its details, which name files and limits, and what to do about it.
func standingRefusal(refused *webservice.Error) string {
	text := refusalDetails(refused)
	switch refused.Code {
	case "CHECKOUT_CONFLICT":
		text += "\nRecovery: preserve the files already there. For an existing shared copy, use its reported project_root. If the destination holds unrelated files, choose an unused directory for the first checkout."
	case "VERSION_STALE":
		text += "\nRecovery: keep the shared copy and its edits. Review the newest version and changed paths with the user. Merge into the shared copy and save the reconciled candidate from the workspace service bar."
	case "NO_CHANGES":
		text += "\nThe copy is the newest version as it is: there is nothing to propose."
	case "MANIFEST_INVALID":
		text += "\nRecovery: correct pogo-web.json in the working copy."
	case "SECRET_IN_SOURCE":
		text += "\nRecovery: take the value out of the files; name it in the manifest as a secret instead, and the owner fills it in."
	case "CONFIRMATION_UNAVAILABLE":
		text += "\nNobody answers in this run, so nothing was stored and nothing was put into use. Say in your answer what you changed and that it is not in use; the owner can have it proposed in a conversation with you."
	case "QUOTA_EXCEEDED":
		switch refused.Details["scope"] {
		case "builds":
			text += "\nRecovery: wait for one of the account's builds to end (builds) or stop one (cancel_build), then repeat the call."
		case "previews":
			text += "\nRecovery: stop a preview that is no longer needed (stop with its preview_id), or say that the owner's previews are all in use."
		}
	}
	return text
}

// notFoundRecovery is where to find the ID of what a call named and is not
// there: a website, a service or a preview. It says nothing of whether
// anything else has that ID.
func notFoundRecovery(req webservice.Request, refused *webservice.Error, standing bool) string {
	kept := strings.HasPrefix(refused.Message, "this website was kept as a standing service")
	if req.ServiceID == "" || !kept && refused.Message != "service not found" && refused.Message != "preview not found" {
		return ""
	}
	switch {
	case kept:
		return "\nRecovery: a kept website is a standing service with an ID of its own: find it in list under standing_services, where kept_from is this ID. If it is not there, it is on another Agent."
	case strings.HasPrefix(req.ServiceID, webServicePreviewPrefix):
		return "\nRecovery: a preview ends 30 minutes after it was last used, or when it is stopped. Run preview with the copy's project_root for a new preview_id."
	case !strings.HasPrefix(req.ServiceID, webServiceRecordPrefix) && !strings.HasPrefix(req.ServiceID, webServiceUnitPrefix):
		return "\nRecovery: service_id is an ID this tool returned, never a name: call list and use the service_id given next to the name."
	case !standing:
		return "\nRecovery: a website belongs to the conversation that started it. Call list for this conversation's websites and their service_id."
	case strings.HasPrefix(req.ServiceID, webServiceRecordPrefix):
		return "\nRecovery: a website belongs to the conversation that started it. list shows this conversation's websites under services and this Agent's standing services under standing_services; use a service_id from there."
	}
	return "\nRecovery: list shows this Agent's standing services under standing_services; a service on another Agent cannot be reached from this conversation."
}

// refusalDetails are a refusal's details, which name files, versions and
// limits, as far as a few kilobytes go.
func refusalDetails(refused *webservice.Error) string {
	if len(refused.Details) == 0 {
		return ""
	}
	details, err := json.Marshal(refused.Details)
	if err != nil {
		return ""
	}
	const most = 4000
	if len(details) > most {
		details = append(bytes.ToValidUTF8(details[:most], nil), "…"...)
	}
	return "\nDetails: " + string(details)
}

// trimBuild tells the build run in a website's receipt in fewer words. A
// receipt without one is returned as it is.
func trimBuild(data json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields["build"] == nil {
		return data
	}
	var run webservice.BuildRun
	if json.Unmarshal(fields["build"], &run) != nil || run.ID == "" || run.State == "" {
		return data
	}
	brief, err := json.Marshal(run.Brief(time.Now()))
	if err != nil {
		return data
	}
	fields["build"] = brief
	if trimmed, err := json.Marshal(fields); err == nil {
		return trimmed
	}
	return data
}
