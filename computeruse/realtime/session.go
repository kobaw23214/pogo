// Package realtime models the lifetime of one authorized desktop goal.
// Its owner serializes calls with the same lock that orders steering,
// model admission and receipts. This state never holds pixels or credentials.
package realtime

type Phase string

const (
	NeedFrame Phase = "observe"
	Watching  Phase = "watching"
	Deciding  Phase = "decide"
	Acting    Phase = "act"
	Paused    Phase = "paused"
	Review    Phase = "review"
	Reporting Phase = "report"
	Ended     Phase = "ended"
)

// Session keeps the last revision rather than a queue. A slow consumer
// must never walk through obsolete pictures to catch up with the user.
type Session struct {
	phase                                 Phase
	latest, presented                     int64
	epoch                                 uint64
	observations, stale, actions, changes int
	churn                                 int
	claimed                               bool
	reason                                string
}

func New() *Session               { return &Session{phase: NeedFrame} }
func (s *Session) Phase() Phase   { return s.phase }
func (s *Session) Epoch() uint64  { return s.epoch }
func (s *Session) Reason() string { return s.reason }
func (s *Session) CanClaim() bool { return s.phase == NeedFrame && !s.claimed }
func (s *Session) Claim() bool {
	if !s.CanClaim() {
		return false
	}
	s.claimed = true
	return true
}

type Progress struct {
	FullDesktop     bool   `json:"full_desktop,omitempty"`
	UploadBytes     int64  `json:"upload_bytes,omitempty"`
	FrameBytes      int64  `json:"frame_bytes,omitempty"`
	DeltaFrames     int    `json:"delta_frames,omitempty"`
	Projections     int    `json:"projections,omitempty"`
	OmittedPixels   int64  `json:"omitted_pixels,omitempty"`
	Structured      bool   `json:"structured,omitempty"`
	Repairs         int    `json:"repairs,omitempty"`
	Corrections     int    `json:"corrections,omitempty"`
	LastRejection   string `json:"last_rejection,omitempty"`
	ExecutionMS     int64  `json:"execution_ms,omitempty"`
	Reporting       bool   `json:"reporting,omitempty"`
	OverlapMS       int64  `json:"overlap_ms,omitempty"`
	DesktopFusion   bool   `json:"desktop_fusion,omitempty"`
	DesktopOverview bool   `json:"desktop_overview,omitempty"`
	VisionModel     string `json:"vision_model,omitempty"`
	Samples         int    `json:"samples,omitempty"`
	Waits           int    `json:"waits,omitempty"`
	RepeatReads     int    `json:"repeat_reads,omitempty"`
	CoalescedReads  int    `json:"coalesced_reads,omitempty"`
	StaticReads     int    `json:"static_reads,omitempty"`
	MotionReads     int    `json:"motion_reads,omitempty"`
	ReadLimits      int    `json:"read_limits,omitempty"`
	// Capture counts include discarded candidates. WaitMS covers passive
	// visual waits and settling, separately from capture and model time.
	Captures     int    `json:"captures,omitempty"`
	CaptureMS    int64  `json:"capture_ms,omitempty"`
	WaitMS       int64  `json:"wait_ms,omitempty"`
	ActiveApp    string `json:"active_app,omitempty"`
	Decisions    int    `json:"decisions,omitempty"`
	DecisionMS   int64  `json:"decision_ms,omitempty"`
	FastSteps    int    `json:"fast_steps,omitempty"`
	Phase        Phase  `json:"phase"`
	Latest       int64  `json:"latest"`
	Presented    int64  `json:"presented"`
	Observations int    `json:"observations"`
	Changes      int    `json:"changes"`
	Invalidated  int    `json:"invalidated"`
	Actions      int    `json:"actions"`
}

func (s *Session) Progress() Progress {
	return Progress{Phase: s.phase, Latest: s.latest, Presented: s.presented, Observations: s.observations, Changes: s.changes, Invalidated: s.stale, Actions: s.actions}
}

// Notice records the newest revision without erasing a temporal sample.
// A continuous observer may still compare an ordered pair or wait relative
// to its last picture. BeginAction checks the watermark again at dispatch.
func (s *Session) Notice(seq int64) {
	if seq <= s.latest || s.phase == Ended || s.phase == Paused || s.phase == Reporting {
		return
	}
	s.latest = seq
	s.changes++
}

// Changed invalidates an obsolete decision. Never cancel a dispatched
// action or lose its receipt, even if the notice was already coalesced.
func (s *Session) Changed(seq int64) bool {
	s.Notice(seq)
	if s.phase != Deciding || s.latest <= s.presented {
		return false
	}
	s.invalidate()
	return true
}
func (s *Session) invalidate() {
	s.epoch++
	s.stale++
	s.churn++
	s.phase = NeedFrame
	s.claimed = false
}

