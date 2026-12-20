package webservice

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/webegress"
)

type runnerRPCRequest struct {
	Record Record  `json:"record"`
	Launch *Launch `json:"launch,omitempty"`
	Cursor string  `json:"cursor,omitempty"`
	Limit  int     `json:"limit,omitempty"`
	// Run is which run of a service logs reads; none is the current one. Only
	// a runner with FeatureLogRuns is sent another, as an older one refuses
	// what it does not know.
	Run string `json:"run,omitempty"`
	// Lines and Before read logs from the end of the run (LogRead); only a
	// runner with FeatureLogTail is sent them, for the same reason.
	Lines  int    `json:"lines,omitempty"`
	Before string `json:"before,omitempty"`
	runnerRPCBuild
	BackupID string `json:"backup_id,omitempty"`
}

// runnerRPCBackup is what the requests about backups of data have.
type runnerRPCBackup struct {
	Record   Record `json:"record"`
	BackupID string `json:"backup_id,omitempty"`
}

// interruptible is what is sent, which who receives it can stop waiting for: a
// sender that has nothing more for a while keeps nobody that calls it off.
type interruptible struct {
	io.Reader
	w http.ResponseWriter
}

func (i interruptible) Interrupt() { _ = http.NewResponseController(i.w).SetReadDeadline(time.Now()) }

// runnerRPCBuild is what the requests about builds have.
type runnerRPCBuild struct {
	Build   *BuildRequest `json:"build,omitempty"`
	BuildID string        `json:"build_id,omitempty"`
	Step    int           `json:"step,omitempty"`
	Owner   string        `json:"owner,omitempty"`
	Digest  string        `json:"digest,omitempty"`
}

var (
	_ Builder        = (*RunnerRPCClient)(nil)
	_ ArtifactLister = (*RunnerRPCClient)(nil)
	_ ArtifactReader = (*RunnerRPCClient)(nil)
	_ DataBackuper   = (*RunnerRPCClient)(nil)
)

type runnerRPCResponse struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// NewRunnerRPCHandler is a private control API, not a model-facing tool/API.
// Deployment must bind it only to the control network and protect its token.
func NewRunnerRPCHandler(runner Runner, token string) http.Handler {
	return runnerRPCHandler(runner, token, streamStall)
}

