package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

const testDataURL = "data:image/jpeg;base64,"

// refResolver stands in for a model that sees images: every reference resolves,
// and the data URL carries the reference so a test can tell which image a
// request sent.
func refResolver(ref string) (string, bool) { return testDataURL + ref, true }

// wireImages reads one captured request body: the references of the images it
// carries as pixels, in order, how many bytes those are, and all of its text.
func wireImages(t *testing.T, body map[string]any) (pixels []string, bytes int, text string) {
	t.Helper()
	messages, _ := body["messages"].([]any)
	var b strings.Builder
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		switch content := msg["content"].(type) {
		case string:
			b.WriteString(content)
		case []any:
			for _, p := range content {
				part, _ := p.(map[string]any)
				switch part["type"] {
				case "text":
					s, _ := part["text"].(string)
					b.WriteString(s)
				case "image_url":
					image, _ := part["image_url"].(map[string]any)
					url, _ := image["url"].(string)
					if !strings.HasPrefix(url, testDataURL) {
						t.Fatalf("unexpected image payload %q", url)
					}
					pixels = append(pixels, strings.TrimPrefix(url, testDataURL))
					bytes += len(url)
				}
			}
		}
	}
	return pixels, bytes, b.String()
}

func shotRef(n int) string { return fmt.Sprintf("browser/shot-%02d.jpg", n) }

