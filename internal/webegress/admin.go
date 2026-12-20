package webegress

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	api "github.com/yosukeno/pogo/webegress"
)

const (
	// MinToken is the shortest token the management interface takes.
	MinToken   = 32
	maxRequest = 1 << 20
	// Entries of the log a page asks for, unless it says, and at most.
	defaultLogLimit = 200
	maxLogLimit     = 500
	maxText         = 256
)

// Error codes of the management interface. An error is answered as
// {"error":{"code":…,"message":…}}.
const (
	CodeInvalidRequest   = "INVALID_REQUEST"
	CodePermissionDenied = "PERMISSION_DENIED"
	CodeNotFound         = "NOT_FOUND"
	CodeMethod           = "METHOD_NOT_ALLOWED"
	CodeInternal         = "INTERNAL"
)

type adminError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *adminError) Error() string { return e.Message }

func invalid(format string, args ...any) *adminError {
	return &adminError{Code: CodeInvalidRequest, Message: fmt.Sprintf(format, args...)}
}

// Admin is the handler of the management interface. Nothing but the runner
// should be able to connect to its socket; the token is asked for all the
// same.
func (g *Gateway) Admin(token string) (http.Handler, error) {
	if len(token) < MinToken {
		return nil, errors.New("the token of the management interface must have at least 32 characters")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.PathHealth, g.adminHealth)
	mux.HandleFunc("GET "+api.PathServices, g.adminServices)
	mux.HandleFunc("PUT "+api.PathServices+"/{address}", g.adminPut)
	mux.HandleFunc("DELETE "+api.PathServices+"/{address}", g.adminDelete)
	mux.HandleFunc("GET "+api.PathLog, g.adminLog)
	// What is there, asked for in another way.
	for path, allow := range map[string]string{api.PathHealth: "GET", api.PathServices: "GET", api.PathServices + "/{address}": "PUT, DELETE", api.PathLog: "GET"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Allow", allow)
			refuse(w, http.StatusMethodNotAllowed, &adminError{Code: CodeMethod, Message: "this is asked for with " + allow})
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		refuse(w, http.StatusNotFound, &adminError{Code: CodeNotFound, Message: "there is nothing here"})
	})
	want := sha256.Sum256([]byte("Bearer " + token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		given := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(given[:], want[:]) != 1 {
			refuse(w, http.StatusUnauthorized, &adminError{Code: CodePermissionDenied, Message: "the token is missing or wrong"})
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func respond(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func refuse(w http.ResponseWriter, status int, err *adminError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]*adminError{"error": err})
}

// readRequest reads one JSON value of known fields.
func readRequest(w http.ResponseWriter, r *http.Request, value any) *adminError {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return invalid("the request cannot be read: %v", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return invalid("there is more than one thing in the request")
	}
	return nil
}

func (g *Gateway) adminHealth(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	n := len(g.services)
	g.mu.Unlock()
	respond(w, api.Health{Version: g.opts.Version, StartedAt: g.started, Services: n, Route: g.opts.route()})
}

func (g *Gateway) adminServices(w http.ResponseWriter, r *http.Request) {
	respond(w, g.list())
}

// list is the services, by address.
func (g *Gateway) list() []api.Service {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]api.Service, 0, len(g.services))
	for _, s := range g.services {
		out = append(out, s.Service)
	}
	sortServices(out)
	return out
}

func sortServices(list []api.Service) {
	slices.SortFunc(list, func(a, b api.Service) int {
		x, _ := netip.ParseAddr(a.Address)
		y, _ := netip.ParseAddr(b.Address)
		return x.Compare(y)
	})
}

func (g *Gateway) adminPut(w http.ResponseWriter, r *http.Request) {
	var s api.Service
	if err := readRequest(w, r, &s); err != nil {
		refuse(w, http.StatusBadRequest, err)
		return
	}
	if r.PathValue("address") != s.Address {
		refuse(w, http.StatusBadRequest, invalid("the address in the path is not the service's"))
		return
	}
	a, p, err := g.check(s)
	if err != nil {
		refuse(w, http.StatusBadRequest, err)
		return
	}
	g.changing.Lock()
	defer g.changing.Unlock()
	list := slices.DeleteFunc(g.list(), func(x api.Service) bool { return x.Address == s.Address })
	list = append(list, s)
	sortServices(list)
	if err := g.saveServices(list); err != nil {
		g.opts.Logf("pogo-web-egress: the services cannot be kept: %v", err)
		refuse(w, http.StatusInternalServerError, &adminError{Code: CodeInternal, Message: "the services cannot be kept"})
		return
	}
	g.put(s, a, p)
	respond(w, s)
}

