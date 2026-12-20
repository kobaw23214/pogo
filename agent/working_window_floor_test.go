package agent

import (
	"testing"

	"github.com/yosukeno/pogo/config"
)

// The smallest working window a model entry may configure is defined where the
// file is read, and what it stands for is defined here. Just above it both
// reductions are armed, whether or not the model declares a window of its own
// — which is the whole reason for the bound: at it, for a model that declares
// none, automatic compaction resolved to manual without a word.
func TestWorkingWindowFloorIsTheCompactionReserve(t *testing.T) {
	if config.WorkingWindowFloor != CompactReserveFloor {
		t.Fatalf("config.WorkingWindowFloor is %d and CompactReserveFloor %d: the bound on working_window is the reserve", config.WorkingWindowFloor, CompactReserveFloor)
	}
	for _, modelWindow := range []int{0, 200_000, 1_000_000} {
		for _, w := range []int{config.WorkingWindowFloor + 1, 20_000} {
			edit, err := ParseContextEdit("auto", modelWindow, w)
			if err != nil || edit.Trigger < 1 {
				t.Errorf("model window %d, working window %d: clearing trigger %d (%v), want it armed", modelWindow, w, edit.Trigger, err)
			}
			compact, err := ParseCompactSpec("auto", modelWindow, w)
			if err != nil || compact.Threshold < 1 {
				t.Errorf("model window %d, working window %d: compaction threshold %d (%v), want it armed", modelWindow, w, compact.Threshold, err)
			}
		}
	}
	// What the bound keeps out: at the floor a model with no declared window
	// gets no automatic compaction at all.
	if compact, err := ParseCompactSpec("auto", 0, config.WorkingWindowFloor); err != nil || compact.Threshold != 0 {
		t.Errorf("at the floor, with no declared window: threshold %d (%v); the bound was drawn where this is 0", compact.Threshold, err)
	}
	if compact, err := ParseCompactSpec("auto", 0, config.WorkingWindowFloor+1); err != nil || compact.Threshold != 1 {
		t.Errorf("one token above the floor: threshold %d (%v), want 1", compact.Threshold, err)
	}
}
