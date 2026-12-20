package computeruse

import (
	"context"
	"errors"
	"testing"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

func TestDiveDisplayAlongsideDesktop(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win/12")
	d, err := r.OpenDiveDisplay(r.binding.Principal, r.binding.Device)
	checkLab(t, err)
	var sequence int64
	show := func(phase, user, reply string) {
		t.Helper()
		checkLab(t, d.Show(r.ctx, phase, user, reply))
		m := r.read(r.manager, "dive.display")
		sequence++
		if m.Conn != d.manager.conn || m.Dialogue != d.id || m.Sequence != sequence || m.Phase != phase || m.UserText != user || m.AgentText != reply {
			t.Fatal("snapshot changed in transit")
		}
	}
	show("listening", "", "")
	show("speaking", "", "")
	devices, err := r.Devices(r.binding.Principal)
	checkLab(t, err)
	if len(devices) != 1 || devices[0].Busy || devices[0].ControlConnected {
		t.Fatal("display opened a control lease")
	}
	r.binding.DesktopFusion, r.binding.FullDesktop = true, true
	checkLab(t, r.acquire(r.binding.Capabilities))
	show("working", "查看桌面", "")
	r.pause(true, 1)
	show("paused", "暂停", "")
	r.pause(false, 2)
	if _, err := r.observe(3, nil); err != nil {
		t.Fatal(err)
	}
	r.stop()
	show("listening", "查看桌面", "已完成。")
	show("muted", "查看桌面", "已完成。")
	show("off", "", "")
	if err := d.Show(r.ctx, "listening", "", ""); !errors.Is(err, ErrExpired) {
		t.Fatal("off revived an old display")
	}
}

func TestDiveDisplayQueuedUpdateCannotOutliveSelection(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win-test/12")
	a, err := r.OpenDiveDisplay(r.binding.Principal, r.binding.Device)
	checkLab(t, err)
	m := a.manager
	m.displayWrite <- struct{}{}
	waiting := make(chan error, 1)
	go func() { waiting <- a.Show(r.ctx, "working", "stale", "") }()
	b, err := r.OpenDiveDisplay(r.binding.Principal, r.binding.Device)
	checkLab(t, err)
	ctx, cancel := context.WithCancel(r.ctx)
	cancel()
	if err := b.Show(ctx, "working", "canceled", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request: %v", err)
	}
	<-m.displayWrite
	if err := <-waiting; !errors.Is(err, ErrExpired) {
		t.Fatalf("retired handle: %v", err)
	}
	if err := a.Show(r.ctx, "off", "", ""); !errors.Is(err, ErrExpired) {
		t.Fatalf("old off: %v", err)
	}
	if err := b.Show(r.ctx, "working", "bad\ntext", ""); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("malformed snapshot: %v", err)
	}

	const count = 12
	done := make(chan error, count)
	for range count {
		go func() { done <- b.Show(r.ctx, "listening", "current", "") }()
	}
	for i := range int64(count) {
		q := r.read(r.manager, "dive.display")
		if q.Dialogue != b.id || q.Dialogue == a.id || q.Sequence != i+1 || q.UserText != "current" {
			t.Fatal("stale or out-of-order snapshot")
		}
		checkLab(t, <-done)
	}
}

func TestDiveHistoryNegotiatedOnVersion13(t *testing.T) {
	for _, version := range []string{"pogo-win/12", "pogo-win/13"} {
		r := newRealtimeLab(t, version)
		d, err := r.OpenDiveDisplay(r.binding.Principal, r.binding.Device)
		checkLab(t, err)
		e := &protocol.DiveHistoryEntry{Role: "assistant", Index: 1, Part: 1, Last: true, Text: "第一行\n第二行"}
		err = d.ShowEntry(r.ctx, "listening", "用户", "回复", e)
		if version == "pogo-win/12" {
			if !errors.Is(err, ErrUnsupported) {
				t.Fatal("legacy manager accepted history")
			}
			continue
		}
		checkLab(t, err)
		m := r.read(r.manager, "dive.display")
		if m.HistoryEntry == nil || *m.HistoryEntry != *e {
			t.Fatal("lost history entry")
		}
		e.Text = "forbidden\x00"
		if !errors.Is(d.ShowEntry(r.ctx, "listening", "", "", e), protocol.ErrInvalid) {
			t.Fatal("accepted invalid display content")
		}
		e.Text = "again"
		if !errors.Is(d.ShowEntry(r.ctx, "off", "", "", e), protocol.ErrInvalid) {
			t.Fatal("off must not include text")
		}
	}
}

func TestDivePlaybackOnlyOnCompatibleManager(t *testing.T) {
	for _, version := range []string{"pogo-win/12", "pogo-win-test/13", "pogo-win/14", "pogo-win-test/14", "pogo-win/15", "pogo-win-test/15", "pogo-win/16", "pogo-win-test/16", "pogo-win/17", "pogo-win-test/17", "pogo-win/18", "pogo-win-test/18", "pogo-win/19", "pogo-win-test/19", "pogo-win/20", "pogo-win-test/20"} {
		t.Run(version, func(t *testing.T) {
			r := newRealtimeLab(t, version)
			d, err := r.OpenDiveDisplay(r.binding.Principal, r.binding.Device)
			checkLab(t, err)
			checkLab(t, d.Show(r.ctx, "talking", "hello", "welcome"))
			msg := r.read(r.manager, "dive.display")
			want := "listening"
			if supportsDivePlayback(version) {
				want = "talking"
			}
			if msg.Phase != want || msg.AgentText != "welcome" {
				t.Errorf("got phase %s, want %s with the reply", msg.Phase, want)
			}
		})
	}
}
