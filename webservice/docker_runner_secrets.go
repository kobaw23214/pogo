package webservice

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
)

// The values of a generation's secrets exist in one place the runner writes: a
// file of the generation's control volume that only root can read. The
// supervisor gives them to the application, and the runner reads them back to
// take them out of logs, so that it needs to remember none of them.
const (
	controlDir  = "/run/pogo-control"
	secretsFile = "secrets.json"

	// secretsLabel marks, on the container only, that there are values to hide
	// in its log. It is never part of an identity.
	secretsLabel = "pogo.web.secrets"

	secretMask = "••••••"

	maxSecrets     = 128
	maxSecretBytes = 512 << 10
	// JSON may spell each byte as six.
	maxSecretsFile = 8 * maxSecretBytes
)

// errSecretsUnreadable stands for a log that cannot be shown because what must
// be hidden in it is unknown.
var errSecretsUnreadable = Fail("LOG_UNAVAILABLE", "the values to hide in this log could not be read")

// secretsJSON checks a launch's secrets and returns secrets.json, or nil when
// there are none. Its errors name the variable, never its value.
func (e profileEntry) secretsJSON(secrets map[string]string) ([]byte, error) {
	total := 0
	for name, value := range secrets {
		if err := e.mayDefine(name, value); err != nil {
			return nil, err
		}
		total += len(name) + len(value)
	}
	if len(secrets) > maxSecrets || total > maxSecretBytes {
		return nil, Fail("INVALID_ARGUMENT", "too many or too large secrets")
	}
	if len(secrets) == 0 {
		return nil, nil
	}
	return json.Marshal(secrets)
}

// controlFile reads one file that the runner or the supervisor wrote to a
// generation's control volume, running or not.
func (r *DockerRunner) controlFile(ctx context.Context, container, file string, limit int64) ([]byte, error) {
	res, err := r.raw(ctx, "GET", "/containers/"+container+"/archive?path="+url.QueryEscape(controlDir+"/"+file), nil, "")
	if err != nil {
		return nil, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10)) // to use the connection again
		res.Body.Close()
	}()
	reader := tar.NewReader(io.LimitReader(res.Body, limit+64<<10))
	header, err := reader.Next()
	if err != nil {
		return nil, err
	}
	if header.Typeflag != tar.TypeReg || header.Name != file || header.Size > limit {
		return nil, errors.New("unexpected control file")
	}
	return io.ReadAll(reader)
}

// hiddenTexts are the texts that must not leave the runner in a container's log.
func (r *DockerRunner) hiddenTexts(ctx context.Context, rec Record, c dockerContainer) ([][]byte, error) {
	if c.Config.Labels[secretsLabel] == "" {
		return nil, nil
	}
	name, _, _, _, _ := r.names(rec)
	data, err := r.controlFile(ctx, name, secretsFile, maxSecretsFile)
	if statusIs(err, 404) {
		return nil, nil // The start failed before it wrote them; nothing ran with them.
	}
	var refused *dockerError
	if err != nil && !errors.As(err, &refused) && ctx.Err() != nil {
		return nil, err
	}
	var secrets map[string]string
	if err != nil || json.Unmarshal(data, &secrets) != nil {
		return nil, errSecretsUnreadable
	}
	values := make([]string, 0, len(secrets))
	for _, value := range secrets {
		values = append(values, value)
	}
	return secretTexts(values), nil
}

// secretTexts are the forms in which secrets appear in logs: as they are,
// without the white space around them, line by line when they have several,
// and escaped in JSON, with and without the escapes for HTML. Longest first.
func secretTexts(values []string) [][]byte {
	seen := map[string]bool{}
	var texts [][]byte
	add := func(text string) {
		if strings.TrimSpace(text) != "" && !seen[text] {
			seen[text] = true
			texts = append(texts, []byte(text))
		}
	}
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		for _, text := range []string{value, trimmed} {
			add(text)
			for _, html := range []bool{false, true} {
				var escaped bytes.Buffer
				encoder := json.NewEncoder(&escaped)
				encoder.SetEscapeHTML(html)
				if encoder.Encode(text) == nil {
					add(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSuffix(escaped.String(), "\n"), `"`), `"`))
				}
			}
		}
		if lines := strings.Split(trimmed, "\n"); len(lines) > 1 {
			for _, line := range lines {
				// A short line, such as a brace, says nothing by itself.
				if line = strings.TrimSpace(line); len(line) >= 8 {
					add(line)
				}
			}
		}
	}
	slices.SortFunc(texts, func(a, b []byte) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), bytes.Compare(a, b))
	})
	return texts
}

// maskSecrets replaces every stretch of the text that is covered by hidden
// texts, overlapping or side by side, with one mask.
//
// Of a log that may still grow it leaves out an end that could be the beginning
// of a hidden text: what was shown once then never turns out to have been part
// of a secret, and never changes.
func maskSecrets(text []byte, hidden [][]byte, complete bool) []byte {
	stop, found := len(text), false
	for _, h := range hidden {
		found = found || bytes.Contains(text, h)
		for k := min(len(h)-1, len(text)); !complete && k > len(text)-stop; k-- {
			if bytes.HasSuffix(text, h[:k]) {
				stop = len(text) - k
			}
		}
	}
	if !found {
		return text[:stop]
	}
	var starts [256][][]byte
	for _, h := range hidden {
		starts[h[0]] = append(starts[h[0]], h)
	}
	out := make([]byte, 0, len(text))
	covered, masking := 0, false // text[:covered] is accounted for
	for i := 0; i < len(text) && (i < stop || i < covered); i++ {
		for _, h := range starts[text[i]] {
			if i+len(h) <= covered {
				break // the rest are shorter still
			}
			if bytes.HasPrefix(text[i:], h) {
				covered = i + len(h)
				break
			}
		}
		if i < covered {
			if !masking {
				out = append(out, secretMask...)
			}
			masking = true
			continue
		}
		masking = false
		out = append(out, text[i])
		// Only the last part is kept anyway; a mask is longer than what a very
		// short secret hides.
		if len(out) > 4*maxRuntimeLog {
			out = append(out[:0], out[len(out)-maxRuntimeLog:]...)
		}
	}
	return out
}

// runtimeLog is a container's log as it may leave the runner.
func (r *DockerRunner) runtimeLog(ctx context.Context, rec Record, c dockerContainer) ([]byte, error) {
	hidden, err := r.hiddenTexts(ctx, rec, c)
	if err != nil {
		return nil, err
	}
	text, err := r.readDockerLog(ctx, rec)
	if err != nil {
		return nil, err
	}
	// Before it is cut, so that no secret is cut in two.
	text = maskSecrets(text, hidden, !c.State.Running)
	if len(text) > maxRuntimeLog {
		text = text[len(text)-maxRuntimeLog:]
	}
	return append([]byte(nil), text...), nil
}

// RedactLogSecrets applies the runner's log masking to one complete excerpt.
// It covers overlapping values, multi-line secrets and their JSON forms.
func RedactLogSecrets(text string, values []string) string {
	return string(maskSecrets([]byte(text), secretTexts(values), true))
}
