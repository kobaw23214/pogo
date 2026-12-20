package webunit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// Manifest is pogo-web.json: what a service is, how it is built, started and
// checked, and what it asks for. It names secrets and never holds the value of
// one.
type Manifest struct {
	Schema              int                      `json:"schema"`
	Name                string                   `json:"name,omitempty"`
	Profile             string                   `json:"profile"`
	Version             string                   `json:"version,omitempty"`
	Build               []webservice.BuildStep   `json:"build,omitempty"`
	Test                []webservice.BuildStep   `json:"test,omitempty"`
	Artifact            *webservice.ArtifactSpec `json:"artifact,omitempty"`
	Start               []string                 `json:"start"`
	Health              string                   `json:"health,omitempty"`
	StartTimeoutSeconds int                      `json:"start_timeout_seconds,omitempty"`
	Resources           *ManifestResources       `json:"resources,omitempty"`
	Env                 []ManifestEnv            `json:"env,omitempty"`
	Network             *ManifestNetwork         `json:"network,omitempty"`
}

// ManifestResources is what the service asks for. An administrator's ceiling
// decides what of it applies.
type ManifestResources struct {
	CPUs      float64 `json:"cpus,omitempty"`
	MemoryMiB int     `json:"memory_mib,omitempty"`
	Pids      int     `json:"pids,omitempty"`
}

// ManifestEnv is a variable: a plain one with its value, or a secret, whose
// value is filled in on the platform and is nowhere in a package.
type ManifestEnv struct {
	Name   string `json:"name"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret,omitempty"`
}

// ManifestNetwork lists addresses the service would like to reach. It is a
// request: nothing here opens a connection.
type ManifestNetwork struct {
	Egress []string `json:"egress,omitempty"`
}

const (
	manifestBytes  = 256 << 10
	manifestSchema = 1
	maxSteps       = 16
	maxIncludes    = 64
	maxArgv        = 64
	maxToken       = 8192
	maxEnv         = 64
	maxEnvValue    = 8192
	maxEnvBytes    = 64 << 10
	maxSecrets     = 32
	maxEgress      = 64
)

var (
	profileName   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	versionName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
	toolchainName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	envName       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// readManifest parses a manifest and says everything that is wrong with it.
// Warnings are fields it does not know and settings that have no effect.
func readManifest(data []byte) (m Manifest, problems, warnings []Problem) {
	refuse := func(message string) {
		problems = append(problems, Problem{Code: "MANIFEST_INVALID", File: ManifestFile, Message: message})
	}
	if len(data) > manifestBytes {
		refuse("the manifest is larger than " + size(manifestBytes))
		return
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		refuse("the manifest is not UTF-8 text")
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&m); err != nil {
		refuse(jsonProblem(data, err))
		return Manifest{}, problems, warnings
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		refuse("there is something after the end of the manifest")
		return Manifest{}, problems, warnings
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) == nil {
		for _, name := range unknownFields(fields) {
			warnings = append(warnings, Problem{Code: "MANIFEST_FIELD_UNKNOWN", File: ManifestFile, Message: "the field " + strconv.Quote(name) + " is not known and has no effect"})
		}
	}
	m.check(refuse)
	for _, v := range m.Env {
		if v.Secret && v.Value != "" {
			problems = append(problems, Problem{Code: "MANIFEST_SECRET_VALUE", File: ManifestFile, Message: "env " + clip(v.Name, 64) + " is a secret, so its value must not be in the manifest: fill it in under settings after the import"})
		}
		if reservedEnv(v.Name) {
			warnings = append(warnings, Problem{Code: "ENV_RESERVED", File: ManifestFile, Message: "env " + clip(v.Name, 64) + " is set by the platform; the manifest's is ignored"})
		}
	}
	if m.Network != nil && len(m.Network.Egress) > 0 {
		warnings = append(warnings, Problem{Code: "EGRESS_REQUESTED", File: ManifestFile, Message: "network.egress is a request only: a service reaches nothing outside until an administrator allows it"})
	}
	return m, problems, warnings
}

var manifestFields = []string{"schema", "name", "profile", "version", "build", "test", "artifact", "start", "health", "start_timeout_seconds", "resources", "env", "network"}

func unknownFields(fields map[string]json.RawMessage) []string {
	var unknown []string
	for name := range fields {
		if !slices.Contains(manifestFields, name) && !slices.ContainsFunc(manifestFields, func(known string) bool { return strings.EqualFold(known, name) }) {
			unknown = append(unknown, clip(name, 64))
		}
	}
	sort.Strings(unknown)
	return unknown
}

// jsonProblem says what is wrong with a JSON file, and where.
func jsonProblem(data []byte, err error) string {
	line := func(offset int64) string {
		offset = min(max(offset, 0), int64(len(data)))
		return "line " + strconv.Itoa(1+bytes.Count(data[:offset], []byte("\n")))
	}
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		return "the manifest is not valid JSON (" + line(syntax.Offset) + ")"
	case errors.As(err, &kind):
		field := kind.Field
		if field == "" {
			field = "the manifest"
		}
		return clip(field, 120) + " has the wrong type (" + line(kind.Offset) + ")"
	}
	return "the manifest is not valid JSON"
}

