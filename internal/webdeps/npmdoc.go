package webdeps

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
)

// A package's document has all of its versions and is large: megabytes are
// common. It is read once, in place, for the few things in it that matter here,
// and sent on with nothing else changed.

// npmDocument says where in a package's document something is.
type npmDocument struct {
	archives []npmArchive
	versions span // the object of all versions
	tags     span // the object of the names of some of them
}

type span struct{ from, to int }

func (s span) of(doc []byte) []byte { return doc[s.from:s.to] }

// An npmArchive is the file of one version of a package.
type npmArchive struct {
	version   string
	url       string
	address   span // of url, with its quotes
	integrity string
	shasum    string
	about     span // all there is about the version, and with its name:
	member    span
}

// readNPM finds the versions' files. A document is an object.
func readNPM(doc []byte) (npmDocument, error) {
	var d npmDocument
	w := &jsonWalk{data: doc}
	if w.space(); w.next() != '{' {
		w.fail()
	}
	w.object(func(key string, _ int) {
		switch key {
		case "versions":
			d.versions.from = w.at
			d.archives = nil // of two, the last one counts
			w.object(func(version string, member int) {
				a := npmArchive{version: version, about: span{from: w.at}, member: span{from: member}}
				w.object(func(key string, _ int) {
					if key == "dist" {
						a.dist(w)
					} else {
						w.skip()
					}
				})
				a.about.to, a.member.to = w.at, w.at
				if a.url != "" {
					d.archives = append(d.archives, a)
				}
			})
			d.versions.to = w.at
		case "dist-tags":
			d.tags.from = w.at
			w.skip()
			d.tags.to = w.at
		default:
			w.skip()
		}
	})
	w.space()
	if w.failed || w.at != len(w.data) {
		return npmDocument{}, errors.New("not a package's document")
	}
	return d, nil
}

func (a *npmArchive) dist(w *jsonWalk) {
	w.object(func(key string, _ int) {
		from := w.at
		switch key {
		case "tarball":
			if text, ok := w.text(); ok {
				a.url, a.address = text, span{from, w.at}
			}
		case "integrity":
			a.integrity, _ = w.text()
		case "shasum":
			a.shasum, _ = w.text()
		default:
			w.skip()
		}
	})
}

// jsonWalk goes through a JSON text once. It looks at no more than it has to,
// so that it takes some texts that are none.
type jsonWalk struct {
	data   []byte
	at     int
	failed bool
}

func (w *jsonWalk) space() {
	for w.at < len(w.data) {
		switch w.data[w.at] {
		case ' ', '\t', '\r', '\n':
			w.at++
		default:
			return
		}
	}
}

func (w *jsonWalk) fail() {
	w.failed, w.at = true, len(w.data)
}

func (w *jsonWalk) next() byte {
	if w.at < len(w.data) {
		return w.data[w.at]
	}
	return 0
}

// object calls back with each key, and where it is, at its value, which has to
// be walked over. Anything else than an object is walked over.
func (w *jsonWalk) object(member func(key string, at int)) {
	w.space()
	if w.next() != '{' {
		w.skip()
		return
	}
	w.at++
	w.space()
	if w.next() == '}' {
		w.at++
		return
	}
	for !w.failed {
		w.space()
		at := w.at
		key, ok := w.text()
		if !ok {
			w.fail()
			return
		}
		w.space()
		if w.next() != ':' {
			w.fail()
			return
		}
		w.at++
		w.space()
		before := w.at
		member(key, at)
		if w.at == before {
			w.fail()
			return
		}
		w.space()
		switch w.next() {
		case ',':
			w.at++
		case '}':
			w.at++
			return
		default:
			w.fail()
		}
	}
}

// text reads a string. Anything else is walked over.
func (w *jsonWalk) text() (string, bool) {
	if w.next() != '"' {
		w.skip()
		return "", false
	}
	from, plain := w.at, true
	for w.at++; w.at < len(w.data); w.at++ {
		switch c := w.data[w.at]; {
		case c == '"':
			w.at++
			raw := w.data[from:w.at]
			if plain {
				return string(raw[1 : len(raw)-1]), true
			}
			var s string
			if json.Unmarshal(raw, &s) != nil {
				w.fail()
				return "", false
			}
			return s, true
		case c == '\\':
			plain = false
			w.at++
		case c < ' ':
			w.fail()
			return "", false
		}
	}
	w.fail()
	return "", false
}

