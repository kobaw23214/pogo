package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const dots = "••••••"

func TestMaskReplacesEveryOccurrenceOfASecret(t *testing.T) {
	pem := "-----BEGIN KEY-----\nMIIEvQIBADANBg\nshort\nkqhkiG9w0BAQEF\n-----END KEY-----\n"
	for name, tc := range map[string]struct {
		secrets []string
		text    string
		want    string
	}{
		"none":                       {nil, "token=abc", "token=abc"},
		"absent":                     {[]string{"hunter2"}, "nothing here", "nothing here"},
		"one":                        {[]string{"hunter2"}, "pw=hunter2;", "pw=" + dots + ";"},
		"several times":              {[]string{"hunter2"}, "hunter2 hunter2\nhunter2", dots + " " + dots + "\n" + dots},
		"side by side":               {[]string{"hunter2"}, "hunter2hunter2", dots},
		"several values":             {[]string{"alpha", "beta"}, "alpha/beta/gamma", dots + "/" + dots + "/gamma"},
		"one inside another":         {[]string{"secret", "my-secret-key"}, "my-secret-key secret", dots + " " + dots},
		"overlapping":                {[]string{"abcd", "cdef"}, "xabcdefx", "x" + dots + "x"},
		"overlapping itself":         {[]string{"aba"}, "xababax", "x" + dots + "x"},
		"longest at the same place":  {[]string{"abc", "abcdef"}, "abcdefg abcx", dots + "g " + dots + "x"},
		"not across lines":           {[]string{"hunter2"}, "hunt\ner2", "hunt\ner2"},
		"short":                      {[]string{"7"}, "17 of 70", "1" + dots + " of " + dots + "0"},
		"not ASCII":                  {[]string{"口令"}, "我的口令是口令", "我的" + dots + "是" + dots},
		"empty and blank are not":    {[]string{"", " ", "\n\t"}, "a b\n\tc", "a b\n\tc"},
		"printed without its spaces": {[]string{"  token-123\n"}, "got token-123.", "got " + dots + "."},
		"lines of a long value":      {[]string{pem}, "key: kqhkiG9w0BAQEF, short", "key: " + dots + ", short"},
		"the whole long value":       {[]string{pem}, "<" + pem + ">", "<" + dots + ">"},
		"inside JSON":                {[]string{`a"b\c`}, `{"v":"a\"b\\c"}`, `{"v":"` + dots + `"}`},
		"line break inside JSON":     {[]string{"one\ntwo<&>"}, `{"v":"one\ntwo<&>"}`, `{"v":"` + dots + `"}`},
		"Go and Java escapes":        {[]string{"a<b&c"}, `{"v":"a<b&c"}`, `{"v":"` + dots + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			values := secretTexts(tc.secrets)
			if got := string(maskSecrets([]byte(tc.text), values, true)); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// What a reader was shown never changes, and no part of a secret is shown while
// the rest of it is still to come.
func TestMaskOfAGrowingLogIsStableAndNeverShowsHalfASecret(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	alphabet := "ab\nc"
	word := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = alphabet[random.Intn(len(alphabet))]
		}
		return string(b)
	}
	for round := 0; round < 400; round++ {
		var secrets []string
		for i := 0; i <= random.Intn(3); i++ {
			secrets = append(secrets, word(2+random.Intn(5)))
		}
		values := secretTexts(secrets)
		text := word(random.Intn(40))
		full := maskSecrets([]byte(text), values, true)
		for _, v := range values {
			if bytes.Contains(full, v) {
				t.Fatalf("secrets %q text %q: %q is still there", secrets, text, v)
			}
		}
		for cut := 0; cut <= len(text); cut++ {
			part := maskSecrets([]byte(text[:cut]), values, false)
			if !bytes.HasPrefix(full, part) {
				t.Fatalf("secrets %q text %q: after %d bytes %q, later %q", secrets, text, cut, part, full)
			}
		}
	}
}

func TestMaskStaysBoundedForAnAbsurdSecret(t *testing.T) {
	text := bytes.Repeat([]byte("ab"), 6<<20)
	started := time.Now()
	got := maskSecrets(text, secretTexts([]string{"a"}), true)
	if len(got) > 8*maxRuntimeLog || !bytes.HasSuffix(got, []byte(dots+"b")) {
		t.Fatalf("%d bytes", len(got))
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Fatalf("took %s", elapsed)
	}
}

func startWithSecrets(t *testing.T, r *DockerRunner, rec Record, secrets map[string]string) Record {
	t.Helper()
	instance, err := r.Start(context.Background(), Launch{Record: rec, Archive: jarArchive(t), Secrets: secrets})
	if err != nil {
		t.Fatal(err)
	}
	rec.Instance = instance
	return rec
}

// stateFiles is everything the runner keeps on its own disk.
func stateFiles(t *testing.T, r *DockerRunner) string {
	t.Helper()
	var all strings.Builder
	entries, err := os.ReadDir(r.opts.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(r.opts.StateDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		all.WriteString(entry.Name())
		all.Write(data)
		// Stored text may be encoded, as the stopped log is.
		var log stoppedLog
		if json.Unmarshal(data, &log) == nil {
			all.Write(log.Text)
		}
	}
	return all.String()
}

func TestSecretsGoToTheControlVolumeAndNowhereElse(t *testing.T) {
	const value = "s3cr3t-<&>-\"值\""
	r, f := newServiceRunner(t)
	rec := javaRecord()
	rec.Spec.Secrets = []string{"API_TOKEN", "UNSET"}
	recorder := recordDocker(r)
	rec = startWithSecrets(t, r, rec, map[string]string{"API_TOKEN": value, "EMPTY": ""})
	name, _, _, _, _ := r.names(rec)
	f.mu.Lock()
	stored := f.containers[name].Files["/run/pogo-control"]["secrets.json"]
	mode := f.containers[name].Modes["/run/pogo-control/secrets.json"]
	labels := fmt.Sprint(f.containers[name].Labels, f.volumes, f.networks)
	f.mu.Unlock()
	var written map[string]string
	if err := json.Unmarshal(stored, &written); err != nil || written["API_TOKEN"] != value || len(written) != 2 {
		t.Fatalf("control volume: %v %v", written, err)
	}
	if mode != "400 0:0" {
		t.Fatalf("secrets.json is %s, only root may read it", mode)
	}
	if controlJSON(t, r, f, rec, "config.json")["secrets"] != true {
		t.Fatal("the supervisor would not read the secrets")
	}
	encoded, _ := json.Marshal(value)
	places := 0
	for _, line := range recorder.take() {
		if !strings.Contains(line, value) && !strings.Contains(line, strings.Trim(string(encoded), `"`)) && !strings.Contains(line, "s3cr3t") {
			continue
		}
		places++
		if !strings.HasPrefix(line, "PUT /v1.48/containers/"+name+"/archive?") || !strings.Contains(line, "path=%2Frun%2Fpogo-control ") {
			t.Errorf("secret sent to Docker in %.120s", line)
		}
	}
	if places != 1 {
		t.Errorf("secret sent %d times", places)
	}
	if strings.Contains(labels, "s3cr3t") {
		t.Error("secret in a label")
	}
	// Replayed starts, renewals and the stopped log keep nothing either.
	f.mu.Lock()
	f.log = "connecting with " + value + "\n"
	f.mu.Unlock()
	startWithSecrets(t, r, rec, map[string]string{"API_TOKEN": value})
	rec.LeaseExpiresAt = time.Now().Add(time.Hour)
	if err := r.Renew(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if err := r.ReconcileOwned(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.ReconcileStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stateFiles(t, r), "s3cr3t") {
		t.Fatal("secret in the runner's state directory")
	}
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if kept := stateFiles(t, r); strings.Contains(kept, "s3cr3t") || !strings.Contains(kept, "connecting with "+dots) {
		t.Fatal("stopped log keeps the secret")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for volume := range f.volumes {
		if strings.HasSuffix(volume, "-ctl") {
			t.Fatal("the volume with the secrets outlived the generation")
		}
	}
}

func TestLogsHideSecretsWhileRunningAfterARunnerRestartAndWhenStopped(t *testing.T) {
	const value = "correct-horse"
	r, f := newServiceRunner(t)
	rec := startWithSecrets(t, r, javaRecord(), map[string]string{"PASSWORD": value})
	// A cursor is tied to the first 64 bytes of a log, so it needs that many.
	banner := strings.Repeat("=", 80) + "\n"
	f.mu.Lock()
	f.log = banner + "a=" + value + "\nb=" + value + value + "\nc=correct-"
	f.mu.Unlock()
	read := func(r *DockerRunner, limit int) string {
		t.Helper()
		text, cursor := "", ""
		for i := 0; i < 1000; i++ {
			page, err := r.Logs(context.Background(), rec, cursor, limit)
			if err != nil {
				t.Fatal(err)
			}
			text += page.Text
			if page.NextCursor == cursor {
				return text
			}
			cursor = page.NextCursor
		}
		t.Fatal("log never ends")
		return ""
	}
	// The end may be the beginning of the secret: it waits for the rest.
	want := banner + "a=" + dots + "\nb=" + dots + "\nc="
	// A second runner knows nothing but what is in the control volume.
	restarted, err := NewDockerRunner(r.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	for _, runner := range []*DockerRunner{r, restarted} {
		for _, limit := range []int{1 << 10, 7, 4} {
			if got := read(runner, limit); got != want {
				t.Fatalf("limit %d: %q", limit, got)
			}
		}
	}
	page, err := r.Logs(context.Background(), rec, "", 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.log += "horse\nd\n"
	f.mu.Unlock()
	next, err := r.Logs(context.Background(), rec, page.NextCursor, 1<<10)
	if err != nil || next.Text != dots+"\nd\n" || next.Truncated {
		t.Fatalf("continued with %q %v", next.Text, err)
	}
	if err := r.Stop(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if got := read(restarted, 1<<10); got != want+dots+"\nd\n" {
		t.Fatalf("stopped log %q", got)
	}
}

// Without the values to hide there is no log to show, but a service can still
// be stopped.
func TestLogsAreWithheldWhenTheSecretsCannotBeRead(t *testing.T) {
	for _, failure := range []string{"docker", "damaged"} {
		t.Run(failure, func(t *testing.T) {
			r, f := newServiceRunner(t)
			rec := startWithSecrets(t, r, javaRecord(), map[string]string{"PASSWORD": "correct-horse"})
			name, _, _, _, _ := r.names(rec)
			f.mu.Lock()
			f.log = "pw correct-horse\n"
			if failure == "docker" {
				f.archiveReadErr = 500
			} else {
				f.containers[name].Files["/run/pogo-control"]["secrets.json"] = []byte(`{"PASSWORD":`)
			}
			f.mu.Unlock()
			page, err := r.Logs(context.Background(), rec, "", 64)
			requireCode(t, err, "LOG_UNAVAILABLE")
			if page.Text != "" || strings.Contains(err.Error(), "correct-horse") {
				t.Fatal("unmasked log returned")
			}
			if err := r.Stop(context.Background(), rec); err != nil {
				t.Fatal(err)
			}
			page, err = r.Logs(context.Background(), rec, "", 1<<10)
			if err != nil || strings.Contains(page.Text, "correct-horse") || !strings.Contains(page.Text, "withheld") {
				t.Fatalf("stopped log %q %v", page.Text, err)
			}
			if strings.Contains(stateFiles(t, r), "correct-horse") {
				t.Fatal("unmasked log on disk")
			}
		})
	}
	t.Run("never written", func(t *testing.T) {
		// A start that failed before the control files: the application never
		// ran, so its log, if any, cannot contain them.
		r, f := newServiceRunner(t)
		rec := startWithSecrets(t, r, javaRecord(), map[string]string{"PASSWORD": "correct-horse"})
		name, _, _, _, _ := r.names(rec)
		f.mu.Lock()
		delete(f.containers[name].Files["/run/pogo-control"], "secrets.json")
		f.mu.Unlock()
		if _, err := r.Logs(context.Background(), rec, "", 64); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSecretsAreCheckedLikeOtherVariablesAndNeverQuoted(t *testing.T) {
	for name, secrets := range map[string]map[string]string{
		"name":            {"API TOKEN": "sensitive"},
		"platform":        {"PORT": "sensitive"},
		"profile's port":  {"SERVER_PORT": "sensitive"},
		"NUL":             {"A": "sensitive\x00"},
		"not text":        {"A": "sensitive\xff"},
		"too large":       {"A": "sensitive" + strings.Repeat("x", 64<<10)},
		"too many":        manySecrets(200, "sensitive"),
		"too large a set": manySecrets(20, "sensitive"+strings.Repeat("x", 60<<10)),
	} {
		t.Run(name, func(t *testing.T) {
			r, f := newServiceRunner(t)
			_, err := r.Start(context.Background(), Launch{Record: javaRecord(), Archive: jarArchive(t), Secrets: secrets})
			requireCode(t, err, "INVALID_ARGUMENT")
			if strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("the refusal quotes a secret: %.100s", err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.creates != 0 {
				t.Fatal("created a container")
			}
		})
	}
}

func manySecrets(n int, value string) map[string]string {
	secrets := map[string]string{}
	for i := 0; i < n; i++ {
		secrets[fmt.Sprintf("SECRET_%d", i)] = value
	}
	return secrets
}

func TestRunnerOffersSecrets(t *testing.T) {
	r, _ := newServiceRunner(t)
	capabilities, err := r.Capabilities(context.Background())
	if err != nil || !capabilities.Has(FeatureSecretsFile) {
		t.Fatal(capabilities.Features, err)
	}
}