// The browsing shape end to end: thirty turns, each a tool call that returns one
// screenshot, against a real client and a provider that records every request
// body. Before the budget, request N carried all N-1 screenshots as pixels.
//
// What is asserted is what the budget promises: only the most recent images
// travel as pixels; older ones are text that still names them; retiring happens
// in one batch, not one image per turn; and between batches every request is a
// byte-for-byte extension of the one before it, so a provider's prefix cache
// holds.
func TestThirtyScreenshotsSendOnlyTheRecentOnesAndRetireInABatch(t *testing.T) {
	const shots = 30
	steps := make([]brokenStep, shots)
	for i := range steps {
		call := map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call-%02d", i+1),
			"type": "function", "function": map[string]string{"name": "shot", "arguments": "{}"}}}}
		steps[i] = brokenStep{frames: []string{sseChunk(call, "tool_calls")}}
	}
	srv, requests := brokenEndpoint(t, steps)

	var taken atomic.Int32
	shot := &fakeTool{name: "shot", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		n := int(taken.Add(1))
		return tools.Result{Text: fmt.Sprintf("screenshot %d taken", n),
			Images: []llm.Block{{Type: llm.BlockImage, ImageRef: shotRef(n), ImageW: 1280, ImageH: 800}}}, nil
	}}
	a := newWithEvidence(Config{
		Client:        llm.New(llm.Options{BaseURL: srv.URL, MaxRetries: -1}),
		Registry:      tools.NewRegistry(shot, &fakeTool{name: "analyze_image"}),
		ImageResolver: refResolver,
		MaxTurns:      shots + 5,
	})
	events := drain(a.Run(context.Background(), "walk the site"))
	if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
		t.Fatalf("end = %+v", end)
	}
	// The interfaces are told once, when the batch is retired, and told enough
	// to say what happened: which images, why, and what is still sent.
	retirements := eventsOf(events, EventImagesRetired)
	if len(retirements) != 1 || retirements[0].ImagesRetired == nil {
		t.Fatalf("%d retirement events for one retired batch", len(retirements))
	}
	report := retirements[0].ImagesRetired
	if report.Reason != RetiredForCount || len(report.Images) != 11 || report.RetiredTotal != 11 || report.Sent != 10 ||
		report.MaxImages != DefaultImageBudgetMax || report.MaxBytes != DefaultImageBudgetBytes ||
		report.SentBytes != int64(10*len(testDataURL+shotRef(1))) {
		t.Fatalf("retirement = %+v", report)
	}
	for i, im := range report.Images {
		if im.Ref != shotRef(i+1) || im.CallID != fmt.Sprintf("call-%02d", i+1) {
			t.Fatalf("retired image %d = %+v, want the oldest screenshots in order with the call each came from", i, im)
		}
	}
	// It arrives after the turn it belongs to has started and before that
	// turn's reply, so a page can attach it to the right turn.
	var order []EventKind
	for _, e := range events {
		if e.Kind == EventTurnStart || e.Kind == EventImagesRetired || e.Kind == EventMessage {
			order = append(order, e.Kind)
		}
	}
	for i, kind := range order {
		if kind == EventImagesRetired && (i == 0 || order[i-1] != EventTurnStart || i+1 >= len(order) || order[i+1] != EventMessage) {
			t.Fatalf("the retirement event is not between its turn's start and its reply: %v", order[max(0, i-2):min(len(order), i+3)])
		}
	}
	reqs := requests()
	if len(reqs) != shots+1 || int(taken.Load()) != shots {
		t.Fatalf("requests=%d shots=%d", len(reqs), taken.Load())
	}

	keep := (DefaultImageBudgetMax + 1) / 2
	retiredAt := DefaultImageBudgetMax + 1 // the request that first carries 21 screenshots
	firstBatch := retiredAt - keep         // how many that request retires
	for n := 1; n <= shots; n++ {
		// reqs[n] is the request after the n-th screenshot.
		pixels, bytes, text := wireImages(t, reqs[n])
		want := n
		if n >= retiredAt {
			want = n - firstBatch
		}
		if len(pixels) != want || len(pixels) > DefaultImageBudgetMax {
			t.Fatalf("after %d screenshots the request carries %d as pixels, want %d (never more than %d)",
				n, len(pixels), want, DefaultImageBudgetMax)
		}
		// The pixels are the most recent ones, in order.
		for i, ref := range pixels {
			if ref != shotRef(n-want+1+i) {
				t.Fatalf("after %d screenshots pixel %d is %s, want the most recent %d", n, i, ref, want)
			}
		}
		if bytes != want*len(testDataURL+shotRef(1)) {
			t.Fatalf("after %d screenshots the image payload is %d bytes", n, bytes)
		}
		// Every retired one is still named, with the way back to it.
		for old := 1; old <= n-want; old++ {
			note := "[较早的图片 " + shotRef(old) + "：本次请求不再附带原图。需要再看时调用 analyze_image，image 填 " + shotRef(old) + "]"
			if !strings.Contains(text, note) {
				t.Fatalf("after %d screenshots the retired %s has no note in the request", n, shotRef(old))
			}
		}
		if n-want == 0 && strings.Contains(text, "较早的图片") {
			t.Fatalf("after %d screenshots a note appeared although nothing was retired", n)
		}
	}

	// Prefix stability: each request extends the previous one unchanged, except
	// at the single step where the batch was retired.
	for n := 1; n < shots; n++ {
		prev, _ := reqs[n]["messages"].([]any)
		next, _ := reqs[n+1]["messages"].([]any)
		if len(next) <= len(prev) {
			t.Fatalf("request %d is not longer than request %d", n+1, n)
		}
		stable := reflect.DeepEqual(next[:len(prev)], prev)
		if retires := n+1 == retiredAt; stable == retires {
			t.Fatalf("screenshots %d -> %d: prefix stable = %v, but a batch is retired only at %d",
				n, n+1, stable, retiredAt)
		}
	}

	// The transcript is untouched: every screenshot is still there by reference,
	// with no pixels and no note. The budget is a view, like context editing.
	var kept int
	for _, m := range a.Messages() {
		for _, b := range m.Content {
			for _, im := range b.Images {
				if im.DataURL != "" || im.ImageNote != "" {
					t.Fatalf("the transcript was rewritten: %+v", im)
				}
				kept++
			}
		}
	}
	if kept != shots {
		t.Fatalf("the transcript holds %d screenshots, want %d", kept, shots)
	}
}

// imageHistory is n user messages, each one image and one line of text.
func imageHistory(n int) []llm.Message {
	msgs := make([]llm.Message, 0, n)
	for i := 1; i <= n; i++ {
		msgs = append(msgs, llm.Message{Role: llm.RoleUser, Content: []llm.Block{
			{Type: llm.BlockImage, ImageRef: shotRef(i)},
			{Type: llm.BlockText, Text: fmt.Sprintf("step %d", i)},
		}})
	}
	return msgs
}

