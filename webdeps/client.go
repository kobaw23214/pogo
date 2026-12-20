package webdeps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// MinToken is the shortest token the management interface takes.
	MinToken = 32

	archiveMedia = "application/x-tar"
	maxAnswer    = 8 << 20
	// A connection test tries several things, each with its own limit.
	callTimeout = 90 * time.Second
)

// A Client manages the dependency proxy.
type Client struct {
	base      string
	tokenFile string
	client    *http.Client
	stream    *http.Client // for whole caches: the caller's context is its limit
}

// NewClient does not connect. The address is unix: and the absolute path of a
// socket, or http://host:port for a proxy that listens there; the token is read
// from its file with each request.
func NewClient(address, tokenFile string) (*Client, error) {
	if !filepath.IsAbs(tokenFile) {
		return nil, errors.New("webdeps: the token file must be an absolute path")
	}
	// A whole cache is sent only once the proxy has agreed to read it.
	transport := &http.Transport{Proxy: nil, MaxIdleConns: 4, IdleConnTimeout: time.Minute, ExpectContinueTimeout: 10 * time.Second}
	base := ""
	if socket, ok := strings.CutPrefix(address, "unix:"); ok {
		if !filepath.IsAbs(socket) {
			return nil, errors.New("webdeps: the address of a socket is unix: and an absolute path")
		}
		socket = filepath.Clean(socket) // also of unix:///path
		base = "http://pogo-web-deps"
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", socket)
		}
	} else {
		u, err := url.Parse(address)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
			return nil, errors.New("webdeps: the address must be unix:/path or http://host:port")
		}
		base = u.Scheme + "://" + u.Host
		transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	stay := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		base: base, tokenFile: tokenFile,
		client: &http.Client{Transport: transport, Timeout: callTimeout, CheckRedirect: stay},
		stream: &http.Client{Transport: transport, CheckRedirect: stay},
	}, nil
}

// ReadToken reads the token of the management interface from its file.
func ReadToken(file string) (string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if len(token) < MinToken || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("webdeps: the token file must have one token of at least 32 characters")
	}
	return token, nil
}

func unavailable(message string) *Error {
	return &Error{Code: CodeUnavailable, Message: message}
}

