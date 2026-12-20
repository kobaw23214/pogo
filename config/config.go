// Package config resolves a model name into an endpoint plus a credential.
//
// Credentials come from the environment only. There is no key file and no
// fallback: a secret that lives in one place is a secret you can rotate in one
// place, and a process that cannot find a key on disk cannot leak one either.
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// Resolved is everything llm.New needs, plus the two figures the harness reads off
// the model rather than the endpoint: ContextWindow and Price.
type Resolved struct {
	Compatibility llm.Compatibility
	Model         string
	Provider      string
	BaseURL       string
	APIKey        string
	// Headers are the provider's extra request headers, passed through to the
	// client and applied on every call. The one field a gateway needs that a
	// vanilla OpenAI endpoint does not.
	Headers map[string]string
	// ExtraBody is merged over the request body's top level — the body-side
	// sibling of Headers.
	ExtraBody map[string]any
	// OptionalBody names the ExtraBody fields a caller added as an
	// optimization rather than read from the configuration: one the provider
	// refuses is dropped and the request sent again (llm.Options.Optional).
	// Never set from a configuration file.
	OptionalBody []string
	Timeout      time.Duration
	// StreamIdleTimeout is the provider's stream watchdog setting, zero when
	// the provider declares none — which the client reads as its default.
	StreamIdleTimeout time.Duration
	// ResponseHeaderTimeout is the provider's wait for a response to begin,
	// zero when it declares none.
	ResponseHeaderTimeout time.Duration
	MaxTokens             int64
	ContextWindow         int
	// WorkingWindow is the model's configured working window, or 0 when its
	// entry declares none. agent.WorkingWindow then uses ContextWindow, or 200K
	// only if both are unknown, and caps W at the model limit. It stays unresolved
	// here so that "not configured" is still visible when printing configuration.
	WorkingWindow int
	// Price is the declared per-million-token rate, or nil when nobody declared one
	// — which is the case for every built-in. Only -cost-budget reads it, and it
	// refuses to run rather than treating nil as free. See llm.Price.
	Price *llm.Price
	// SeesImages reports whether this model accepts image content natively —
	// see Model.SeesImages. The layer that builds prompts reads it to decide
	// between inline pixels and the described-text fallback.
	SeesImages bool
	// Placeholder is set for a model of the installation's stand-in provider
	// (Provider.Placeholder). It resolves, so that pogo starts with it as the
	// default; a run on it is refused before anything is sent.
	Placeholder bool
}

// Resolve looks up a model by id or alias and attaches its provider's endpoint
// and key. An empty name selects the default model.
func Resolve(name string) (Resolved, error) {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	if name == "" {
		name = defaultModelLocked()
	}
	m, ok := lookup(name)
	if !ok {
		return Resolved{}, fmt.Errorf("unknown model %q; known models: %s", name, strings.Join(names(), ", "))
	}
	p := providers[m.Provider]

	// A provider with no key_env needs no credential; the client then omits the
	// Authorization header rather than sending "Bearer ".
	var key string
	if p.KeyEnv != "" {
		key = strings.TrimSpace(os.Getenv(p.KeyEnv))
		if key == "" {
			return Resolved{}, fmt.Errorf("%s is not set; export it to use %s (provider %q)", p.KeyEnv, m.ID, p.Name)
		}
	}

	baseURL := p.BaseURL
	// The env override only fires where base_url_env was explicitly declared.
	// Every other base_url is pinned: environment variables are ambient and
	// often occupied by other clients, so they must not reroute an explicit
	// choice that never asked to be rerouted.
	if !p.pinnedBaseURL {
		if override := strings.TrimSpace(os.Getenv(p.BaseURLEnv)); override != "" {
			baseURL = override
		}
	}
	return Resolved{
		Model:             m.ID,
		Provider:          p.Name,
		BaseURL:           strings.TrimSuffix(baseURL, "/"),
		APIKey:            key,
		Headers:           p.Headers,
		ExtraBody:         p.ExtraBody,
		Timeout:           time.Duration(p.TimeoutSeconds) * time.Second,
		StreamIdleTimeout: time.Duration(p.StreamIdleTimeoutSeconds) * time.Second,

		ResponseHeaderTimeout: time.Duration(p.ResponseHeaderTimeoutSeconds) * time.Second,
		Compatibility:         m.Compatibility,
		MaxTokens:             m.MaxTokens,
		ContextWindow:         m.ContextWindow,
		WorkingWindow:         m.WorkingWindow,
		Price:                 m.Price,
		SeesImages:            m.SeesImages(),
		Placeholder:           p.Placeholder,
	}, nil
}

// Placeholder reports whether a provider is the installation's stand-in
// (Provider.Placeholder): its models are listed, and none of them is
// connected to anything.
func Placeholder(provider string) bool {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	return providers[provider].Placeholder
}

// Configured reports whether a provider's key is present, for listing models
// without attempting a call. A provider with no key_env needs no credential and
// is configured, unless it is the installation's placeholder: that one has
// nothing behind it to call.
func Configured(provider string) bool {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	return configuredLocked(provider)
}

func configuredLocked(provider string) bool {
	p, ok := providers[provider]
	if !ok || p.Placeholder {
		return false
	}
	if p.KeyEnv == "" {
		return true
	}
	return strings.TrimSpace(os.Getenv(p.KeyEnv)) != ""
}

// KeyEnv is the environment variable a provider reads its key from.
func KeyEnv(provider string) string {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	return providers[provider].KeyEnv
}

func names() []string {
	out := make([]string, 0, len(catalog))
	for _, m := range catalog {
		out = append(out, m.ID)
	}
	return out
}