// sentAsPixels lists the references a resolved view carries as pixels and the
// ones it carries as a retirement note.
func sentAsPixels(view []llm.Message) (pixels, notes []string) {
	for _, s := range imageSlots(view) {
		b := s.in(view)
		switch {
		case b.DataURL != "":
			pixels = append(pixels, b.ImageRef)
		case b.ImageNote != "":
			notes = append(notes, b.ImageRef)
		}
	}
	return pixels, notes
}

func TestPlanImageBudget(t *testing.T) {
	sizes := func(n int, each int64) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = each
		}
		return out
	}
	defaults := ImageBudgetConfig{}.resolve()
	if defaults.max != 20 || defaults.keep != 10 || defaults.maxBytes != 8<<20 || defaults.keepBytes != 4<<20 || defaults.off {
		t.Fatalf("defaults = %+v", defaults)
	}
	for _, tc := range []struct {
		name   string
		budget ImageBudgetConfig
		sizes  []int64
		want   int
		reason string
	}{
		{"under the count", ImageBudgetConfig{}, sizes(20, 100), 0, ""},
		{"one over retires down to the low-water mark", ImageBudgetConfig{}, sizes(21, 100), 11, RetiredForCount},
		{"far over still leaves the low-water mark", ImageBudgetConfig{}, sizes(57, 100), 47, RetiredForCount},
		{"custom bounds", ImageBudgetConfig{MaxImages: 6, KeepImages: 2}, sizes(7, 100), 5, RetiredForCount},
		{"keep above max is clamped", ImageBudgetConfig{MaxImages: 4, KeepImages: 9}, sizes(5, 100), 1, RetiredForCount},
		{"bytes under the bound", ImageBudgetConfig{MaxBytes: 1000}, sizes(3, 300), 0, ""},
		{"bytes over retire down to half", ImageBudgetConfig{MaxBytes: 1000}, sizes(4, 300), 3, RetiredForBytes},
		{"the newest is never retired for its size", ImageBudgetConfig{MaxBytes: 1000}, []int64{200, 5000}, 1, RetiredForBytes},
		{"one huge image alone is still sent", ImageBudgetConfig{MaxBytes: 1000}, []int64{5000}, 0, ""},
		{"count first, then bytes on what is left", ImageBudgetConfig{MaxImages: 4, KeepImages: 3, MaxBytes: 1000}, sizes(5, 400), 4, RetiredForBytes},
		{"no byte bound", ImageBudgetConfig{MaxBytes: -1}, sizes(20, 1<<30), 0, ""},
		{"off", ImageBudgetConfig{MaxImages: -1}, sizes(500, 1<<30), 0, ""},
		{"nothing to plan", ImageBudgetConfig{}, nil, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, reason := planImageBudget(tc.budget.resolve(), tc.sizes); got != tc.want || reason != tc.reason {
				t.Fatalf("retire %d for %q, want %d for %q", got, reason, tc.want, tc.reason)
			}
		})
	}
}

// Once retired, an image stays retired, whatever happens to the count later.
// Here the newest images disappear from the view (context editing clears the
// results they rode on): the retired ones must not come back to fill the room.
func TestRetiredImagesStayRetiredWhenRoomAppears(t *testing.T) {
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ImageResolver: refResolver})
	history := imageHistory(21)
	pixels, notes := sentAsPixels(a.resolveImages(history))
	if len(pixels) != 10 || len(notes) != 11 || pixels[0] != shotRef(12) || notes[10] != shotRef(11) {
		t.Fatalf("pixels=%v notes=%v", pixels, notes)
	}
	// The same history with only its first fifteen messages in view.
	pixels, notes = sentAsPixels(a.resolveImages(history[:15]))
	if len(notes) != 11 || !reflect.DeepEqual(pixels, []string{shotRef(12), shotRef(13), shotRef(14), shotRef(15)}) {
		t.Fatalf("pixels=%v notes=%v: a retired image was brought back", pixels, notes)
	}
	// A new history is a new budget: the keys named positions in the old one.
	a.SetMessages(imageHistory(3))
	if a.imagesRetired != nil {
		t.Fatalf("retired set survived a history replacement: %v", a.imagesRetired)
	}
	if pixels, notes = sentAsPixels(a.resolveImages(a.Messages())); len(pixels) != 3 || len(notes) != 0 {
		t.Fatalf("pixels=%v notes=%v", pixels, notes)
	}
}

