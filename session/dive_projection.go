package session

import "slices"

// Clone isolates the saved steps from a live event or a UI snapshot.
func (d *DiveTiming) Clone() *DiveTiming {
	if d == nil {
		return nil
	}
	out := *d
	out.Steps = slices.Clone(d.Steps)
	return &out
}
