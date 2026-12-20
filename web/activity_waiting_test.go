package web

import "testing"

func TestWaitingOnPerson(t *testing.T) {
	cases := []struct {
		name string
		live Live
		want bool
	}{
		{"nothing pending", Live{}, false},
		{"a confirmation", Live{PendingGates: []PendingGate{{}}}, true},
		{"a question that stops the run", Live{PendingUserInputs: []PendingUserInput{{RequestID: "q1"}}}, true},
		{"a question asked in passing", Live{PendingUserInputs: []PendingUserInput{{RequestID: "q1", Async: true}}}, false},
		{"one of each kind of question", Live{PendingUserInputs: []PendingUserInput{{RequestID: "q1", Async: true}, {RequestID: "q2"}}}, true},
	}
	for _, c := range cases {
		if got := waitingOnPerson(c.live); got != c.want {
			t.Errorf("%s: waitingOnPerson = %v, want %v", c.name, got, c.want)
		}
	}
}