// A model that does not see images gets none, so there is nothing to bound: no
// image is retired and none gets a note. Its requests read exactly as before
// the budget existed.
func TestImageBudgetLeavesATextOnlyModelAlone(t *testing.T) {
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(),
		ImageResolver: func(string) (string, bool) { return "", false }})
	view := a.resolveImages(imageHistory(40))
	if pixels, notes := sentAsPixels(view); len(pixels) != 0 || len(notes) != 0 || len(a.imagesRetired) != 0 {
		t.Fatalf("pixels=%v notes=%v retired=%v", pixels, notes, a.imagesRetired)
	}
}

// An image is named by its message, its tool call and its place among that
// call's images — not by its position in the view, which shifts when context
// editing drops a neighbour's images or the speaker view inserts a header.
func TestImageIdentityIsTheSameInEveryRequestView(t *testing.T) {
	result := func(call, ref string) llm.Block {
		return llm.Block{Type: llm.BlockToolResult, ToolUseID: call, Text: "ok",
			Images: []llm.Block{{Type: llm.BlockImage, ImageRef: ref}}}
	}
	history := []llm.Message{
		{Role: llm.RoleUser, Author: &llm.Author{ID: "u1", Name: "Ann"}, Content: []llm.Block{
			{Type: llm.BlockText, Text: "look"}, {Type: llm.BlockImage, ImageRef: "uploads/a.png"}}},
		{Role: llm.RoleUser, Content: []llm.Block{result("c1", "browser/1.jpg"), result("c2", "browser/2.jpg")}},
	}
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ImageResolver: refResolver,
		ImageBudget: ImageBudgetConfig{MaxImages: 2, KeepImages: 2}})
	// Three images against a bound of two: the oldest, the upload, is retired.
	if pixels, notes := sentAsPixels(a.resolveImages(history)); !reflect.DeepEqual(notes, []string{"uploads/a.png"}) || len(pixels) != 2 {
		t.Fatalf("pixels=%v notes=%v", pixels, notes)
	}

	// The speaker view puts a header block before the member's text, moving the
	// upload to a later block index. It is still the same image.
	if pixels, notes := sentAsPixels(a.resolveImages(speakerView(history))); !reflect.DeepEqual(notes, []string{"uploads/a.png"}) || len(pixels) != 2 {
		t.Fatalf("through the speaker view: pixels=%v notes=%v", pixels, notes)
	}

	// Context editing clears the first result and its image. The second
	// result's screenshot is now the first image of its message; it must not
	// inherit anything from the one that used to be.
	b := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ImageResolver: refResolver,
		ImageBudget: ImageBudgetConfig{MaxImages: 2, KeepImages: 1}})
	if _, notes := sentAsPixels(b.resolveImages(history)); !reflect.DeepEqual(notes, []string{"uploads/a.png", "browser/1.jpg"}) {
		t.Fatalf("notes=%v", notes)
	}
	cleared := append([]llm.Message(nil), history...)
	cleared[1].Content = []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "c1", Text: "[cleared]"}, result("c2", "browser/2.jpg")}
	if pixels, _ := sentAsPixels(b.resolveImages(cleared)); !reflect.DeepEqual(pixels, []string{"browser/2.jpg"}) {
		t.Fatalf("pixels=%v: the surviving screenshot was taken for its cleared neighbour", pixels)
	}
}