// skip walks over any value.
func (w *jsonWalk) skip() {
	w.space()
	depth := 0
	for w.at < len(w.data) {
		switch w.data[w.at] {
		case '"':
			w.string()
		case '{', '[':
			depth++
			w.at++
		case '}', ']':
			if depth == 0 {
				w.fail()
				return
			}
			depth--
			w.at++
		case ',', ':', ' ', '\t', '\r', '\n':
			if depth == 0 {
				w.fail()
				return
			}
			w.at++
			continue
		default:
			for w.at < len(w.data) && strings.IndexByte(",:]}[{\" \t\r\n", w.data[w.at]) < 0 {
				w.at++
			}
		}
		if depth == 0 {
			return
		}
	}
	w.fail()
}

// string walks over a string without reading it.
func (w *jsonWalk) string() {
	for w.at++; w.at < len(w.data); w.at++ {
		switch w.data[w.at] {
		case '"':
			w.at++
			return
		case '\\':
			w.at++
		}
	}
	w.fail()
}

// npmFile is what the file of a version is called here: as at the repository,
// unless that is not a name of an archive.
func npmFile(name, version, address string) string {
	if u, err := url.Parse(address); err == nil {
		if file := path.Base(u.Path); npmArchiveName.MatchString(file) && plain(file) {
			return file
		}
	}
	return npmUsualFile(name, version)
}

// npmUsualFile is what nearly all registries call it.
func npmUsualFile(name, version string) string {
	if _, short, scoped := strings.Cut(name, "/"); scoped {
		name = short
	}
	return name + "-" + version + ".tgz"
}

// npmRewrite is a part of the document, in which the addresses of files lead
// here.
func npmRewrite(doc []byte, d npmDocument, part span, name, here string) []byte {
	out := make([]byte, 0, part.to-part.from+len(d.archives)*16)
	at := part.from
	for _, a := range d.archives {
		if a.address.from < part.from || a.address.to > part.to {
			continue
		}
		address, _ := json.Marshal(here + "/npm/" + name + "/-/" + npmFile(name, a.version, a.url))
		out = append(out, doc[at:a.address.from]...)
		out = append(out, address...)
		at = a.address.to
	}
	return append(out, doc[at:part.to]...)
}

// npmPresent is the document with only those versions whose file is there, and
// the tags of those.
func npmPresent(doc []byte, d npmDocument, there func(npmArchive) bool) []byte {
	var kept []npmArchive
	var versions [][]byte
	for _, a := range d.archives {
		if there(a) {
			kept = append(kept, a)
			versions = append(versions, a.member.of(doc))
		}
	}
	tags := map[string]string{}
	_ = json.Unmarshal(d.tags.of(doc), &tags)
	for tag, version := range tags {
		if !slices.ContainsFunc(kept, func(a npmArchive) bool { return a.version == version }) {
			delete(tags, tag)
		}
	}
	if _, has := tags["latest"]; !has && len(kept) > 0 {
		tags["latest"] = slices.MaxFunc(kept, func(a, b npmArchive) int { return npmCompare(a.version, b.version) }).version
	}
	made := map[span][]byte{}
	if d.versions.to > d.versions.from {
		made[d.versions] = slices.Concat([]byte{'{'}, bytes.Join(versions, []byte{','}), []byte{'}'})
	}
	if d.tags.to > d.tags.from {
		made[d.tags], _ = json.Marshal(tags)
	}
	var out []byte
	at := 0
	for _, s := range slices.SortedFunc(maps.Keys(made), func(a, b span) int { return a.from - b.from }) {
		out = append(append(out, doc[at:s.from]...), made[s]...)
		at = s.to
	}
	return append(out, doc[at:]...)
}

// npmCompare orders versions by what is newer; one that is not finished comes
// before all that are.
func npmCompare(a, b string) int {
	split := func(version string) (bool, []string) {
		version, _, _ = strings.Cut(version, "+")
		numbers, rest, unfinished := strings.Cut(version, "-")
		parts := strings.Split(numbers, ".")
		if unfinished {
			parts = append(parts, strings.Split(rest, ".")...)
		}
		return !unfinished, parts
	}
	finishedA, partsA := split(a)
	finishedB, partsB := split(b)
	if finishedA != finishedB {
		if finishedA {
			return 1
		}
		return -1
	}
	return slices.CompareFunc(partsA, partsB, func(x, y string) int {
		numberX, errX := strconv.ParseUint(x, 10, 64)
		numberY, errY := strconv.ParseUint(y, 10, 64)
		switch {
		case errX == nil && errY == nil:
			return cmp.Compare(numberX, numberY)
		case errX == nil:
			return -1
		case errY == nil:
			return 1
		}
		return strings.Compare(x, y)
	})
}
