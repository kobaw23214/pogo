package web

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
)

// When the image budget retires a batch, the page is told with one frame that
// names the images and says why, and a page that loads afterwards finds the
// same images named in the snapshot.
func TestImageRetirementReachesThePageAndTheSnapshot(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	sess := h.session(h.createSession())
	_, live, cancel := sess.Hub().Subscribe(sess.Hub().Snapshot().Seq)
	defer cancel()

	report := &agent.ImageRetirement{
		Reason: agent.RetiredForCount, Sent: 10, SentBytes: 2 << 20, RetiredTotal: 2, MaxImages: 20, MaxBytes: 8 << 20,
		Images: []agent.RetiredImage{
			{Ref: "uploads/browser/screenshot-aaa.jpg", CallID: "call-1"},
			{Ref: "uploads/photo.png", Name: "现场照片.png"},
		},
	}
	events := make(chan agent.Event, 3)
	events <- agent.Event{Kind: agent.EventTurnStart, Turn: 1}
	events <- agent.Event{Kind: agent.EventImagesRetired, ImagesRetired: report}
	events <- agent.Event{Kind: agent.EventAgentEnd, EndReason: agent.EndCompleted, StopReason: llm.StopEndTurn}
	close(events)
	sess.consume(events, agent.NewTurnPersister(func([]llm.Message) error { return nil }, nil), nil)

	frame := waitEvent(t, live, EvImagesRetired)
	if frame.ImagesRetired == nil || !reflect.DeepEqual(*frame.ImagesRetired, *report) {
		t.Fatalf("frame = %+v", frame.ImagesRetired)
	}
	// The shape a page reads, spelled out: these names are the contract.
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"type":"images_retired"`, `"images_retired":{"images":[{"ref":"uploads/browser/screenshot-aaa.jpg","call_id":"call-1"}`,
		`{"ref":"uploads/photo.png","name":"现场照片.png"}`, `"reason":"count"`, `"sent":10`, `"sent_bytes":2097152`,
		`"retired_total":2`, `"max_images":20`, `"max_bytes":8388608`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the frame does not carry %s:\n%s", want, raw)
		}
	}

	// A second batch adds to what the snapshot remembers, without repeating.
	sess.Hub().Publish(Event{Type: EvImagesRetired, ImagesRetired: &agent.ImageRetirement{Reason: agent.RetiredForBytes,
		Images: []agent.RetiredImage{{Ref: "uploads/photo.png"}, {Ref: "uploads/browser/screenshot-bbb.jpg", CallID: "call-2"}}}})
	want := []string{"uploads/browser/screenshot-aaa.jpg", "uploads/photo.png", "uploads/browser/screenshot-bbb.jpg"}
	if got := sess.Hub().Snapshot().RetiredImages; !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot retired images = %v, want %v", got, want)
	}

	// A history that is replaced starts the budget over, and the list with it.
	sess.Hub().Reset(nil, llm.Usage{})
	if got := sess.Hub().Snapshot().RetiredImages; len(got) != 0 {
		t.Fatalf("retired images survived a history replacement: %v", got)
	}
}
