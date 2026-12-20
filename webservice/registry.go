package webservice

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// The profile registry says which kinds of service this runner can run
// (docs/design/web-services.md §3.1). It is administrator configuration: a JSON
// file given with -profiles-file, either an array of entries or an object whose
// "profiles" is that array. Without a file, the image flags describe the two
// profiles there were before the registry, with nothing new about them.
//
// An entry is one profile and major version. Its images must be pinned by
// digest. An entry whose images are missing or do not carry the labels below is
// listed as unavailable, with the reason; everything else that is wrong with
// the file stops the runner at startup.
//
// Labels an entry's run image must carry:
//
//	io.pogo.web.profile    the entry's profile. An entry that starts only its
//	                       build result needs nothing of the image but the
//	                       supervisor's Python, so python-web serves as well.
//	io.pogo.web.python     supervisor_python: the interpreter of the trusted
//	                       supervisor, and of "python" and "python3" commands
//	io.pogo.web.<command>  for every other plain command name in run_commands
//	                       (java, node), its absolute path inside the image
//	io.pogo.web.version    optional; if present it must be the entry's version
type profileEntry struct {
	Profile          string            `json:"profile"`
	Version          string            `json:"version"`
	BuildImage       string            `json:"build_image"`
	RunImage         string            `json:"run_image"`
	SupervisorPython string            `json:"supervisor_python"`
	RunCommands      []string          `json:"run_commands"`
	BuildCommands    []string          `json:"build_commands"`
	DefaultBuild     [][]string        `json:"default_build"`
	DefaultTest      [][]string        `json:"default_test"`
	DefaultStart     []string          `json:"default_start"`
	DefaultEnv       map[string]string `json:"default_env"`
	PortEnv          []string          `json:"port_env"`
	DefaultPids      int               `json:"default_pids"`
	Arch             string            `json:"arch"`

	// Only entries made from flags. Before the registry the runner checked no
	// label of the Python image, and compared Node's with the -node flag.
	unlabelled bool
	paths      map[string]string
}

const (
	profilePython = "python-web"
	profileNode   = "node-web"
	// What the images the flags have always named contain.
	flagPythonVersion = "3.11"
	flagNodeVersion   = "24"

	artifactToken = "{{ARTIFACT}}"

	imageLabelPrefix = "io.pogo.web."

	defaultPids = 128
	minPids     = 16 // the supervisor, a renewal and a storage check, and some room
	maxPids     = 32768

	maxRegistryBytes = 1 << 20
)

