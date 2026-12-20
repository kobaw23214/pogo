package mcpclient

import (
	"net/url"
	"os"
	"strings"

	"github.com/yosukeno/pogo/internal/redact"
)

// A connection error quotes what was dialed — net/http writes the whole
// address into every transport error — and an address can carry a credential
// in its query ("?token=…") or its userinfo. The other side can quote one
// back too: "invalid token abc123". That text does not stay here: a status
// goes to the settings page, to every conversation's tool panel and to the
// serving catalog, and a probe's answer goes straight to a browser. So before
// an error is recorded, the credentials this entry is configured with are
// taken out of it, by value (internal/redact).

// credentialName reports whether a header, an environment variable or a query
// parameter is named for a credential. The environment rule (sensitiveEnvName)
// plus the names it has no reason to know: a cookie, a signed URL's signature.
func credentialName(name string) bool {
	if sensitiveEnvName(name) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "cookie", "sig", "signature":
		return true
	}
	return false
}

// secrets lists the texts this entry sends as credentials: the bearer token
// (inlined, or behind bearer_token_env), the values of headers and
// environment variables named for one — expanded, since the expansion is what
// travels — and what the address carries in its userinfo and under
// credential-named query parameters. A command's arguments are not here: they
// never reach the wire, and a start failure names the command, not its flags.
func (c *ServerConfig) secrets(getenv func(string) string) *redact.Values {
	var out redact.Values
	out.Add(c.BearerToken)
	if c.BearerTokenEnv != "" {
		out.Add(getenv(c.BearerTokenEnv))
	}
	for name, value := range c.Headers {
		if credentialName(name) {
			out.Add(os.Expand(value, getenv))
		}
	}
	for name, value := range c.Env {
		if credentialName(name) {
			out.Add(os.Expand(value, getenv))
		}
	}
	// The address, as written and as decoded: a message may quote either.
	out.Add(rawPassword(c.URL))
	if u, err := url.Parse(c.URL); err == nil {
		if pw, ok := u.User.Password(); ok {
			out.Add(pw)
		}
		for _, pair := range strings.Split(u.RawQuery, "&") {
			key, value, ok := strings.Cut(pair, "=")
			if !ok {
				continue
			}
			if decoded, err := url.QueryUnescape(key); err == nil {
				key = decoded
			}
			if !credentialName(key) {
				continue
			}
			out.Add(value)
			if decoded, err := url.QueryUnescape(value); err == nil {
				out.Add(decoded)
			}
		}
	}
	return &out
}

// rawPassword is the password of a URL's userinfo exactly as it is written,
// escapes included.
func rawPassword(raw string) string {
	_, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return ""
	}
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[:end]
	}
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return ""
	}
	_, password, _ := strings.Cut(rest[:at], ":")
	return password
}

// redact takes this connection's credentials out of a message about it.
func (c *conn) redact(text string) string {
	return c.cfg.secrets(os.Getenv).Apply(text)
}
