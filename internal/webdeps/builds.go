package webdeps

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

const (
	maxPath    = 2048
	maxSegment = 255
)

// serveBuild answers whoever is on the side of the builds. Nothing there
// changes anything, and a request's headers, its query and its body are not
// looked at, except for those headers that choose between forms of an answer.
func (p *Proxy) serveBuild(w http.ResponseWriter, r *http.Request) {
	defer p.mistakes()
	// For all that is sent, unless it says otherwise; and again for the next
	// request on the same connection.
	control := http.NewResponseController(w)
	_ = control.SetWriteDeadline(time.Now().Add(p.limits.file + p.limits.write))
	// Whoever has gone takes nothing any more.
	defer context.AfterFunc(r.Context(), func() { _ = control.SetWriteDeadline(time.Now()) })()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "this only gives out dependencies", http.StatusMethodNotAllowed)
		return
	}
	// The request's own words. Whatever host it names is of no account: this
	// connects to the repositories in the settings and to nothing else.
	path := r.URL.EscapedPath()
	if path == "/" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "Pogo's dependency proxy: /maven, /npm, /pypi/simple and /go")
		return
	}
	prefix, rest, inside := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	repository, known := repositories[api.Kind(prefix)]
	if !known || !inside {
		http.Error(w, "there is nothing here: the dependency proxy has /maven, /npm, /pypi/simple and /go", http.StatusNotFound)
		return
	}
	kind := api.Kind(prefix)
	if len(path) > maxPath {
		repository.refuse(w, r, &failure{status: http.StatusRequestURITooLong, text: "the address is too long"})
		return
	}
	release, err := p.builds.enter(r.Context(), clientOf(r))
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer release()
	f := repository.serve(p, p.settings.upstream(kind), w, r, rest)
	switch {
	case f == nil:
	case r.Context().Err() != nil:
		// Whoever asked has gone, or looks like it. An answer that nobody has
		// made would be one of 200, with nothing in it.
		panic(http.ErrAbortHandler)
	default:
		p.note(r, kind, f)
		repository.refuse(w, r, f)
	}
}

// mistakes logs one that a handler has made, and ends its connection.
func (p *Proxy) mistakes() {
	caught := recover()
	if caught == nil {
		return
	}
	if caught != http.ErrAbortHandler && p.faults.allows(time.Now()) {
		p.opts.Logf("a request failed: %v\n%s", caught, debug.Stack())
	}
	panic(http.ErrAbortHandler)
}