// Watch is a read-only barrier. A notification wakes the observer, but
// cannot cancel its own refresh or authorize an action on the old frame.
func (s *Session) Watch() bool {
	if s.phase != Deciding || s.presented == 0 {
		return false
	}
	s.phase = Watching
	return true
}

// ReviewSample is also used if the initial view never becomes stable.
// No control reference from a timed out capture can start an action.
func (s *Session) ReviewSample(seq int64) bool {
	if s.phase != Watching && s.phase != NeedFrame && s.phase != Deciding {
		return false
	}
	if seq <= 0 || seq < s.presented {
		return false
	}
	s.latest = max(s.latest, seq)
	s.presented = seq
	s.phase = Review
	s.claimed = false
	s.observations++
	s.reason = "No stable new image was confirmed within the sampling budget. Only report what the samples and verified receipts show."
	return true
}

// ReviewWatch preserves the last snapshot from an unstable or expired
// watch for a final read only. Its coordinates can never authorize input.
func (s *Session) ReviewWatch(seq int64) bool {
	return s.phase == Watching && s.ReviewSample(seq)
}

// Present associates the next decision with exactly one current picture.
// A notification may arrive during PNG encoding or on the wire.
func (s *Session) Present(seq int64) bool {
	if seq <= 0 || s.phase != NeedFrame && s.phase != Deciding && s.phase != Watching {
		return false
	}
	if s.phase == Watching {
		if seq < s.latest || seq < s.presented {
			s.invalidate()
			return false
		}
		if seq == s.presented {
			s.phase = Review
			s.observations++
			s.reason = "No visual change was observed before timeout. Report the latest verified state without assuming success."
			return true
		}
		s.churn = 0
	}
	// If the target is animating, a never-ending cancellation loop
	// would erase already verified outcomes. Take a final read-only sample.
	// Its pixels can inform an answer but can never authorize any action.
	if s.churn >= 2 {
		s.latest = max(seq, s.latest)
		s.presented = seq
		s.observations++
		s.claimed = false
		s.phase = Review
		s.reason = "The window keeps changing. This sample is read-only. Report completed receipts accurately and describe what this snapshot shows."
		return true
	}
	if seq < s.latest {
		s.invalidate()
		return false
	}
	s.latest = seq
	s.presented = seq
	s.phase = Deciding
	s.claimed = false
	s.observations++
	return true
}

// ExpireDecision forgets an uncommitted proposal, without recording a write.
func (s *Session) ExpireDecision() {
	if s.phase == Deciding {
		s.invalidate()
	}
}

// RejectProposal invalidates the current proposal without counting a
// malformed model reply as visual churn. The task budgets these separately.
func (s *Session) RejectProposal() bool {
	if s.phase != Deciding {
		return false
	}
	s.epoch++
	s.phase = NeedFrame
	s.claimed = false
	return true
}

func (s *Session) BeginAction(latest int64) bool {
	s.Changed(latest)
	if s.phase != Deciding || s.presented == 0 || s.latest != s.presented {
		return false
	}
	s.phase = Acting
	s.actions++
	return true
}

// The gateway can still reject a view between BeginAction and durable
// admission. This branch requires proof that no action ID was allocated.
func (s *Session) StaleBeforeDispatch() {
	if s.phase != Acting {
		return
	}
	s.actions--
	s.invalidate()
}

// ReobserveRefusal can only follow an accepted request with the device's
// definitive not_executed receipt. Do not change the action count: this
// command consumed a sequence number. The next command needs a new frame.
func (s *Session) ReobserveRefusal(status string) bool {
	if status != "not_executed" || s.phase != Acting {
		return false
	}
	s.epoch++
	s.phase = NeedFrame
	s.claimed = false
	return true
}

func (s *Session) Receipt(status string) {
	if s.phase == Ended {
		return
	}
	if status != "verified" {
		s.Halt("The last command was not verified. Never repeat it. Report its receipt and stop.")
		return
	}
	if s.phase != Acting {
		return
	}
	s.churn = 0
	s.phase = NeedFrame
	s.claimed = false
}

func (s *Session) Halt(reason string) {
	if s.phase == Ended {
		return
	}
	s.phase = Reporting
	s.reason = reason
	s.claimed = false
}

func (s *Session) Pause() {
	if s.phase == Ended || s.phase == Reporting || s.phase == Review {
		return
	}
	s.phase = Paused
	s.epoch++
	s.claimed = false
}
func (s *Session) Resume() {
	if s.phase != Paused {
		return
	}
	s.phase = NeedFrame
	s.churn = 0
}
func (s *Session) Close() {
	s.phase = Ended
	s.claimed = false
}
