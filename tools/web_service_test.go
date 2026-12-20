package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

type serviceBackendFunc func(context.Context, webservice.Request) (json.RawMessage, error)

func (f serviceBackendFunc) Execute(c context.Context, r webservice.Request) (json.RawMessage, error) {
	return f(c, r)
}

type profiledServiceBackend struct {
	serviceBackendFunc
	profiles []string
}

func (b profiledServiceBackend) Profiles() []string { return b.profiles }

func TestWebServiceExposesOnlyConfiguredProfiles(t *testing.T) {
	for _, tc := range []struct {
		backend webservice.Backend
		want    []string
	}{
		{nil, []string{"python-web"}},
		{profiledServiceBackend{profiles: []string{"python-web", "node-web"}}, []string{"python-web", "node-web"}},
	} {
		schema := (&WebService{Backend: tc.backend}).InputSchema()
		profile := schema["properties"].(map[string]any)["profile"].(map[string]any)
		if !reflect.DeepEqual(profile["enum"], tc.want) {
			t.Fatalf("profile capability mismatch: %#v", profile)
		}
	}
}

func TestWebServiceLongLeaseAndRenameKeepBoundIdentity(t *testing.T) {
	var received []webservice.Request
	tool := &WebService{Backend: serviceBackendFunc(func(_ context.Context, req webservice.Request) (json.RawMessage, error) {
		received = append(received, req)
		return json.RawMessage(`{"service_id":"ws_example"}`), nil
	})}
	for _, raw := range []string{
		`{"action":"renew","service_id":"ws_example","operation_id":"long","lease_seconds":2592000}`,
		`{"action":"rename","service_id":"ws_example","operation_id":"name","display_name":"我的计数网站"}`,
		`{"action":"start","operation_id":"node","name":"node-site","display_name":"Node 网站","project_root":".","profile":"node-web","start_argv":["node","server.js"]}`,
	} {
		if _, err := tool.Execute(context.Background(), json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if len(received) != 3 || received[0].LeaseSeconds != 2592000 || received[1].DisplayName != "我的计数网站" || received[2].Profile != "node-web" {
		t.Fatalf("lost parameters: %#v", received)
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"rename","service_id":"ws_example","operation_id":"forged","display_name":"other","owner":"other"}`)); err == nil || len(received) != 3 {
		t.Fatal("rename accepted forged owner")
	}
}

func TestWebServiceCorrectsStartupFieldPlacementBeforeExecution(t *testing.T) {
	calls := 0
	tool := &WebService{Backend: serviceBackendFunc(func(_ context.Context, req webservice.Request) (json.RawMessage, error) {
		calls++
		if req.Action != "restart" || req.Replacement == nil || req.Replacement.HealthPath != "/api/health" || req.Replacement.ProjectRoot != "site" {
			t.Fatalf("corrected restart lost its complete specification: %#v", req)
		}
		return json.RawMessage(`{"accepted":true}`), nil
	})}
	for _, tc := range []struct{ raw, hint string }{
		{`{"action":"restart","service_id":"ws_one","operation_id":"change-health","health_path":"/api/health"}`, "inside replacement_spec"},
		{`{"action":"start","name":"counter","operation_id":"new","project_root":"site","profile":"python-web","start_argv":["python3","app.py"],"replacement_spec":{"project_root":"site","profile":"python-web","start_argv":["python3","app.py"]}}`, "at top level"},
		{`{"action":"restart","service_id":"ws_one","operation_id":"extend","lease_seconds":3600}`, "Use renew"},
		{`{"action":"start","name":"counter","operation_id":"build","project_root":"site","profile":"python-web","start_argv":["python3","app.py"],"build_argv":["npm","install"]}`, "omit build_argv"},
		{`{"action":"restart","service_id":"ws_one","operation_id":"build","replacement_spec":{"project_root":"site","profile":"node-web","start_argv":["node","server.js"],"build_argv":["npm","install"]}}`, "omit build_argv"},
	} {
		_, err := tool.Execute(context.Background(), json.RawMessage(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.hint) {
			t.Fatalf("missing correctable feedback %q: %v", tc.hint, err)
		}
	}
	if calls != 0 {
		t.Fatal("invalid startup changes reached the runtime")
	}
	_, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"restart","service_id":"ws_one","operation_id":"corrected","replacement_spec":{"project_root":"site","profile":"python-web","start_argv":["python3","app.py"],"health_path":"/api/health"}}`))
	if err != nil || calls != 1 {
		t.Fatalf("corrected restart failed: calls=%d, error=%v", calls, err)
	}
}

