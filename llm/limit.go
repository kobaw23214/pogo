package llm

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// A provider that will not serve the account for a while.
//
// Most 429s are a rate limit: a window of seconds, which the retry loop waits
// out (retry.go). Some are not. The plan's five-hour, weekly or monthly usage
// limit is used up, or the account has run out of balance; retrying those
// spends a minute of a person's time to be told the same thing seven more
// times, and the page then calls it "busy". A response that says which it is
// fails at once with a LimitError, which carries when the provider said the
// limit resets, if it said. The run still ends; what to do at that time is the
// caller's business (web/resume_later.go).
//
// The wording is the providers' own, from their error documentation (the table
// in the core-finish handover, 2026-11-16): matched on phrases that mean
// nothing else, because a transient limit taken for a used-up one stops a run
// that a short wait would have saved. Retry-After longer than a call waits
// (MaxRetryAfter) stays a RetryAfterError, and LimitOf reads both.

// LimitKind is which limit stopped the account being served.
type LimitKind string

const (
	// LimitUsage: a usage limit is used up — a plan's 5-hour, weekly or
	// monthly allowance, a daily token limit. It comes back by itself.
	LimitUsage LimitKind = "usage"
	// LimitBalance: the account is out of balance or credit, its plan has
	// expired, or it is in arrears. Only paying brings it back.
	LimitBalance LimitKind = "balance"
	// LimitWait: the provider asked, with Retry-After, to wait longer than a
	// call waits (RetryAfterError), without saying why.
	LimitWait LimitKind = "wait"
)

// LimitError is a provider's refusal to serve the account for a while.
type LimitError struct {
	Kind LimitKind
	// ResumeAt is when the provider said the limit resets; zero when it did
	// not say.
	ResumeAt time.Time
	// Err is the provider's response, an *APIError.
	Err error
}

func (e *LimitError) Error() string {
	what := "the account's usage limit is used up"
	if e.Kind == LimitBalance {
		what = "the account is out of balance"
	}
	if e.ResumeAt.IsZero() {
		return fmt.Sprintf("%v — %s, so it was not retried", e.Err, what)
	}
	return fmt.Sprintf("%v — %s until %s, so it was not retried", e.Err, what, e.ResumeAt.Format(time.RFC3339))
}

func (e *LimitError) Unwrap() error { return e.Err }

// LimitOf reports whether err is, or wraps, a provider's refusal to serve the
// account for a while: which limit, and when it resets (zero when the
// provider did not say).
func LimitOf(err error) (LimitKind, time.Time, bool) {
	var limit *LimitError
	if errors.As(err, &limit) {
		return limit.Kind, limit.ResumeAt, true
	}
	var wait *RetryAfterError
	if errors.As(err, &wait) {
		return LimitWait, wait.At, true
	}
	return "", time.Time{}, false
}

// longestReset is the furthest off a provider's reset time is believed: a
// weekly window and a day's slack. A time further off, or in the past, is
// misread or wrong, and the limit is reported without one.
const longestReset = 8 * 24 * time.Hour

// balanceCodes and balancePhrases mean the account must pay before it is
// served again.
var (
	balanceCodes = map[string]bool{
		"1113":                         true, // Zhipu: insufficient balance or no resource package
		"1309":                         true, // Zhipu: the coding plan has expired
		"exceeded_current_quota_error": true, // Kimi: balance insufficient, account disabled
		"arrearage":                    true, // Aliyun: the account is in arrears (a 400)
	}
	balancePhrases = []string{
		"insufficient balance",            // DeepSeek 402, Zhipu 1113
		"balance is insufficient",         // Kimi
		"credit balance is insufficient",  // Kimi Code
		"extra usage balance has run out", // Kimi Code, organisations
		"余额不足",
		"欠费",
	}
	// usagePhrases mean an allowance is used up and comes back by itself.
	// Not Aliyun's "usage allocated quota exceeded", which is a short rate
	// limit, nor Kimi's "concurrent request limit".
	usagePhrases = []string{
		"usage limit",                         // Zhipu 1308 ("Usage limit reached for"), Kimi Code ("your 5-hour usage limit")
		"limit exhausted",                     // Zhipu 1310 ("Weekly/Monthly Limit Exhausted")
		"token-plan quota has been exhausted", // Aliyun Token Plan
		"hour allocated quota exceeded",       // Aliyun Coding Plan, five hours
		"week allocated quota exceeded",       // Aliyun Coding Plan, the week
		"month allocated quota exceeded",      // Aliyun Coding Plan, the month
		"tpd limit reached",                   // Kimi: tokens per day
		"使用上限",                                // Zhipu 1308/1310 in Chinese
	}
	usageCodes = map[string]bool{
		"1308": true, "1310": true, "1316": true, "1317": true,
		"1318": true, "1319": true, "1320": true, "1321": true,
	}
)

// resetPattern finds the reset time in a provider's message: Zhipu's "Your
// limit will reset at …", "Resets at …", "您的限额将在 … 重置".
var resetPattern = regexp.MustCompile(`(?i)(?:resets? at|将在)\s*([0-9]{4}-[0-9]{2}-[0-9]{2}[T ][0-9]{2}:[0-9]{2}(?::[0-9]{2})?(?:\.[0-9]+)?(?:\s*(?:Z|[+-][0-9]{2}:?[0-9]{2}))?)`)

// shanghai is the zone of a reset time written without one: the providers
// that write the time in their message are Chinese and write it in theirs.
var shanghai = time.FixedZone("UTC+8", 8*3600)

// classifyLimit reads a provider's refusal: which limit it is, if it is one,
// and when it resets. serverWait is the Retry-After the response carried, the
// reset time when the message gives none. "" when the response is not a
// limit, which leaves it to the retry rules.
func classifyLimit(status int, e *APIError, serverWait time.Duration, now time.Time) (LimitKind, time.Time) {
	if e == nil {
		return "", time.Time{}
	}
	switch status {
	case 400, 402, 403, 429:
	default:
		return "", time.Time{}
	}
	code := strings.ToLower(strings.TrimSpace(e.Code))
	kind := strings.ToLower(strings.TrimSpace(e.Type))
	msg := strings.ToLower(e.Message)
	has := func(phrases []string) bool {
		for _, p := range phrases {
			if strings.Contains(msg, p) {
				return true
			}
		}
		return false
	}
	switch {
	case status == 402, balanceCodes[code], balanceCodes[kind], has(balancePhrases):
		return LimitBalance, time.Time{}
	case usageCodes[code], has(usagePhrases):
		return LimitUsage, resetTime(e.Message, serverWait, now)
	case kind == "insufficient_quota" || code == "insufficient_quota":
		// OpenAI's: the billing quota, which paying lifts.
		return LimitBalance, time.Time{}
	}
	return "", time.Time{}
}

// resetTime is when a usage limit lifts: the time in the message, or the
// provider's Retry-After; zero when neither gives a believable one.
func resetTime(message string, serverWait time.Duration, now time.Time) time.Time {
	at := time.Time{}
	if m := resetPattern.FindStringSubmatch(message); m != nil {
		at = parseReset(m[1])
	}
	if at.IsZero() && serverWait > 0 {
		at = now.Add(serverWait)
	}
	if at.IsZero() || !at.After(now) || at.After(now.Add(longestReset)) {
		return time.Time{}
	}
	return at
}

func parseReset(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05 -0700", "2006-01-02 15:04:05-0700"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, shanghai); err == nil {
			return t
		}
	}
	return time.Time{}
}