// The note has to stand in for the picture: it names the image by the path a
// tool can open, passes on the description the image carried, and says how to
// see it again — which depends on whether this session has a way to.
func TestRetiredImageNoteKeepsTheNameAndTheWayBack(t *testing.T) {
	block := llm.Block{Type: llm.BlockImage, ImageRef: "uploads/a1.png", ImageName: "界面截图.png", ImageAlt: "登录页，红色报错 401"}
	with := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(&fakeTool{name: "analyze_image"})})
	if got, want := with.retiredImageNote(block), "[较早的图片 界面截图.png（uploads/a1.png）：本次请求不再附带原图。"+
		"当时的描述：登录页，红色报错 401。需要再看时调用 analyze_image，image 填 uploads/a1.png]"; got != want {
		t.Fatalf("note = %q", got)
	}
	without := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry()})
	got := without.retiredImageNote(llm.Block{Type: llm.BlockImage, ImageRef: "browser/shot.jpg"})
	if want := "[较早的图片 browser/shot.jpg：本次请求不再附带原图。需要时请重新获取这张图（例如重新截图）]"; got != want {
		t.Fatalf("note = %q", got)
	}
	// A note is never sent alongside pixels, and a block without either falls
	// back to the stand-in for a model that cannot see.
	block.ImageNote = got
	if text := llm.ImageStandIn(block); text != got+"\n" {
		t.Fatalf("stand-in = %q", text)
	}
}

// A caller that wants every image sent can say so; the bound is a default, not
// a rule about what a request may contain.
func TestImageBudgetCanBeTurnedOff(t *testing.T) {
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ImageResolver: refResolver,
		ImageBudget: ImageBudgetConfig{MaxImages: -1}})
	if pixels, notes := sentAsPixels(a.resolveImages(imageHistory(60))); len(pixels) != 60 || len(notes) != 0 {
		t.Fatalf("pixels=%d notes=%d", len(pixels), len(notes))
	}
}

// The byte bound, through the resolver's real sizes: four large images cross it,
// the oldest are retired down to half, and the batch then holds.
func TestImageBudgetBoundsThePayloadInBytes(t *testing.T) {
	big := strings.Repeat("x", 300)
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(),
		ImageResolver: func(ref string) (string, bool) { return ref + big, true },
		ImageBudget:   ImageBudgetConfig{MaxBytes: 1300}})
	var sent [][]string
	for n := 1; n <= 7; n++ {
		pixels, _ := sentAsPixels(a.resolveImages(imageHistory(n)))
		sent = append(sent, pixels)
	}
	// Each image is a little over 300 bytes: four fit under 1300, the fifth
	// crosses it and leaves two (about 640 bytes, under the 650 low-water mark);
	// two more then arrive before the bound is near again.
	want := []int{1, 2, 3, 4, 2, 3, 4}
	for i, pixels := range sent {
		if len(pixels) != want[i] || pixels[len(pixels)-1] != shotRef(i+1) {
			t.Fatalf("after %d images: pixels=%v, want the newest %d", i+1, pixels, want[i])
		}
	}
}

// sizedHistory is imageHistory with the dimensions of a viewport screenshot,
// which is what the estimate charges an image by.
func sizedHistory(n int) []llm.Message {
	msgs := imageHistory(n)
	for i := range msgs {
		msgs[i].Content[0].ImageW, msgs[i].Content[0].ImageH = 1280, 800
	}
	return msgs
}

const viewportTokens = 1280 * 800 / 750 // 1,365: what one such screenshot costs as pixels