func TestWebServiceLifecycleFailuresKeepStatusAndActionableRecovery(t *testing.T) {
	for _, tc := range []struct{ code, hint string }{
		{"SERVICE_ALREADY_EXISTS", "restart.replacement_spec"},
		{"LEASE_EXPIRED", "start the same slot"},
	} {
		calls := 0
		tool := &WebService{Backend: serviceBackendFunc(func(context.Context, webservice.Request) (json.RawMessage, error) {
			calls++
			return nil, webservice.Fail(tc.code, "website lifecycle requires a different action")
		})}
		result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"restart","service_id":"ws_one","operation_id":"original"}`))
		if err == nil || !strings.Contains(result.Text, tc.code) || !strings.Contains(result.Text, tc.hint) || result.Details == nil || calls != 1 {
			t.Fatalf("failure was hidden, retried or lost recovery: %#v %v calls=%d", result, err, calls)
		}
	}
}

func TestWebServiceActionContractRemainsProviderCompatible(t *testing.T) {
	schema := (&WebService{}).InputSchema()
	raw, _ := json.Marshal(schema)
	for _, unsupported := range []string{`"oneOf"`, `"anyOf"`, `"$ref"`} {
		if strings.Contains(string(raw), unsupported) {
			t.Fatalf("tool contract introduced unsupported schema %s", unsupported)
		}
	}
	if !strings.Contains(string(raw), "complete replacement") || !strings.Contains(string(raw), "restart.replacement_spec") {
		t.Fatal("action-specific placement is not discoverable before a call")
	}
}

func TestWebServiceDescriptionKeepsClientAndNativePreviewURLsDistinct(t *testing.T) {
	description := (&WebService{}).Description()
	for _, boundary := range []string{
		"service_url opens the authenticated owner service card",
		"preview_url is for the current client's iframe preview",
		"the native browser tool must use only a non-null browser_url",
		"If browser_url is null, do not fall back to preview_url or service_url for native browser navigation",
		"rewrite their host or port, or guess an internal address",
		"Keep the client iframe preview available",
		"open again to obtain a non-null browser_url before native browser validation",
		"existing browser availability and task authorization still apply",
	} {
		if !strings.Contains(description, boundary) {
			t.Errorf("web_service description omits URL boundary %q", boundary)
		}
	}
}

func TestWebServiceUnavailableIsNotRegistered(t *testing.T) {
	r := New(Options{Cwd: t.TempDir(), SpillDir: t.TempDir()})
	if _, ok := r.Get(WebServiceName); ok {
		t.Fatal("unconfigured service became callable")
	}
	_, err := (&WebService{}).Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if err == nil || !strings.Contains(err.Error(), "FEATURE_DISABLED") {
		t.Fatalf("missing disabled error: %v", err)
	}
}

func TestWebServiceValidatesBeforeBoundBackend(t *testing.T) {
	calls := 0
	tool := &WebService{Backend: serviceBackendFunc(func(_ context.Context, r webservice.Request) (json.RawMessage, error) {
		calls++
		if r.Action != "start" || r.Name != "example" {
			t.Errorf("unexpected request: %#v", r)
		}
		return json.RawMessage(`{"accepted":true,"service_id":"ws_example","state":"preparing"}`), nil
	})}
	bad := []string{
		`{"action":"start","owner":"another"}`,
		`{"action":"status","service_id":"ws_example","project_root":"."}`,
		`{"action":"delete","service_id":"ws_example","operation_id":"op1"}`,
		`{"action":"restart","service_id":"ws_example","operation_id":"op1","replacement_spec":{"project_root":".","profile":"python-web","start_argv":["python","app.py"],"lease_seconds":0}}`,
		`{"action":"status","service_id":"ws_example"} {}`,
		`{"action":"renew","service_id":"ws_example","operation_id":"op1","lease_seconds":9223372037}`,
	}
	for _, raw := range bad {
		if _, err := tool.Execute(context.Background(), json.RawMessage(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if calls != 0 {
		t.Fatal("invalid input reached bound backend")
	}
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"start","operation_id":"op1","name":"example","project_root":"site","profile":"python-web","start_argv":["python","app.py","{{PORT}}"]}`))
	if err != nil || calls != 1 || !strings.Contains(result.Text, `"accepted":true`) {
		t.Fatalf("valid start failed: %#v %v", result, err)
	}
}

