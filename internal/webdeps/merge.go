package webdeps

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"
)

// When an import brings a document of the base library that is here with
// other content, and it is a list of versions (a project's page of PyPI, a
// package's document of npm, a module's list of Go), what stays is what either
// has: the versions of both. Where both have a version, or a file, and differ
// about it, theirs says which: the import's (true) or the one here. It is asked
// with the key of the file that the version stands for, so that what a list
// says of a file (its hashes, npm's integrity) is true of the one that is here.
// Other documents (Maven's metadata, Go's @latest) are taken whole, the newer.

// maxMerged: documents larger than that are taken whole, the newer.
const maxMerged = 16 << 20

// mergeMemory is about what merging takes, at most, of documents of that size.
func mergeMemory(size int64) int64 { return 4 * size }

type mergeOutcome int

const (
	notMerged mergeOutcome = iota // not a list of versions: the newer is taken whole
	asHere                        // what both have is what the one here has
	asImport                      // is what the import's has
	merged                        // is more than either has: it has to be written
)

// mergeDocuments returns what either document has, when it is a list of
// versions.
func mergeDocuments(key string, have, brought []byte, broughtNewer bool, theirs func(fileKey string) bool) ([]byte, mergeOutcome) {
	if len(have) > maxMerged || len(brought) > maxMerged {
		return nil, notMerged
	}
	switch {
	case strings.HasPrefix(key, "go/") && strings.HasSuffix(key, "/@v/list"):
		return mergeLines(have, brought)
	case strings.HasPrefix(key, pypiPrefix):
		return mergePyPIPage(strings.TrimPrefix(key, pypiPrefix), have, brought, theirs)
	case strings.HasPrefix(key, "npm/full/"), strings.HasPrefix(key, "npm/short/"):
		name := strings.TrimPrefix(strings.TrimPrefix(key, "npm/full/"), "npm/short/")
		return mergeNPMDocument(name, have, brought, broughtNewer, theirs)
	}
	return nil, notMerged
}

// outcome is what a merge comes to, knowing whether its result has something
// that the one here has not, and something that the import's has not.
func outcome(hereLacks, importLacks bool) mergeOutcome {
	switch {
	case !hereLacks:
		return asHere
	case !importLacks:
		return asImport
	}
	return merged
}

// mergeLines: the lines of both, each once, those here first.
func mergeLines(have, brought []byte) ([]byte, mergeOutcome) {
	lines := func(text []byte) []string {
		var out []string
		for _, line := range strings.Split(string(text), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				out = append(out, line)
			}
		}
		return out
	}
	here, there := lines(have), lines(brought)
	seen := map[string]bool{}
	var out bytes.Buffer
	for _, line := range here {
		if !seen[line] {
			seen[line] = true
			out.WriteString(line + "\n")
		}
	}
	hereLacks := false
	for _, line := range there {
		if !seen[line] {
			seen[line] = true
			hereLacks = true
			out.WriteString(line + "\n")
		}
	}
	importLacks := len(seen) > len(uniq(there))
	return out.Bytes(), outcome(hereLacks, importLacks)
}

func uniq(lines []string) map[string]bool {
	set := make(map[string]bool, len(lines))
	for _, line := range lines {
		set[line] = true
	}
	return set
}

// mergePyPIPage: the files of both pages, by name, and the versions of both.
func mergePyPIPage(project string, have, brought []byte, theirs func(string) bool) ([]byte, mergeOutcome) {
	var a, b simplePage
	if json.Unmarshal(have, &a) != nil || json.Unmarshal(brought, &b) != nil {
		return nil, notMerged
	}
	same := func(x, y simpleFile) bool {
		one, _ := json.Marshal(x)
		two, _ := json.Marshal(y)
		return bytes.Equal(one, two)
	}
	at := map[string]int{}
	for i, f := range a.Files {
		at[f.Name] = i
	}
	hereLacks, importLacks := false, false
	inImport := map[string]bool{}
	for _, f := range b.Files {
		inImport[f.Name] = true
		i, there := at[f.Name]
		switch {
		case !there:
			at[f.Name] = len(a.Files)
			a.Files = append(a.Files, f)
			hereLacks = true
		case same(a.Files[i], f):
		case theirs("pypi/file/" + project + "/" + f.Name):
			a.Files[i] = f
			hereLacks = true
		default:
			importLacks = true
		}
	}
	for name := range at {
		if !inImport[name] {
			importLacks = true
		}
	}
	versions, imported := uniq(a.Versions), uniq(b.Versions)
	for _, v := range b.Versions {
		if !versions[v] {
			versions[v] = true
			a.Versions = append(a.Versions, v)
			hereLacks = true
		}
	}
	if len(versions) > len(imported) {
		importLacks = true
	}
	out, err := json.Marshal(a)
	if err != nil {
		return nil, notMerged
	}
	return out, outcome(hereLacks, importLacks)
}

