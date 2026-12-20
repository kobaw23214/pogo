package webservice

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"io"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// What the tools of a step are told of the dependency proxy. It has one port for
// builds, where it answers everybody alike and nothing can be changed. What it
// has not got it refuses at once, whether or not there is a repository behind it,
// so that no tool waits for one. Its addresses are cmd/pogo-web-deps's.
const (
	dependencyURL = "http://" + dependencyHost + ":8090"

	mavenSettings    = ".pogo-maven.xml" // in buildTempDir
	mavenSettingsXML = `<settings><mirrors><mirror><id>pogo</id><mirrorOf>*</mirrorOf><url>` + dependencyURL + `/maven</url></mirror></mirrors></settings>
`

	maxPipLog     = 32 << 20
	maxPipReasons = 10
	maxPipReason  = 500
)

// proxyEnv is what a step is told of the proxy, in place of what it is told
// where there is none (offlineEnv).
func proxyEnv(step BuildStep, index int) map[string]string {
	switch step.Toolchain {
	case "go":
		// The proxy may have no checksum database; a project's go.sum is enough.
		return map[string]string{"GOPROXY": dependencyURL + "/go", "GOSUMDB": "off", "GOVCS": "*:off"}
	case "java":
		// -U: Maven would not ask for a day for what was not there once.
		//
		// In a repository on disk Maven keeps where each thing is from, and takes
		// nothing that is from elsewhere. Here all of it is from one mirror, so what
		// a project brings with it, which is from elsewhere, would be no good; nor,
		// where there is no proxy any more, would be what a service has from it.
		// Kept in a file of another name, where a thing is from is nothing that
		// Maven knows in either case, and it takes what it has.
		return map[string]string{"MAVEN_ARGS": "-s " + buildTempDir + "/" + mavenSettings + " -U -Daether.enhancedLocalRepository.trackingFilename=_pogo.repositories"}
	case "node":
		env := map[string]string{
			"npm_config_registry": dependencyURL + "/npm/",
			// A lock file names the registry that it was written with. That is not
			// to be reached, and the proxy is not to be named.
			"npm_config_replace_registry_host": "always", "npm_config_omit_lockfile_registry_resolved": "true",
			"npm_config_fetch_retry_mintimeout": "1000", "npm_config_fetch_retry_maxtimeout": "10000",
		}
		if path.Base(step.Argv[0]) == "pnpm" {
			env["npm_config_store_dir"] = buildCacheDir + "/pnpm" // npm complains about it
		}
		return env
	case "python":
		return map[string]string{
			"PIP_INDEX_URL": dependencyURL + "/pypi/simple/", "PIP_TRUSTED_HOST": dependencyHost,
			"PIP_NO_INPUT": "1", "PIP_DEFAULT_TIMEOUT": "60", "PIP_LOG": pipLog(index),
		}
	}
	return nil
}

// pipLog is each step's own, so that it says nothing of another.
func pipLog(index int) string {
	return buildTempDir + "/.pogo-pip-" + strconv.Itoa(index+1) + ".log"
}

// putMavenSettings puts the file into a step that was not started yet. The steps
// before it may have done anything to the one that they had.
func (r *DockerRunner) putMavenSettings(ctx context.Context, container string) error {
	var data bytes.Buffer
	w := tar.NewWriter(&data)
	_ = w.WriteHeader(&tar.Header{Name: mavenSettings, Typeflag: tar.TypeReg, Mode: 0644, Uid: 1000, Gid: 1000, Size: int64(len(mavenSettingsXML))})
	_, _ = io.WriteString(w, mavenSettingsXML)
	_ = w.Close()
	return r.putArchive(ctx, container, buildTempDir, data.Bytes())
}

// notePipReasons adds why pip did not get something to the output of a step that
// failed: pip itself only writes it to its own log.
func (r *DockerRunner) notePipReasons(ctx context.Context, container string, index int, output *buildLog) {
	res, err := r.long(ctx, "GET", "/containers/"+container+"/archive?path="+url.QueryEscape(pipLog(index)), nil, "")
	if err != nil {
		return // there is none, or it cannot be had: the step failed anyway
	}
	defer res.Body.Close()
	for _, reason := range pipReasons(res.Body) {
		output.note("%s", reason)
	}
}

// pipReasons reads the last ones from Docker's archive of a log. A step may have
// put anything in its place; what is no file has no content.
func pipReasons(archive io.Reader) []string {
	log := tar.NewReader(archive)
	if _, err := log.Next(); err != nil {
		return nil
	}
	const said = "Could not fetch URL "
	var reasons []string
	for lines, whole := bufio.NewReaderSize(io.LimitReader(log, maxPipLog), 64<<10), true; ; {
		line, goesOn, err := lines.ReadLine()
		if err != nil {
			return reasons
		}
		begins := whole
		whole = !goesOn
		_, reason, found := strings.Cut(string(line), said)
		if !begins || !found {
			continue
		}
		reason = strings.ToValidUTF8(reason, "�")
		reason = strings.Map(func(c rune) rune {
			if !unicode.IsGraphic(c) {
				return -1
			}
			return c
		}, reason)
		if reason = said + reason; len(reason) > maxPipReason {
			reason = strings.ToValidUTF8(reason[:maxPipReason], "") + "…"
		}
		if slices.Contains(reasons, reason) {
			continue
		}
		if reasons = append(reasons, reason); len(reasons) > maxPipReasons {
			reasons = reasons[1:]
		}
	}
}
