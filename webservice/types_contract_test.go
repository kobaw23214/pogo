package webservice

import (
	"encoding/json"
	"testing"
	"time"
)

// The Web 服务 contract only adds fields. A website that uses none of them must
// keep exactly the JSON it had before: an older runner and gateway reject
// unknown fields, and the digests of Spec and RuntimeConfig are container labels
// that every later inspect, stop and renew is checked against.
func TestContractLeavesLegacyWireFormatUnchanged(t *testing.T) {
	spec := Spec{Name: "site", DisplayName: "站点", ProjectRoot: "site", Profile: "python-web", StartArgv: []string{"python3", "app.py", "{{PORT}}"}, HealthPath: "/", LeaseSeconds: 7200}
	if got, want := specDigest(spec), "1de4ed1437439b9937a8329ed85b4623ce64a3198638f8f8c7f24b82a13f112a"; got != want {
		t.Fatalf("legacy spec digest changed: %s", got)
	}
	runtime, _ := json.Marshal(DefaultPolicy().Runtime())
	if got, want := string(runtime), `{"internal_port":8080,"cpus":1,"memory_mib":512}`; got != want {
		t.Fatalf("legacy runtime JSON changed: %s", got)
	}
	if got, want := digestID(string(runtime)), "5f97cbe0affc966cd039d19f66d40fe3238fffa3529bf49c29417a2a6915b7d7"; got != want {
		t.Fatalf("legacy runtime label changed: %s", got)
	}
	record := Record{SchemaVersion: 1, ServiceID: "svc_1", Owner: "o", Session: "s", Installation: "inst_1", Spec: spec, SpecDigest: specDigest(spec), Generation: 1, Revision: 1, State: "ready",
		CreatedAt: time.Unix(1, 0).UTC(), UpdatedAt: time.Unix(2, 0).UTC(), LeaseExpiresAt: time.Unix(3, 0).UTC(), Runtime: DefaultPolicy().Runtime()}
	body, _ := json.Marshal(record)
	const want = `{"schema_version":1,"service_id":"svc_1","owner":"o","session":"s","installation":"inst_1","spec":{"name":"site","display_name":"站点","project_root":"site","profile":"python-web","start_argv":["python3","app.py","{{PORT}}"],"health_path":"/","lease_seconds":7200},"runtime":{"internal_port":8080,"cpus":1,"memory_mib":512},"spec_digest":"1de4ed1437439b9937a8329ed85b4623ce64a3198638f8f8c7f24b82a13f112a","generation":1,"revision":1,"state":"ready","created_at":"1970-01-01T00:00:01Z","updated_at":"1970-01-01T00:00:02Z","lease_expires_at":"1970-01-01T00:00:03Z","instance":{"id":"","network_id":"","upstream":""}}`
	if string(body) != want {
		t.Fatalf("legacy record JSON changed:\n%s", body)
	}
	launch, _ := json.Marshal(Launch{Record: record})
	if got := string(launch); got != `{"record":`+want+`,"archive":null}` {
		t.Fatalf("legacy launch JSON changed:\n%s", got)
	}
	status, _ := json.Marshal(RuntimeStatus{Running: true, Exists: true})
	if got, want := string(status), `{"running":true,"exists":true,"exit_code":0,"instance":{"id":"","network_id":"","upstream":""}}`; got != want {
		t.Fatalf("legacy runtime status JSON changed: %s", got)
	}
	// The digest of a request is how a repeated operation is recognized, across
	// an upgrade as well.
	request, _ := json.Marshal(Request{Action: "restart", OperationID: "op_1", ServiceID: "svc_1"})
	if got, want := string(request), `{"action":"restart","operation_id":"op_1","service_id":"svc_1"}`; got != want {
		t.Fatalf("legacy request JSON changed: %s", got)
	}
	if (RuntimeConfig{}) != (RuntimeConfig{}) || DefaultPolicy().Runtime() != (RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 512}) {
		t.Fatal("RuntimeConfig must stay comparable and default to today's values")
	}
}

