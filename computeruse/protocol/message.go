// Package protocol encodes and validates individual Pogo Computer Use v1
// control messages. Connection state, permissions, freshness and correlation
// belong to the caller.
package protocol

import (
	"crypto/rand"
	"encoding/base64"
)

const (
	Subprotocol      = "pogo.cu.v1"
	MaxBytes         = 256 << 10
	MaxDiveTextBytes = 400
	MaxDivePartBytes = 8192
)

// NewID returns an opaque identifier with 128 bits of randomness.
func NewID() string {
	var b [16]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// DiveHistoryEntry is a single ordered fragment of a public dialogue line.
// The index distinguishes repeated equal messages from status updates.
type DiveHistoryEntry struct {
	Index int64  `json:"index"`
	Role  string `json:"role"`
	Text  string `json:"text"`
	Part  int64  `json:"part"`
	Last  bool   `json:"last"`
}

// Message is the union of the fields of all control messages. Use Encode
// and Decode on the wire, as required fields depend on Type and Op.Kind.
type Message struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	ReplyTo string `json:"reply_to,omitempty"`
	Conn    string `json:"conn,omitempty"`

	FPS     int `json:"fps,omitzero"`
	Quality int `json:"quality,omitzero"`

	Device        string   `json:"device,omitempty"`
	Login         string   `json:"login,omitempty"`
	ClientVersion string   `json:"client_version,omitempty"`
	Capabilities  []string `json:"capabilities,omitzero"`
	State         string   `json:"state,omitempty"`
	PingMS        int64    `json:"ping_ms,omitzero"`
	RenewMS       int64    `json:"renew_ms,omitzero"`
	WatchdogMS    int64    `json:"watchdog_ms,omitzero"`
	ServerTimeMS  int64    `json:"server_time_ms,omitzero"`

	Dialogue     string            `json:"dialogue,omitempty"`
	Sequence     int64             `json:"sequence,omitzero"`
	Phase        string            `json:"phase,omitempty"`
	UserText     string            `json:"user_text,omitempty"`
	AgentText    string            `json:"agent_text,omitempty"`
	HistoryEntry *DiveHistoryEntry `json:"history_entry,omitempty"`

	Lease      string `json:"lease,omitempty"`
	Fence      int64  `json:"fence,omitzero"`
	Principal  string `json:"principal,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Session    string `json:"session,omitempty"`
	Run        string `json:"run,omitempty"`
	ModelRoute string `json:"model_route,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Slot       string `json:"slot,omitempty"`
	TTLMS      int64  `json:"ttl_ms,omitzero"`

	Workspace       []string     `json:"workspace,omitzero"`
	DesktopFusion   bool         `json:"desktop_fusion,omitzero"`
	DesktopOverview bool         `json:"desktop_overview,omitzero"`
	FullDesktop     bool         `json:"full_desktop,omitzero"`
	CloseVisible    bool         `json:"close_visible,omitzero"`
	WindowAction    string       `json:"window_action,omitempty"`
	ViewInventory   string       `json:"view_inventory,omitempty"`
	Apps            []DesktopApp `json:"apps,omitzero"`

	Window       string  `json:"window,omitempty"`
	Observation  string  `json:"observation,omitempty"`
	UploadTicket string  `json:"upload_ticket,omitempty"`
	Expand       *Expand `json:"expand,omitempty"`
	ValidMS      int64   `json:"valid_ms,omitzero"`
	Nodes        []Node  `json:"nodes,omitzero"`
	Truncated    bool    `json:"truncated,omitzero"`
	Frame        *Frame  `json:"frame,omitempty"`

	ActionID           string     `json:"action_id,omitempty"`
	Seq                int64      `json:"seq,omitzero"`
	DeadlineMS         int64      `json:"deadline_ms,omitzero"`
	Op                 *Operation `json:"op,omitempty"`
	Status             string     `json:"status,omitempty"`
	Evidence           string     `json:"evidence,omitempty"`
	Reason             string     `json:"reason,omitempty"`
	UnresolvedActionID string     `json:"unresolved_action_id,omitempty"`
	Code               string     `json:"code,omitempty"`
}

// DesktopSnapshot lists only permitted top-level windows. Multiple windows
// from one application have separate rows. No row is a control reference.
type DesktopSnapshot struct {
	Apps      []DesktopApp `json:"apps"`
	Truncated bool         `json:"truncated"`
}

type DesktopApp struct {
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

type Node struct {
	State   string   `json:"state,omitempty"`  // v7, finite selection state only, never edit contents
	Bounds  []int    `json:"bounds,omitempty"` // x, y, width, height in this visual frame
	Ref     string   `json:"ref"`
	Parent  string   `json:"parent,omitempty"`
	Role    string   `json:"role"`
	Name    string   `json:"name"`
	Actions []string `json:"actions"`
}

type Expand struct {
	Observation string `json:"observation"`
	Ref         string `json:"ref"`
}

type Frame struct {
	Revision     int64  `json:"revision,omitzero"`
	FrameID      string `json:"frame_id"`
	SHA256       string `json:"sha256"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	TargetWidth  int    `json:"target_width,omitzero"`
	TargetHeight int    `json:"target_height,omitzero"`
}

// TargetSize returns the actionable top-left client area. The rest of a
// composite image contains only the read-only desktop overview or padding.
func (f *Frame) TargetSize() (int, int) {
	if f == nil {
		return 0, 0
	}
	if f.TargetWidth != 0 || f.TargetHeight != 0 {
		return f.TargetWidth, f.TargetHeight
	}
	return f.Width, f.Height
}

type Operation struct {
	Key       string `json:"key,omitempty"`
	ToX       int    `json:"to_x,omitzero"`
	ToY       int    `json:"to_y,omitzero"`
	Kind      string `json:"kind"`
	Ref       string `json:"ref,omitempty"`
	Text      string `json:"text,omitempty"`
	FrameID   string `json:"frame_id,omitempty"`
	Direction string `json:"direction,omitempty"`
	X         int    `json:"x,omitzero"`
	Y         int    `json:"y,omitzero"`
	Steps     int    `json:"steps,omitzero"`
}

// ExtendedInput requires a v6 realtime grant. A v5 client knows press
// and hotkey but supports only navigation and select-all.
func (o Operation) ExtendedInput() bool {
	return o.Kind == "insert" || o.Kind == "wheel" ||
		o.Kind == "press" && (o.Key == "backspace" || o.Key == "delete") ||
		o.Kind == "hotkey" && o.Key != "ctrl+a"
}