func runnerRPCHandler(runner Runner, token string, stall time.Duration) http.Handler {
	active := make(chan struct{}, 8)
	uploads := make(chan struct{}, 4) // which take long
	streams := make(chan struct{}, maxTreeStreams)
	copies := make(chan struct{}, maxDataCopies)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		respond := func(status int, result any, err error) {
			var response runnerRPCResponse
			if err != nil {
				var typed *Error
				if errors.As(err, &typed) {
					response.Error = typed
				} else {
					response.Error = &Error{Code: "RUNNER_UNAVAILABLE", Message: "runner operation was not confirmed", Retryable: true}
				}
			} else {
				response.Result, _ = json.Marshal(result)
			}
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(response)
		}
		if runner == nil || len(token) < 32 {
			respond(503, nil, Fail("FEATURE_DISABLED", "runner configuration is unavailable"))
			return
		}
		provided := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
			respond(401, nil, Fail("PERMISSION_DENIED", "runner authentication required"))
			return
		}
		// receive has what is sent taken in.
		receive := func(kind, what string, within time.Duration, take func(io.Reader) (any, error)) {
			if r.Header.Get("Content-Type") != kind {
				respond(400, nil, Fail("INVALID_REQUEST", "the "+what+" must be a tar stream"))
				return
			}
			select {
			case uploads <- struct{}{}:
				defer func() { <-uploads }()
			default:
				respond(429, nil, &Error{Code: "RUNNER_CAPACITY", Message: "too many " + what + "s are being received", Retryable: true})
				return
			}
			// A sender that stops sending does not keep its place for ever.
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(within))
			result, err := take(r.Body)
			// Of what was refused early the rest is still on its way. Who is sending it
			// reads the answer only after that.
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxDiscarded))
			if err != nil {
				respond(409, nil, err)
				return
			}
			respond(200, result, nil)
		}
		if id, ok := strings.CutPrefix(r.URL.Path, "/v1/runner/build-source/"); ok && r.Method == "PUT" {
			builder, ok := runner.(Builder)
			if !ok {
				respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
				return
			}
			receive("application/x-tar", "source", sourceTransfer, func(body io.Reader) (any, error) {
				return builder.PutBuildSource(r.Context(), id, body)
			})
			return
		}
		if r.URL.Path == "/v1/runner/data-backup-receive" && r.Method == "PUT" {
			backuper, ok := runner.(DataBackuper)
			if !ok {
				respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
				return
			}
			receive(backupUpload, "backup", backupTransfer, func(body io.Reader) (any, error) {
				content := bufio.NewReaderSize(body, maxBackupHead)
				line, err := content.ReadSlice('\n')
				var head runnerRPCBackup
				var extra any
				decoder := json.NewDecoder(bytes.NewReader(line))
				decoder.DisallowUnknownFields()
				if err != nil || decoder.Decode(&head) != nil || decoder.Decode(&extra) != io.EOF {
					return nil, Fail("INVALID_REQUEST", "invalid runner request")
				}
				return backuper.ReceiveDataBackup(r.Context(), head.Record, head.BackupID, interruptible{content, w})
			})
			return
		}
		if r.Method != "POST" || !strings.HasPrefix(r.URL.Path, "/v1/runner/") {
			respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
			return
		}
		action := strings.TrimPrefix(r.URL.Path, "/v1/runner/")
		switch action {
		case "preflight", "profiles", "start", "inspect", "stop", "renew", "logs", "delete-data":
		case "build-create", "build-status", "build-logs", "build-reports", "build-cancel", "artifact-delete":
			if _, ok := runner.(Builder); !ok {
				respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
				return
			}
		case "preview-cache-clear":
			if _, ok := runner.(PreviewCacheCleaner); !ok {
				respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
				return
			}
		case "artifact-list":
			if _, ok := runner.(ArtifactLister); !ok {
				respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
				return
			}
		case "artifact-content":
			if _, ok := runner.(ArtifactReader); !ok {
				respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
				return
			}
		case "data-backup", "data-backup-list", "data-backup-content", "data-backup-restore", "data-backup-delete":
			if _, ok := runner.(DataBackuper); !ok {
				respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
				return
			}
		case "egress-log", "egress-health":
			if _, ok := runner.(EgressLogger); !ok {
				respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
				return
			}
		case "capabilities":
			// A runner without a registry answers as one that predates it.
			if _, ok := runner.(CapabilityRunner); ok {
				break
			}
			fallthrough
		default:
			respond(404, nil, Fail("NOT_FOUND", "unknown runner operation"))
			return
		}
		places, full := active, Fail("RUNNER_CAPACITY", "runner control requests are at capacity")
		switch action {
		case "artifact-content", "data-backup-content":
			places, full = streams, &Error{Code: "RUNNER_CAPACITY", Message: "too much is being read from the runner", Retryable: true}
		case "data-backup", "data-backup-restore":
			places, full = copies, &Error{Code: "RUNNER_CAPACITY", Message: "too much data is being copied", Retryable: true}
		}
		select {
		case places <- struct{}{}:
			defer func() { <-places }()
		default:
			respond(429, nil, full)
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 80<<20))
		decoder.DisallowUnknownFields()
		var input runnerRPCRequest
		if decoder.Decode(&input) != nil {
			respond(400, nil, Fail("INVALID_REQUEST", "invalid runner request"))
			return
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			respond(400, nil, Fail("INVALID_REQUEST", "runner request has trailing data"))
			return
		}
		var result any
		var content io.ReadCloser
		var err error
		switch action {
		case "preflight":
			err = runner.Preflight(r.Context())
		case "profiles":
			if provider, ok := runner.(interface {
				Profiles(context.Context) ([]string, error)
			}); ok {
				result, err = provider.Profiles(r.Context())
			} else {
				result = []string{profilePython}
			}
		case "capabilities":
			result, err = runner.(CapabilityRunner).Capabilities(r.Context())
		case "start":
			if input.Launch == nil {
				err = Fail("INVALID_REQUEST", "launch is required")
			} else {
				result, err = runner.Start(r.Context(), *input.Launch)
			}
		case "inspect":
			result, err = runner.Inspect(r.Context(), input.Record)
		case "stop":
			err = runner.Stop(r.Context(), input.Record)
		case "renew":
			err = runner.Renew(r.Context(), input.Record)
		case "logs":
			if tail, ok := runner.(TailLogger); ok && (input.Lines != 0 || input.Before != "") {
				which := input.Run
				if which == "" {
					which = LogRunCurrent
				}
				result, err = tail.ReadLogs(r.Context(), input.Record, LogRead{Run: which, Cursor: input.Cursor, Before: input.Before, Lines: input.Lines, Limit: input.Limit})
			} else if input.Lines != 0 || input.Before != "" {
				err = Fail("INVALID_REQUEST", "this runner reads a log from its beginning")
			} else if runs, ok := runner.(RunLogger); ok && input.Run != "" {
				result, err = runs.RunLogs(r.Context(), input.Record, input.Run, input.Cursor, input.Limit)
			} else if input.Run != "" {
				err = Fail("INVALID_REQUEST", "this runner does not tell runs apart")
			} else {
				result, err = runner.Logs(r.Context(), input.Record, input.Cursor, input.Limit)
			}
		case "preview-cache-clear":
			err = runner.(PreviewCacheCleaner).ClearWorkspacePreviewCache(r.Context(), input.Record.Owner, input.Record.PreviewID)
		case "delete-data":
			err = runner.DeleteData(r.Context(), input.Record)
		case "build-create":
			if input.Build == nil {
				err = Fail("INVALID_REQUEST", "build is required")
			} else {
				result, err = runner.(Builder).CreateBuild(r.Context(), *input.Build)
			}
		case "build-status":
			result, err = runner.(Builder).BuildStatus(r.Context(), input.BuildID)
		case "build-logs":
			result, err = runner.(Builder).BuildLogs(r.Context(), input.BuildID, input.Step, input.Cursor, input.Limit)
		case "build-reports":
			result, err = runner.(Builder).BuildReports(r.Context(), input.BuildID)
		case "build-cancel":
			result, err = runner.(Builder).CancelBuild(r.Context(), input.BuildID)
		case "artifact-delete":
			err = runner.(Builder).DeleteArtifact(r.Context(), input.Owner, input.Digest)
		case "artifact-list":
			var page runnerRPCArtifacts
			page.Artifacts, page.Next, err = runner.(ArtifactLister).ListArtifacts(r.Context(), input.Owner, input.Cursor, input.Limit)
			result = page
		case "artifact-content":
			content, err = runner.(ArtifactReader).ReadArtifact(r.Context(), input.Owner, input.Digest)
		case "data-backup":
			result, err = runner.(DataBackuper).BackupData(r.Context(), input.Record, input.BackupID)
		case "data-backup-list":
			result, err = runner.(DataBackuper).DataBackups(r.Context(), input.Record)
		case "data-backup-content":
			content, err = runner.(DataBackuper).ReadDataBackup(r.Context(), input.Record, input.BackupID)
		case "data-backup-restore":
			err = runner.(DataBackuper).RestoreData(r.Context(), input.Record, input.BackupID)
		case "data-backup-delete":
			err = runner.(DataBackuper).DeleteDataBackup(r.Context(), input.Record, input.BackupID)
		case "egress-log":
			result, err = runner.(EgressLogger).EgressLog(r.Context(), input.Record, input.Limit)
		case "egress-health":
			result, err = runner.(EgressLogger).EgressHealth(r.Context())
		}
		if err != nil {
			respond(409, nil, err)
			return
		}
		if content != nil {
			sendStream(w, content, stall)
			return
		}
		respond(200, result, nil)
	})
}