// The new fields round-trip, so a host and a runner built from the same contract
// agree on the names.
func TestContractFieldsRoundTrip(t *testing.T) {
	spec := Spec{Name: "svc", ProjectRoot: "svc", Profile: "java-web", Version: "17", StartArgv: []string{"java", "-jar", "{{ARTIFACT}}"},
		Build:    []BuildStep{{Toolchain: "java", Workdir: "web", Argv: []string{"mvn", "-B", "-DskipTests", "package"}}},
		Test:     []BuildStep{{Toolchain: "java", Workdir: "web", Argv: []string{"mvn", "-B", "test"}, Report: "target/surefire-reports/*.xml"}},
		Artifact: &ArtifactSpec{Include: []string{"web/target/*.jar"}, Entry: "web/target/*.jar"},
		Env:      []EnvVar{{Name: "APP_MODE", Value: "demo"}}, Secrets: []string{"API_TOKEN"}, StartTimeoutSeconds: 120}
	record := Record{ServiceID: "svc_1", Spec: spec, Unit: "wu_1", Artifact: &ArtifactRef{BuildID: "wb_1", Digest: "sha256:abc", Entry: "web/target/app.jar"},
		Runtime: RuntimeConfig{InternalPort: 8080, CPUs: 1, MemoryMiB: 768, PidsLimit: 384, Network: NetworkLoopback, Restart: RestartOnFailure}}
	body, err := json.Marshal(Launch{Record: record, Secrets: map[string]string{"API_TOKEN": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	var back Launch
	if err := json.Unmarshal(body, &back); err != nil {
		t.Fatal(err)
	}
	again, _ := json.Marshal(back)
	if string(again) != string(body) {
		t.Fatalf("contract fields do not round-trip:\n%s\n%s", body, again)
	}
	if back.Record.Unit != "wu_1" || back.Record.Runtime.Network != NetworkLoopback || back.Record.Spec.Artifact.Entry == "" || back.Secrets["API_TOKEN"] != "x" {
		t.Fatalf("lost a contract field: %s", again)
	}
	request := Request{Action: "builds", ServiceID: "svc_1", BuildID: "bld_1", Step: 2, ServiceVersion: VersionRef{Number: 7}, Message: "改了什么", WaitSeconds: 30}
	body, _ = json.Marshal(request)
	if got, want := string(body), `{"action":"builds","service_id":"svc_1","build_id":"bld_1","step":2,"service_version":7,"message":"改了什么","wait_seconds":30}`; got != want {
		t.Fatalf("request fields: %s", got)
	}
	stored, _ := json.Marshal(StoredArtifact{Owner: "o", Digest: "d", Bytes: 1, Files: 2, CreatedAt: time.Unix(1, 0).UTC()})
	if got, want := string(stored), `{"owner":"o","digest":"d","bytes":1,"files":2,"created_at":"1970-01-01T00:00:01Z"}`; got != want {
		t.Fatalf("stored artifact: %s", got)
	}
	backup, _ := json.Marshal(DataBackup{ID: "b", Files: 1, Bytes: 2, Digest: "d", CreatedAt: time.Unix(1, 0).UTC()})
	if got, want := string(backup), `{"id":"b","files":1,"bytes":2,"digest":"d","created_at":"1970-01-01T00:00:01Z"}`; got != want {
		t.Fatalf("data backup: %s", got)
	}
	none, _ := json.Marshal(Capabilities{})
	if got, want := string(none), `{"profiles":null,"features":null}`; got != want {
		t.Fatalf("empty capabilities: %s", got)
	}
	caps := Capabilities{Features: []string{FeatureBuild, FeatureLoopbackNetwork}}
	if !caps.Has(FeatureBuild) || caps.Has(FeatureUsage) {
		t.Fatal("Capabilities.Has is wrong")
	}
}
