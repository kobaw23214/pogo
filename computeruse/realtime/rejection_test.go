package realtime

import "testing"

func TestDesktopRejectionIsNotVisualChurn(t *testing.T) {
	s := New()
	if s.RejectProposal() || !s.Present(1) || !s.Changed(2) || !s.Present(2) {
		t.Fatal("setup")
	}
	e := s.Epoch()
	if !s.RejectProposal() || s.Epoch() == e || s.Progress().Invalidated != 1 || !s.Present(3) || !s.BeginAction(3) {
		t.Fatal("rejection counted as churn")
	}
	if s.RejectProposal() || s.ReobserveRefusal("unknown") || s.ReobserveRefusal("dispatched") || !s.ReobserveRefusal("not_executed") || s.ReobserveRefusal("not_executed") {
		t.Fatal("unsafe re-observe transition")
	}
}
