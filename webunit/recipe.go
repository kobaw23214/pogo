package webunit

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/webservice"
)

// How a delivery package is built and run where there is nothing of this
// platform: with images anybody can fetch, as the platform itself runs it.

const (
	deliveryPort = 8080
	deliveryData = "/data"
	deliveryHome = "/app" // where the service is in its container

	// platformTemp is where the defaults of a kind send temporary files on the
	// platform, which makes it there and lets nothing in /tmp be executed.
	platformTemp = deliveryData + "/.tmp"
)

// A kind of service, and a toolchain, in images anybody can fetch.
type publicImages struct{ build, run string }

// publicOf are the images for a kind, in a version of it.
func publicOf(kind, version string) (publicImages, bool) {
	switch kind {
	case "go":
		return publicImages{"golang:" + version + "-bookworm", "debian:bookworm-slim"}, version != ""
	case "java":
		return publicImages{"maven:3.9-eclipse-temurin-" + version, "eclipse-temurin:" + version + "-jre"}, version != ""
	case "node":
		return publicImages{"node:" + version + "-bookworm-slim", "node:" + version + "-bookworm-slim"}, version != ""
	case "python":
		return publicImages{"python:" + version + "-slim-bookworm", "python:" + version + "-slim-bookworm"}, version != ""
	}
	return publicImages{}, false
}

// toolchainSettings are what the platform sets for a toolchain's steps, as far
// as they change what comes of them.
var toolchainSettings = map[string][]string{
	"go":     {"CGO_ENABLED=0", "GOFLAGS=-buildvcs=false", "GOTOOLCHAIN=local"},
	"python": {"PIP_BREAK_SYSTEM_PACKAGES=1", "PIP_DISABLE_PIP_VERSION_CHECK=1", "PYTHONDONTWRITEBYTECODE=1"},
	"node":   {"npm_config_update_notifier=false", "npm_config_fund=false"},
}

// recipe is what a Dockerfile and a README are made from.
type recipe struct {
	unit     Unit
	version  Version
	manifest Manifest
	about    about
	entry    string
	kind     string            // "go" of "go-web"
	images   publicImages      // of the kind
	known    bool              // whether there are any
	env      [][2]string       // what the service finds set
	ports    []string          // the names it gets its port in
	builders map[string]string // images of the toolchains, by name
}

