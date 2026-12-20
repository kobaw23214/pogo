package webservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	registryJavaImage  = "sha256:1717171717171717171717171717171717171717171717171717171717171717"
	registryJava21     = "sha256:2121212121212121212121212121212121212121212121212121212121212121"
	registryBuildImage = "sha256:b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1"
)

// registryExample is the entry of docs/design/web-services.md §3.1.
const registryExample = `{
  "profile": "java-web", "version": "17",
  "build_image": "` + registryBuildImage + `", "run_image": "` + registryJavaImage + `",
  "supervisor_python": "/usr/bin/python3",
  "run_commands": ["java"], "build_commands": ["mvn"],
  "default_build": [["mvn", "-B", "-DskipTests", "package"]],
  "default_test": [["mvn", "-B", "test"]],
  "default_start": ["java", "-jar", "{{ARTIFACT}}"],
  "default_env": {"JAVA_TOOL_OPTIONS": "-XX:MaxRAMPercentage=60 -Djava.io.tmpdir=/data/.tmp"},
  "port_env": ["SERVER_PORT"],
  "default_pids": 384, "arch": "arm64"
}`

func registryFile(entries ...string) string { return "[" + strings.Join(entries, ",") + "]" }

func writeRegistry(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

// useRegistry reloads a fake runner with a registry file.
func useRegistry(t *testing.T, r *DockerRunner, entries ...string) *DockerRunner {
	t.Helper()
	options := r.opts
	options.ProfilesFile = writeRegistry(t, registryFile(entries...))
	next, err := NewDockerRunner(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	return next
}

func TestProfileRegistryFromFlagsIsTheTwoLegacyProfiles(t *testing.T) {
	options := DockerRunnerOptions{Image: runnerTestImage, PythonPath: "/opt/venv/bin/python3", NodePath: "/usr/local/bin/node", NodePythonPath: "/usr/bin/python3"}
	entries := flagProfiles(options)
	if len(entries) != 1 || entries[0].Profile != "python-web" || entries[0].Version != "3.11" || entries[0].RunImage != runnerTestImage || entries[0].SupervisorPython != "/opt/venv/bin/python3" || !reflect.DeepEqual(entries[0].RunCommands, []string{"python3", "python"}) {
		t.Fatalf("python-web from flags: %+v", entries)
	}
	options.NodeImage = runnerNodeTestImage
	entries = flagProfiles(options)
	if len(entries) != 2 || entries[1].Profile != "node-web" || entries[1].Version != "24" || entries[1].RunImage != runnerNodeTestImage || entries[1].SupervisorPython != "/usr/bin/python3" || !reflect.DeepEqual(entries[1].RunCommands, []string{"node"}) {
		t.Fatalf("node-web from flags: %+v", entries)
	}
	for _, e := range entries {
		// Nothing that would change how a website from r79 is started.
		if e.DefaultPids != 0 || len(e.DefaultEnv) != 0 || len(e.PortEnv) != 0 || e.BuildImage != "" {
			t.Fatalf("flags gave a legacy profile something new: %+v", e)
		}
	}
}

func TestProfileRegistryFileAcceptsTheDocumentedEntries(t *testing.T) {
	other := strings.NewReplacer(`"version": "17"`, `"version": "21"`, registryJavaImage, registryJava21).Replace(registryExample)
	for name, content := range map[string]string{
		"array":  registryFile(registryExample, other),
		"object": `{"profiles": ` + registryFile(registryExample, other) + `}`,
	} {
		entries, err := parseProfiles([]byte(content))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(entries) != 2 || entries[0].Version != "17" || entries[1].Version != "21" || entries[1].RunImage != registryJava21 {
			t.Fatalf("%s: %+v", name, entries)
		}
		e := entries[0]
		if e.BuildImage != registryBuildImage || e.DefaultPids != 384 || e.PortEnv[0] != "SERVER_PORT" || e.Arch != "arm64" || len(e.DefaultBuild) != 1 || e.DefaultTest[0][2] != "test" || !strings.Contains(e.DefaultEnv["JAVA_TOOL_OPTIONS"], "MaxRAMPercentage") || e.DefaultStart[2] != "{{ARTIFACT}}" {
			t.Fatalf("%s: lost a field: %+v", name, e)
		}
	}
	// Images may be missing: such an entry is listed, not usable, and says so.
	bare := `{"profile":"go-web","version":"1.26","supervisor_python":"/usr/bin/python3","run_commands":["{{ARTIFACT}}"],"default_start":["{{ARTIFACT}}"]}`
	if _, err := parseProfiles([]byte(registryFile(bare))); err != nil {
		t.Fatal(err)
	}
}

func TestProfileRegistryFileRejectsWhatAnAdministratorMustFix(t *testing.T) {
	edit := func(old, new string) string {
		t.Helper()
		if !strings.Contains(registryExample, old) {
			t.Fatalf("fixture lost %s", old)
		}
		return registryFile(strings.Replace(registryExample, old, new, 1))
	}
	for name, content := range map[string]string{
		"empty file":                  ``,
		"not JSON":                    `profiles: []`,
		"no entries":                  `[]`,
		"null":                        `null`,
		"trailing data":               registryFile(registryExample) + `[]`,
		"unknown field":               edit(`"arch": "arm64"`, `"arch": "arm64", "default_pid": 3`),
		"unknown top-level field":     `{"profile": []}`,
		"duplicate version":           registryFile(registryExample, registryExample),
		"profile name":                edit(`"java-web"`, `"Java"`),
		"missing version":             edit(`"version": "17",`, ``),
		"version text":                edit(`"version": "17"`, `"version": "17; rm"`),
		"run image by tag":            edit(registryJavaImage, `pogo-web-java:17`),
		"build image by tag":          edit(registryBuildImage, `maven:3.9`),
		"relative supervisor":         edit(`"/usr/bin/python3"`, `"python3"`),
		"unclean supervisor":          edit(`"/usr/bin/python3"`, `"/usr/bin/../bin/python3"`),
		"no run commands":             edit(`"run_commands": ["java"],`, ``),
		"empty run command":           edit(`"run_commands": ["java"]`, `"run_commands": ["java", ""]`),
		"run command with arguments":  edit(`"run_commands": ["java"]`, `"run_commands": ["java", "java -jar"]`),
		"run command escaping":        edit(`"run_commands": ["java"]`, `"run_commands": ["java", "../bin/java"]`),
		"run command other template":  edit(`"run_commands": ["java"]`, `"run_commands": ["java", "{{PORT}}"]`),
		"default start not permitted": edit(`"default_start": ["java",`, `"default_start": ["sh",`),
		"empty build step":            edit(`[["mvn", "-B", "-DskipTests", "package"]]`, `[[]]`),
		"environment name":            edit(`"JAVA_TOOL_OPTIONS"`, `"JAVA TOOL"`),
		"environment sets PORT":       edit(`"JAVA_TOOL_OPTIONS"`, `"PORT"`),
		"environment sets a port":     edit(`"JAVA_TOOL_OPTIONS"`, `"SERVER_PORT"`),
		"environment value":           edit(`-XX:MaxRAMPercentage=60`, `\u0000`),
		"port variable name":          edit(`["SERVER_PORT"]`, `["SERVER-PORT"]`),
		"port variable is HOST":       edit(`["SERVER_PORT"]`, `["HOST"]`),
		"port variable twice":         edit(`["SERVER_PORT"]`, `["SERVER_PORT", "SERVER_PORT"]`),
		"negative pids":               edit(`384`, `-1`),
		"too few pids":                edit(`384`, `4`),
		"too many pids":               edit(`384`, `1000000`),
		"architecture":                edit(`"arm64"`, `"sparc"`),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseProfiles([]byte(content))
			requireCode(t, err, "INVALID_RUNNER_CONFIG")
			r, _ := newFakeDocker(t)
			options := r.opts
			options.ProfilesFile = writeRegistry(t, content)
			if _, err := NewDockerRunner(options); err == nil {
				t.Fatal("runner started with an invalid registry")
			}
		})
	}
}

