package redact

import (
	"reflect"
	"testing"
)

func TestApplyReplacesByValue(t *testing.T) {
	var v Values
	v.Add("token-1")
	v.Add("Bearer header-token-2")
	v.Add("p@ss")
	msg := `Post "https://user:p@ss@h.example/mcp?token=token-1": 401 (sent "Bearer header-token-2", saw header-token-2)`
	want := `Post "https://user:********@h.example/mcp?token=********": 401 (sent "********", saw ********)`
	if got := v.Apply(msg); got != want {
		t.Errorf("Apply = %s", got)
	}
}

func TestValuesAreDistinctAndLongestFirst(t *testing.T) {
	var v Values
	v.Add("abcd")
	v.Add("  abcd-and-more  ")
	v.Add("abcd")
	v.Add("Bearer abcd")
	if got, want := v.List(), []string{"abcd-and-more", "Bearer abcd", "abcd"}; !reflect.DeepEqual(got, want) {
		t.Errorf("List = %q, want %q", got, want)
	}
	// The longer value goes as a whole, not as a marked prefix with a tail.
	if got := v.Apply("saw abcd-and-more"); got != "saw "+Mark {
		t.Errorf("Apply = %q", got)
	}
}

func TestShortValuesAndTheMarkAreNotRecorded(t *testing.T) {
	var v Values
	for _, text := range []string{"", "1", "abc", "   ", Mark} {
		v.Add(text)
	}
	if got := v.List(); len(got) != 0 {
		t.Errorf("List = %q, want nothing", got)
	}
	// With nothing recorded a message is returned as it is.
	const msg = "dial tcp 127.0.0.1:1: connect: connection refused"
	if got := v.Apply(msg); got != msg {
		t.Errorf("Apply = %q", got)
	}
	var zero Values
	if got := zero.Apply(msg); got != msg {
		t.Errorf("the zero value changed a message: %q", got)
	}
}