var (
	profileName    = regexp.MustCompile(`^[a-z][a-z0-9]{0,30}-web$`)
	profileVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,31}$`)
	commandName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	envName        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// snapshotChecks are a profile's own rules for the files of a source that is
// started as it is.
var snapshotChecks = map[string]func(name string, size int64, content io.Reader) error{profileNode: checkNodeFile}

// platformEnv are the variables that tell a service where it runs. Neither the
// registry nor a service may change them; a wrong PORT only fails later, as a
// health check that never passes.
var platformEnv = map[string]bool{"HOST": true, "PORT": true, "POGO_DATA_DIR": true}

// flagProfiles are the entries that a runner without a registry file has.
func flagProfiles(o DockerRunnerOptions) []profileEntry {
	entries := []profileEntry{{
		Profile: profilePython, Version: flagPythonVersion, RunImage: o.Image, SupervisorPython: o.PythonPath,
		RunCommands: []string{"python3", "python"}, DefaultStart: []string{"python3", "app.py"}, unlabelled: true,
	}}
	if o.NodeImage != "" {
		entries = append(entries, profileEntry{
			Profile: profileNode, Version: flagNodeVersion, RunImage: o.NodeImage, SupervisorPython: o.NodePythonPath,
			RunCommands: []string{"node"}, DefaultStart: []string{"node", "app.js"}, paths: map[string]string{"node": o.NodePath},
		})
	}
	return entries
}

// loadProfiles reads the registry file. A file that does not exist is the same
// as none: the result is nil and the flags apply.
func loadProfiles(file string) ([]profileEntry, error) {
	if file == "" {
		return nil, nil
	}
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		log.Printf("web profiles: %s does not exist; the profiles come from the image flags", file)
		return nil, nil
	}
	if err != nil {
		return nil, Fail("INVALID_RUNNER_CONFIG", "profiles file cannot be opened")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxRegistryBytes+1))
	if err != nil || len(data) > maxRegistryBytes {
		return nil, Fail("INVALID_RUNNER_CONFIG", "profiles file cannot be read or is larger than 1 MiB")
	}
	return parseProfiles(data)
}

func parseProfiles(data []byte) ([]profileEntry, error) {
	invalid := func(format string, args ...any) error {
		return Fail("INVALID_RUNNER_CONFIG", "profiles file: "+fmt.Sprintf(format, args...))
	}
	var entries []profileEntry
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var err error
	if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 && trimmed[0] == '{' {
		var document struct {
			Profiles []profileEntry `json:"profiles"`
		}
		err = decoder.Decode(&document)
		entries = document.Profiles
	} else {
		err = decoder.Decode(&entries)
	}
	if err != nil {
		return nil, invalid("%v", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, invalid("unexpected data after the profiles")
	}
	if len(entries) == 0 {
		return nil, invalid("no profiles are listed")
	}
	seen := map[string]bool{}
	for i, e := range entries {
		if !profileName.MatchString(e.Profile) {
			return nil, invalid("entry %d: profile must be a name like java-web", i+1)
		}
		if err := e.validate(); err != nil {
			return nil, invalid("%s: %v", e.title(), err)
		}
		if seen[e.title()] {
			return nil, invalid("%s is listed twice", e.title())
		}
		seen[e.title()] = true
	}
	return entries, nil
}

func (e profileEntry) title() string { return strings.TrimSpace(e.Profile + " " + e.Version) }

func (e profileEntry) validate() error {
	if !profileVersion.MatchString(e.Version) {
		return errors.New("a version such as \"17\" is required")
	}
	for name, image := range map[string]string{"build_image": e.BuildImage, "run_image": e.RunImage} {
		if image != "" && !pinnedImage.MatchString(image) {
			return fmt.Errorf("%s must be an image ID or a reference pinned by digest", name)
		}
	}
	if !path.IsAbs(e.SupervisorPython) || path.Clean(e.SupervisorPython) != e.SupervisorPython {
		return errors.New("supervisor_python must be an absolute path inside the run image")
	}
	if len(e.RunCommands) == 0 || len(e.RunCommands) > 32 {
		return errors.New("run_commands must list what a service may start")
	}
	for _, name := range e.RunCommands {
		if !validCommand(name) {
			return fmt.Errorf("run_commands: %q is not a command name, a path or %s", name, artifactToken)
		}
	}
	for field, argvs := range map[string][][]string{"default_build": e.DefaultBuild, "default_test": e.DefaultTest, "default_start": {e.DefaultStart}} {
		for _, argv := range argvs {
			if len(argv) == 0 && field == "default_start" {
				continue // not every profile has one
			}
			if len(argv) == 0 || len(argv) > 128 || argv[0] == "" {
				return fmt.Errorf("%s: every command needs at least its program", field)
			}
			for _, arg := range argv {
				if len(arg) > 16384 || strings.ContainsRune(arg, 0) || !utf8.ValidString(arg) {
					return fmt.Errorf("%s: invalid argument", field)
				}
			}
		}
	}
	if len(e.DefaultStart) > 0 && !slices.Contains(e.RunCommands, e.DefaultStart[0]) {
		return fmt.Errorf("default_start: %q is not one of run_commands", e.DefaultStart[0])
	}
	ports := map[string]bool{}
	for _, name := range e.PortEnv {
		if !envName.MatchString(name) || platformEnv[name] || ports[name] {
			return fmt.Errorf("port_env: %q is not a variable the runner may add", name)
		}
		ports[name] = true
	}
	for name, value := range e.DefaultEnv {
		if err := validEnv(name, value); err != nil {
			return fmt.Errorf("default_env: %v", err)
		}
		if ports[name] {
			return fmt.Errorf("default_env: %s is in port_env", name)
		}
	}
	if e.DefaultPids != 0 && (e.DefaultPids < minPids || e.DefaultPids > maxPids) {
		return fmt.Errorf("default_pids must be between %d and %d", minPids, maxPids)
	}
	if e.Arch != "" && e.Arch != "amd64" && e.Arch != "arm64" {
		return errors.New("arch must be amd64 or arm64")
	}
	return nil
}

// validCommand: a plain name ("java"), a path inside the image or the project
// ("/opt/app/run", "./app"), or the build result.
func validCommand(name string) bool {
	if name == artifactToken || commandName.MatchString(name) {
		return true
	}
	if !strings.Contains(name, "/") || strings.ContainsAny(name, "\x00{}") || len(name) > 1024 {
		return false
	}
	local := strings.TrimPrefix(name, "./")
	return path.Clean(local) == local && local != "." && local != ".." && !strings.HasPrefix(local, "../")
}

func validEnv(name, value string) error {
	if !envName.MatchString(name) {
		return fmt.Errorf("%q is not a variable name", name)
	}
	if platformEnv[name] {
		return fmt.Errorf("%s is set by the platform", name)
	}
	if len(value) > 64<<10 || strings.ContainsRune(value, 0) || !utf8.ValidString(value) {
		return fmt.Errorf("the value of %s is too long or not text", name)
	}
	return nil
}

// dockerImage is what the runner reads from an image.
type dockerImage struct {
	ID           string `json:"Id"`
	Architecture string
	Config       struct{ Labels map[string]string }
}

// commands checks a run image against its entry and returns what argv[0] may
// be: each permitted command, and the absolute path of each interpreter, to the
// program that is executed. The reason is empty when the image is usable.
func (e profileEntry) commands(image dockerImage) (map[string]string, string) {
	labels := image.Config.Labels
	wrong := func(label, want string) string {
		return fmt.Sprintf("run image label %s%s is %q, expected %q", imageLabelPrefix, label, labels[imageLabelPrefix+label], want)
	}
	if !e.unlabelled {
		if e.Arch != "" && image.Architecture != "" && image.Architecture != e.Arch {
			return nil, fmt.Sprintf("run image is built for %s, not %s", image.Architecture, e.Arch)
		}
		declared := labels[imageLabelPrefix+"profile"]
		if declared != e.Profile && !(declared == profilePython && e.runsOnlyArtifacts()) {
			return nil, wrong("profile", e.Profile)
		}
		if labels[imageLabelPrefix+"python"] != e.SupervisorPython {
			return nil, wrong("python", e.SupervisorPython)
		}
		// Absent on images built before versions were declared.
		if version := labels[imageLabelPrefix+"version"]; version != "" && version != e.Version {
			return nil, wrong("version", e.Version)
		}
	}
	programs := map[string]string{}
	for _, name := range e.RunCommands {
		program := name
		switch {
		case name == artifactToken:
			continue // stands for a path of the build result, see startArgv
		case strings.Contains(name, "/"):
		case name == "python" || name == "python3":
			program = e.SupervisorPython
		default:
			program = labels[imageLabelPrefix+name]
			if want := e.paths[name]; want != "" && program != want {
				return nil, wrong(name, want)
			}
			if !path.IsAbs(program) || path.Clean(program) != program {
				return nil, fmt.Sprintf("run image does not declare the absolute path of %s in label %s%s", name, imageLabelPrefix, name)
			}
		}
		programs[name], programs[program] = program, program
	}
	return programs, ""
}

// runsOnlyArtifacts: the entry starts build results or paths, no interpreter.
func (e profileEntry) runsOnlyArtifacts() bool {
	for _, name := range e.RunCommands {
		if name != artifactToken && !strings.Contains(name, "/") {
			return false
		}
	}
	return true
}

func (e profileEntry) info() ProfileInfo {
	return ProfileInfo{
		Profile: e.Profile, Version: e.Version, RunCommands: e.RunCommands, BuildCommands: e.BuildCommands,
		DefaultBuild: e.DefaultBuild, DefaultTest: e.DefaultTest, DefaultStart: e.DefaultStart, DefaultEnv: e.DefaultEnv,
		PortEnv: e.PortEnv, DefaultPids: e.DefaultPids, Arch: e.Arch,
	}
}

func (e profileEntry) unavailable(reason string) error {
	return Fail("PROFILE_UNAVAILABLE", e.title()+" is unavailable: "+reason)
}

// lookupProfile selects by profile and version. Without a version it is the
// first listed: the order of the registry is the administrator's preference,
// and it does not depend on which images happen to be present.
func lookupProfile(entries []profileEntry, spec Spec) (profileEntry, error) {
	var same, all []string
	for _, e := range entries {
		if e.Profile == spec.Profile {
			if spec.Version == "" || spec.Version == e.Version {
				return e, nil
			}
			same = append(same, e.title())
		}
		all = append(all, e.title())
	}
	if len(same) > 0 {
		all = same
	}
	slices.Sort(all)
	requested := strings.TrimSpace(spec.Profile + " " + spec.Version)
	return profileEntry{}, Fail("PROFILE_UNAVAILABLE", fmt.Sprintf("%s is not one of this runner's profiles: %s", requested, strings.Join(all, ", ")))
}