const (
	maxTreeStreams = 4
	streamStall    = 2 * time.Minute // that somebody may take to read what was sent

	// streamTrailer says after a stream that it is whole, or why it is not.
	streamTrailer = "Pogo-Stream"
	streamWhole   = "whole"
	streamDigest  = "Pogo-Digest" // a header, if what sends the stream has one

	maxDataCopies = 4
	maxBackupHead = 1 << 20 // a record
	// What is about the backup is sent before it, as a line of JSON.
	backupUpload = "application/vnd.pogo.data-backup"
)

// sendStream sends an archive. What was sent of one that cannot be sent to its
// end is not to be taken for the whole: that is said after it or, if there is
// nothing to be said, the connection is cut.
func sendStream(w http.ResponseWriter, content io.ReadCloser, stall time.Duration) {
	defer content.Close()
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Trailer", streamTrailer)
	if c, ok := content.(interface{ Digest() string }); ok {
		w.Header().Set(streamDigest, c.Digest())
	}
	control := http.NewResponseController(w)
	_ = control.Flush() // it has begun, however long the first of it takes
	for buffer := make([]byte, 128<<10); ; {
		n, err := content.Read(buffer)
		if n > 0 {
			// Who stops reading does not keep its place for ever.
			_ = control.SetWriteDeadline(time.Now().Add(stall))
			if _, err := w.Write(buffer[:n]); err != nil {
				panic(http.ErrAbortHandler)
			}
		}
		if err == io.EOF {
			w.Header().Set(streamTrailer, streamWhole)
			return
		}
		var typed *Error
		if errors.As(err, &typed) {
			data, _ := json.Marshal(typed)
			w.Header().Set(streamTrailer, base64.StdEncoding.EncodeToString(data))
			return
		}
		if err != nil {
			log.Printf("web runner: a stream broke off: %v", err)
			panic(http.ErrAbortHandler)
		}
	}
}

