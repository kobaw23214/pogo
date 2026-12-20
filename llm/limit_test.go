package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// The providers' documented answers when an account will not be served for a
// while (the table in the core-finish handover, 2026-11-16). None was
// recorded from a live call except DeepSeek's 402 (eval-runner, 2026-11-15):
// the bodies follow each provider's error documentation.
type limitCase struct {
	name    string
	status  int
	header  map[string]string
	body    string
	kind    LimitKind
	resumes bool // the provider said when
}

func limitCases(now time.Time) []limitCase {
	shanghai := time.FixedZone("CST", 8*3600)
	reset := now.In(shanghai).Add(3 * time.Hour).Format("2006-01-02 15:04:05")
	return []limitCase{
		{name: "zhipu 1308, five-hour limit with its reset time", status: 429,
			body: fmt.Sprintf(`{"error":{"code":"1308","message":"Usage limit reached for 5 hour. Your limit will reset at %s"}}`, reset),
			kind: LimitUsage, resumes: true},
		{name: "zhipu 1308 in Chinese", status: 429,
			body: fmt.Sprintf(`{"error":{"code":"1308","message":"已达到 5 小时的使用上限。您的限额将在 %s 重置。"}}`, reset),
			kind: LimitUsage, resumes: true},
		{name: "zhipu 1310, weekly limit", status: 429,
			body: fmt.Sprintf(`{"error":{"code":"1310","message":"Weekly/Monthly Limit Exhausted. Your limit will reset at %s"}}`, reset),
			kind: LimitUsage, resumes: true},
		{name: "zhipu 1113, no balance", status: 429,
			body: `{"error":{"code":"1113","message":"Insufficient balance or no resource package. Please recharge."}}`,
			kind: LimitBalance},
		{name: "kimi code, five-hour limit", status: 429,
			body: `{"error":{"message":"You've reached your 5-hour usage limit. Your quota will reset when the current 5-hour window ends.","type":"rate_limit_reached_error"}}`,
			kind: LimitUsage},
		{name: "kimi code, credit", status: 429,
			body: `{"error":{"message":"Your credit balance is insufficient.","type":"exceeded_current_quota_error"}}`,
			kind: LimitBalance},
		{name: "kimi platform, quota or balance", status: 429,
			body: `{"error":{"message":"Account balance is insufficient or the account has been disabled","type":"exceeded_current_quota_error"}}`,
			kind: LimitBalance},
		{name: "kimi platform, tokens per day", status: 429,
			body: `{"error":{"message":"Organization-level TPD limit reached","type":"rate_limit_reached_error"}}`,
			kind: LimitUsage},
		{name: "aliyun token plan, quota used up", status: 429,
			body: `{"error":{"message":"Your token-plan quota has been exhausted.","type":"insufficient_quota","code":"insufficient_quota"}}`,
			kind: LimitUsage},
		{name: "aliyun coding plan, five hours", status: 429,
			body: `{"error":{"message":"hour allocated quota exceeded","type":"Throttling.AllocationQuota"}}`,
			kind: LimitUsage},
		{name: "aliyun, arrears", status: 400,
			body: `{"error":{"message":"Access denied, please make sure your account is in good standing.","type":"Arrearage","code":"Arrearage"}}`,
			kind: LimitBalance},
		{name: "deepseek, out of balance", status: 402,
			body: `{"error":{"message":"Insufficient Balance","type":"unknown_error","param":null,"code":"invalid_request_error"}}`,
			kind: LimitBalance},
		{name: "openai, billing quota", status: 429,
			body: `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","code":"insufficient_quota"}}`,
			kind: LimitBalance},
		{name: "a usage limit with a long Retry-After", status: 429,
			header: map[string]string{"Retry-After": "10800"},
			body:   `{"error":{"message":"You've reached your 5-hour usage limit.","type":"rate_limit_reached_error"}}`,
			kind:   LimitUsage, resumes: true},
	}
}

// A limit that waiting a minute will not lift fails at once: no retries, no
// retry frames, and the error says which limit it is and when it resets, when
// the provider said.
func TestALimitThatRetryingWillNotLiftFailsAtOnce(t *testing.T) {
	now := time.Now()
	for _, tc := range limitCases(now) {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			c, seen := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				attempts++
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			_, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
			if attempts != 1 || len(*seen) != 0 {
				t.Fatalf("attempts = %d, retry frames = %d; want one attempt and no retry", attempts, len(*seen))
			}
			kind, at, ok := LimitOf(err)
			if !ok || kind != tc.kind {
				t.Fatalf("LimitOf(%v) = %q, %v; want %q", err, kind, ok, tc.kind)
			}
			if tc.resumes {
				if at.Before(now.Add(2*time.Hour)) || at.After(now.Add(4*time.Hour)) {
					t.Errorf("resumes at %v; want about three hours from now (%v)", at, now.Add(3*time.Hour))
				}
			} else if !at.IsZero() {
				t.Errorf("resumes at %v; the provider did not say", at)
			}
			// What the provider said is still there to show.
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != tc.status {
				t.Errorf("the provider's error is not kept: %v", err)
			}
		})
	}
}

// A rate limit that a short wait lifts is still waited out, and a long
// Retry-After without any limit wording is a wait, with its time.
func TestAnOrdinaryRateLimitIsStillRetried(t *testing.T) {
	for _, body := range []string{
		`{"error":{"message":"Requests rate limit exceeded","type":"Throttling.RateQuota"}}`,
		`{"error":{"message":"Organization-level RPM limit reached","type":"rate_limit_reached_error"}}`,
		`{"error":{"code":"1302","message":"Rate limit reached for requests"}}`,
		`{"error":{"message":"usage allocated quota exceeded","type":"Throttling.AllocationQuota"}}`,
		`{"error":{"message":"You've reached your concurrent request limit.","type":"rate_limit_reached_error"}}`,
	} {
		attempts := 0
		c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			attempts++
			if attempts == 1 {
				w.Header().Set("Retry-After-Ms", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, body)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, okStream)
		})
		if _, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil); err != nil || attempts != 2 {
			t.Errorf("%s: attempts = %d, err = %v; want it waited out", body, attempts, err)
		}
	}

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"slow down","type":"rate_limit_error"}}`)
	})
	_, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	kind, at, ok := LimitOf(err)
	if !ok || kind != LimitWait || at.Before(time.Now().Add(110*time.Minute)) {
		t.Errorf("LimitOf(%v) = %q, %v, %v; want a wait of two hours", err, kind, at, ok)
	}
}

// A reset time that cannot be right is not believed: in the past, or further
// off than any plan's window. The limit is still a limit.
func TestAResetTimeThatCannotBeRightIsNotBelieved(t *testing.T) {
	now := time.Now()
	for _, when := range []time.Time{now.Add(-time.Hour), now.Add(30 * 24 * time.Hour)} {
		msg := fmt.Sprintf("Usage limit reached for 5 hour. Your limit will reset at %s", when.UTC().Format(time.RFC3339))
		kind, at := classifyLimit(429, &APIError{Status: 429, Code: "1308", Message: msg}, 0, now)
		if kind != LimitUsage || !at.IsZero() {
			t.Errorf("reset %v: kind %q at %v; want a usage limit with no time", when, kind, at)
		}
	}
}
