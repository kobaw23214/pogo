package webdeps

import (
	"encoding/json"
	"strings"
	"testing"
)

func never(string) bool  { return false }
func always(string) bool { return true }

func TestListsOfGoVersionsAreMerged(t *testing.T) {
	for _, c := range []struct {
		have, brought, want string
		outcome             mergeOutcome
	}{
		{"v1.0.0\nv1.1.0\n", "v1.1.0\nv1.2.0\n", "v1.0.0\nv1.1.0\nv1.2.0\n", merged},
		{"v1.0.0\nv1.1.0\n", "v1.1.0\n", "", asHere},
		{"v1.1.0\nv1.0.0\n", "v1.0.0\nv1.1.0", "", asHere}, // the same, in another order
		{"v1.1.0\n", "v1.0.0\nv1.1.0\n", "", asImport},
		{"", "v1.0.0\n", "", asImport},
	} {
		got, outcome := mergeDocuments("go/example.com/m/@v/list", []byte(c.have), []byte(c.brought), true, never)
		if outcome != c.outcome || outcome == merged && string(got) != c.want {
			t.Errorf("%q and %q: %q %v, want %q %v", c.have, c.brought, got, outcome, c.want, c.outcome)
		}
	}
	if _, outcome := mergeDocuments("go/example.com/m/@latest", []byte("a"), []byte("b"), true, never); outcome != notMerged {
		t.Errorf("@latest is merged: %v", outcome)
	}
	if _, outcome := mergeDocuments("maven/org/x/a/maven-metadata.xml", []byte("a"), []byte("b"), true, never); outcome != notMerged {
		t.Errorf("Maven's metadata is merged: %v", outcome)
	}
	if _, outcome := mergeDocuments("go/example.com/m/@v/list", []byte(strings.Repeat("v", maxMerged+1)), []byte("b"), true, never); outcome != notMerged {
		t.Errorf("a document too large for memory is merged: %v", outcome)
	}
}

func pypiPageOf(t *testing.T, versions []string, files ...simpleFile) []byte {
	t.Helper()
	data, err := json.Marshal(simplePage{Versions: versions, Files: files})
	must(t, err)
	return data
}

func TestPagesOfPyPIAreMerged(t *testing.T) {
	a10 := simpleFile{Name: "six-1.0.whl", URL: "https://r/six-1.0.whl", Hashes: map[string]string{"sha256": "aa"}}
	a10other := simpleFile{Name: "six-1.0.whl", URL: "https://r/six-1.0.whl", Hashes: map[string]string{"sha256": "bb"}}
	a11 := simpleFile{Name: "six-1.1.whl", URL: "https://r/six-1.1.whl", Hashes: map[string]string{"sha256": "cc"}}
	have := pypiPageOf(t, []string{"1.0"}, a10)
	brought := pypiPageOf(t, []string{"1.0", "1.1"}, a10other, a11)
	var asked []string
	got, outcome := mergeDocuments("pypi/page/six", have, brought, true, func(key string) bool { asked = append(asked, key); return false })
	var page simplePage
	if outcome != merged || json.Unmarshal(got, &page) != nil {
		t.Fatalf("%s %v", got, outcome)
	}
	if strings.Join(asked, " ") != "pypi/file/six/six-1.0.whl" {
		t.Errorf("asked about %v", asked)
	}
	// The file that is here stays, with what the page here says of it.
	if len(page.Files) != 2 || page.Files[0].Hashes["sha256"] != "aa" || page.Files[1].Name != "six-1.1.whl" || strings.Join(page.Versions, " ") != "1.0 1.1" {
		t.Errorf("%+v", page)
	}
	// The import's file is taken: the page has nothing that the import's has not.
	if _, outcome := mergeDocuments("pypi/page/six", have, brought, true, always); outcome != asImport {
		t.Errorf("%v", outcome)
	}
	if _, outcome := mergeDocuments("pypi/page/six", brought, have, false, never); outcome != asHere {
		t.Errorf("%v", outcome)
	}
	if _, outcome := mergeDocuments("pypi/page/six", []byte("not json"), have, true, never); outcome != notMerged {
		t.Errorf("%v", outcome)
	}
}