// check says what is wrong with a manifest's values. What the platform offers
// is not its concern: a service of a kind this platform cannot run is stored
// like any other.
func (m *Manifest) check(refuse func(string)) {
	if m.Schema != manifestSchema {
		refuse("schema must be 1")
	}
	if m.Name != "" {
		if _, err := cleanName(m.Name); err != nil {
			refuse("name must be 1–80 characters on one line")
		}
	}
	if !profileName.MatchString(m.Profile) {
		refuse("profile must name a kind of service, such as java-web, go-web, python-web or node-web")
	}
	if m.Version != "" && !versionName.MatchString(m.Version) {
		refuse("version must be a runtime version, such as \"17\" or \"1.26\"")
	}
	if len(m.Start) == 0 {
		refuse("start is missing: the command that starts the service, as a list")
	}
	artifact := m.Artifact != nil && m.Artifact.Entry != ""
	checkArgv("start", m.Start, true, artifact, refuse)
	checkSteps("build", m.Build, refuse)
	checkSteps("test", m.Test, refuse)
	if len(m.Build) > 0 && m.Artifact == nil {
		refuse("build needs artifact: say in artifact.include which files of the build to keep")
	}
	if m.Artifact != nil {
		if n := len(m.Artifact.Include); n == 0 || n > maxIncludes {
			refuse("artifact.include needs 1 to " + strconv.Itoa(maxIncludes) + " patterns")
		}
		for _, pattern := range m.Artifact.Include {
			if !insideProject(pattern) {
				refuse("artifact.include: " + strconv.Quote(clip(pattern, 120)) + " must be a path or a pattern inside the project")
			}
		}
		if m.Artifact.Entry != "" && !insideProject(m.Artifact.Entry) {
			refuse("artifact.entry must be a path or a pattern inside the project")
		}
	}
	if m.Health != "" && !localPath(m.Health) {
		refuse("health must be a path of the service itself, such as /health")
	}
	if m.StartTimeoutSeconds < 0 || m.StartTimeoutSeconds > 3600 {
		refuse("start_timeout_seconds must be between 1 and 3600")
	}
	if r := m.Resources; r != nil && (r.CPUs < 0 || math.IsNaN(r.CPUs) || math.IsInf(r.CPUs, 0) || r.MemoryMiB < 0 || r.Pids < 0) {
		refuse("resources must not be negative")
	}
	m.checkEnv(refuse)
	if m.Network != nil {
		if len(m.Network.Egress) > maxEgress {
			refuse("network.egress has more than " + strconv.Itoa(maxEgress) + " addresses")
		}
		for _, address := range m.Network.Egress {
			if address == "" || len(address) > 300 || strings.ContainsAny(address, " \t\r\n\x00") {
				refuse("network.egress holds something that is not host:port")
				break
			}
		}
	}
}

func (m *Manifest) checkEnv(refuse func(string)) {
	plain, secrets, total := 0, 0, 0
	seen := map[string]bool{}
	for i, v := range m.Env {
		if !envName.MatchString(v.Name) {
			refuse("env " + strconv.Itoa(i+1) + ": the name must be letters, digits and underscores, not starting with a digit")
			continue
		}
		if seen[v.Name] {
			refuse("env " + v.Name + " is listed twice")
		}
		seen[v.Name] = true
		if v.Secret {
			secrets++
			continue
		}
		plain++
		total += len(v.Name) + len(v.Value)
		if len(v.Value) > maxEnvValue || strings.ContainsRune(v.Value, 0) {
			refuse("env " + v.Name + ": the value must be text of at most " + strconv.Itoa(maxEnvValue) + " bytes")
		}
	}
	if plain > maxEnv || total > maxEnvBytes {
		refuse("env has more than " + strconv.Itoa(maxEnv) + " variables or " + size(maxEnvBytes))
	}
	if secrets > maxSecrets {
		refuse("env names more than " + strconv.Itoa(maxSecrets) + " secrets")
	}
}

