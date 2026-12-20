package agent

import "fmt"

// Stop-loss for a run that repeats itself.
//
// A round is one reply's tool calls and their results. Two rounds are the same
// when every call, its arguments and its result are the same (hashToolResults);
// a model that makes the same calls and gets the same results has learned
// nothing since the round before, and making them again will not change that.
//
// It works in two stages, like the stop-loss for a failing tool (toolfailure.go).
// At StagnationThreshold identical rounds in a row the model is told so and the
// run goes on: one notice is often enough, and ending there would throw away a
// run that could still be finished. At twice the threshold the run ends as
// EndStagnation.
//
// Only rounds that are identical byte for byte count. The same call returning
// something new — a poll whose output moved, a page that scrolled, a test whose
// failure changed — starts the count again, and so does any other round in
// between. A poll that returns the same bytes round after round does count:
// asking again without waiting is the loop this check exists for, and the
// notice says what to do instead.

// DefaultStagnationThreshold is the CLI default and the web app's setting: three
// identical rounds in a row earn a notice, six end the run. Two in a row happens
// in ordinary work (a command re-run to confirm a result); three is a pattern.
const DefaultStagnationThreshold = 3

// repeatedRounds is one run's count of identical rounds in a row.
type repeatedRounds struct {
	last   string // the previous round's hash
	streak int
	warned bool
}

// observe records one round by its hash. It returns the notice to give the
// model when limit identical rounds have been seen in a row, and a non-empty
// reason when twice that many have and the run should end. limit <= 0 disables
// the check; a limit of 1 is read as 2, because one round repeats nothing.
func (s *repeatedRounds) observe(limit int, round string) (notice, end string) {
	if limit <= 0 {
		return "", ""
	}
	if limit == 1 {
		limit = 2
	}
	if s.streak == 0 || round != s.last {
		s.last, s.streak, s.warned = round, 1, false
		return "", ""
	}
	s.streak++
	if s.streak >= 2*limit {
		return "", fmt.Sprintf("%d identical rounds of tool calls in a row", s.streak)
	}
	if s.streak >= limit && !s.warned {
		s.warned = true
		return stagnationNotice(s.streak, 2*limit), ""
	}
	return "", ""
}

func stagnationNotice(n, stopAt int) string {
	return fmt.Sprintf(NoticePrefix+"Repeated round: your last %d rounds of tool calls were identical: the same calls "+
		"with the same arguments returned the same results. Making them again will return the same thing. Do something "+
		"different: use the results you already have, try another approach, or stop now and tell the user what is "+
		"blocking you. If you are waiting for something to finish, do not ask again in a loop: a command running in "+
		"the background reports its completion to you without being polled. This notice did not block any call, but "+
		"the run will be stopped at %d identical rounds in a row.", n, stopAt)
}