func npmDocOf(t *testing.T, modified string, tags map[string]string, versions map[string]string) []byte {
	t.Helper()
	doc := map[string]any{"name": "pkg", "modified": modified, "dist-tags": tags}
	vs, times := map[string]any{}, map[string]string{"modified": modified}
	for v, integrity := range versions {
		vs[v] = map[string]any{"name": "pkg", "version": v, "dist": map[string]string{"tarball": "https://r/pkg/-/pkg-" + v + ".tgz", "integrity": integrity}}
		times[v] = "2026-01-01T00:00:00Z"
	}
	doc["versions"], doc["time"] = vs, times
	data, err := json.Marshal(doc)
	must(t, err)
	return data
}

type mergedNPM struct {
	Modified string            `json:"modified"`
	Tags     map[string]string `json:"dist-tags"`
	Versions map[string]struct {
		Dist struct {
			Integrity string `json:"integrity"`
		} `json:"dist"`
	} `json:"versions"`
	Time map[string]string `json:"time"`
}

func TestDocumentsOfNPMAreMerged(t *testing.T) {
	have := npmDocOf(t, "old", map[string]string{"latest": "2.0.0", "beta": "2.1.0-b"}, map[string]string{"1.0.0": "A", "2.0.0": "C", "2.1.0-b": "D"})
	brought := npmDocOf(t, "new", map[string]string{"latest": "3.0.0"}, map[string]string{"1.0.0": "B", "3.0.0": "E"})
	for _, take := range []bool{false, true} {
		var asked []string
		got, outcome := mergeDocuments("npm/full/pkg", have, brought, true, func(key string) bool { asked = append(asked, key); return take })
		var doc mergedNPM
		if outcome != merged || json.Unmarshal(got, &doc) != nil {
			t.Fatalf("%s %v", got, outcome)
		}
		if strings.Join(asked, " ") != "npm/file/pkg/pkg-1.0.0.tgz" {
			t.Errorf("asked about %v", asked)
		}
		want := map[bool]string{false: "A", true: "B"}[take]
		if len(doc.Versions) != 4 || doc.Versions["1.0.0"].Dist.Integrity != want || doc.Versions["3.0.0"].Dist.Integrity != "E" || doc.Versions["2.0.0"].Dist.Integrity != "C" {
			t.Errorf("take %v: %+v", take, doc.Versions)
		}
		// The rest is the newer one's; its tags, and the older one's that it has not.
		if doc.Modified != "new" || doc.Tags["latest"] != "3.0.0" || doc.Tags["beta"] != "2.1.0-b" || doc.Time["modified"] != "new" || doc.Time["2.0.0"] == "" {
			t.Errorf("take %v: %+v", take, doc)
		}
	}
	// An older import: the rest is what is here.
	got, outcome := mergeDocuments("npm/full/pkg", have, brought, false, never)
	var doc mergedNPM
	if outcome != merged || json.Unmarshal(got, &doc) != nil || doc.Modified != "old" || doc.Tags["latest"] != "2.0.0" {
		t.Errorf("%s %v", got, outcome)
	}
	// What has nothing new is not written again.
	if _, outcome := mergeDocuments("npm/full/pkg", have, have, true, always); outcome != asHere {
		t.Errorf("the same: %v", outcome)
	}
	smaller := npmDocOf(t, "old", map[string]string{"latest": "2.0.0"}, map[string]string{"2.0.0": "C"})
	if _, outcome := mergeDocuments("npm/short/pkg", have, smaller, false, never); outcome != asHere {
		t.Errorf("less, and older: %v", outcome)
	}
	if _, outcome := mergeDocuments("npm/short/pkg", smaller, have, true, never); outcome != asImport {
		t.Errorf("more, and newer: %v", outcome)
	}
	// A tag of a version that neither has goes.
	tagged := npmDocOf(t, "new", map[string]string{"latest": "9.9.9"}, map[string]string{"3.0.0": "E"})
	got, outcome = mergeDocuments("npm/full/pkg", have, tagged, true, never)
	doc = mergedNPM{}
	if outcome != merged || json.Unmarshal(got, &doc) != nil || doc.Tags["latest"] != "2.0.0" {
		t.Errorf("%s %v", got, outcome)
	}
}