const (
	maxDiscarded     = 512 << 20
	maxRPCResult     = 1 << 20
	maxReportsResult = 16 << 20 // base64, and the names
	maxListResult    = 8 << 20  // of owners as long as they may be
)

type runnerRPCArtifacts struct {
	Artifacts []StoredArtifact `json:"artifacts"`
	Next      string           `json:"next"`
}

type RunnerRPCClient struct {
	endpoint, token string
	client          *http.Client
	stream          *http.Client // for what takes long: the caller's context is its limit
	// noEgress: the runner's last answer about its features did not name
	// FeatureEgress. Such a runner, from before it, reads requests strictly and
	// refuses a record that says where its service may reach outside; the
	// records it is sent leave that out (forRunner). Until it has answered,
	// records go as they are.
	noEgress atomic.Bool
}

func NewRunnerRPCClient(endpoint, token string) (*RunnerRPCClient, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(token) < 32 {
		return nil, Fail("INVALID_RUNNER_CONFIG", "valid private runner endpoint and token are required")
	}
	transport := &http.Transport{Proxy: nil}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &RunnerRPCClient{endpoint: strings.TrimRight(endpoint, "/"), token: token, client: &http.Client{Transport: transport, Timeout: 2 * time.Minute, CheckRedirect: noRedirect}, stream: &http.Client{Transport: transport, CheckRedirect: noRedirect}}, nil
}

// forRunner is a request as the runner can read it (noEgress). A start is sent
// as it is: the Manager asks for egress only of a runner that has it, and one
// that turns out not to refuses the start rather than run the service without
// what its record says. Any other request is about a record that may be from
// when the runner was a newer one: without the field, a runner from before it
// still stops, inspects and deletes what it has; what has a container that a
// newer runner made with egress is refused either way.
func (c *RunnerRPCClient) forRunner(input any) any {
	if !c.noEgress.Load() {
		return input
	}
	switch request := input.(type) {
	case runnerRPCRequest:
		request.Record.Runtime.Egress = ""
		return request
	case runnerRPCBackup:
		request.Record.Runtime.Egress = ""
		return request
	}
	return input
}