func checkSteps(kind string, steps []webservice.BuildStep, refuse func(string)) {
	if len(steps) > maxSteps {
		refuse(kind + " has more than " + strconv.Itoa(maxSteps) + " steps")
		return
	}
	for i, step := range steps {
		where := kind + " step " + strconv.Itoa(i+1)
		if !toolchainName.MatchString(step.Toolchain) {
			refuse(where + ": toolchain must be one of the platform's, such as java, go, node or python")
		}
		if step.Workdir != "" && !insideProject(step.Workdir) {
			refuse(where + ": workdir must be a directory inside the project")
		}
		if len(step.Argv) == 0 {
			refuse(where + ": argv is missing: a command and its arguments, as a list")
		}
		checkArgv(where, step.Argv, false, false, refuse)
		if step.Report != "" && (kind != "test" || !insideProject(step.Report)) {
			refuse(where + ": report is a path or a pattern inside the project, and only test steps have one")
		}
	}
}

func checkArgv(where string, argv []string, templates, artifact bool, refuse func(string)) {
	if len(argv) > maxArgv {
		refuse(where + " has more than " + strconv.Itoa(maxArgv) + " arguments")
		return
	}
	for _, arg := range argv {
		if arg == "" || len(arg) > maxToken || strings.ContainsRune(arg, 0) {
			refuse(where + ": an argument is empty, too long or not text")
			return
		}
		if !strings.Contains(arg, "{{") && !strings.Contains(arg, "}}") {
			continue
		}
		used, valid := templateNames(arg)
		switch {
		case !templates:
			refuse(where + ": templates are only filled in in start")
		case !valid:
			refuse(where + ": only the templates {{HOST}}, {{PORT}}, {{DATA_DIR}} and {{ARTIFACT}} can be used")
		case slices.Contains(used, "ARTIFACT") && !artifact:
			refuse(where + ": {{ARTIFACT}} stands for artifact.entry, and there is none")
		default:
			continue
		}
		return
	}
}

// templateNames lists the templates of an argument; each must be one of the
// four, closed, and not inside another.
func templateNames(arg string) (names []string, valid bool) {
	for {
		open, shut := strings.Index(arg, "{{"), strings.Index(arg, "}}")
		if open < 0 {
			return names, shut < 0
		}
		if shut < open {
			return names, false
		}
		name := arg[open+2 : shut]
		if !slices.Contains([]string{"HOST", "PORT", "DATA_DIR", "ARTIFACT"}, name) {
			return names, false
		}
		names = append(names, name)
		arg = arg[shut+2:]
	}
}

func insideProject(pattern string) bool {
	if pattern == "" || len(pattern) > 512 || strings.ContainsAny(pattern, "\\\x00") || strings.HasPrefix(pattern, "/") {
		return false
	}
	return !slices.Contains(strings.Split(pattern, "/"), "..")
}

func localPath(p string) bool {
	u, err := url.ParseRequestURI(p)
	return err == nil && !u.IsAbs() && u.Host == "" && strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && len(p) <= 1024
}

// reservedEnv reports a variable the platform sets itself. The list is the
// manager's (webservice.reservedEnvironmentName), without the names a profile
// passes its port in: a manifest that sets one of these works all the same,
// with the platform's value.
func reservedEnv(name string) bool {
	return strings.HasPrefix(name, "POGO_") || strings.HasPrefix(name, "LD_") || slices.Contains([]string{"HOST", "PORT", "HOME", "PATH", "PYTHONUNBUFFERED"}, name)
}

// secretNames lists the secrets a manifest names.
func (m Manifest) secretNames() []string {
	names := []string{}
	for _, v := range m.Env {
		if v.Secret && !reservedEnv(v.Name) {
			names = append(names, v.Name)
		}
	}
	return names
}

// requested is what a manifest asks for, as a service's own settings.
func (m Manifest) requested() webservice.ServiceConfig {
	config := webservice.ServiceConfig{}
	if m.Resources != nil {
		config.CPUs, config.MemoryMiB, config.PidsLimit = m.Resources.CPUs, m.Resources.MemoryMiB, m.Resources.Pids
	}
	return config
}

// render is the manifest as a file.
func (m Manifest) render() []byte {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(m)
	return out.Bytes()
}