// mergeNPMDocument: the versions of both documents. Of a version that both
// have, and that is not the same in both, it is the one of the file that is
// here. The rest of the document is the newer one's; its tags first, and a tag
// of the older one stays if the newer has not got it.
func mergeNPMDocument(name string, have, brought []byte, broughtNewer bool, theirs func(string) bool) ([]byte, mergeOutcome) {
	var a, b map[string]json.RawMessage
	if json.Unmarshal(have, &a) != nil || json.Unmarshal(brought, &b) != nil || a == nil || b == nil {
		return nil, notMerged
	}
	va, vb := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	if json.Unmarshal(orEmpty(a["versions"]), &va) != nil || json.Unmarshal(orEmpty(b["versions"]), &vb) != nil {
		return nil, notMerged
	}
	ta, tb := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	_ = json.Unmarshal(orEmpty(a["time"]), &ta)
	_ = json.Unmarshal(orEmpty(b["time"]), &tb)
	var tagsA, tagsB map[string]string
	_ = json.Unmarshal(orEmpty(a["dist-tags"]), &tagsA)
	_ = json.Unmarshal(orEmpty(b["dist-tags"]), &tagsB)

	versions := maps.Clone(va)
	fromB := map[string]bool{}
	for version, doc := range vb {
		mine, there := va[version]
		if !there || !bytes.Equal(mine, doc) && theirs(npmFileKey(name, npmVersionFile(name, version, doc))) {
			versions[version] = doc
			fromB[version] = true
		}
	}
	newer, older, tNewer, tOlder, tagsNewer, tagsOlder := a, b, ta, tb, tagsA, tagsB
	if broughtNewer {
		newer, older, tNewer, tOlder, tagsNewer, tagsOlder = b, a, tb, ta, tagsB, tagsA
	}
	// The time of each version is of the one that is taken; the rest of it the
	// newer one's.
	times := map[string]json.RawMessage{}
	for key, when := range tOlder {
		times[key] = when
	}
	for key, when := range tNewer {
		times[key] = when
	}
	for version := range versions {
		side, other := ta, tb
		if fromB[version] {
			side, other = tb, ta
		}
		if when, ok := side[version]; ok {
			times[version] = when
		} else if when, ok := other[version]; ok {
			times[version] = when
		}
	}
	tags := map[string]string{}
	for _, from := range []map[string]string{tagsOlder, tagsNewer} {
		for tag, version := range from {
			if _, ok := versions[version]; ok {
				tags[tag] = version
			}
		}
	}
	rest := func(doc map[string]json.RawMessage) map[string]json.RawMessage {
		out := maps.Clone(doc)
		delete(out, "versions")
		delete(out, "time")
		delete(out, "dist-tags")
		return out
	}
	restSame := maps.EqualFunc(rest(newer), rest(older), func(x, y json.RawMessage) bool { return bytes.Equal(x, y) })
	equalRaw := func(x, y map[string]json.RawMessage) bool {
		return maps.EqualFunc(x, y, func(p, q json.RawMessage) bool { return bytes.Equal(p, q) })
	}
	hereLacks := !equalRaw(versions, va) || !equalRaw(times, ta) || !maps.Equal(tags, orNone(tagsA)) || broughtNewer && !restSame
	importLacks := !equalRaw(versions, vb) || !equalRaw(times, tb) || !maps.Equal(tags, orNone(tagsB)) || !broughtNewer && !restSame
	if result := outcome(hereLacks, importLacks); result != merged {
		return nil, result
	}
	out := rest(newer)
	var err error
	if out["versions"], err = json.Marshal(versions); err != nil {
		return nil, notMerged
	}
	if len(times) > 0 {
		if out["time"], err = json.Marshal(times); err != nil {
			return nil, notMerged
		}
	}
	if out["dist-tags"], err = json.Marshal(tags); err != nil {
		return nil, notMerged
	}
	doc, err := json.Marshal(out)
	if err != nil {
		return nil, notMerged
	}
	return doc, merged
}

// npmVersionFile is the file that a version of a document stands for.
func npmVersionFile(name, version string, doc json.RawMessage) string {
	var v struct {
		Dist struct {
			Tarball string `json:"tarball"`
		} `json:"dist"`
	}
	_ = json.Unmarshal(doc, &v)
	return npmFile(name, version, v.Dist.Tarball)
}

func orEmpty(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage("{}")
	}
	return raw
}

func orNone(tags map[string]string) map[string]string {
	if tags == nil {
		return map[string]string{}
	}
	return tags
}