func TestProfileRegistryMissingFileFallsBackToFlagsAndOthersFail(t *testing.T) {
	r, f := newFakeDocker(t)
	enableFakeNode(r, f)
	options := r.opts
	options.ProfilesFile = filepath.Join(t.TempDir(), "absent.json")
	missing, err := NewDockerRunner(options)
	if err != nil {
		t.Fatal(err)
	}
	defer missing.Close()
	profiles, err := missing.Profiles(context.Background())
	if err != nil || strings.Join(profiles, ",") != "python-web,node-web" {
		t.Fatal("an absent registry must behave as the flags do", profiles, err)
	}
	options.ProfilesFile = t.TempDir() // what Docker makes of a missing bind source
	if _, err := NewDockerRunner(options); err == nil {
		t.Fatal("a directory was accepted as the registry")
	}
}

func javaLabels() map[string]string {
	return map[string]string{"io.pogo.web.profile": "java-web", "io.pogo.web.version": "17", "io.pogo.web.python": "/usr/bin/python3", "io.pogo.web.java": "/opt/java/openjdk/bin/java"}
}

func TestCapabilitiesReportEveryProfileWithTheReasonItIsUnusable(t *testing.T) {
	entry := func(profile, version, image, commands string, extra ...string) string {
		text := `{"profile":"` + profile + `","version":"` + version + `","supervisor_python":"/usr/bin/python3","run_commands":[` + commands + `]`
		if image != "" {
			text += `,"run_image":"` + image + `"`
		}
		return text + strings.Join(extra, "") + `}`
	}
	image := func(digit string) string { return "sha256:" + strings.Repeat(digit, 64) }
	r, f := newFakeDocker(t)
	r = useRegistry(t, r,
		registryExample,
		entry("java-web", "21", image("2"), `"java"`),
		entry("java-web", "8", image("3"), `"java"`),
		entry("java-web", "11", image("4"), `"java"`),
		entry("java-web", "25", "", `"java"`),
		entry("go-web", "1.26", image("5"), `"{{ARTIFACT}}"`),
		entry("python-web", "3.11", image("5"), `"python3","python"`),
		entry("node-web", "24", image("6"), `"node"`),
		entry("node-web", "22", image("7"), `"node"`),
		entry("php-web", "8.4", image("8"), `"php"`, `,"arch":"amd64"`),
	)
	f.mu.Lock()
	f.imageArch = map[string]string{registryJavaImage: "arm64", image("8"): "arm64"}
	f.missingImages = map[string]bool{image("2"): true}
	java := javaLabels()
	wrongVersion := javaLabels()
	wrongPython := javaLabels()
	delete(wrongPython, "io.pogo.web.version")
	wrongPython["io.pogo.web.python"] = "/opt/venv/bin/python3"
	f.imageLabels = map[string]map[string]string{
		registryJavaImage: java,
		image("3"):        wrongVersion,
		image("4"):        wrongPython,
		image("5"):        {"io.pogo.web.profile": "python-web", "io.pogo.web.python": "/usr/bin/python3"},
		image("6"):        {"io.pogo.web.profile": "node-web", "io.pogo.web.python": "/usr/bin/python3", "io.pogo.web.node": "/usr/local/bin/node"},
		image("7"):        {"io.pogo.web.profile": "node-web", "io.pogo.web.python": "/usr/bin/python3"},
		image("8"):        {"io.pogo.web.profile": "php-web", "io.pogo.web.python": "/usr/bin/python3", "io.pogo.web.php": "/usr/bin/php"},
	}
	f.mu.Unlock()
	capabilities, err := r.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{ // title -> a part of the reason; "" means usable
		"java-web 17":     "",
		"java-web 21":     "not present",
		"java-web 8":      "io.pogo.web.version",
		"java-web 11":     "io.pogo.web.python",
		"java-web 25":     "no run image",
		"go-web 1.26":     "",
		"python-web 3.11": "",
		"node-web 24":     "",
		"node-web 22":     "io.pogo.web.node",
		"php-web 8.4":     "arm64",
	}
	if len(capabilities.Profiles) != len(want) {
		t.Fatalf("%d entries reported, want %d", len(capabilities.Profiles), len(want))
	}
	for _, p := range capabilities.Profiles {
		reason, ok := want[p.Profile+" "+p.Version]
		if !ok || p.Run != (reason == "") || (reason == "") != (p.Reason == "") || !strings.Contains(p.Reason, reason) {
			t.Errorf("%s %s: run=%t reason=%q, want reason containing %q", p.Profile, p.Version, p.Run, p.Reason, reason)
		}
		if p.Build != (p.Profile+p.Version == "java-web17") { // the only one with a build image
			t.Errorf("%s %s: build=%t", p.Profile, p.Version, p.Build)
		}
	}
	first := capabilities.Profiles[0]
	if first.DefaultPids != 384 || first.PortEnv[0] != "SERVER_PORT" || first.DefaultStart[0] != "java" || first.RunCommands[0] != "java" || first.BuildCommands[0] != "mvn" || len(first.DefaultBuild) != 1 || len(first.DefaultTest) != 1 || first.Arch != "arm64" || first.DefaultEnv["JAVA_TOOL_OPTIONS"] == "" {
		t.Fatalf("registry fields missing from capabilities: %+v", first)
	}
	profiles, err := r.Profiles(context.Background())
	if err != nil || strings.Join(profiles, ",") != "java-web,go-web,python-web,node-web" {
		t.Fatal("profiles must come from the registry, by each profile's default version", profiles, err)
	}
	// The trusted helper image prepares every start; without it nothing runs.
	f.mu.Lock()
	f.missingImages[runnerTestImage] = true
	f.mu.Unlock()
	capabilities, err = r.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range capabilities.Profiles {
		if p.Run || p.Reason == "" {
			t.Fatalf("usable without the helper image: %+v", p)
		}
	}
}

