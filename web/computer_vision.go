package web

import (
	"maps"
	"net/http"
	"slices"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// One explicit model choice belongs to this run only. Never mutate the
// conversation's regular client or use its fallback to transmit pixels.
type computerVision struct {
	// The observer and the actor share evidence, never an inference client or control capability.
	observerConfig                                                    *config.Resolved
	scene                                                             *diveScene
	sceneReady                                                        chan struct{}
	motion                                                            *computerMotionTracker
	fullDesktop                                                       bool
	validUntil                                                        time.Time
	wireBytes, frameBytes                                             int64
	deltas                                                            int
	projections                                                       int
	omittedPixels                                                     int64
	model, route                                                      string
	client                                                            llm.Client
	continuous, controls, desktopFusion, desktopOverview              bool
	samples                                                           int
	previous                                                          *llm.Block
	previousSurface                                                   [32]byte
	previousLayout, currentLayout                                     string
	change                                                            desktopChange
	repeatReads, coalescedReads, staticReads, motionReads, readLimits int
	previousEdges, currentEdges                                       cu.DesktopEdges
	previousRevision                                                  int64
	previousDigest, currentDigest                                     string
	finalSample                                                       bool
	waits                                                             int
	wake                                                              chan struct{}
	noticedRevision                                                   int64
	noticedAt                                                         time.Time
	settlingUntil                                                     time.Time
	pendingOverlap, overlapTime                                       time.Duration
	captures                                                          int
	captureTime, waitTime                                             time.Duration
}

func visionCandidate(a studioAgent, b studioBinding, id string) (config.Resolved, bool) {
	if id == "" || !a.allowsModel(id) || !slices.Contains(b.allowedModels(), id) {
		return config.Resolved{}, false
	}
	cfg, err := config.Resolve(id)
	return cfg, err == nil && cfg.Model == id && cfg.Provider != "" && !cfg.Placeholder && cfg.SeesImages
}

func (s *Server) computerModels(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.computerOwner(w, r)
	if !ok {
		return
	}
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	a, ok := s.computerAgent(r, sess, owner)
	if !ok {
		writeErr(w, 403, cu.ErrDenied)
		return
	}
	b, latest, err := s.mgr.studio.modelPolicyState(sess.ID)
	if err != nil || latest.ID != a.ID || latest.Revision != a.Revision {
		writeErr(w, 409, cu.ErrDenied)
		return
	}
	type item struct {
		ID            string `json:"id"`
		Provider      string `json:"provider"`
		Compatibility string `json:"compatibility"`
		Reason        string `json:"reason,omitempty"`
	}
	out := []item{}
	for _, id := range a.allowedModels() {
		if cfg, ok := visionCandidate(a, b, id); ok {
			profile := s.mgr.computerProfiles.lookup(computerProfileKey(cfg))
			out = append(out, item{cfg.Model, cfg.Provider, profile.state(), profile.reason})
		}
	}
	writeJSON(w, 200, map[string]any{"models": out, "current": sess.Model().Model})
}

// Use the existing optional-field negotiation for providers with a
// thinking switch. Honor catalog overrides and never change endpoint.
func visionProfile(cfg config.Resolved) config.Resolved {
	if cfg.MaxTokens == 0 || cfg.MaxTokens > 1024 {
		cfg.MaxTokens = 1024
	}
	if cfg.Timeout == 0 || cfg.Timeout > 20*time.Second {
		cfg.Timeout = 20 * time.Second
	}
	// The opt-in field follows the route's observed contract. Never infer a
	// capability from a provider name or override explicit reasoning settings.
	if explicitVisionReasoning(cfg) {
		return cfg
	}
	if !llm.FieldRefused(cfg.BaseURL, cfg.Model, "thinking") {
		cfg.ExtraBody = maps.Clone(cfg.ExtraBody)
		if cfg.ExtraBody == nil {
			cfg.ExtraBody = map[string]any{}
		}
		cfg.ExtraBody["thinking"] = map[string]any{"type": "disabled"}
		cfg.OptionalBody = append(slices.Clone(cfg.OptionalBody), "thinking")
	}
	return cfg
}

func explicitVisionReasoning(cfg config.Resolved) bool {
	for _, k := range []string{"thinking", "enable_thinking", "reasoning_effort", "reasoning", "thinking_budget"} {
		if _, ok := cfg.ExtraBody[k]; ok {
			return true
		}
	}
	return false
}

func (t *computerTask) visionAuthorized(a studioAgent, b studioBinding, cfg config.Resolved) bool {
	if modelRoute(cfg) != t.route {
		return false
	}
	if t.vision.model == "" {
		return !t.visual || cfg.SeesImages
	}
	v, ok := visionCandidate(a, b, t.vision.model)
	return ok && t.realtime != nil && t.visual && t.vision.route == modelRoute(v)
}
func (t *computerTask) leaseRoute() string {
	if t.vision.model != "" {
		return t.vision.route
	}
	return t.route
}

// The Agent resolves the selected lane at each request boundary. No model
// operation, steering text or observation can propose a different client.
func (t *computerTask) ComputerVisionClient() (llm.Client, error) {
	if t.vision.model == "" {
		return nil, nil
	}
	if !t.authorized() || t.vision.client == nil || t.vision.client.Model() != t.vision.model {
		return nil, cu.ErrDenied
	}
	return t.vision.client, nil
}

func plainDesktopParts(parts []MessageInputPart) bool {
	for _, p := range parts {
		if p.Type != "text" {
			return false
		}
	}
	return true
}