func (c *RunnerRPCClient) call(ctx context.Context, action string, input any, out any) error {
	b, err := json.Marshal(c.forRunner(input))
	if err != nil {
		return err
	}
	limit := int64(maxRPCResult)
	switch action {
	case "build-reports":
		limit = maxReportsResult
	case "artifact-list":
		limit = maxListResult
	}
	client := c.client
	if action == "data-backup" || action == "data-backup-restore" {
		client = c.stream
	}
	return c.send(ctx, client, "POST", action, bytes.NewReader(b), "application/json", limit, out)
}

func (c *RunnerRPCClient) send(ctx context.Context, client *http.Client, method, action string, content io.Reader, kind string, limit int64, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+"/v1/runner/"+action, content)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", kind)
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := client.Do(req)
	if err != nil {
		return Fail("RUNNER_UNAVAILABLE", "runner connection failed")
	}
	defer res.Body.Close()
	var body runnerRPCResponse
	if err := body.read(res, limit); err != nil {
		return err
	}
	if out != nil {
		if err := json.Unmarshal(body.Result, out); err != nil {
			return Fail("RUNNER_UNAVAILABLE", "invalid runner result")
		}
	}
	return nil
}

func (body *runnerRPCResponse) read(res *http.Response, limit int64) error {
	if json.NewDecoder(io.LimitReader(res.Body, limit)).Decode(body) != nil {
		return Fail("RUNNER_UNAVAILABLE", "invalid runner response")
	}
	if body.Error != nil {
		return body.Error
	}
	if res.StatusCode != 200 {
		return Fail("RUNNER_UNAVAILABLE", "runner request rejected")
	}
	return nil
}

// open asks for a stream. The context is its only limit.
func (c *RunnerRPCClient) open(ctx context.Context, action string, input any) (*http.Response, error) {
	data, err := json.Marshal(c.forRunner(input))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.endpoint+"/v1/runner/"+action, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.stream.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{Code: "RUNNER_UNAVAILABLE", Message: "runner connection failed", Retryable: true}
	}
	if res.StatusCode == 200 && res.Header.Get("Content-Type") == "application/x-tar" {
		return res, nil
	}
	defer res.Body.Close()
	var body runnerRPCResponse
	if err := body.read(res, maxRPCResult); err != nil {
		return nil, err
	}
	return nil, Fail("RUNNER_UNAVAILABLE", "invalid runner response")
}

func (c *RunnerRPCClient) Preflight(ctx context.Context) error {
	return c.call(ctx, "preflight", runnerRPCRequest{}, nil)
}

func (c *RunnerRPCClient) Profiles(ctx context.Context) ([]string, error) {
	var profiles []string
	err := c.call(ctx, "profiles", runnerRPCRequest{}, &profiles)
	return profiles, err
}

// Capabilities fails with NOT_FOUND on a runner that predates the registry. The
// caller then has no feature to use and falls back to Profiles. What the runner
// says of FeatureEgress is kept for what it is sent (forRunner).
func (c *RunnerRPCClient) Capabilities(ctx context.Context) (Capabilities, error) {
	var v Capabilities
	err := c.call(ctx, "capabilities", runnerRPCRequest{}, &v)
	var refused *Error
	switch {
	case err == nil:
		c.noEgress.Store(!v.Has(FeatureEgress))
	case errors.As(err, &refused) && refused.Code == "NOT_FOUND":
		c.noEgress.Store(true)
	}
	return v, err
}
func (c *RunnerRPCClient) Start(ctx context.Context, l Launch) (Instance, error) {
	var v Instance
	err := c.call(ctx, "start", runnerRPCRequest{Launch: &l}, &v)
	return v, err
}
func (c *RunnerRPCClient) Inspect(ctx context.Context, r Record) (RuntimeStatus, error) {
	var v RuntimeStatus
	err := c.call(ctx, "inspect", runnerRPCRequest{Record: r}, &v)
	return v, err
}
func (c *RunnerRPCClient) Stop(ctx context.Context, r Record) error {
	return c.call(ctx, "stop", runnerRPCRequest{Record: r}, nil)
}
func (c *RunnerRPCClient) Renew(ctx context.Context, r Record) error {
	return c.call(ctx, "renew", runnerRPCRequest{Record: r}, nil)
}
func (c *RunnerRPCClient) Logs(ctx context.Context, r Record, cursor string, limit int) (LogPage, error) {
	return c.RunLogs(ctx, r, LogRunCurrent, cursor, limit)
}

