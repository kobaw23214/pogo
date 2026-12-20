package webservice

import (
	"context"
	"time"
)

// A build run is told to an Agent in fewer words than to a page. The run's own
// JSON names every command, image and operation and how much each step
// printed; an Agent reads all of that on every answer and needs little of it.
// Brief is what it needs to go on, Summary what a list of runs takes. The full
// output of a step is read with BuildRunLogs.

const (
	// How long an Agent's call waits for a build unless it says otherwise, and
	// how long it may. A conversation's run is stopped after a quarter of an
	// hour without a sign of life, which a waiting call gives none of.
	DefaultBuildWait = 2 * time.Minute
	MaxBuildWait     = 10 * time.Minute

	briefFailures = 10
	briefMessage  = 300
	briefDetail   = 600

	briefMissing   = 8
	briefAvailable = 8
	// What an Agent can do about dependencies that a build did not get.
	missingHint = "Use an available version, or tell the owner what is missing: an administrator can add it."
)

// BuildBrief is a build run in the words an Agent is told.
type BuildBrief struct {
	BuildID string `json:"build_id"`
	Purpose string `json:"purpose"`
	// Activate is set for a run that ends by putting its result into use.
	Activate bool   `json:"activate,omitempty"`
	State    string `json:"state"`
	Reused   bool   `json:"reused,omitempty"`
	// Seconds is how long the run took, or has taken so far.
	Seconds float64          `json:"seconds"`
	Steps   []BuildBriefStep `json:"steps"`
	Error   *Error           `json:"error,omitempty"`
	Excerpt string           `json:"excerpt,omitempty"`
	// Missing are dependencies that the build did not get, MissingMore those
	// that are not listed, and MissingHint what to do about them.
	Missing     []BuildBriefMissing `json:"missing,omitempty"`
	MissingMore int                 `json:"missing_more,omitempty"`
	MissingHint string              `json:"missing_hint,omitempty"`
	Tests       *BuildBriefTests    `json:"tests,omitempty"`
	// Result is what the build left, for a run that has a result.
	Result   *ArtifactInfo       `json:"result,omitempty"`
	Rollback *BuildBriefRollback `json:"rollback,omitempty"`
}

// BuildBriefMissing is a dependency that a build did not get. Available are the
// versions of it that a build here gets, releases first and each the newest
// first: [] where there is none, absent where that is not known.
type BuildBriefMissing struct {
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Version   string    `json:"version,omitempty"`
	Reason    string    `json:"reason"`
	Available *[]string `json:"available,omitempty"`
}

// BuildBriefStep is one step. Step is its index, which is what reads its output.
type BuildBriefStep struct {
	Step     int     `json:"step"`
	Kind     string  `json:"kind"`
	Name     string  `json:"name"`
	State    string  `json:"state"`
	Seconds  float64 `json:"seconds,omitempty"`
	ExitCode int     `json:"exit_code,omitempty"`
}

// BuildBriefTests counts a run's tests and lists some that did not pass. The
// Step of each is the step's index in the run, as everywhere in a brief.
type BuildBriefTests struct {
	Passed          int           `json:"passed"`
	Failed          int           `json:"failed"`
	Skipped         int           `json:"skipped"`
	Seconds         float64       `json:"seconds,omitempty"`
	Failures        []TestFailure `json:"failures,omitempty"`
	FailuresOmitted int           `json:"failures_omitted,omitempty"`
	Unreadable      []string      `json:"unreadable,omitempty"`
	Truncated       bool          `json:"truncated,omitempty"`
}

// BuildBriefRollback says that a version was given up and what runs instead.
type BuildBriefRollback struct {
	State            string            `json:"state"`
	Reason           *BuildBriefReason `json:"reason,omitempty"`
	FailedGeneration int               `json:"failed_generation"`
	Generation       int               `json:"generation,omitempty"`
	WaitedSeconds    float64           `json:"waited_seconds,omitempty"`
	DownSeconds      float64           `json:"down_seconds,omitempty"`
}

// BuildBriefReason is an error without its details.
type BuildBriefReason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func briefReason(e *Error) *BuildBriefReason {
	if e == nil {
		return nil
	}
	return &BuildBriefReason{Code: e.Code, Message: e.Message}
}

// tookSeconds is how long something took that began at from, up to its end or,
// while it has none, up to now; zero for what has not begun.
func tookSeconds(from, to, now time.Time) float64 {
	if from.IsZero() {
		return 0
	}
	if to.IsZero() {
		to = now
	}
	return secondsOf(max(to.Sub(from), 0))
}

