package session

// DiveTiming is host telemetry. It is not part of an LLM message. Times are
// relative to the run start, in milliseconds. The model and tool intervals
// are siblings; wait/capture are subsets of the enclosing tool interval.
type DiveTiming struct {
	// Final host-validated state of a single-click request. An omitted
	// field is not evidence that an earlier action can be continued.
	Outcome string     `json:"outcome,omitempty"`
	Legacy  bool       `json:"legacy,omitempty"`
	RunID   string     `json:"run_id"`
	TotalMS int64      `json:"total_ms"`
	Steps   []DiveStep `json:"steps"`
	Partial bool       `json:"partial,omitempty"`
}

type DiveStep struct {
	Kind          string `json:"kind"`
	AtMS          int64  `json:"at_ms"`
	DurationMS    int64  `json:"duration_ms"`
	Status        string `json:"status,omitempty"`
	CallID        string `json:"call_id,omitempty"`
	Model         string `json:"model,omitempty"`
	Attempt       int    `json:"attempt,omitempty"`
	HTTPAttempts  int    `json:"http_attempts,omitempty"`
	HTTPStatus    int    `json:"http_status,omitempty"`
	AttemptMS     int64  `json:"attempt_ms,omitempty"`
	TTFBMS        int64  `json:"ttfb_ms,omitempty"`
	TTFTMS        int64  `json:"ttft_ms,omitempty"`
	FirstOutputMS int64  `json:"first_output_ms,omitempty"`
	LastContentMS int64  `json:"last_content_ms,omitempty"`
	ThinkingMS    int64  `json:"thinking_ms,omitempty"`
	GenerationMS  int64  `json:"generation_ms,omitempty"`
	UsageReported bool   `json:"usage_reported,omitempty"`
	Input         int64  `json:"input,omitempty"`
	Output        int64  `json:"output,omitempty"`
	CacheRead     int64  `json:"cache_read,omitempty"`
	Reasoning     int64  `json:"reasoning,omitempty"`
	CaptureMS     int64  `json:"capture_ms,omitempty"`
	WaitMS        int64  `json:"wait_ms,omitempty"`
}
