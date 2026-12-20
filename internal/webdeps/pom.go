package webdeps

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"io"
	"maps"
	"regexp"
	"strings"
)

// A fill follows a Maven project down as far as a build of it would go: its
// parents, the boms it imports, its dependencies and theirs, and its plugins.
// It takes what Maven would take, and may take a little more: where Maven would
// choose one of two versions, or leave something out, both are taken. What a
// project needs only under some profile, or by a property from outside, is not
// known here.

type pomXML struct {
	GroupID          string          `xml:"groupId"`
	ArtifactID       string          `xml:"artifactId"`
	Version          string          `xml:"version"`
	Packaging        string          `xml:"packaging"`
	Parent           *pomRef         `xml:"parent"`
	Properties       pomProperties   `xml:"properties"`
	Management       []pomDependency `xml:"dependencyManagement>dependencies>dependency"`
	Dependencies     []pomDependency `xml:"dependencies>dependency"`
	Plugins          []pomPlugin     `xml:"build>plugins>plugin"`
	PluginManagement []pomPlugin     `xml:"build>pluginManagement>plugins>plugin"`
	Modules          []string        `xml:"modules>module"`
	Relocation       *pomRef         `xml:"distributionManagement>relocation"`
}

type pomRef struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
}

type pomDependency struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Type       string `xml:"type"`
	Classifier string `xml:"classifier"`
	Scope      string `xml:"scope"`
	Optional   string `xml:"optional"`
}

type pomPlugin struct {
	GroupID      string          `xml:"groupId"`
	ArtifactID   string          `xml:"artifactId"`
	Version      string          `xml:"version"`
	Dependencies []pomDependency `xml:"dependencies>dependency"`
}

// pomProperties are the elements of <properties>, by name.
type pomProperties map[string]string

func (p *pomProperties) UnmarshalXML(d *xml.Decoder, _ xml.StartElement) error {
	*p = pomProperties{}
	for {
		token, err := d.Token()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			var value string
			if err := d.DecodeElement(&value, &token); err != nil {
				return err
			}
			(*p)[token.Name.Local] = strings.TrimSpace(value)
		case xml.EndElement:
			return nil
		}
	}
}

// A pomModel is a project as Maven sees it once its parents are known: what it
// inherits, with its properties put in.
type pomModel struct {
	raw                        pomXML
	group, artifact, version   string
	packaging                  string
	parent                     *pomModel
	props                      map[string]string
	managed                    map[string]pomDependency // by managementKey
	deps                       []pomDependency
	plugins                    []pomPlugin
	pluginVersions             map[string]string // by groupId:artifactId
	relocation                 *pomRef
	unresolvedParent, resolved bool
}

const maxPOM = 4 << 20

var errNotPOM = errors.New("this is not a Maven project")