// RunLogs asks for the current run as Logs always did, without naming it.
func (c *RunnerRPCClient) RunLogs(ctx context.Context, r Record, which, cursor string, limit int) (LogPage, error) {
	if which == LogRunCurrent {
		which = ""
	}
	var v LogPage
	err := c.call(ctx, "logs", runnerRPCRequest{Record: r, Cursor: cursor, Limit: limit, Run: which}, &v)
	return v, err
}

// ReadLogs asks a runner with FeatureLogTail for a page read from the end of a
// run; without lines it is RunLogs.
func (c *RunnerRPCClient) ReadLogs(ctx context.Context, r Record, read LogRead) (LogPage, error) {
	which := read.Run
	if which == LogRunCurrent {
		which = ""
	}
	var v LogPage
	err := c.call(ctx, "logs", runnerRPCRequest{Record: r, Cursor: read.Cursor, Limit: read.Limit, Run: which, Lines: read.Lines, Before: read.Before}, &v)
	return v, err
}
func (c *RunnerRPCClient) DeleteData(ctx context.Context, r Record) error {
	return c.call(ctx, "delete-data", runnerRPCRequest{Record: r}, nil)
}

// CreateBuild and the calls below fail with NOT_FOUND on a runner that does not
// build. Its Capabilities have no FeatureBuild.
func (c *RunnerRPCClient) CreateBuild(ctx context.Context, req BuildRequest) (Build, error) {
	var v Build
	err := c.call(ctx, "build-create", runnerRPCBuild{Build: &req}, &v)
	return v, err
}

// PutBuildSource may take minutes; the context is its only limit. If reading the
// source fails, that error is returned. After any error the source may still be
// read from once.
func (c *RunnerRPCClient) PutBuildSource(ctx context.Context, buildID string, source io.Reader) (SourceReceipt, error) {
	var v SourceReceipt
	err := c.put(ctx, "build-source/"+url.PathEscape(buildID), "application/x-tar", source, &v)
	return v, err
}

func (c *RunnerRPCClient) put(ctx context.Context, action, kind string, source io.Reader, out any) error {
	// An HTTP request that is cancelled waits for a read of its body to return.
	// This one returns, whatever the source does.
	reading, writing := io.Pipe()
	defer reading.Close()
	stop := context.AfterFunc(ctx, func() { _ = reading.CloseWithError(ctx.Err()) })
	defer stop()
	read := &watchedReader{r: source}
	ended := make(chan struct{})
	go func() {
		_, err := io.Copy(writing, read)
		close(ended)
		_ = writing.CloseWithError(err)
	}()
	err := c.send(ctx, c.stream, "PUT", action, reading, kind, maxRPCResult, out)
	if err != nil {
		select {
		case <-ended:
			if read.err != nil {
				return read.err
			}
		default:
		}
	}
	return err
}
func (c *RunnerRPCClient) BuildStatus(ctx context.Context, buildID string) (Build, error) {
	var v Build
	err := c.call(ctx, "build-status", runnerRPCBuild{BuildID: buildID}, &v)
	return v, err
}
func (c *RunnerRPCClient) BuildLogs(ctx context.Context, buildID string, step int, cursor string, limit int) (LogPage, error) {
	var v LogPage
	err := c.call(ctx, "build-logs", struct {
		runnerRPCBuild
		Cursor string `json:"cursor,omitempty"`
		Limit  int    `json:"limit,omitempty"`
	}{runnerRPCBuild{BuildID: buildID, Step: step}, cursor, limit}, &v)
	return v, err
}
func (c *RunnerRPCClient) BuildReports(ctx context.Context, buildID string) ([]ReportFile, error) {
	var v []ReportFile
	err := c.call(ctx, "build-reports", runnerRPCBuild{BuildID: buildID}, &v)
	return v, err
}