func newRecipe(u Unit, v Version, entry string, a about, view webservice.CapabilityView) *recipe {
	r := &recipe{unit: u, version: v, manifest: v.Manifest, about: a, entry: entry, kind: strings.TrimSuffix(v.Manifest.Profile, "-web"), builders: map[string]string{}}
	r.images, r.known = publicOf(r.kind, a.Runtime)
	row, _ := view.Profile(v.Manifest.Profile, v.Manifest.Version)
	r.ports = row.PortEnv
	set := func(name, value string) { r.env = append(r.env, [2]string{name, value}) }
	set("HOST", "0.0.0.0")
	set("PORT", fmt.Sprint(deliveryPort))
	set("HOME", "/tmp")
	set("POGO_DATA_DIR", deliveryData)
	if r.kind == "python" {
		set("PYTHONUNBUFFERED", "1")
	}
	for _, name := range row.PortEnv {
		set(name, fmt.Sprint(deliveryPort))
	}
	for _, name := range sortedKeys(row.DefaultEnv) {
		set(name, strings.ReplaceAll(row.DefaultEnv[name], platformTemp, "/tmp"))
	}
	for _, e := range v.Manifest.Env {
		if !e.Secret && !reservedEnv(e.Name) && !slices.Contains(row.PortEnv, e.Name) {
			set(e.Name, e.Value)
		}
	}
	for _, t := range a.Build.Toolchains {
		if images, ok := publicOf(t.Name, t.Version); ok {
			r.builders[t.Name] = images.build
		}
	}
	return r
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// start is the command, with the places the platform fills in.
func (r *recipe) start() []string {
	entry := ""
	if r.entry != "" {
		entry = path.Join(deliveryHome, r.entry)
	}
	out := make([]string, 0, len(r.manifest.Start))
	for _, arg := range r.manifest.Start {
		out = append(out, strings.NewReplacer("{{HOST}}", "0.0.0.0", "{{PORT}}", fmt.Sprint(deliveryPort), "{{DATA_DIR}}", deliveryData, "{{ARTIFACT}}", entry).Replace(arg))
	}
	return out
}

func argvJSON(argv []string) string {
	data, _ := json.Marshal(argv)
	return string(data)
}

// envLine is a line of a Dockerfile that sets a variable.
func envLine(name, value string) string {
	return "ENV " + name + "=\"" + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`).Replace(value) + "\"\n"
}

func lines(value string) bool { return strings.ContainsAny(value, "\r\n") }

// dockerfile is the package's Dockerfile: from what was built, which is the
// last stage and so what is built without naming one, or from the source.
func (r *recipe) dockerfile() []byte {
	var out strings.Builder
	run := r.images.run
	if !r.known {
		run = "debian:bookworm-slim"
	}
	fmt.Fprintf(&out, "# %s，%s。不需要 Pogo。\n#\n#   用 artifacts/ 里现成的：docker build -t %s .\n", r.title(), r.about.Label, r.unit.Slot)
	if r.buildable() {
		fmt.Fprintf(&out, "#   从 source/ 重新构建：  docker build -t %s --target from-source .\n", r.unit.Slot)
	}
	if !r.known {
		fmt.Fprintf(&out, "#\n# 这种服务（%s）用什么公共镜像，打包的平台不知道：把下面的 FROM 换成带它的运行时的镜像。\n", strings.TrimSpace(r.manifest.Profile+" "+r.about.Runtime))
	}
	out.WriteString("\nFROM " + run + " AS runtime\nWORKDIR " + deliveryHome + "\n")
	for _, e := range r.env {
		if lines(e[1]) {
			fmt.Fprintf(&out, "# %s 的值有好几行，启动时用 -e 给，见 source/%s\n", e[0], ManifestFile)
			continue
		}
		out.WriteString(envLine(e[0], e[1]))
	}
	fmt.Fprintf(&out, "RUN mkdir -p %[1]s && chown 1000:1000 %[1]s %[2]s\nVOLUME [\"%[1]s\"]\nEXPOSE %[3]d\nUSER 1000:1000\nCMD %[4]s\n", deliveryData, deliveryHome, deliveryPort, argvJSON(r.start()))
	if r.buildable() {
		out.WriteString("\n" + r.stages())
		out.WriteString("\nFROM runtime AS from-source\nCOPY --chown=1000:1000 --from=collected /out/ ./\n")
	}
	out.WriteString("\nFROM runtime AS from-artifacts\nCOPY --chown=1000:1000 " + deliveryArtifacts + " ./\n")
	if r.kind == "go" && r.entry != "" {
		out.WriteString("RUN " + argvJSON([]string{"chmod", "0755", path.Join(deliveryHome, r.entry)}) + "\n")
	}
	return []byte(out.String())
}

// buildable reports whether there is an image for every step.
func (r *recipe) buildable() bool {
	for _, step := range r.manifest.Build {
		if r.builders[step.Toolchain] == "" {
			return false
		}
	}
	return r.known
}

// stages build the source, a stage for each toolchain in turn, and collect what
// of it is kept.
func (r *recipe) stages() string {
	var out strings.Builder
	stage, toolchain := 0, ""
	for _, step := range r.manifest.Build {
		if step.Toolchain != toolchain {
			from := "COPY " + deliverySource + " ./\n"
			if stage > 0 {
				from = fmt.Sprintf("COPY --from=build%d /src/ ./\n", stage)
				out.WriteString("\n")
			}
			stage, toolchain = stage+1, step.Toolchain
			fmt.Fprintf(&out, "FROM %s AS build%d\n", r.builders[toolchain], stage)
			for _, set := range toolchainSettings[toolchain] {
				name, value, _ := strings.Cut(set, "=")
				out.WriteString(envLine(name, value))
			}
			out.WriteString("WORKDIR /src\n" + from)
		}
		if dir := path.Clean(step.Workdir); step.Workdir != "" && dir != "." {
			fmt.Fprintf(&out, "WORKDIR %s\nRUN %s\nWORKDIR /src\n", path.Join("/src", dir), argvJSON(step.Argv))
		} else {
			out.WriteString("RUN " + argvJSON(step.Argv) + "\n")
		}
	}
	last := fmt.Sprintf("build%d", stage)
	if stage == 0 {
		// Nothing is built: the source as far as it is kept.
		fmt.Fprintf(&out, "FROM %s AS build0\nWORKDIR /src\nCOPY %s ./\n", r.images.run, deliverySource)
		last = "build0"
	}
	include := []string{"."}
	if r.manifest.Artifact != nil {
		include = r.manifest.Artifact.Include
	}
	fmt.Fprintf(&out, "\nFROM %s AS collected\nRUN %s\n", last, argvJSON([]string{"bash", "-c", "set -o pipefail; shopt -s globstar nullglob dotglob; mkdir -p /out; printf '%s\\0' " + globs(include) + " | tar --null --no-recursion -T - -cf - | tar -xf - -C /out"}))
	return out.String()
}

// globs writes patterns of a manifest for a shell that knows "**": each with all
// that is in what it matches, if that is a directory. What is not part of a
// pattern is quoted.
func globs(patterns []string) string {
	words := []string{}
	for _, pattern := range patterns {
		if pattern = path.Clean(pattern); pattern == "." {
			words = append(words, "**")
			continue
		}
		var word strings.Builder
		for _, c := range pattern {
			switch {
			case c == '*' || c == '?' || c == '[' || c == ']' || c == '/' || c == '-' || c == '.' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9':
				word.WriteRune(c)
			default:
				word.WriteString("'" + strings.ReplaceAll(string(c), "'", `'\''`) + "'")
			}
		}
		words = append(words, word.String())
		if !strings.HasSuffix(pattern, "**") {
			words = append(words, word.String()+"/**")
		}
	}
	return strings.Join(words, " ")
}

func (r *recipe) title() string {
	if r.unit.Name != "" {
		return strings.Join(strings.Fields(r.unit.Name), " ")
	}
	return r.unit.Slot
}

// readme is the package's README.md: what is in it and how it is run.
func (r *recipe) readme() []byte {
	var out strings.Builder
	slot := r.unit.Slot
	kind := strings.TrimSpace(r.manifest.Profile + " " + r.about.Runtime)
	fmt.Fprintf(&out, "# %s\n\n%s，%s。这个包不需要 Pogo 就能构建和运行。\n", r.title(), r.about.Label, kind)
	if r.version.Note != "" {
		fmt.Fprintf(&out, "\n这一版改了什么：%s\n", strings.Join(strings.Fields(r.version.Note), " "))
	}
	out.WriteString("\n## 包里有什么\n\n| 位置 | 内容 |\n| --- | --- |\n| `source/` | 源码，不含版本控制、装出来和编译出来的目录 |\n")
	arch := ""
	if r.about.Arch != "" {
		arch = "（linux/" + r.about.Arch + "）"
	}
	fmt.Fprintf(&out, "| `artifacts/` | 构建结果%s，跑起来要的都在里面 |\n| `MANIFEST.json` | 版本、工具链的版本和镜像摘要、构建命令、依赖清单 |\n| `Dockerfile` | 两种跑法都在里面 |\n| `SHA256SUMS` | 每个文件的校验值，`sha256sum -c SHA256SUMS` 核对 |\n", arch)
	out.WriteString("\n## 启动\n\n直接用 `artifacts/` 里现成的，不用下载依赖：\n\n```bash\n")
	fmt.Fprintf(&out, "docker build -t %s .\n```\n", slot)
	if r.buildable() && len(r.manifest.Build) > 0 {
		fmt.Fprintf(&out, "\n从源码重新构建（要能下载依赖；机器的架构和上面写的不一样时用这一种）：\n\n```bash\ndocker build -t %s --target from-source .\n```\n", slot)
	}
	secrets, plain := []string{}, []string{}
	for _, e := range r.manifest.Env {
		if e.Secret {
			secrets = append(secrets, e.Name)
		} else {
			plain = append(plain, e.Name)
		}
	}
	set := ""
	for _, name := range secrets {
		set += " -e " + name + "=…"
	}
	fmt.Fprintf(&out, "\n然后：\n\n```bash\ndocker run -d --name %[1]s -p %[2]d:%[2]d -v %[1]s-data:%[3]s%[4]s %[1]s\n```\n", slot, deliveryPort, deliveryData, set)
	out.WriteString("\n## 端口、健康检查、数据\n\n")
	fmt.Fprintf(&out, "- 端口：容器里是 %d，由环境变量 `PORT`%s 给；监听的地址由 `HOST` 给。\n", deliveryPort, also(r.ports))
	if r.manifest.Health != "" {
		fmt.Fprintf(&out, "- 健康检查：`http://127.0.0.1:%d%s` 返回 200 就是起来了。\n", deliveryPort, r.manifest.Health)
	}
	fmt.Fprintf(&out, "- 数据：写在 `%s`（环境变量 `POGO_DATA_DIR`）。换容器、换版本时留着这个卷。包里没有任何运行数据。\n", deliveryData)
	fmt.Fprintf(&out, "- 用户：1000:1000，数据目录要它能写。\n- 启动命令：`%s`，在 `%s` 下执行。\n", shellLine(r.start()), deliveryHome)
	out.WriteString("\n## 环境变量\n\n")
	if len(plain)+len(secrets) == 0 {
		out.WriteString("除了上面的，没有别的。\n")
	}
	for _, e := range r.manifest.Env {
		switch {
		case e.Secret:
			fmt.Fprintf(&out, "- `%s`：密钥，值不在包里，启动时用 `-e` 给。\n", e.Name)
		case lines(e.Value):
			fmt.Fprintf(&out, "- `%s`：默认值有好几行，见 `source/%s`，启动时用 `-e` 给。\n", e.Name, ManifestFile)
		default:
			fmt.Fprintf(&out, "- `%s`：默认 `%s`。\n", e.Name, e.Value)
		}
	}
	if len(r.manifest.Build) > 0 {
		out.WriteString("\n## 构建命令\n\n```bash\n")
		for _, step := range r.manifest.Build {
			line := shellLine(step.Argv)
			if dir := path.Clean(step.Workdir); step.Workdir != "" && dir != "." {
				line = "(cd " + shellWord(dir) + " && " + line + ")"
			}
			out.WriteString(line + "\n")
		}
		out.WriteString("```\n")
	}
	return []byte(out.String())
}

func also(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "、`" + strings.Join(names, "`、`") + "`"
}
