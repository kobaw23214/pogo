package webdeps

import (
	"strconv"
	"strings"

	api "github.com/yosukeno/pogo/webdeps"
)

// pnpm's lock file, pnpm-lock.yaml, is YAML that pnpm writes in one way:
// sections at the left, their entries two spaces in, the fields of an entry
// four spaces in, and short maps and lists on one line ({…}, […]). What is
// read of it is the version of the file, and of each entry of packages its key,
// its resolution, the platforms that it is for, and the name and version that
// an entry of a package from elsewhere has as fields.
//
// Version 6 (pnpm 8) names a package from a registry as /name@version, with
// the versions of its peers after it in brackets; the key of one from
// elsewhere is something else (file:…, a host and a path). Version 9 (pnpm 9
// and later) names each package name@version or name@where-from, without
// peers: those are in snapshots, which say nothing more of what is to be got.
// pnpm 11 may put a document of its own settings before the lock file's, after
// "---"; the packages of both are read.
//
// A resolution says where a package is from: with an integrity alone, from the
// registry at the usual address; with a tarball too, from that address, which
// pnpm goes to whatever registry it is told of (one without a host, below the
// registry that it is told of); with a type, from a folder (directory) or a
// repository (git).

// pnpmPackage is an entry of packages.
type pnpmPackage struct {
	key           string
	name, version string // the fields, which a package from elsewhere has
	resolved      bool   // it has a resolution
	integrity     string
	tarball       string
	kind          string // the resolution's type
	os, cpu, libc []string
}

// readPNPMLock reads pnpm's lock file: each package from a registry, with its
// document. Packages for another platform than the target are left out, and
// those of the project's own (a folder, or an archive beside it) are nothing to
// get; one from elsewhere is said as such. The form is FormPNPMLock6 for pnpm
// 8's, whose packages are got all the same: pnpm 9 makes it one of version 9
// with the same versions, and the build image's pnpm (10) reads no other (of
// version 6 it says ERR_PNPM_LOCKFILE_BREAKING_CHANGE). What is no lock file is
// FormUnknown.
func readPNPMLock(content string, target api.Target, add func(fillThing), skip func(what, why string)) string {
	version, packages, ok := parsePNPMLock(content)
	if !ok {
		return api.FormUnknown
	}
	major, _, _ := strings.Cut(version, ".")
	if major != "6" && major != "9" {
		skip("lockfileVersion: "+version, api.SkipUnread)
		return api.FormPNPMLock
	}
	for _, p := range packages {
		p.take(major == "6", target, add, skip)
	}
	if major == "6" {
		return api.FormPNPMLock6
	}
	return api.FormPNPMLock
}

func (p *pnpmPackage) take(v6 bool, target api.Target, add func(fillThing), skip func(what, why string)) {
	key, fromRegistry := p.key, true
	if v6 {
		// A package from elsewhere has its name and version as fields.
		key, fromRegistry = strings.CutPrefix(key, "/")
	}
	name, ref := p.name, key
	if fromRegistry {
		if name, ref, fromRegistry = splitPNPMKey(key); !fromRegistry {
			skip(p.key, api.SkipUnread)
			return
		}
	}
	what := p.key
	if name != "" {
		what = name + "@" + ref
		if p.version != "" {
			what = name + "@" + p.version
		}
	}
	file := npmUsualFile(name, ref)
	switch {
	case p.kind == "directory" || strings.HasPrefix(p.tarball, "file:") || hasAnyPrefix(ref, "file:", "link:", "workspace:"):
		return // the project's own
	case !npmForTarget(npmLockPackage{OS: p.os, CPU: p.cpu, Libc: p.libc}, target):
		skip(what, api.SkipPlatform)
		return
	case !fromRegistry || p.kind != "" || !npmVersion.MatchString(ref):
		skip(what, api.SkipNotHere)
		return
	case p.tarball != "":
		// pnpm downloads it from there, and not from the proxy that it is told
		// of, unless it is an address below the registry's.
		q, ok := parseNPM(p.tarball)
		if strings.Contains(p.tarball, ":") || strings.HasPrefix(p.tarball, "/") || !ok || q.name != name || q.file == "" {
			skip(what, api.SkipTarballURL)
			return
		}
		file = q.file
	}
	q, ok := parseNPM(name)
	if !p.resolved || p.integrity == "" || !ok || q.name != name || q.file != "" || q.version != "" {
		skip(what, api.SkipUnread)
		return
	}
	add(fillThing{kind: api.NPM, path: npmDocPath(name)})
	add(fillThing{kind: api.NPM, path: npmDocPath(name) + "/-/" + file})
}