// CancelBuild waits a moment for a running build to end; the answer says
// whether it has.
func (c *RunnerRPCClient) CancelBuild(ctx context.Context, buildID string) (Build, error) {
	var v Build
	err := c.call(ctx, "build-cancel", runnerRPCBuild{BuildID: buildID}, &v)
	return v, err
}
func (c *RunnerRPCClient) DeleteArtifact(ctx context.Context, owner, digest string) error {
	return c.call(ctx, "artifact-delete", runnerRPCBuild{Owner: owner, Digest: digest}, nil)
}

// ListArtifacts fails with NOT_FOUND on a runner without FeatureArtifactList.
func (c *RunnerRPCClient) ListArtifacts(ctx context.Context, owner, cursor string, limit int) ([]StoredArtifact, string, error) {
	var page runnerRPCArtifacts
	err := c.call(ctx, "artifact-list", struct {
		runnerRPCBuild
		Cursor string `json:"cursor,omitempty"`
		Limit  int    `json:"limit,omitempty"`
	}{runnerRPCBuild{Owner: owner}, cursor, limit}, &page)
	return page.Artifacts, page.Next, err
}

// ReadArtifact fails with NOT_FOUND on a runner without FeatureArtifactContent.
// What is read has been found to be what the digest says before the archive ends.
func (c *RunnerRPCClient) ReadArtifact(ctx context.Context, owner, digest string) (io.ReadCloser, error) {
	res, err := c.open(ctx, "artifact-content", runnerRPCBuild{Owner: owner, Digest: digest})
	if err != nil {
		return nil, err
	}
	return checkStream(ctx, res, storedResult, digest), nil
}

// BackupData and the calls below fail with NOT_FOUND on a runner without
// FeatureDataBackup. This one, ReceiveDataBackup and RestoreData may take minutes;
// the context is their only limit.
func (c *RunnerRPCClient) BackupData(ctx context.Context, rec Record, id string) (DataBackup, error) {
	var v DataBackup
	err := c.call(ctx, "data-backup", runnerRPCBackup{rec, id}, &v)
	return v, err
}

// ReceiveDataBackup returns the error of reading the content, if that fails. After
// any error the content may still be read from once.
func (c *RunnerRPCClient) ReceiveDataBackup(ctx context.Context, rec Record, id string, content io.Reader) (DataBackup, error) {
	var v DataBackup
	head, err := json.Marshal(c.forRunner(runnerRPCBackup{rec, id}))
	if err != nil {
		return v, err
	}
	err = c.put(ctx, "data-backup-receive", backupUpload, io.MultiReader(bytes.NewReader(append(head, '\n')), content), &v)
	return v, err
}

// EgressHealth fails with NOT_FOUND on a runner without FeatureEgress.
func (c *RunnerRPCClient) EgressHealth(ctx context.Context) (webegress.Health, error) {
	var v webegress.Health
	err := c.call(ctx, "egress-health", runnerRPCRequest{}, &v)
	return v, err
}

// EgressLog fails with NOT_FOUND on a runner without FeatureEgress.
func (c *RunnerRPCClient) EgressLog(ctx context.Context, rec Record, limit int) (EgressLog, error) {
	var v EgressLog
	err := c.call(ctx, "egress-log", runnerRPCRequest{Record: rec, Limit: limit}, &v)
	return v, err
}

func (c *RunnerRPCClient) DataBackups(ctx context.Context, rec Record) ([]DataBackup, error) {
	var v []DataBackup
	err := c.call(ctx, "data-backup-list", runnerRPCBackup{Record: rec}, &v)
	return v, err
}

