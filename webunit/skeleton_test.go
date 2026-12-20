package webunit

import (
	"encoding/xml"
	"testing"
)

// Maven warns of each plugin of a project that has no version, in every build:
// "'build.plugins.plugin.version' for org.apache.maven.plugins:maven-jar-plugin
// is missing", and that builds may not be stable. The skeleton names the
// version that the build image's Maven (3.9.16) takes for a jar.
func TestJavaSkeletonNamesTheVersionsOfItsPlugins(t *testing.T) {
	m, files, ok := skeleton(profileJava, "21", "notes")
	if !ok || m.Build[0].Argv[1] != "-B" {
		t.Fatalf("%+v", m)
	}
	var pom struct {
		ArtifactID string `xml:"artifactId"`
		Release    string `xml:"properties>maven.compiler.release"`
		Plugins    []struct {
			GroupID    string `xml:"groupId"`
			ArtifactID string `xml:"artifactId"`
			Version    string `xml:"version"`
		} `xml:"build>plugins>plugin"`
	}
	if err := xml.Unmarshal([]byte(files["pom.xml"]), &pom); err != nil {
		t.Fatal(err)
	}
	if pom.ArtifactID != "notes" || pom.Release != "21" || len(pom.Plugins) != 1 {
		t.Fatalf("%+v", pom)
	}
	for _, plugin := range pom.Plugins {
		if plugin.GroupID != "org.apache.maven.plugins" || plugin.ArtifactID != "maven-jar-plugin" || plugin.Version != "3.5.0" {
			t.Errorf("%+v", plugin)
		}
	}
}