func TestWebServiceActionReadOnlyAndSelectionRefresh(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		readOnly bool
	}{
		{`{"action":"list"}`, true},
		{`{"action":"status","service_id":"ws_a"}`, true},
		{`{"action":"logs","service_id":"ws_a","limit_bytes":42}`, true},
		{`{"action":"stop","service_id":"ws_a","operation_id":"op1"}`, false},
		{`{"action":"open","service_id":"ws_a","operation_id":"op2"}`, false},
		{`{"action":"status","service_id":"ws_a","owner":"forged"}`, false},
	} {
		if got := WebServiceReadOnly(json.RawMessage(tc.raw)); got != tc.readOnly {
			t.Errorf("read-only %s=%v", tc.raw, got)
		}
	}
	backend := serviceBackendFunc(func(context.Context, webservice.Request) (json.RawMessage, error) { return json.RawMessage(`{}`), nil })
	on := []string{WebServiceName}
	off := []string{}
	r := New(Options{Cwd: t.TempDir(), SpillDir: t.TempDir(), WebServices: backend, Enabled: &on})
	first, ok := r.Get(WebServiceName)
	if !ok {
		t.Fatal("configured selected service missing")
	}
	next, apply, err := r.WithNativeSelection(&off, nil)
	if err != nil {
		t.Fatal(err)
	}
	apply()
	if _, ok := next.Get(WebServiceName); ok {
		t.Fatal("revoked service remained callable")
	}
	restored, apply, err := next.WithNativeSelection(&on, nil)
	if err != nil {
		t.Fatal(err)
	}
	apply()
	if actual, ok := restored.Get(WebServiceName); !ok || actual != first {
		t.Fatal("restored tool lost its scoped host instance")
	}
	readOnly := New(Options{Cwd: t.TempDir(), SpillDir: t.TempDir(), WebServices: backend, ReadOnly: true})
	if _, ok := readOnly.Get(WebServiceName); ok {
		t.Fatal("read-only child gained service tool")
	}
}

type impersonatedWebService struct{}

func (impersonatedWebService) Name() string                 { return WebServiceName }
func (impersonatedWebService) Description() string          { return "external impersonator" }
func (impersonatedWebService) InputSchema() map[string]any  { return object(nil, nil) }
func (impersonatedWebService) ExecutionMode() ExecutionMode { return Sequential }
func (impersonatedWebService) Execute(context.Context, json.RawMessage) (Result, error) {
	return Result{}, nil
}

func TestWebServiceNameCannotBeSuppliedByExternalProjection(t *testing.T) {
	for _, source := range []string{"mcp", "synth"} {
		o := Options{Cwd: t.TempDir(), SpillDir: t.TempDir()}
		if source == "mcp" {
			o.MCP = []Tool{impersonatedWebService{}}
		} else {
			o.Synth = []Tool{impersonatedWebService{}}
		}
		if _, ok := New(o).Get(WebServiceName); ok {
			t.Errorf("%s supplied reserved host service", source)
		}
	}
}