// ReadDataBackup streams a backup as ReadArtifact does a result.
func (c *RunnerRPCClient) ReadDataBackup(ctx context.Context, rec Record, id string) (io.ReadCloser, error) {
	res, err := c.open(ctx, "data-backup-content", runnerRPCBackup{rec, id})
	if err != nil {
		return nil, err
	}
	return checkStream(ctx, res, storedBackup, res.Header.Get(streamDigest)), nil
}

func (c *RunnerRPCClient) RestoreData(ctx context.Context, rec Record, id string) error {
	return c.call(ctx, "data-backup-restore", runnerRPCBackup{rec, id}, nil)
}

func (c *RunnerRPCClient) DeleteDataBackup(ctx context.Context, rec Record, id string) error {
	return c.call(ctx, "data-backup-delete", runnerRPCBackup{rec, id}, nil)
}

// checkedStream is a stream that does not end before it is found to be whole. Of
// an archive it holds back the end until then: who reads one does not look at
// what comes after it.
type checkedStream struct {
	ctx    context.Context
	res    *http.Response
	as     storedAs
	buffer []byte
	ready  int // of the buffer may be read
	err    error
	tee    *io.PipeWriter
	found  chan error
}

const archiveEnd = 1024 // bytes, of zeros

func checkStream(ctx context.Context, res *http.Response, as storedAs, digest string) *checkedStream {
	reading, writing := io.Pipe()
	s := &checkedStream{ctx: ctx, res: res, as: as, tee: writing, found: make(chan error, 1)}
	go func() {
		t, err := readTree(reading)
		if err == nil && t.digest() != digest {
			err = Fail(as.code, "what the runner has sent is not the "+as.name+" that was asked for")
		}
		_, _ = io.Copy(io.Discard, reading)
		s.found <- err
	}()
	return s
}

func (s *checkedStream) Read(p []byte) (int, error) {
	for s.ready == 0 {
		if s.err != nil {
			return 0, s.err
		}
		s.fill()
	}
	n := copy(p, s.buffer[:s.ready])
	s.buffer, s.ready = s.buffer[n:], s.ready-n
	return n, nil
}

func (s *checkedStream) fill() {
	s.buffer = append(make([]byte, 0, 64<<10), s.buffer...)
	n, err := s.res.Body.Read(s.buffer[len(s.buffer):cap(s.buffer)])
	_, _ = s.tee.Write(s.buffer[len(s.buffer) : len(s.buffer)+n])
	s.buffer = s.buffer[:len(s.buffer)+n]
	if err == nil {
		s.ready = max(0, len(s.buffer)-archiveEnd)
		return
	}
	_ = s.tee.Close()
	found := <-s.found
	said := s.res.Trailer.Get(streamTrailer)
	switch {
	case s.ctx.Err() != nil:
		s.err = s.ctx.Err()
	case err != io.EOF || said == "":
		s.err = &Error{Code: "RUNNER_UNAVAILABLE", Message: "what the runner was sending broke off", Retryable: true}
	case said != streamWhole:
		refusal := &Error{Code: "RUNNER_UNAVAILABLE", Message: "invalid runner response"}
		if data, err := base64.StdEncoding.DecodeString(said); err == nil {
			_ = json.Unmarshal(data, refusal)
		}
		s.err = refusal
	case found != nil:
		var typed *Error
		if s.err = found; !errors.As(found, &typed) {
			s.err = Fail(s.as.code, "what the runner has sent is no archive")
		}
	default:
		s.ready, s.err = len(s.buffer), io.EOF
	}
}

func (s *checkedStream) Close() error {
	s.buffer, s.ready = nil, 0
	if s.err == nil || s.err == io.EOF {
		s.err = errors.New("the stream was closed")
	}
	_ = s.tee.Close()
	return s.res.Body.Close()
}

// The actual container IDs change at each cutover. A working copy's build
// cache uses its stable ID and is removed when the logical lease ends.
func (c *RunnerRPCClient) ClearWorkspacePreviewCache(ctx context.Context, owner, id string) error {
	return c.call(ctx, "preview-cache-clear", runnerRPCRequest{Record: Record{Owner: owner, PreviewID: id}}, nil)
}