// splitPNPMKey: name@version, or name@where-from; a scope's "@" is the name's.
// The peers after a version are not of it.
func splitPNPMKey(key string) (name, ref string, ok bool) {
	if len(key) < 3 {
		return "", "", false
	}
	at := strings.IndexByte(key[1:], '@') + 1
	if at < 1 {
		return "", "", false
	}
	name, ref = key[:at], key[at+1:]
	if peers := strings.IndexByte(ref, '('); peers >= 0 {
		ref = ref[:peers]
	}
	return name, ref, name != "" && ref != ""
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// parsePNPMLock reads what readPNPMLock needs of the lines of a lock file. ok:
// it is one (it says its version).
func parsePNPMLock(content string) (version string, packages []*pnpmPackage, ok bool) {
	content = strings.TrimPrefix(content, "\ufeff")
	section, field := "", ""
	var p *pnpmPackage
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSuffix(line, "\r")
		text := strings.TrimLeft(line, " ")
		indent := len(line) - len(text)
		item, isItem := strings.CutPrefix(text, "- ")
		switch {
		case text == "" || text[0] == '#':
		case indent == 0:
			section, p = "", nil
			if line == "---" || line == "..." || strings.HasPrefix(line, "--- ") {
				continue // a document begins, or ends
			}
			key, value, _ := yamlEntry(line)
			section = key
			if key == "lockfileVersion" {
				version, ok = yamlScalar(value), true
			}
		case section != "packages":
		case indent == 2:
			p, field = nil, ""
			if key, _, good := yamlEntry(text); good {
				p = &pnpmPackage{key: key}
				packages = append(packages, p)
			}
		case p == nil:
		case isItem && (field == "os" || field == "cpu" || field == "libc"):
			// A list a line at a time; pnpm writes them on one.
			list := p.list(field)
			*list = append(*list, yamlScalar(item))
		case indent == 4:
			key, value, _ := yamlEntry(text)
			field = key
			switch key {
			case "resolution":
				p.resolved = true
				for _, entry := range yamlFlow(value, '{', '}') {
					k, v, _ := yamlEntry(entry)
					p.resolve(k, yamlScalar(v))
				}
			case "os", "cpu", "libc":
				if value != "" {
					*p.list(key) = yamlList(value)
				}
			case "name":
				p.name = yamlScalar(value)
			case "version":
				p.version = yamlScalar(value)
			}
		case indent == 6 && field == "resolution":
			// A resolution of more than a line, as that of a runtime.
			k, v, _ := yamlEntry(text)
			p.resolve(k, yamlScalar(v))
		}
	}
	return version, packages, ok
}

func (p *pnpmPackage) resolve(key, value string) {
	switch key {
	case "integrity":
		p.integrity = value
	case "tarball":
		p.tarball = value
	case "type":
		p.kind = value
	}
}

func (p *pnpmPackage) list(field string) *[]string {
	switch field {
	case "os":
		return &p.os
	case "cpu":
		return &p.cpu
	}
	return &p.libc
}

// yamlEntry splits "key: value", or "key:" of a map that follows; the key may
// be quoted.
func yamlEntry(text string) (key, value string, ok bool) {
	if text != "" && (text[0] == '\'' || text[0] == '"') {
		end := yamlQuoteEnd(text)
		if end < 0 {
			return "", "", false
		}
		rest := text[end+1:]
		if rest != ":" && !strings.HasPrefix(rest, ": ") {
			return "", "", false
		}
		return yamlUnquote(text[:end+1]), strings.TrimSpace(rest[1:]), true
	}
	if key, value, found := strings.Cut(text, ": "); found {
		return key, strings.TrimSpace(value), key != ""
	}
	key, found := strings.CutSuffix(text, ":")
	return key, "", found && key != ""
}

// yamlScalar is a value as it is meant: without its quotes.
func yamlScalar(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && (value[0] == '\'' || value[0] == '"') {
		if end := yamlQuoteEnd(value); end > 0 {
			return yamlUnquote(value[:end+1])
		}
	}
	return value
}

// yamlList is a list on one line, or a value that is one.
func yamlList(value string) []string {
	if !strings.HasPrefix(value, "[") {
		return []string{yamlScalar(value)}
	}
	var out []string
	for _, item := range yamlFlow(value, '[', ']') {
		out = append(out, yamlScalar(item))
	}
	return out
}

// yamlFlow is what is between the brackets of a map or a list on one line, an
// entry at a time.
func yamlFlow(value string, open, close byte) []string {
	if len(value) < 2 || value[0] != open || value[len(value)-1] != close {
		return nil
	}
	inner := value[1 : len(value)-1]
	var out []string
	depth, from := 0, 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '\'', '"':
			end := yamlQuoteEnd(inner[i:])
			if end < 0 {
				return nil
			}
			i += end
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(inner[from:i]))
				from = i + 1
			}
		}
	}
	if last := strings.TrimSpace(inner[from:]); last != "" {
		out = append(out, last)
	}
	return out
}

// yamlQuoteEnd is where the quoted scalar at the start of s ends, or -1.
func yamlQuoteEnd(s string) int {
	quote := s[0]
	for i := 1; i < len(s); i++ {
		switch {
		case quote == '\'' && s[i] == '\'':
			if i+1 < len(s) && s[i+1] == '\'' {
				i++ // '' is a quote
				continue
			}
			return i
		case quote == '"' && s[i] == '\\':
			i++
		case quote == '"' && s[i] == '"':
			return i
		}
	}
	return -1
}

func yamlUnquote(quoted string) string {
	inner := quoted[1 : len(quoted)-1]
	if quoted[0] == '\'' {
		return strings.ReplaceAll(inner, "''", "'")
	}
	if s, err := strconv.Unquote(quoted); err == nil {
		return s
	}
	return inner
}