func (c *Client) send(ctx context.Context, client *http.Client, method, path string, body io.Reader, media string) (*http.Response, error) {
	token, err := ReadToken(c.tokenFile)
	if err != nil {
		return nil, unavailable("the token of the dependency proxy cannot be read")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if media != "" {
		req.Header.Set("Content-Type", media)
	}
	if media == archiveMedia {
		req.Header.Set("Expect", "100-continue")
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, unavailable("the dependency proxy does not answer")
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	defer res.Body.Close()
	var refusal struct {
		Error *Error `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(&refusal) != nil || refusal.Error == nil || refusal.Error.Code == "" {
		return nil, unavailable("the dependency proxy gave an answer that cannot be read")
	}
	if refusal.Error.Code == CodePermissionDenied {
		// Whoever asked is allowed to. It is the deployment that is wrong.
		return nil, unavailable("the dependency proxy does not take the token of this installation")
	}
	return nil, refusal.Error
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	media := ""
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, media = bytes.NewReader(data), "application/json"
	}
	res, err := c.send(ctx, c.client, method, path, body, media)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(out) != nil {
		return unavailable("the dependency proxy gave an answer that cannot be read")
	}
	return nil
}

func (c *Client) State(ctx context.Context) (State, error) {
	var v State
	err := c.call(ctx, http.MethodGet, "/v1/state", nil, &v)
	return v, err
}

// SetRepository replaces the settings of a kind and returns what they are now.
func (c *Client) SetRepository(ctx context.Context, kind Kind, settings RepositorySettings) (Repository, error) {
	var v Repository
	err := c.call(ctx, http.MethodPut, "/v1/repositories/"+url.PathEscape(string(kind)), settings, &v)
	return v, err
}

// TestRepository takes as long as the repository does, up to about half a
// minute. That the repository does not answer is not an error but a Check.
func (c *Client) TestRepository(ctx context.Context, kind Kind, test TestRequest) (Check, error) {
	var v Check
	err := c.call(ctx, http.MethodPost, "/v1/repositories/"+url.PathEscape(string(kind))+"/test", test, &v)
	return v, err
}

// Problems are the latest first. A client's address asks for those of one
// build only, and a time for those since then.
func (c *Client) Problems(ctx context.Context, client string, since time.Time) ([]Problem, error) {
	query := url.Values{}
	if client != "" {
		query.Set("client", client)
	}
	if !since.IsZero() {
		query.Set("since", since.UTC().Format(time.RFC3339Nano))
	}
	path := "/v1/problems"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	v := []Problem{}
	err := c.call(ctx, http.MethodGet, path, nil, &v)
	return v, err
}

// Versions says which versions of packages builds get whole from the cache and
// the base library. A proxy without FeatureVersions refuses it as NOT_FOUND.
func (c *Client) Versions(ctx context.Context, request VersionsRequest) (Versions, error) {
	var v Versions
	err := c.call(ctx, http.MethodPost, "/v1/versions", request, &v)
	return v, err
}

func (c *Client) Clean(ctx context.Context, request CleanRequest) (CleanResult, error) {
	var v CleanResult
	err := c.call(ctx, http.MethodPost, "/v1/cache/clean", request, &v)
	return v, err
}

// Export returns the cache as a tar stream, all of it or that of some kinds.
// The stream is whole only if it ends without an error.
func (c *Client) Export(ctx context.Context, scope string, kinds ...Kind) (io.ReadCloser, error) {
	query := url.Values{}
	if scope != "" {
		query.Set("scope", scope)
	}
	for _, kind := range kinds {
		query.Add("kind", string(kind))
	}
	path := "/v1/cache/export"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	res, err := c.send(ctx, c.stream, http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// Import adds what an export has. Nothing is added unless all of it is sound.
// If the archive cannot be read, that error is returned.
func (c *Client) Import(ctx context.Context, archive io.Reader, options ImportOptions) (ImportResult, error) {
	var v ImportResult
	// A request that has been answered goes on reading its body. Closing the
	// pipe ends that.
	reading, writing := io.Pipe()
	defer reading.Close()
	read := make(chan error, 1)
	go func() {
		_, err := io.Copy(writing, archive)
		_ = writing.CloseWithError(err)
		read <- err
	}()
	path := "/v1/cache/import"
	if query := options.query(); len(query) > 0 {
		path += "?" + query.Encode()
	}
	res, err := c.send(ctx, c.stream, http.MethodPost, path, reading, archiveMedia)
	if err != nil {
		select {
		case failed := <-read:
			if failed != nil && !errors.Is(failed, io.ErrClosedPipe) {
				return v, failed
			}
		default:
		}
		return v, err
	}
	defer res.Body.Close()
	if json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(&v) != nil {
		return v, unavailable("the dependency proxy gave an answer that cannot be read")
	}
	return v, nil
}

// query is how the management interface is told the options.
func (o ImportOptions) query() url.Values {
	query := url.Values{}
	if o.Base {
		query.Set("base", "1")
	}
	if o.Conflicts != "" {
		query.Set("conflicts", o.Conflicts)
	}
	// An older proxy ignores it, and refuses a local repository as an archive
	// that is not an export.
	if o.Summary {
		query.Set("summary", "1")
	}
	return query
}

// Review returns the import that waits for an administrator's choices, with its
// files. CodeNoReview if there is none.
func (c *Client) Review(ctx context.Context) (Review, error) {
	var v Review
	err := c.call(ctx, http.MethodGet, "/v1/cache/review", nil, &v)
	return v, err
}

// ReviewTexts returns both files of a conflict, if they are text.
func (c *Client) ReviewTexts(ctx context.Context, id, key string) (ReviewTexts, error) {
	var v ReviewTexts
	query := url.Values{"id": {id}, "key": {key}}
	err := c.call(ctx, http.MethodGet, "/v1/cache/review/texts?"+query.Encode(), nil, &v)
	return v, err
}

// Commit takes the import that waits, as the choices say.
func (c *Client) Commit(ctx context.Context, choices ReviewChoices) (ImportResult, error) {
	var v ImportResult
	err := c.call(ctx, http.MethodPost, "/v1/cache/review/commit", choices, &v)
	return v, err
}

// Discard lets go of the import that waits: nothing of it is taken.
func (c *Client) Discard(ctx context.Context, id string) error {
	var v struct{}
	return c.call(ctx, http.MethodDelete, "/v1/cache/review?"+url.Values{"id": {id}}.Encode(), nil, &v)
}

// PlanFill says what a fill of these files would get, without getting anything.
func (c *Client) PlanFill(ctx context.Context, request FillRequest) (FillPlan, error) {
	var v FillPlan
	err := c.call(ctx, http.MethodPost, "/v1/fill/plan", request, &v)
	return v, err
}

// StartFill begins a fill, in place of the last one. CodeBusy while one goes on.
func (c *Client) StartFill(ctx context.Context, request FillRequest) (Fill, error) {
	var v Fill
	err := c.call(ctx, http.MethodPost, "/v1/fill", request, &v)
	return v, err
}

// Fill is the fill that goes on, or the last one. CodeNoFill if there was none.
func (c *Client) Fill(ctx context.Context) (Fill, error) {
	var v Fill
	err := c.call(ctx, http.MethodGet, "/v1/fill", nil, &v)
	return v, err
}

// StopFill ends the fill that goes on. What it got stays, and can be exported.
func (c *Client) StopFill(ctx context.Context) (Fill, error) {
	var v Fill
	err := c.call(ctx, http.MethodPost, "/v1/fill/stop", struct{}{}, &v)
	return v, err
}

// ExportFill returns what the last fill got, and what it found there, as an
// exported cache. The stream is whole only if it ends without an error.
func (c *Client) ExportFill(ctx context.Context) (io.ReadCloser, error) {
	res, err := c.send(ctx, c.stream, http.MethodGet, "/v1/fill/export", nil, "")
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}