// The loop's estimate of how full the prompt is used to see an image as its
// description: the history holds a reference, and nothing resolved it for the
// estimate. Twenty screenshots were some 27,000 tokens no trigger knew about.
func TestPromptEstimateCountsImagesTheWayTheyAreSent(t *testing.T) {
	seeing := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ImageResolver: refResolver})
	seeing.SetMessages(sizedHistory(5))
	blind := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry()})
	blind.SetMessages(sizedHistory(5))

	asText := blind.promptTokens()
	asPixels := seeing.promptTokens()
	// Each image now counts for its pixels instead of its stand-in text, which
	// is a couple of dozen tokens.
	if gain := asPixels - asText; gain < 5*(viewportTokens-40) || gain > 5*viewportTokens {
		t.Fatalf("five screenshots add %d tokens to the estimate (text %d, pixels %d), want about %d",
			gain, asText, asPixels, 5*viewportTokens)
	}

	// A model that does not see images is told apart by its first request: it
	// had images and sent none as pixels. From then on they count as text.
	textOnly := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(),
		ImageResolver: func(string) (string, bool) { return "", false }})
	textOnly.SetMessages(sizedHistory(5))
	if before := textOnly.promptTokens(); before != asPixels {
		t.Fatalf("before any request the estimate is %d, want the cautious %d", before, asPixels)
	}
	textOnly.resolveImages(textOnly.Messages())
	if after := textOnly.promptTokens(); after != asText {
		t.Fatalf("after a request that sent no pixels the estimate is %d, want %d", after, asText)
	}

	// A retired image counts as its note, not as pixels and not as nothing.
	many := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ImageResolver: refResolver})
	many.SetMessages(sizedHistory(21))
	before := many.promptTokens()
	many.resolveImages(many.Messages()) // 21 > 20: eleven are retired
	after := many.promptTokens()
	if dropped := before - after; dropped < 11*(viewportTokens-60) || dropped > 11*viewportTokens {
		t.Fatalf("retiring eleven screenshots took %d tokens off the estimate (from %d to %d)", dropped, before, after)
	}
}

// The estimate recorded for a request is taken from the request as it went out,
// so it and the estimate made before the next one are in the same terms: with
// nothing new in the history they differ by exactly the reply.
func TestSentEstimateAndNextEstimateAgreeOnImages(t *testing.T) {
	client := &fakeClient{}
	a := newWithEvidence(Config{Client: client, Registry: tools.NewRegistry(), ImageResolver: refResolver})
	first := sizedHistory(1)[0]
	for range drain(a.RunMessage(context.Background(), first)) {
	}
	sent := client.lastSeen()
	if sent[0].Content[0].DataURL == "" {
		t.Fatalf("the request carried no pixels: %+v", sent[0].Content[0])
	}
	if want := llm.EstimateTokens(sent) + a.fixedCostTokens; a.lastPromptEstimate != want || want < viewportTokens {
		t.Fatalf("recorded estimate = %d, want %d (the request as sent, its image included)", a.lastPromptEstimate, want)
	}
	reply := a.Messages()[len(a.Messages())-1:]
	if got, want := a.promptTokens()-a.lastPromptEstimate, llm.EstimateTokens(reply); got != want {
		t.Fatalf("the next estimate differs from the sent one by %d tokens, want the reply's %d", got, want)
	}
}

// A tool batch's images ride the next request however its text is cut, and the
// batch is not in the history yet when its text is planned. Their cost comes
// out of the room the text is given.
func TestToolBatchPlanLeavesRoomForTheBatchImages(t *testing.T) {
	shots := func(n int) []llm.Block {
		images := make([]llm.Block, n)
		for i := range images {
			images[i] = llm.Block{Type: llm.BlockImage, ImageRef: shotRef(i + 1), ImageW: 1280, ImageH: 800}
		}
		return []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "c1", Text: strings.Repeat("row\n", 2000), Images: images}}
	}
	plan := func(a *Agent, results []llm.Block) toolResultBudgetPlan {
		a.cacheToolBatch(context.Background(), []llm.Block{{Name: "browser"}}, results, 0, 4000)
		return a.lastToolBudgetPlan
	}
	budget := ToolOutputBudgetConfig{ContextWindow: 20000, MaxOutputTokens: 1000}
	seeing := func() *Agent {
		return newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ImageResolver: refResolver, ToolOutputBudget: budget})
	}

	bare := plan(seeing(), shots(0))
	with := plan(seeing(), shots(4))
	if got := seeing().batchImageTokens(shots(4)); got != 4*viewportTokens {
		t.Fatalf("four screenshots are charged %d tokens, want %d", got, 4*viewportTokens)
	}
	if bare.Headroom-with.Headroom != 4*viewportTokens {
		t.Fatalf("headroom without images %d, with four screenshots %d: the plan did not make room for them",
			bare.Headroom, with.Headroom)
	}
	// A session whose model reads text gives the room back: there the images
	// cost their stand-in, a few dozen tokens each.
	blind := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ToolOutputBudget: budget})
	if got := plan(blind, shots(4)); got.Headroom != bare.Headroom {
		t.Fatalf("a session with no image resolver was charged for pixels: headroom %d, want %d", got.Headroom, bare.Headroom)
	}
}