// setField replaces one field of a manifest and leaves everything else of the
// file as it is: the order, the fields this build does not know, the values
// as they were written.
func setField(data []byte, name string, value any) ([]byte, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("the manifest is not a JSON object")
	}
	encode := func(v any) (json.RawMessage, error) {
		var out bytes.Buffer
		encoder := json.NewEncoder(&out)
		encoder.SetEscapeHTML(false)
		err := encoder.Encode(v)
		return bytes.TrimSpace(out.Bytes()), err
	}
	replacement, err := encode(value)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteByte('{')
	replaced, first := false, true
	put := func(key string, raw json.RawMessage) error {
		quoted, err := encode(key)
		if err != nil {
			return err
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		out.Write(quoted)
		out.WriteByte(':')
		out.Write(raw)
		return nil
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := token.(string)
		var raw json.RawMessage
		if err = decoder.Decode(&raw); err != nil {
			return nil, err
		}
		if key == name {
			raw, replaced = replacement, true
		}
		if err = put(key, raw); err != nil {
			return nil, err
		}
	}
	if !replaced {
		if err = put(name, replacement); err != nil {
			return nil, err
		}
	}
	out.WriteByte('}')
	var pretty bytes.Buffer
	if err = json.Indent(&pretty, out.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	pretty.WriteByte('\n')
	return pretty.Bytes(), nil
}

func clip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "") + "…"
}

// envExample is the .env.example of a manifest that brings none.
func (m Manifest) envExample() []byte {
	var out strings.Builder
	out.WriteString("# 环境变量的名字和示例。平台上在“配置”里填；在本机跑时把这个文件复制成 .env。\n")
	for _, v := range m.Env {
		switch {
		case v.Secret:
			fmt.Fprintf(&out, "# 密钥，值不在包里\n%s=\n", v.Name)
		case strings.ContainsAny(v.Value, "\r\n"):
			fmt.Fprintf(&out, "# %s 的值有好几行，见 %s\n", v.Name, ManifestFile)
		default:
			fmt.Fprintf(&out, "%s=%s\n", v.Name, v.Value)
		}
	}
	return []byte(out.String())
}

// readme is the README.md of a service that brings none.
func (m Manifest) readme(name string) []byte {
	var out strings.Builder
	title := m.Name
	if title == "" {
		title = name
	}
	kind := strings.TrimSpace(m.Profile + " " + m.Version)
	fmt.Fprintf(&out, "# %s\n\n用 Pogo 写的 Web 服务（%s）。清单是 `%s`，改完以后把整个文件夹打成 zip，就可以再导入 Pogo。\n", title, kind, ManifestFile)
	out.WriteString("\n## 在本机跑\n\n")
	if len(m.Build) > 0 {
		out.WriteString("先构建：\n\n```bash\n")
		for _, step := range m.Build {
			line := shellLine(step.Argv)
			if step.Workdir != "" && path.Clean(step.Workdir) != "." {
				line = "(cd " + shellWord(step.Workdir) + " && " + line + ")"
			}
			out.WriteString(line + "\n")
		}
		out.WriteString("```\n\n")
	}
	start := make([]string, 0, len(m.Start))
	for _, arg := range m.Start {
		entry := ""
		if m.Artifact != nil {
			entry = m.Artifact.Entry
		}
		if arg == "{{ARTIFACT}}" && len(start) == 0 && entry != "" && !strings.Contains(entry, "/") {
			entry = "./" + entry
		}
		start = append(start, strings.NewReplacer("{{HOST}}", "127.0.0.1", "{{PORT}}", "8080", "{{DATA_DIR}}", "./data", "{{ARTIFACT}}", entry).Replace(arg))
	}
	out.WriteString("启动，服务监听环境变量 `HOST`、`PORT` 给的地址，数据写在 `POGO_DATA_DIR`：\n\n```bash\n")
	out.WriteString("HOST=127.0.0.1 PORT=8080 POGO_DATA_DIR=./data " + shellLine(start) + "\n```\n")
	if m.Health != "" {
		fmt.Fprintf(&out, "\n健康检查：`http://127.0.0.1:8080%s`。\n", m.Health)
	}
	if len(m.Env) > 0 {
		fmt.Fprintf(&out, "\n环境变量的名字和示例在 `%s`。密钥的值不在包里。\n", EnvExampleFile)
	}
	return []byte(out.String())
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./{}*-]+$`)

func shellWord(word string) string {
	if plainWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

func shellLine(argv []string) string {
	words := make([]string, len(argv))
	for i, arg := range argv {
		words[i] = shellWord(arg)
	}
	return strings.Join(words, " ")
}