func parsePOM(data []byte) (*pomModel, error) {
	if len(data) > maxPOM {
		return nil, errNotPOM
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	var raw pomXML
	if err := decoder.Decode(&raw); err != nil || raw.ArtifactID == "" {
		return nil, errNotPOM
	}
	m := &pomModel{raw: raw, artifact: strings.TrimSpace(raw.ArtifactID)}
	m.group = strings.TrimSpace(raw.GroupID)
	m.version = strings.TrimSpace(raw.Version)
	if raw.Parent != nil {
		m.group = cmp.Or(m.group, strings.TrimSpace(raw.Parent.GroupID))
		m.version = cmp.Or(m.version, strings.TrimSpace(raw.Parent.Version))
	}
	m.packaging = cmp.Or(strings.TrimSpace(raw.Packaging), "jar")
	return m, nil
}

func (m *pomModel) coordinates() string { return m.group + ":" + m.artifact + ":" + m.version }

// resolve fills in what a project inherits from its parent, which is resolved.
func (m *pomModel) resolve(parent *pomModel, imported func(pomDependency) *pomModel) {
	m.parent = parent
	m.props = map[string]string{}
	if parent != nil {
		maps.Copy(m.props, parent.props)
	}
	maps.Copy(m.props, m.raw.Properties)
	for _, name := range []string{"project.groupId", "pom.groupId", "groupId"} {
		m.props[name] = m.group
	}
	for _, name := range []string{"project.artifactId", "pom.artifactId", "artifactId"} {
		m.props[name] = m.artifact
	}
	for _, name := range []string{"project.version", "pom.version", "version"} {
		m.props[name] = m.version
	}
	if m.raw.Parent != nil {
		m.props["project.parent.groupId"] = strings.TrimSpace(m.raw.Parent.GroupID)
		m.props["project.parent.version"] = strings.TrimSpace(m.raw.Parent.Version)
	}
	m.group, m.version = m.interpolate(m.group), m.interpolate(m.version)

	m.managed = map[string]pomDependency{}
	m.pluginVersions = map[string]string{}
	if parent != nil {
		maps.Copy(m.managed, parent.managed)
		maps.Copy(m.pluginVersions, parent.pluginVersions)
	}
	var imports []pomDependency
	for _, d := range m.raw.Management {
		d = m.dependency(d)
		if d.Scope == "import" && d.Type == "pom" {
			imports = append(imports, d)
			continue
		}
		m.managed[managementKey(d)] = d
	}
	// What a project manages itself, or inherits, is not changed by a bom.
	for _, d := range imports {
		if bom := imported(d); bom != nil {
			for key, managed := range bom.managed {
				if _, there := m.managed[key]; !there {
					m.managed[key] = managed
				}
			}
		}
	}
	for _, p := range m.raw.PluginManagement {
		p = m.plugin(p)
		if p.Version != "" {
			m.pluginVersions[p.GroupID+":"+p.ArtifactID] = p.Version
		}
	}

	byKey := map[string]int{}
	if parent != nil {
		for _, d := range parent.deps {
			byKey[managementKey(d)] = len(m.deps)
			m.deps = append(m.deps, d)
		}
	}
	for _, d := range m.raw.Dependencies {
		d = m.dependency(d)
		if d.Version == "" {
			if managed, ok := m.managed[managementKey(d)]; ok {
				d.Version = managed.Version
				d.Scope = cmp.Or(d.Scope, managed.Scope)
			}
		}
		if i, there := byKey[managementKey(d)]; there {
			m.deps[i] = d
			continue
		}
		byKey[managementKey(d)] = len(m.deps)
		m.deps = append(m.deps, d)
	}

	plugins := map[string]int{}
	if parent != nil {
		for _, p := range parent.plugins {
			plugins[p.GroupID+":"+p.ArtifactID] = len(m.plugins)
			m.plugins = append(m.plugins, p)
		}
	}
	for _, p := range m.raw.Plugins {
		p = m.plugin(p)
		if p.Version == "" {
			p.Version = m.pluginVersions[p.GroupID+":"+p.ArtifactID]
		}
		if i, there := plugins[p.GroupID+":"+p.ArtifactID]; there {
			m.plugins[i] = p
			continue
		}
		plugins[p.GroupID+":"+p.ArtifactID] = len(m.plugins)
		m.plugins = append(m.plugins, p)
	}
	if m.raw.Relocation != nil {
		r := pomRef{GroupID: m.interpolate(m.raw.Relocation.GroupID), ArtifactID: m.interpolate(m.raw.Relocation.ArtifactID), Version: m.interpolate(m.raw.Relocation.Version)}
		r.GroupID, r.ArtifactID, r.Version = cmp.Or(r.GroupID, m.group), cmp.Or(r.ArtifactID, m.artifact), cmp.Or(r.Version, m.version)
		if r != (pomRef{m.group, m.artifact, m.version}) {
			m.relocation = &r
		}
	}
	m.resolved = true
}

func (m *pomModel) dependency(d pomDependency) pomDependency {
	d.GroupID, d.ArtifactID, d.Version = m.interpolate(d.GroupID), m.interpolate(d.ArtifactID), m.interpolate(d.Version)
	d.Type, d.Classifier = cmp.Or(m.interpolate(d.Type), "jar"), m.interpolate(d.Classifier)
	d.Scope, d.Optional = strings.TrimSpace(m.interpolate(d.Scope)), strings.TrimSpace(m.interpolate(d.Optional))
	return d
}

func (m *pomModel) plugin(p pomPlugin) pomPlugin {
	p.GroupID = cmp.Or(m.interpolate(p.GroupID), "org.apache.maven.plugins")
	p.ArtifactID, p.Version = m.interpolate(p.ArtifactID), m.interpolate(p.Version)
	deps := make([]pomDependency, 0, len(p.Dependencies))
	for _, d := range p.Dependencies {
		deps = append(deps, m.dependency(d))
	}
	p.Dependencies = deps
	return p
}

var property = regexp.MustCompile(`\$\{([^}]+)\}`)

// interpolate puts in the properties that are known; others stay as they are.
func (m *pomModel) interpolate(s string) string {
	s = strings.TrimSpace(s)
	for range 10 {
		if !strings.Contains(s, "${") {
			return s
		}
		next := property.ReplaceAllStringFunc(s, func(ref string) string {
			if value, ok := m.props[ref[2:len(ref)-1]]; ok {
				return value
			}
			return ref
		})
		if next == s {
			return s
		}
		s = next
	}
	return s
}

func managementKey(d pomDependency) string {
	return d.GroupID + ":" + d.ArtifactID + ":" + cmp.Or(d.Type, "jar") + ":" + d.Classifier
}

// mavenVersionUsable: a version that names one release, which a fill can get.
func mavenVersionUsable(version string) bool {
	return version != "" && !strings.Contains(version, "${") && !strings.ContainsAny(version, "[](),") && !strings.HasSuffix(version, "-SNAPSHOT") && mavenSegment.MatchString(version)
}

var mavenSegment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// mavenFiles are the paths of a dependency's pom and of its file, if it has one
// that is not its pom.
func mavenFiles(group, artifact, version, typ, classifier string) (pom, file string) {
	dir := strings.ReplaceAll(group, ".", "/") + "/" + artifact + "/" + version + "/"
	pom = dir + artifact + "-" + version + ".pom"
	ext := typ
	switch typ {
	case "", "jar", "ejb", "maven-plugin", "bundle":
		ext = "jar"
	case "pom":
		return pom, ""
	case "test-jar":
		ext, classifier = "jar", cmp.Or(classifier, "tests")
	case "ejb-client":
		ext, classifier = "jar", cmp.Or(classifier, "client")
	case "java-source":
		ext, classifier = "jar", cmp.Or(classifier, "sources")
	case "javadoc":
		ext, classifier = "jar", cmp.Or(classifier, "javadoc")
	}
	name := artifact + "-" + version
	if classifier != "" {
		name += "-" + classifier
	}
	return pom, dir + name + "." + ext
}

// mavenCoordinates are those of the pom at a path of the repository.
func mavenCoordinates(path string) (group, artifact, version string, ok bool) {
	names := strings.Split(path, "/")
	if len(names) < 4 || !strings.HasSuffix(names[len(names)-1], ".pom") {
		return "", "", "", false
	}
	artifact, version = names[len(names)-3], names[len(names)-2]
	if names[len(names)-1] != artifact+"-"+version+".pom" {
		return "", "", "", false
	}
	return strings.Join(names[:len(names)-3], "."), artifact, version, true
}

// The plugins of the default lifecycle up to package, as the build image's
// Maven (3.9.16) binds them, by packaging: what `mvn -B -DskipTests package`
// and `mvn -B test` use when a project names no other version.
var defaultPlugins = map[string][]pomRef{
	"jar": {{"org.apache.maven.plugins", "maven-resources-plugin", "3.4.0"}, {"org.apache.maven.plugins", "maven-compiler-plugin", "3.15.0"}, {"org.apache.maven.plugins", "maven-surefire-plugin", "3.5.4"}, {"org.apache.maven.plugins", "maven-jar-plugin", "3.5.0"}},
	"war": {{"org.apache.maven.plugins", "maven-resources-plugin", "3.4.0"}, {"org.apache.maven.plugins", "maven-compiler-plugin", "3.15.0"}, {"org.apache.maven.plugins", "maven-surefire-plugin", "3.5.4"}, {"org.apache.maven.plugins", "maven-war-plugin", "3.5.1"}},
}

// surefireProviders: surefire gets the provider of a project's tests when they
// run; which one is known by what the tests are written with.
func surefireProviders(deps []pomDependency) []string {
	var out []string
	has := func(match func(pomDependency) bool) bool {
		for _, d := range deps {
			if match(d) {
				return true
			}
		}
		return false
	}
	if has(func(d pomDependency) bool {
		return d.GroupID == "org.junit.jupiter" || d.GroupID == "org.junit.platform" || d.GroupID == "org.junit"
	}) ||
		has(func(d pomDependency) bool {
			return d.GroupID == "org.springframework.boot" && d.ArtifactID == "spring-boot-starter-test"
		}) {
		out = append(out, "surefire-junit-platform")
	}
	if has(func(d pomDependency) bool { return d.GroupID == "junit" && d.ArtifactID == "junit" }) {
		out = append(out, "surefire-junit4")
	}
	if has(func(d pomDependency) bool { return d.GroupID == "org.testng" }) {
		out = append(out, "surefire-testng")
	}
	return out
}