// browsingHistory is n turns of a browser session: a call, and a result whose
// text is one line and whose weight is the screenshot riding on it.
func browsingHistory(n int) []llm.Message {
	msgs := []llm.Message{llm.UserText("walk the site")}
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("call-%02d", i)
		msgs = append(msgs,
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: "browser",
				Input: json.RawMessage(`{"action":"screenshot"}`)}}},
			llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id,
				Text:   fmt.Sprintf("screenshot %d taken", i),
				Images: []llm.Block{{Type: llm.BlockImage, ImageRef: shotRef(i), ImageW: 1280, ImageH: 800}}}}})
	}
	return msgs
}

// Clearing a tool result drops its images with it, and for a browser result
// the image is nearly all of it: a line of text and 1,400 tokens of pixels.
// The floor that decides whether a pass is worth a cache miss used to see only
// the line, so a pass that would have freed ten screenshots looked like fifty
// tokens and was refused.
func TestClearingWeighsTheScreenshotsItFrees(t *testing.T) {
	history := browsingHistory(12)
	edit := ContextEditConfig{Trigger: 1000, Keep: 2, ClearAtLeast: 4000}
	screenshots := func(view []llm.Message) (n int) {
		for _, m := range view {
			for _, b := range m.Content {
				n += len(b.Images)
			}
		}
		return n
	}

	seeing := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ImageResolver: refResolver, ContextEdit: edit})
	seeing.SetMessages(history)
	view, stat := editContext(history, seeing.activeContextEditConfig(), nil, 20_000)
	if stat.ClearedResults != 10 || stat.ClearedImages != 10 || screenshots(view) != 2 {
		t.Fatalf("cleared %d results and %d images, %d screenshots left in the prompt; want the ten oldest gone",
			stat.ClearedResults, stat.ClearedImages, screenshots(view))
	}
	if stat.ClearedImageTokens < 10*(viewportTokens-40) || stat.ClearedImageTokens > 10*viewportTokens {
		t.Fatalf("ten screenshots are reported as %d tokens, want about %d", stat.ClearedImageTokens, 10*viewportTokens)
	}
	// The text figure stays what it was: the results' text, and no pixels in it.
	if stat.ClearedTokens > 400 {
		t.Fatalf("ClearedTokens = %d: the images were folded into the text figure", stat.ClearedTokens)
	}
	if screenshots(history) != 12 {
		t.Fatal("clearing rewrote the history instead of the view")
	}

	// A model that reads text gets no pixels, so the same pass frees fifty
	// tokens and is still not worth it.
	blind := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ContextEdit: edit})
	blind.SetMessages(history)
	if _, stat := editContext(history, blind.activeContextEditConfig(), nil, 20_000); stat.Cleared() {
		t.Fatalf("a text-only session cleared %d results for their stand-in text", stat.ClearedResults)
	}

	// An image the budget has already retired is a line of text. Clearing its
	// result frees no pixels, and must not be counted as if it did.
	retired := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(), ImageResolver: refResolver,
		ContextEdit: edit, ImageBudget: ImageBudgetConfig{MaxImages: 4, KeepImages: 2}})
	retired.SetMessages(history)
	if pixels, notes := sentAsPixels(retired.resolveImages(history)); len(pixels) != 2 || len(notes) != 10 {
		t.Fatalf("pixels=%d notes=%d", len(pixels), len(notes))
	}
	if _, stat := editContext(history, retired.activeContextEditConfig(), nil, 20_000); stat.Cleared() || stat.ClearedImages != 0 {
		t.Fatalf("results whose images were already retired were cleared for %d images", stat.ClearedImages)
	}
}