func (g *Gateway) adminDelete(w http.ResponseWriter, r *http.Request) {
	a, err := netip.ParseAddr(r.PathValue("address"))
	if err != nil || !a.Is4() || a.String() != r.PathValue("address") {
		refuse(w, http.StatusBadRequest, invalid("the address is not an IPv4 address in its usual form"))
		return
	}
	g.changing.Lock()
	defer g.changing.Unlock()
	list := g.list()
	if kept := slices.DeleteFunc(slices.Clone(list), func(x api.Service) bool { return x.Address == a.String() }); len(kept) != len(list) {
		if err := g.saveServices(kept); err != nil {
			g.opts.Logf("pogo-web-egress: the services cannot be kept: %v", err)
			refuse(w, http.StatusInternalServerError, &adminError{Code: CodeInternal, Message: "the services cannot be kept"})
			return
		}
		g.mu.Lock()
		if s := g.services[a]; s != nil {
			g.retire(s)
			delete(g.services, a)
		}
		g.mu.Unlock()
	}
	// Whether or not there was one, there is none now.
	w.WriteHeader(http.StatusNoContent)
}

func (g *Gateway) adminLog(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	service := query.Get("service")
	if service == "" || !plain(service) {
		refuse(w, http.StatusBadRequest, invalid("service is the ID of a service"))
		return
	}
	limit := defaultLogLimit
	if text := query.Get("limit"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 {
			refuse(w, http.StatusBadRequest, invalid("limit is a number from 1"))
			return
		}
		limit = min(n, maxLogLimit)
	}
	respond(w, g.log.page(service, limit, g.opts.now()))
}

// check reads what the runner says of a service, and refuses what it cannot
// mean.
func (g *Gateway) check(s api.Service) (netip.Addr, api.Policy, *adminError) {
	a, err := netip.ParseAddr(s.Address)
	if err != nil || !a.Is4() || a.String() != s.Address {
		return netip.Addr{}, api.Policy{}, invalid("address is not an IPv4 address in its usual form")
	}
	n, err := netip.ParsePrefix(s.Network)
	if err != nil || !n.Addr().Is4() || n.Masked() != n || n.String() != s.Network {
		return netip.Addr{}, api.Policy{}, invalid("network is not an IPv4 range in its usual form")
	}
	if n.Bits() < g.opts.Pool.Bits() || !g.opts.Pool.Contains(n.Addr()) {
		return netip.Addr{}, api.Policy{}, invalid("network is not in the website pool %s", g.opts.Pool)
	}
	if !n.Contains(a) || a == n.Addr() || a == lastOf(n) {
		return netip.Addr{}, api.Policy{}, invalid("address is not one of the network's hosts")
	}
	if s.ServiceID == "" || !plain(s.ServiceID) {
		return netip.Addr{}, api.Policy{}, invalid("service_id is missing or not plain text")
	}
	if s.Generation < 0 {
		return netip.Addr{}, api.Policy{}, invalid("generation cannot be negative")
	}
	if !plain(s.Owner) || !plain(s.Unit) {
		return netip.Addr{}, api.Policy{}, invalid("owner and unit are plain text")
	}
	p, err := api.ParsePolicy(s.Policy)
	if err != nil {
		return netip.Addr{}, api.Policy{}, invalid("%v", err)
	}
	return a, p, nil
}

// plain is short text without control characters, or none.
func plain(text string) bool {
	return len(text) <= maxText && utf8.ValidString(text) && !strings.ContainsFunc(text, unicode.IsControl)
}

func lastOf(n netip.Prefix) netip.Addr {
	b := n.Addr().As4()
	for i := n.Bits(); i < 32; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	return netip.AddrFrom4(b)
}

// put takes a service into use. The same generation again keeps what it was
// given and its connections; another one at its address ends them. Its caller
// holds g.changing.
func (g *Gateway) put(s api.Service, a netip.Addr, p api.Policy) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if old := g.services[a]; old != nil {
		if old.ServiceID == s.ServiceID && old.Generation == s.Generation {
			old.Service, old.policy = s, p
			return
		}
		g.retire(old)
	}
	g.services[a] = newService(s, a, p)
}

// ReadToken reads the token of the management interface from its file.
func ReadToken(file string) (string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if len(token) < MinToken || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("the token file must have one token of at least 32 characters")
	}
	return token, nil
}

// ReadOrCreateToken reads the token of the management interface, and makes
// one if there is no file yet. The runner reads it as a member of the
// gateway's group, without root's power over files: so it is made 0640, and
// one that others may read, or anyone but its owner change, is refused.
func ReadOrCreateToken(file string) (string, error) {
	info, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		if err := createToken(file); err != nil {
			return "", err
		}
		info, err = os.Stat(file)
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("the token file is not a file")
	}
	if perm := info.Mode().Perm(); perm&0o027 != 0 {
		return "", fmt.Errorf("the token file is %04o: others may read it or it is writable by more than its owner; make it 0640 or 0600", perm)
	}
	return ReadToken(file)
}

func createToken(file string) error {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	// Whole, or not at all; and not in place of one that another has made.
	f, err := os.CreateTemp(filepath.Dir(file), ".token-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(hex.EncodeToString(random) + "\n")
	if err == nil {
		err = f.Chmod(0o640)
	}
	if err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Link(f.Name(), file)
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}
