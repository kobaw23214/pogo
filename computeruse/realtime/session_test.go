package realtime

import "testing"

func TestLatestOnlyAndReceiptBarrier(t *testing.T) {
	s := New()
	if !s.Claim() || s.Claim() {
		t.Fatal("duplicate bootstrap")
	}
	s.Changed(2)
	if s.Present(1) || !s.Claim() || !s.Present(2) {
		t.Fatal("stale upload")
	}
	s = New()
	s.Present(2)
	rev := s.Epoch()
	if !s.Changed(4) || s.Epoch() == rev || s.Changed(3) || s.BeginAction(4) {
		t.Fatal("stale decision")
	}
	if !s.Present(4) || !s.BeginAction(4) || s.Changed(5) || s.Phase() != Acting {
		t.Fatal("view change must not lose receipt")
	}
	s.Receipt("verified")
	if !s.CanClaim() || !s.Present(5) || !s.BeginAction(5) {
		t.Fatal("fresh view expected")
	}
	s.Pause()
	s.Receipt("unknown")
	s.Resume()
	if s.Phase() != Reporting || s.BeginAction(5) {
		t.Fatal("uncertain action repeated")
	}
	s.Close()
	if s.Present(7) || s.Changed(8) || s.Phase() != Ended {
		t.Fatal("revived session")
	}
}
func TestPauseAndChurn(t *testing.T) {
	s := New()
	s.Present(1)
	s.Pause()
	if s.Changed(2) || s.Present(2) || s.BeginAction(2) {
		t.Fatal("paused")
	}
	s.Resume()
	if !s.CanClaim() {
		t.Fatal("resume did not invalidate")
	}
	for i := int64(2); i <= 3; i++ {
		if !s.Present(i) || !s.Changed(i+1) {
			t.Fatal("unobserved change")
		}
	}
	if !s.Present(4) || s.Changed(5) || s.Phase() != Review || s.Progress().Invalidated != 2 || s.BeginAction(5) || s.CanClaim() {
		t.Fatal("unbounded retries")
	}
}

func TestUnsentStaleActionForcesNewDecision(t *testing.T) {
	s := New()
	if !s.Present(1) || !s.BeginAction(1) {
		t.Fatal("missing view")
	}
	s.StaleBeforeDispatch()
	if s.Progress().Actions != 0 || s.BeginAction(1) || !s.Claim() || !s.Present(2) {
		t.Fatal("old action revived")
	}
	if !s.BeginAction(2) {
		t.Fatal("fresh view refused")
	}
	s.Receipt("dispatched")
	if s.CanClaim() || s.Phase() != Reporting {
		t.Fatal("unverified action retried")
	}
}

func TestWatchingIsBoundedAndReadOnly(t *testing.T) {
	s := New()
	if s.Watch() || !s.Present(1) || !s.Watch() || s.Watch() || s.BeginAction(1) {
		t.Fatal("invalid watch transition")
	}
	before := s.Epoch()
	if s.Changed(2) || s.Changed(4) || s.Epoch() != before || !s.Present(4) || !s.Watch() {
		t.Fatal("changes canceled their own observer")
	}
	if !s.Present(4) || s.Phase() != Review || s.BeginAction(4) || s.Watch() {
		t.Fatal("no-change timeout allowed new actions")
	}
	s.Pause()
	s.Resume()
	if s.Phase() != Review || s.Present(5) || s.BeginAction(5) {
		t.Fatal("review lost read-only state")
	}
	s = New()
	s.Present(8)
	s.Watch()
	s.Pause()
	if s.Present(9) || s.Changed(9) || s.Watch() {
		t.Fatal("watch survived pause")
	}
	s.Resume()
	if !s.Claim() || !s.Present(10) || !s.Watch() {
		t.Fatal("resume did not require a new picture")
	}
	s.Close()
	if s.Present(11) || s.Watch() {
		t.Fatal("closed watch resumed")
	}
}

func TestReviewWatchNeverRestoresControl(t *testing.T) {
	s := New()
	if s.ReviewWatch(1) || !s.Present(3) || !s.Watch() || s.ReviewWatch(2) {
		t.Fatal("unbound review")
	}
	s.Changed(8)
	if !s.ReviewWatch(7) || s.Phase() != Review || s.Progress().Latest != 8 || s.Progress().Presented != 7 {
		t.Fatal("missing read-only sample")
	}
	s.Pause()
	s.Resume()
	if s.BeginAction(8) || s.Watch() || s.Present(9) || s.Claim() {
		t.Fatal("authorization revived")
	}
}

func TestContinuousNoticesKeepSamplesButRejectStaleWrites(t *testing.T) {
	s := New()
	if !s.Present(1) {
		t.Fatal("no initial sample")
	}
	epoch := s.Epoch()
	s.Notice(2)
	s.Notice(4)
	s.Notice(3)
	if s.Epoch() != epoch || s.Progress().Latest != 4 || s.Progress().Presented != 1 || !s.Watch() || !s.Present(4) {
		t.Fatalf("lost temporal sample %+v", s.Progress())
	}
	s.Notice(5)
	if s.BeginAction(4) || s.BeginAction(5) || s.Progress().Actions != 0 || s.Progress().Invalidated != 1 || !s.Claim() {
		t.Fatalf("stale write was not blocked %+v", s.Progress())
	}
	if !s.Present(6) || !s.BeginAction(6) {
		t.Fatal("fresh decision refused")
	}
}

func TestUnstableCaptureOnlyAllowsReporting(t *testing.T) {
	s := New()
	s.Pause()
	if s.ReviewSample(1) {
		t.Fatal("sampling resumed a paused session")
	}
	s.Resume()
	s.Notice(4)
	if !s.ReviewSample(3) || s.Phase() != Review || s.Progress().Latest != 4 || s.Progress().Presented != 3 {
		t.Fatal("unstable sample lost")
	}
	if s.Claim() || s.Present(4) || s.BeginAction(4) || s.Watch() || s.ReviewSample(5) {
		t.Fatal("review restored control")
	}
}
