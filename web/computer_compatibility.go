package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Learn from authorized calls, never from browsing the model menu. A route
// hint never grants screen access and never changes the recipient.
type computerProfile struct {
	portable bool
	reason   string
	rejected bool
	updated  time.Time
}

func (p computerProfile) state() string {
	switch {
	case p.updated.IsZero():
		return "unknown"
	case p.rejected:
		return "unsupported"
	case p.portable || p.reason != "":
		return "adapted"
	default:
		return "ready"
	}
}

type computerProfiles struct {
	mu      sync.Mutex
	entries map[[32]byte]computerProfile
}

func computerProfileKey(cfg config.Resolved) [32]byte {
	// Partition provider aliases, endpoint changes and explicit dialect overrides.
	// Do not retain request headers, URLs or credential material in the cache.
	raw, _ := json.Marshal([]any{modelRoute(cfg), cfg.Compatibility, cfg.ExtraBody, cfg.Headers})
	return sha256.Sum256(raw)
}

func (c *computerProfiles) lookup(key [32]byte) computerProfile {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.entries[key]
	if time.Since(p.updated) > time.Hour {
		delete(c.entries, key)
		return computerProfile{}
	}
	return p
}

func (c *computerProfiles) record(key [32]byte, p computerProfile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[[32]byte]computerProfile)
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= 128 {
		var oldest [32]byte
		var stamp time.Time
		for k, v := range c.entries {
			if stamp.IsZero() || v.updated.Before(stamp) {
				stamp, oldest = v.updated, k
			}
		}
		delete(c.entries, oldest)
	}
	p.updated = time.Now()
	c.entries[key] = p
}

type computerVisionClient struct {
	llm.Client
	profiles     *computerProfiles
	key          [32]byte
	endpoint     string
	autoThinking bool
}

func (s *Session) computerClient(cfg config.Resolved) llm.Client {
	p := visionProfile(cfg)
	return &computerVisionClient{Client: s.client(p), profiles: &s.mgr.computerProfiles, key: computerProfileKey(cfg),
		endpoint: cfg.BaseURL, autoThinking: slices.Contains(p.OptionalBody, "thinking") || !explicitVisionReasoning(cfg)}
}

func (c *computerVisionClient) Unwrap() llm.Client { return c.Client }

func (c *computerVisionClient) Stream(ctx context.Context, sys string, messages []llm.Message, schemas []llm.ToolSchema, delta func(llm.Delta)) (llm.Response, error) {
	// Never retry after a stream has delivered any output.
	if !llm.IsPrivateComputer(ctx) || len(schemas) != 1 || schemas[0].Name != tools.ComputerName {
		return c.Client.Stream(ctx, sys, messages, schemas, delta)
	}
	profile := c.profiles.lookup(c.key)
	props, _ := schemas[0].InputSchema["properties"].(map[string]any)
	op, _ := props["op"].(map[string]any)
	_, rich := op["anyOf"]
	selected := schemas
	portable := rich && profile.portable
	if portable {
		selected = []llm.ToolSchema{tools.PortableComputerSchema(schemas[0])}
	}
	sent := false
	if delta != nil {
		deliver := delta
		delta = func(d llm.Delta) { sent = true; deliver(d) }
	}
	out, err := c.Client.Stream(ctx, sys, messages, selected, delta)
	// Only an explicit schema refusal at the HTTP boundary qualifies. The host
	// still checks the full protocol and does not reuse old action arguments.
	if !sent && rich && !portable && ctx.Err() == nil && llm.ComputerRequestIssue(err) == "model_schema" {
		elapsed, attempts := out.Timing.Total, out.Timing.Attempts
		portable = true
		out, err = c.Client.Stream(ctx, sys, messages, []llm.ToolSchema{tools.PortableComputerSchema(schemas[0])}, delta)
		out.Timing.Total += elapsed
		out.Timing.Attempts += attempts
	}
	if ctx.Err() != nil || out.StopReason == llm.StopAborted {
		return out, err
	}
	if issue := llm.ComputerRequestIssue(err); issue != "" {
		c.profiles.record(c.key, computerProfile{reason: issue, rejected: true})
	} else if err == nil && out.ProtocolIssue == nil && (out.StopReason == llm.StopToolUse || out.StopReason == llm.StopEndTurn) {
		if !rich && profile.portable {
			portable = true
		}
		p := computerProfile{portable: portable}
		if portable {
			p.reason = "model_schema"
		} else if c.autoThinking && llm.FieldRefused(c.endpoint, c.Model(), "thinking") {
			p.reason = "model_thinking"
		}
		c.profiles.record(c.key, p)
	}
	return out, err
}