// Brief is the run in the words an Agent is told. now is when it is told.
func (r BuildRun) Brief(now time.Time) BuildBrief {
	brief := BuildBrief{BuildID: r.ID, Purpose: r.Purpose, Activate: r.Activate, State: r.State, Reused: r.Reused, Seconds: tookSeconds(r.CreatedAt, r.FinishedAt, now), Steps: make([]BuildBriefStep, 0, len(r.Steps)), Error: r.Error, Excerpt: r.Excerpt, Result: r.Artifact}
	// The runner counts test steps among themselves.
	tests := []int{}
	for i, step := range r.Steps {
		brief.Steps = append(brief.Steps, BuildBriefStep{Step: i, Kind: step.Kind, Name: step.Name, State: step.State, Seconds: tookSeconds(step.StartedAt, step.FinishedAt, now), ExitCode: step.ExitCode})
		if step.Kind == StepTest {
			tests = append(tests, i)
		}
	}
	if t := r.Tests; t != nil {
		brief.Tests = &BuildBriefTests{Passed: t.Passed, Failed: t.Failed, Skipped: t.Skipped, Seconds: t.Seconds, FailuresOmitted: t.FailuresOmitted, Unreadable: t.Unreadable, Truncated: t.Truncated}
		for i, failure := range t.Failures {
			if i == briefFailures {
				brief.Tests.FailuresOmitted += len(t.Failures) - i
				break
			}
			if failure.Step >= 0 && failure.Step < len(tests) {
				failure.Step = tests[failure.Step]
			}
			failure.Message, failure.Detail = clipText(failure.Message, briefMessage), clipText(failure.Detail, briefDetail)
			brief.Tests.Failures = append(brief.Tests.Failures, failure)
		}
	}
	if back := r.Rollback; back != nil {
		brief.Rollback = &BuildBriefRollback{State: back.State, Reason: briefReason(back.Reason), FailedGeneration: back.FailedGeneration, Generation: back.Generation, WaitedSeconds: back.WaitedSeconds, DownSeconds: back.DownSeconds}
	}
	for i, d := range r.Missing {
		if i == briefMissing {
			brief.MissingMore = len(r.Missing) - i
			break
		}
		item := BuildBriefMissing{Kind: d.Kind, Name: d.Name, Version: d.Version, Reason: d.Reason}
		if d.Available != nil {
			// What pip would not take on this machine is no choice.
			versions := []string{}
			for _, v := range *d.Available {
				if !v.Elsewhere && len(versions) < briefAvailable {
					versions = append(versions, v.Version)
				}
			}
			item.Available = &versions
		}
		brief.Missing = append(brief.Missing, item)
	}
	if len(brief.Missing) > 0 {
		brief.MissingHint = missingHint
	}
	return brief
}

// BuildSummary is a build run in a list.
type BuildSummary struct {
	BuildID   string              `json:"build_id"`
	Purpose   string              `json:"purpose"`
	Activate  bool                `json:"activate,omitempty"`
	State     string              `json:"state"`
	CreatedAt time.Time           `json:"created_at"`
	Seconds   float64             `json:"seconds"`
	Reused    bool                `json:"reused,omitempty"`
	Error     *BuildBriefReason   `json:"error,omitempty"`
	Tests     *BuildSummaryTests  `json:"tests,omitempty"`
	Result    *BuildSummaryResult `json:"result,omitempty"`
	// Missing counts the dependencies that the build did not get, which its
	// brief lists.
	Missing int `json:"missing,omitempty"`
}

// BuildSummaryTests counts a run's tests.
type BuildSummaryTests struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
}

// BuildSummaryResult names a run's result.
type BuildSummaryResult struct {
	Digest string `json:"digest"`
}

// Summary is the run as one of a list. now is when it is told.
func (r BuildRun) Summary(now time.Time) BuildSummary {
	summary := BuildSummary{BuildID: r.ID, Purpose: r.Purpose, Activate: r.Activate, State: r.State, CreatedAt: r.CreatedAt, Seconds: tookSeconds(r.CreatedAt, r.FinishedAt, now), Reused: r.Reused, Error: briefReason(r.Error)}
	if t := r.Tests; t != nil {
		summary.Tests = &BuildSummaryTests{Passed: t.Passed, Failed: t.Failed, Skipped: t.Skipped}
	}
	if r.Artifact != nil {
		summary.Result = &BuildSummaryResult{Digest: r.Artifact.Digest}
	}
	summary.Missing = len(r.Missing)
	return summary
}

// WaitBuildRun waits for a run to be over, for at most wait (and MaxBuildWait),
// and returns it as it is then. A run that is not over by then is no error.
// Nothing is cancelled when the caller goes away: the run goes on, and can be
// waited for again.
func (m *Manager) WaitBuildRun(ctx context.Context, scope Scope, id string, wait time.Duration) (BuildRun, error) {
	scope, err := checkScope(scope)
	if err != nil {
		return BuildRun{}, err
	}
	m.mu.Lock()
	run, err := m.runForLocked(scope, id)
	var over chan struct{}
	if err == nil {
		over = run.done
	}
	m.mu.Unlock()
	if err != nil {
		return BuildRun{}, err
	}
	if wait = min(wait, MaxBuildWait); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-over:
		case <-timer.C:
		case <-ctx.Done():
			return BuildRun{}, ctx.Err()
		case <-m.ctx.Done():
		}
	}
	return m.BuildRun(scope, id)
}