func TestCapabilitiesOfAFlagConfiguredRunner(t *testing.T) {
	r, f := newFakeDocker(t)
	capabilities, err := r.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(capabilities.Profiles) != 1 || !capabilities.Profiles[0].Run || capabilities.Profiles[0].Profile != "python-web" {
		t.Fatalf("%+v", capabilities)
	}
	r.opts.NodeImage = runnerNodeTestImage // configured, but its labels are not the reviewed ones
	capabilities, err = r.Capabilities(context.Background())
	if err != nil || len(capabilities.Profiles) != 2 || capabilities.Profiles[1].Run || !strings.Contains(capabilities.Profiles[1].Reason, "io.pogo.web.profile") {
		t.Fatalf("%+v %v", capabilities, err)
	}
	enableFakeNode(r, f)
	capabilities, err = r.Capabilities(context.Background())
	if err != nil || !capabilities.Profiles[1].Run || capabilities.Profiles[1].Reason != "" {
		t.Fatalf("%+v %v", capabilities, err)
	}
	// Absent lists are [] on the wire, never null.
	body, _ := json.Marshal(Capabilities{Profiles: capabilities.Profiles, Features: capabilities.Features})
	if strings.Contains(string(body), `"profiles":null`) || strings.Contains(string(body), `"features":null`) {
		t.Fatalf("%s", body)
	}
}

func TestProfileLookupByVersion(t *testing.T) {
	r, _ := newFakeDocker(t)
	other := strings.NewReplacer(`"version": "17"`, `"version": "21"`, registryJavaImage, registryJava21).Replace(registryExample)
	r = useRegistry(t, r, registryExample, other)
	for _, tc := range []struct{ profile, version, want string }{
		{"java-web", "", "17"}, {"java-web", "17", "17"}, {"java-web", "21", "21"},
	} {
		e, err := r.findProfile(Spec{Profile: tc.profile, Version: tc.version})
		if err != nil || e.Version != tc.want {
			t.Fatalf("%+v: %+v %v", tc, e, err)
		}
	}
	_, err := r.findProfile(Spec{Profile: "java-web", Version: "8"})
	requireCode(t, err, "PROFILE_UNAVAILABLE")
	if !strings.Contains(err.Error(), "java-web 17") || !strings.Contains(err.Error(), "java-web 21") {
		t.Fatalf("the refusal must name what is available: %v", err)
	}
	_, err = r.findProfile(Spec{Profile: "python-web"})
	requireCode(t, err, "PROFILE_UNAVAILABLE")
}