func clientOf(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// segments takes the escaped path of a request apart. What comes out becomes
// part of an address at a repository, where an account may be used, so each
// segment has to be a plain name that means the same to everybody, encoded or
// not. Encoding a name twice does not make it one.
func segments(escaped string) ([]string, bool) {
	parts := strings.Split(escaped, "/")
	for i, part := range parts {
		name, err := url.PathUnescape(part)
		if err != nil || !plain(name) {
			return nil, false
		}
		parts[i] = name
	}
	return parts, true
}

// plain: every character stands for itself in the path of an address.
func plain(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > maxSegment {
		return false
	}
	for i := range len(name) {
		c := name[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte("-._~!@+", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// under returns the address of a path below another. The path consists of plain
// names, or of what npm makes of them.
func under(base *url.URL, path string) *url.URL {
	u := *base
	u.RawPath = strings.TrimSuffix(base.EscapedPath(), "/") + "/" + path
	u.Path, _ = url.PathUnescape(u.RawPath)
	return &u
}

// A failure is why a build does not get what it asked for. The build is told
// the status and the text. The rest is for the administrator.
type failure struct {
	status int
	code   string // of a problem; empty if it is none, as with what does not exist
	text   string // one line of ASCII, which names no address
	host   string // of the repository, or where it led to
	lacks  string // a host that the settings would have to have
	detail string // more than the text
	got    int    // what the repository answered
	// unconnected: there was not even a connection
	unconnected bool
	again       int // seconds until a busy repository wants to be asked again
}

func (f *failure) Error() string { return f.text }

// gone: the repository could be asked, and this is its answer.
func (f *failure) gone() bool { return f.status == http.StatusNotFound }

func notFound(text string) *failure {
	return &failure{status: http.StatusNotFound, text: text}
}

// refused is for what trying again does not help with, and what does not mean
// that there is no such thing. Maven and npm remember a 404, all of them try
// again after a 5xx, and some ask for a password after a 401.
func refused(code, format string, args ...any) *failure {
	return &failure{status: http.StatusFailedDependency, code: code, text: fmt.Sprintf(format, args...)}
}

// title is what a kind's repository is called in texts.
func title(kind api.Kind) string {
	switch kind {
	case api.Maven:
		return "Maven"
	case api.NPM:
		return "npm"
	case api.PyPI:
		return "PyPI"
	default:
		return "Go"
	}
}

func notConfigured(kind api.Kind) *failure {
	return refused(api.ProblemNotConfigured, "no %s repository is configured, and this is not in the cache", title(kind))
}

func notMade(kind api.Kind) *failure {
	return notFound("this is not a name of something in a " + title(kind) + " repository")
}

// answer writes a failure. Maven and pip print the reason in the status line,
// and net/http writes only the standard ones, so where there is a reason to
// tell the line is written here and the connection ends after it.
func (f *failure) answer(w http.ResponseWriter, r *http.Request, media string, body []byte) {
	if f.again > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(f.again))
	}
	if f.code != "" {
		if conn, out, err := http.NewResponseController(w).Hijack(); err == nil {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
			f.write(out, r, media, body)
			return
		}
	}
	w.Header().Set("Content-Type", media)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(f.status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func (f *failure) write(out *bufio.ReadWriter, r *http.Request, media string, body []byte) {
	fmt.Fprintf(out, "HTTP/1.1 %d %s\r\nContent-Type: %s\r\nContent-Length: %d\r\nCache-Control: no-store\r\nX-Content-Type-Options: nosniff\r\nConnection: close\r\n", f.status, printable(f.text), media, len(body))
	if f.again > 0 {
		fmt.Fprintf(out, "Retry-After: %d\r\n", f.again)
	}
	_, _ = out.WriteString("\r\n")
	if r.Method != http.MethodHead {
		_, _ = out.Write(body)
	}
	_ = out.Flush()
}

// printable makes one line of anything.
func printable(text string) string {
	out := make([]byte, 0, len(text))
	for i := range len(text) {
		if c := text[i]; c >= ' ' && c < 0x7f {
			out = append(out, c)
		} else {
			out = append(out, '?')
		}
	}
	if len(out) > 300 {
		out = append(out[:300], "..."...)
	}
	return string(out)
}

func refuseWithText(w http.ResponseWriter, r *http.Request, f *failure) {
	f.answer(w, r, "text/plain; charset=utf-8", []byte(f.text+"\n"))
}

func refuseWithJSON(w http.ResponseWriter, r *http.Request, f *failure) {
	body, _ := json.Marshal(map[string]string{"error": f.text})
	f.answer(w, r, "application/json", body)
}

// note keeps a failure for the administrator.
func (p *Proxy) note(r *http.Request, kind api.Kind, f *failure) {
	// What a fill did not get is the fill's to say; it is told why.
	if r.RemoteAddr == fillClient {
		if cause, ok := r.Context().Value(fillCauseKey{}).(*fillCause); ok {
			cause.f = f
		}
		return
	}
	if f.code == "" {
		return
	}
	problem := api.Problem{
		At: p.opts.now().UTC(), Kind: kind, Path: printable(r.URL.EscapedPath()), Client: clientOf(r),
		Code: f.code, Message: printable(cmp.Or(f.detail, f.text)), Host: printable(f.host), Status: f.status, Count: 1,
	}
	if p.problems.add(problem) && p.logged.allows(problem.At) {
		p.opts.Logf("%s: %s: %s", problem.Code, problem.Path, strings.TrimPrefix(problem.Host+": ", ": ")+problem.Message)
	}
}
