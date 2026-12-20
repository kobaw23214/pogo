package webdeps

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// settings are the four repositories, with their accounts, in one private file.
type settings struct {
	p    *Proxy
	file string

	mu     sync.Mutex // of changes
	saved  map[api.Kind]savedRepository
	checks map[api.Kind]*api.Check

	current atomic.Pointer[map[api.Kind]*upstream]
}

type savedRepository struct {
	URL          string        `json:"url"`
	FileHosts    []string      `json:"file_hosts,omitempty"`
	AllowPrivate bool          `json:"allow_private,omitempty"`
	SumDB        string        `json:"sumdb,omitempty"`
	Account      *savedAccount `json:"account,omitempty"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

type savedAccount struct {
	Type     string `json:"type"`
	Username string `json:"username,omitempty"`
	Secret   string `json:"secret"`
	// Origin is the scheme, host and port that it was entered for, and all that
	// it is ever sent to.
	Origin string `json:"origin"`
}

func (a *savedAccount) header() string {
	if a.Type == api.AccountBearer {
		return "Bearer " + a.Secret
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(a.Username+":"+a.Secret))
}

type settingsFile struct {
	Version      int                          `json:"version"`
	Repositories map[api.Kind]savedRepository `json:"repositories"`
}

const (
	settingsVersion = 1
	maxSettings     = 1 << 20
)

func (p *Proxy) loadSettings(file string) (*settings, error) {
	s := &settings{p: p, file: file, saved: map[api.Kind]savedRepository{}, checks: map[api.Kind]*api.Check{}}
	f, err := os.Open(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		defer f.Close()
		if err := f.Chmod(0o600); err != nil {
			return nil, err
		}
		var saved settingsFile
		// The decoder's error is not passed on: it may quote the file.
		if json.NewDecoder(io.LimitReader(f, maxSettings)).Decode(&saved) != nil || saved.Version != settingsVersion {
			return nil, errors.New("the saved repositories cannot be read: " + file)
		}
		for kind, repository := range saved.Repositories {
			if !slices.Contains(api.Kinds, kind) {
				return nil, errors.New("the saved repositories are of a kind that is not known here: " + file)
			}
			s.saved[kind] = repository
		}
	}
	upstreams, err := s.upstreams()
	if err != nil {
		return nil, err
	}
	s.current.Store(&upstreams)
	return s, nil
}

// upstreams are what requests use once the saved settings count.
func (s *settings) upstreams() (map[api.Kind]*upstream, error) {
	upstreams := map[api.Kind]*upstream{}
	for kind, saved := range s.saved {
		if saved.URL == "" {
			continue
		}
		up, err := s.p.newUpstream(kind, saved)
		if err != nil {
			return nil, err
		}
		upstreams[kind] = up
	}
	return upstreams, nil
}

// close ends the connections that are not in use.
func (s *settings) close() {
	for _, up := range *s.current.Load() {
		up.client.CloseIdleConnections()
	}
}

// upstream is nil if none is configured.
func (s *settings) upstream(kind api.Kind) *upstream { return (*s.current.Load())[kind] }

func (s *settings) view(kind api.Kind) api.Repository {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked(kind)
}

func (s *settings) viewLocked(kind api.Kind) api.Repository {
	saved := s.saved[kind]
	v := api.Repository{
		Kind: kind, URL: saved.URL, FileHosts: append([]string{}, saved.FileHosts...),
		AllowPrivate: saved.AllowPrivate, SumDB: saved.SumDB, UpdatedAt: saved.UpdatedAt, Check: s.checks[kind],
	}
	if saved.Account != nil {
		v.Account = api.AccountStatus{Saved: true, Type: saved.Account.Type}
	}
	if saved.URL != "" {
		v.LastProblem = s.p.problems.last(kind, saved.UpdatedAt)
	}
	return v
}

// set replaces the settings of one kind.
func (s *settings) set(kind api.Kind, in api.RepositorySettings) (api.Repository, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.resolveLocked(kind, in)
	if err != nil {
		return api.Repository{}, err
	}
	next.UpdatedAt = s.p.opts.now().UTC()
	before := maps.Clone(s.saved)
	s.saved[kind] = next
	upstreams, err := s.upstreams()
	if err == nil {
		err = s.write()
	}
	if err != nil {
		s.saved = before
		return api.Repository{}, err
	}
	s.close()
	s.current.Store(&upstreams)
	delete(s.checks, kind)
	s.p.opts.Logf("settings: the %s repository was changed", title(kind))
	return s.viewLocked(kind), nil
}

// draft makes an upstream of settings that are not saved, or of the saved ones.
func (s *settings) draft(kind api.Kind, in *api.RepositorySettings) (*upstream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved := s.saved[kind]
	if in != nil {
		var err error
		if saved, err = s.resolveLocked(kind, *in); err != nil {
			return nil, err
		}
	}
	if saved.URL == "" {
		return nil, nil
	}
	return s.p.newUpstream(kind, saved)
}

// tested remembers the outcome of a test of the saved settings, if they are
// still those that it was about.
func (s *settings) tested(kind api.Kind, since time.Time, check api.Check) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saved[kind].UpdatedAt.Equal(since) {
		s.checks[kind] = &check
	}
}

func (s *settings) updatedAt(kind api.Kind) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saved[kind].UpdatedAt
}

func invalidRepository(field, message string) *api.Error {
	return &api.Error{Code: api.CodeInvalidRepository, Message: message, Details: map[string]string{"field": field}}
}

var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

const maxFileHosts = 20

// resolveLocked checks settings and puts the saved account to them. None of its
// refusals repeats what was entered: an account may have been entered where an
// address belongs.
func (s *settings) resolveLocked(kind api.Kind, in api.RepositorySettings) (savedRepository, error) {
	next := savedRepository{AllowPrivate: in.AllowPrivate}
	if in.URL == "" {
		if len(in.FileHosts) > 0 || in.SumDB != "" || in.AllowPrivate || in.Account != nil && in.Account.Type != api.AccountNone {
			return next, invalidRepository("url", "without an address there is nothing else to set")
		}
		return next, nil
	}
	base, err := repositoryURL("url", in.URL, in.AllowPrivate)
	if err != nil {
		return next, err
	}
	next.URL = base.String()
	if in.SumDB != "" {
		if kind != api.Go {
			return next, invalidRepository("sumdb", "only Go has a checksum database")
		}
		sums, err := repositoryURL("sumdb", in.SumDB, in.AllowPrivate)
		if err != nil {
			return next, err
		}
		next.SumDB = sums.String()
	}
	if len(in.FileHosts) > maxFileHosts {
		return next, invalidRepository("file_hosts", "there are too many file hosts")
	}
	for _, host := range in.FileHosts {
		host, err := fileHost(host)
		if err != nil {
			return next, err
		}
		if !slices.Contains(next.FileHosts, host) {
			next.FileHosts = append(next.FileHosts, host)
		}
	}
	saved := s.saved[kind].Account
	switch {
	case in.Account == nil && saved != nil:
		if saved.Origin != originOf(base) {
			return next, &api.Error{
				Code:    api.CodeAccountElsewhere,
				Message: "the saved account was entered for another address: enter one for this address, or remove it",
				Details: map[string]string{"field": "account"},
			}
		}
		next.Account = saved
	case in.Account != nil && in.Account.Type != api.AccountNone:
		if next.Account, err = newAccount(*in.Account, base); err != nil {
			return next, err
		}
	}
	return next, nil
}

func newAccount(in api.Account, base *url.URL) (*savedAccount, error) {
	text := func(s string, max int) bool {
		return len(s) <= max && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
	}
	if in.Secret == "" || !text(in.Secret, 16<<10) || !text(in.Username, 1<<10) {
		return nil, invalidRepository("account", "the account needs a password or a token, of one line")
	}
	account := &savedAccount{Type: in.Type, Username: in.Username, Secret: in.Secret, Origin: originOf(base)}
	switch in.Type {
	case api.AccountBasic:
		if in.Username == "" || strings.Contains(in.Username, ":") {
			return nil, invalidRepository("account", "the account needs a user name, which has no colon")
		}
	case api.AccountBearer:
		if in.Username != "" || strings.ContainsFunc(in.Secret, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
			return nil, invalidRepository("account", "a token has no user name, and no spaces")
		}
	default:
		return nil, invalidRepository("account", "the account is of a type that is not known")
	}
	return account, nil
}

func repositoryURL(field, text string, private bool) (*url.URL, error) {
	text = strings.TrimSpace(text)
	u, err := url.Parse(text)
	switch {
	case err != nil || len(text) > 1<<10 || u.Opaque != "":
		return nil, invalidRepository(field, "the address cannot be read")
	case u.User != nil:
		return nil, invalidRepository(field, "the address must not contain an account: enter it in its own fields")
	case u.Scheme != "https" && u.Scheme != "http":
		return nil, invalidRepository(field, "the address must begin with https://")
	case u.Scheme == "http" && !private:
		return nil, invalidRepository(field, "plain http is only for repositories that may be on the internal network")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(text, "#"):
		return nil, invalidRepository(field, "the address must not have a query or a fragment")
	}
	if !validHost(u.Host) {
		return nil, invalidRepository(field, "the address has no host that can be used")
	}
	u.Host = strings.ToLower(u.Host)
	path := strings.Trim(u.EscapedPath(), "/")
	if path != "" {
		for _, part := range strings.Split(path, "/") {
			name, err := url.PathUnescape(part)
			if err != nil || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\%") || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f }) {
				return nil, invalidRepository(field, "the path of the address cannot be used")
			}
		}
		path = "/" + path
	}
	u.RawPath = path
	u.Path, _ = url.PathUnescape(path)
	return u, nil
}

// validHost: a name or an address, and a port if there is one.
func validHost(host string) bool {
	name := strings.ToLower(host)
	if h, port, err := net.SplitHostPort(host); err == nil {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return false
		}
		name = strings.ToLower(h)
	} else {
		name = strings.TrimSuffix(strings.TrimPrefix(name, "["), "]")
	}
	if a, err := netip.ParseAddr(name); err == nil {
		return a.Zone() == ""
	}
	return len(name) <= 253 && hostPattern.MatchString(name)
}

func fileHost(text string) (string, error) {
	host := strings.ToLower(strings.TrimSpace(text))
	if !validHost(host) {
		return "", invalidRepository("file_hosts", "a file host is a host name, without https:// and without a path")
	}
	// IPv6 addresses are written as they are in addresses.
	if a, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")); err == nil && a.Is6() {
		return a.String(), nil
	}
	return host, nil
}

// write replaces the file as a whole.
func (s *settings) write() error {
	data, err := json.MarshalIndent(settingsFile{Version: settingsVersion, Repositories: s.saved}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.file), ".repositories-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, bytes.NewReader(append(data, '\n')))
	if err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Rename(f.Name(), s.file)
	}
	if err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(s.file)); err == nil {
		_ = dir.Sync()
		dir.Close()
	}
	return nil
}
