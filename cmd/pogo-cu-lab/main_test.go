package main

import (
	"testing"
	"time"
)

func TestLabExercisesWSSAndScheduling(t *testing.T) {
	if err := run(t.Context(), options{listen: "127.0.0.1:0", local: 4, parallel: 2, rounds: 3, timeout: 20 * time.Second}); err != nil {
		t.Fatal(err)
	}
}

func TestLabRequiresExplicitPrivateListenerAndBoundedWork(t *testing.T) {
	for _, o := range []options{
		{listen: "0.0.0.0:0", local: 2, parallel: 2, rounds: 1},
		{listen: "198.51.100.1:0", external: "device", parallel: 1, rounds: 1},
		{listen: "127.0.0.1:0", external: "device", parallel: 1, rounds: 1},
		{listen: "127.0.0.1:0", local: 0, parallel: 1, rounds: 1},
		{listen: "127.0.0.1:0", local: 257, parallel: 1, rounds: 1},
		{listen: "127.0.0.1:0", local: 2, parallel: 0, rounds: 1},
	} {
		o.timeout = time.Second
		if run(t.Context(), o) == nil {
			t.Fatal("unsafe lab configuration accepted", o)
		}
	}
}