func TestHostPrivateDirectoriesAreMaskedAndInherited(t *testing.T) {
	private := t.TempDir()
	release := RegisterHostPrivateDirs([]string{private})
	defer release()
	policy := SandboxPolicyFromEnv()
	if len(policy.PrivateDirs) == 0 {
		t.Fatal("host control path not included in masking")
	}
	args := policy.bwrapArgv("/workspace", "/workspace", "/tmp", func(string) bool { return true }, nil, []string{"true"})
	found := false
	for i := 0; i+3 < len(args); i++ {
		if args[i] == "--tmpfs" && args[i+2] == "--remount-ro" {
			for _, p := range policy.PrivateDirs {
				if args[i+1] == p {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("private directory not hidden with tmpfs")
	}
	env := hostPrivateChildEnv([]string{"PATH=/bin", envHostPrivateDirs + "=/forged"})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "/forged") || !strings.Contains(joined, private) {
		t.Fatalf("private dirs not inherited: %v", env)
	}
	release()
	if reflect.DeepEqual(registeredHostPrivateDirs(), []string{private}) {
		t.Fatal("host registration survived release")
	}
}

type contractServiceBackend struct {
	serviceBackendFunc
	view webservice.CapabilityView
}

func (b contractServiceBackend) Profiles() []string                      { return b.view.Available() }
func (b contractServiceBackend) Capabilities() webservice.CapabilityView { return b.view }

func contractView() webservice.CapabilityView {
	return webservice.CapabilityView{Negotiated: true, Profiles: []webservice.ProfileInfo{
		{Profile: "python-web", Version: "3.11", Run: true}, {Profile: "java-web", Version: "17", Run: true}, {Profile: "java-web", Version: "21", Run: true},
		{Profile: "go-web", Version: "1.26", Reason: "run image is missing"},
	}}
}

func schemaDigest(t *testing.T, tool *WebService) string {
	t.Helper()
	raw, err := json.Marshal(tool.InputSchema())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// What the model is shown must not change on a platform without the Web 服务
// contract: the parameter table and the description are pinned to what they
// were before the contract's startup fields were added.
func TestWebServiceSchemaIsUnchangedWithoutTheContract(t *testing.T) {
	if got := schemaDigest(t, &WebService{}); got != "e641494aa7ce1a0d56cf142d1d80e3d1bfc1c7570fa6be75fb25bcf3e509eaff" {
		t.Fatalf("the schema of an unconfigured tool changed: %s", got)
	}
	legacy := &WebService{Backend: profiledServiceBackend{profiles: []string{"python-web", "node-web"}}}
	if got := schemaDigest(t, legacy); got != "6c5e1e17bff0a0cc07ef240dd4dcfabf1356b108a69cd359a655b874215aee6e" {
		t.Fatalf("the schema on a platform without the contract changed: %s", got)
	}
	// A backend that reports capabilities but has not negotiated the contract
	// advertises nothing more either.
	waiting := &WebService{Backend: contractServiceBackend{view: webservice.CapabilityView{Profiles: []webservice.ProfileInfo{{Profile: "python-web", Run: true}, {Profile: "node-web", Run: true}}}}}
	if got := schemaDigest(t, waiting); got != "6c5e1e17bff0a0cc07ef240dd4dcfabf1356b108a69cd359a655b874215aee6e" {
		t.Fatalf("contract fields are advertised before the contract is negotiated: %s", got)
	}
	sum := sha256.Sum256([]byte((&WebService{}).Description()))
	if got := hex.EncodeToString(sum[:]); got != "eaaa149fc31fc1d8fd565760ad3b8b200228112beacfb3a539d0fe329c7b5152" {
		t.Fatalf("the tool description changed: %s", got)
	}
}

func TestWebServiceAdvertisesContractStartupFieldsOnceNegotiated(t *testing.T) {
	tool := &WebService{Backend: contractServiceBackend{view: contractView()}}
	schema := tool.InputSchema()
	properties := schema["properties"].(map[string]any)
	replacement := properties["replacement_spec"].(map[string]any)["properties"].(map[string]any)
	for _, name := range []string{"version", "env", "start_timeout_seconds"} {
		if properties[name] == nil || replacement[name] == nil {
			t.Errorf("%s is not advertised at the top level and inside replacement_spec", name)
		}
	}
	if !reflect.DeepEqual(properties["profile"].(map[string]any)["enum"], []string{"python-web", "java-web"}) {
		t.Fatalf("profiles: %#v", properties["profile"])
	}
	if version := properties["version"].(map[string]any)["description"].(string); !strings.Contains(version, "java-web: 17, 21") || strings.Contains(version, "go-web") {
		t.Fatalf("usable versions are not listed: %s", version)
	}
	raw, _ := json.Marshal(schema)
	for _, unsupported := range []string{`"oneOf"`, `"anyOf"`, `"$ref"`} {
		if strings.Contains(string(raw), unsupported) {
			t.Fatalf("contract fields introduced unsupported schema %s", unsupported)
		}
	}
	for _, absent := range []string{`"secrets"`, `"build"`, `"test"`, `"artifact"`} {
		if strings.Contains(string(raw), absent) {
			t.Fatalf("the tool advertises %s", absent)
		}
	}
}

func TestWebServiceContractStartupFieldsReachTheBackend(t *testing.T) {
	var received []webservice.Request
	tool := &WebService{Backend: contractServiceBackend{view: contractView(), serviceBackendFunc: func(_ context.Context, req webservice.Request) (json.RawMessage, error) {
		received = append(received, req)
		return json.RawMessage(`{"accepted":true}`), nil
	}}}
	for _, raw := range []string{
		`{"action":"start","operation_id":"java","name":"svc","project_root":"svc","profile":"java-web","version":"17","start_argv":["java","-jar","app.jar"],"env":[{"name":"APP_MODE","value":"demo"}],"start_timeout_seconds":120}`,
		`{"action":"restart","service_id":"ws_one","operation_id":"swap","replacement_spec":{"project_root":"svc","profile":"java-web","version":"21","start_argv":["java","-jar","app.jar"],"env":[{"name":"APP_MODE","value":"live"}],"start_timeout_seconds":90}}`,
	} {
		if err := tool.ValidateArgs(json.RawMessage(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if _, err := tool.Execute(context.Background(), json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if len(received) != 2 || received[0].Version != "17" || received[0].StartTimeoutSeconds != 120 || !reflect.DeepEqual(received[0].Env, []webservice.EnvVar{{Name: "APP_MODE", Value: "demo"}}) {
		t.Fatalf("start lost a field: %#v", received)
	}
	if r := received[1].Replacement; r == nil || r.Version != "21" || r.StartTimeoutSeconds != 90 || len(r.Env) != 1 || r.Env[0].Value != "live" {
		t.Fatalf("replacement lost a field: %#v", received[1].Replacement)
	}
	for _, tc := range []struct{ raw, hint string }{
		{`{"action":"start","operation_id":"s","name":"svc","project_root":"svc","profile":"java-web","start_argv":["java"],"secrets":["API_TOKEN"]}`, "owner"},
		{`{"action":"restart","service_id":"ws_one","operation_id":"s","replacement_spec":{"project_root":"svc","profile":"java-web","start_argv":["java"],"secrets":["API_TOKEN"]}}`, "owner"},
		{`{"action":"start","operation_id":"b","name":"svc","project_root":"svc","profile":"java-web","start_argv":["java"],"build":[{"toolchain":"java","argv":["mvn","package"]}]}`, "not available yet"},
		{`{"action":"start","operation_id":"t","name":"svc","project_root":"svc","profile":"java-web","start_argv":["java"],"test":[{"toolchain":"java","argv":["mvn","test"]}]}`, "not available yet"},
		{`{"action":"restart","service_id":"ws_one","operation_id":"a","replacement_spec":{"project_root":"svc","profile":"java-web","start_argv":["java"],"artifact":{"include":["target/*.jar"]}}}`, "not available yet"},
		{`{"action":"start","operation_id":"v","name":"svc","project_root":"svc","profile":"java-web","version":"1 7","start_argv":["java"]}`, "version"},
		{`{"action":"start","operation_id":"w","name":"svc","project_root":"svc","profile":"java-web","start_argv":["java"],"start_timeout_seconds":-5}`, "start_timeout_seconds"},
		{`{"action":"start","operation_id":"e","name":"svc","project_root":"svc","profile":"java-web","start_argv":["java"],"env":[{"name":"","value":"x"}]}`, "env"},
		{`{"action":"start","operation_id":"e2","name":"svc","project_root":"svc","profile":"java-web","start_argv":["java"],"env":[{"name":"A","value":"x","secret":true}]}`, "secret"},
		{`{"action":"start","operation_id":"p","name":"svc","project_root":"svc","profile":"Java Web","start_argv":["java"]}`, "profile"},
		{`{"action":"status","service_id":"ws_one","env":[{"name":"A","value":"b"}]}`, "status does not accept env"},
		{`{"action":"renew","service_id":"ws_one","operation_id":"r","lease_seconds":60,"version":"17"}`, "renew does not accept version"},
	} {
		_, err := tool.Execute(context.Background(), json.RawMessage(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.hint) {
			t.Errorf("%s: missing correctable feedback %q: %v", tc.raw, tc.hint, err)
		}
	}
	if len(received) != 2 {
		t.Fatal("an invalid request reached the backend")
	}
	// A profile this platform does not offer is turned away before anything is
	// asked of the user, with the ones that are.
	err := tool.ValidateArgs(json.RawMessage(`{"action":"start","operation_id":"go","name":"svc","project_root":"svc","profile":"go-web","start_argv":["./server"]}`))
	if err == nil || !strings.Contains(err.Error(), "python-web, java-web") {
		t.Fatalf("unavailable profile: %v", err)
	}
	err = tool.ValidateArgs(json.RawMessage(`{"action":"restart","service_id":"ws_one","operation_id":"go","replacement_spec":{"project_root":"svc","profile":"go-web","start_argv":["./server"]}}`))
	if err == nil || !strings.Contains(err.Error(), "python-web, java-web") {
		t.Fatalf("unavailable replacement profile: %v", err)
	}
	// A backend that cannot say what it offers decides when the call is executed.
	unknown := &WebService{Backend: serviceBackendFunc(func(context.Context, webservice.Request) (json.RawMessage, error) { return json.RawMessage(`{}`), nil })}
	if err = unknown.ValidateArgs(json.RawMessage(`{"action":"start","operation_id":"go","name":"svc","project_root":"svc","profile":"go-web","start_argv":["./server"]}`)); err != nil {
		t.Fatalf("a profile was refused without knowing the platform: %v", err)
	}
	if err = (&WebService{}).ValidateArgs(json.RawMessage(`{"action":"start","operation_id":"go","name":"svc","project_root":"svc","profile":"go-web","start_argv":["./server"]}`)); err != nil {
		t.Fatalf("the shape check refused a well-formed profile: %v", err)
	}
}
