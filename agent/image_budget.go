package agent

import (
	"context"
	"fmt"

	"github.com/yosukeno/pogo/llm"
)

// ImageBudgetConfig bounds the images one model request carries as pixels.
//
// Images live in the history by reference and are turned into pixels again for
// every request (resolveImages). Without a bound, a session that takes
// screenshots resends every one of them on every turn: the request body only
// grows, and a browsing task is where it grows fastest. With one, only the most
// recent images travel as pixels; an older one is sent as a short note that
// keeps its name, so the model knows it existed and how to look at it again.
//
// The zero value selects the defaults below, so every caller gets a bound
// without asking for one.
type ImageBudgetConfig struct {
	// MaxImages is the most images a request sends as pixels. Zero uses
	// DefaultImageBudgetMax; negative turns the whole budget off.
	MaxImages int
	// KeepImages is how many of the newest stay as pixels when the budget
	// retires older ones. Zero uses half of MaxImages. The gap between the two
	// is the batch: see imageBudget.
	KeepImages int
	// MaxBytes bounds the image payload of one request, measured as the bytes
	// actually sent (the data URLs). Zero uses DefaultImageBudgetBytes; negative
	// removes the byte bound and leaves the count.
	MaxBytes int64
}

const (
	// DefaultImageBudgetMax is twenty images. By this project's own estimate an
	// image costs about 1,600 tokens (llm.EstimateTokens), so twenty is some
	// 32,000 tokens resent on every turn — a ceiling on what pictures may cost, where
	// before there was none. It is also far more than a task looks at: a
	// browsing session reasons about the page in front of it and the few before
	// it, and an older screenshot shows a state the page has since left. (The
	// group conversation log already takes only the latest four.)
	DefaultImageBudgetMax = 20

	// DefaultImageBudgetBytes is 8 MiB of data URLs. Twenty viewport screenshots
	// as JPEG are a few megabytes, so in the ordinary case the count is what
	// binds and this never fires. It is the guard for the other case — PNG
	// captures, photographs, anything near the 8 MiB one attachment may weigh —
	// where twenty images would be a body several providers refuse outright and
	// every provider is slow to receive, on every turn.
	DefaultImageBudgetBytes int64 = 8 << 20
)

// imageBudget is ImageBudgetConfig with its defaults applied.
//
// Retiring happens in batches, and that is the point of having two numbers per
// bound rather than one. Crossing max does not retire one image, it retires
// down to keep; after that, max-keep more images arrive before anything is
// retired again. A bound that retired one image per turn would change the
// start of the prompt on every turn, and every provider's cache is a prefix
// cache: the whole conversation would be read at full price each time. In
// batches the prefix moves once per batch and is stable in between.
type imageBudget struct {
	off                 bool
	max, keep           int
	maxBytes, keepBytes int64 // maxBytes zero: no byte bound
}

func (c ImageBudgetConfig) resolve() imageBudget {
	if c.MaxImages < 0 {
		return imageBudget{off: true}
	}
	b := imageBudget{max: c.MaxImages, keep: c.KeepImages, maxBytes: c.MaxBytes}
	if b.max == 0 {
		b.max = DefaultImageBudgetMax
	}
	if b.keep <= 0 {
		b.keep = (b.max + 1) / 2
	}
	if b.keep > b.max {
		b.keep = b.max
	}
	if b.maxBytes == 0 {
		b.maxBytes = DefaultImageBudgetBytes
	}
	if b.maxBytes < 0 {
		b.maxBytes = 0
	}
	b.keepBytes = b.maxBytes / 2
	return b
}

// imageKey names one image of the history in a way every request view agrees
// on. Views are built per request and differ in detail: the speaker view inserts
// a block, context editing drops the images of a cleared result. What none of
// them changes is which message an image is in, which tool call it came from,
// and its position among that call's images — or, for an image that is a block
// of its own, its position among the message's image blocks.
type imageKey struct {
	msg  int
	call string
	n    int
}

// imageSlot is where one image sits in a request view.
type imageSlot struct {
	key      imageKey
	msg, blk int
	img      int // index into Block.Images, or -1 when the block is the image
}

func (s imageSlot) in(msgs []llm.Message) *llm.Block {
	b := &msgs[s.msg].Content[s.blk]
	if s.img >= 0 {
		return &b.Images[s.img]
	}
	return b
}

// imageSlots lists a view's images oldest first, which is also the order they
// are retired in.
func imageSlots(msgs []llm.Message) []imageSlot {
	var slots []imageSlot
	for i, m := range msgs {
		direct := 0
		for j, b := range m.Content {
			if b.Type == llm.BlockImage {
				slots = append(slots, imageSlot{key: imageKey{msg: i, n: direct}, msg: i, blk: j, img: -1})
				direct++
			}
			for k, im := range b.Images {
				if im.Type == llm.BlockImage {
					slots = append(slots, imageSlot{key: imageKey{msg: i, call: b.ToolUseID, n: k}, msg: i, blk: j, img: k})
				}
			}
		}
	}
	return slots
}

// planImageBudget decides how many of the oldest live images to retire.
//
// sizes holds the payload of each image that is still a candidate for pixels,
// oldest first. The count bound is applied first; the byte bound then looks at
// what is left. Each retires down to its low-water mark once it is crossed, not
// just back under the limit. The newest image is never retired for its size: it
// is the observation the model has just asked for, and a request too large to
// send says so more usefully than a model answering about a picture it was
// never shown.
//
// reason names the bound that did it: RetiredForCount, RetiredForBytes when the
// byte bound retired any image the count had not, or "" when nothing is retired.
func planImageBudget(b imageBudget, sizes []int64) (retire int, reason string) {
	if b.off {
		return 0, ""
	}
	if len(sizes) > b.max {
		retire, reason = len(sizes)-b.keep, RetiredForCount
	}
	if b.maxBytes > 0 {
		var total int64
		for _, size := range sizes[retire:] {
			total += size
		}
		if total > b.maxBytes {
			for retire < len(sizes)-1 && total > b.keepBytes {
				total -= sizes[retire]
				retire++
				reason = RetiredForBytes
			}
		}
	}
	return retire, reason
}

// Which bound retired a batch of images (ImageRetirement.Reason).
const (
	RetiredForCount = "count"
	RetiredForBytes = "bytes"
)

// ImageRetirement reports one batch of images that a request stopped sending as
// pixels (EventImagesRetired). It is what an interface needs to say so: which
// images, why, and what still travels.
type ImageRetirement struct {
	// Images are the ones this request retired, oldest first.
	Images []RetiredImage `json:"images"`
	// Reason is the bound that was crossed: RetiredForCount or RetiredForBytes.
	Reason string `json:"reason"`
	// Sent and SentBytes are the images the request still carries as pixels,
	// and the bytes of them.
	Sent      int   `json:"sent"`
	SentBytes int64 `json:"sent_bytes"`
	// RetiredTotal is how many images of this conversation are now sent as a
	// note, this batch included.
	RetiredTotal int `json:"retired_total"`
	// MaxImages and MaxBytes are the bounds in force (MaxBytes zero: none), so
	// an interface can say "only the 20 most recent images are sent".
	MaxImages int   `json:"max_images"`
	MaxBytes  int64 `json:"max_bytes,omitempty"`
}

// RetiredImage names one retired image the way the transcript does.
type RetiredImage struct {
	// Ref is the image's path in the session workspace: what a timeline's
	// thumbnail is keyed by, and what analyze_image takes to look at it again.
	Ref string `json:"ref"`
	// Name is the name it was attached under, when it had one.
	Name string `json:"name,omitempty"`
	// CallID is the tool call the image came from; empty for an attachment.
	CallID string `json:"call_id,omitempty"`
}

// resolveImages returns msgs as the request sends them: every image block
// either carrying its data URL, carrying the note that stands in for an image
// the budget has retired, or left for convert.go's description fallback. It
// copies only the messages it rewrites, and returns msgs itself when there is
// nothing to do — the common conversation pays nothing for this feature existing.
//
// An image is retired for good. The set is carried between requests so that a
// retired image stays text whatever the count is later: letting one come back
// when context editing or a quiet stretch freed room would change the prompt's
// prefix twice for nothing, the same flapping the cleared set prevents for
// tool results.
func (a *Agent) resolveImages(msgs []llm.Message) []llm.Message {
	if a.imageResolver == nil {
		return msgs
	}
	slots := imageSlots(msgs)
	if len(slots) == 0 {
		return msgs
	}

	// Only what is still a candidate is read from disk. Before the budget this
	// loop read and encoded every image of the history on every request.
	urls := make([]string, len(slots))
	var live []int // slots that resolved, oldest first
	var sizes []int64
	for i, s := range slots {
		if a.imagesRetired[s.key] {
			continue
		}
		block := s.in(msgs)
		if url, ok := a.imageResolver(block.ImageRef); ok && url != "" {
			urls[i] = url
			live = append(live, i)
			sizes = append(sizes, int64(len(url)))
		}
	}
	budget := a.imageBudget.resolve()
	retire, reason := planImageBudget(budget, sizes)
	a.lastImageRetirement = nil
	if retire > 0 {
		report := &ImageRetirement{Reason: reason, Sent: len(live) - retire, MaxImages: budget.max, MaxBytes: budget.maxBytes}
		for n, i := range live {
			if n >= retire {
				report.SentBytes += sizes[n]
				continue
			}
			if a.imagesRetired == nil {
				a.imagesRetired = make(map[imageKey]bool)
			}
			a.imagesRetired[slots[i].key] = true
			urls[i] = ""
			block := slots[i].in(msgs)
			report.Images = append(report.Images, RetiredImage{Ref: block.ImageRef, Name: block.ImageName, CallID: slots[i].key.call})
		}
		report.RetiredTotal = len(a.imagesRetired)
		a.lastImageRetirement = report
	}

	// What each image turned out to be is remembered for the estimates made
	// before the next request (imageEstimateView): they cannot afford to read
	// the files again, and do not need to.
	a.imagesSent = make(map[imageKey]bool, len(slots))
	return rewriteImages(msgs, slots, func(i int, s imageSlot, block *llm.Block) {
		switch {
		case a.imagesRetired[s.key]:
			block.DataURL, block.ImageNote = "", a.retiredImageNote(*block)
		case urls[i] != "":
			block.DataURL, block.ImageNote = urls[i], ""
			a.imagesSent[s.key] = true
		default:
			a.imagesSent[s.key] = false
			if s.img >= 0 {
				// A tool observation never rides with bytes it did not get from
				// the resolver: whatever the tool left on the block is not for
				// the wire.
				block.DataURL = ""
			}
		}
	})
}

// requestImages is resolveImages for a request that is about to be sent: when
// the budget retired a batch for it, the interfaces are told, once, here.
// Display only — the transcript does not change, and what the model reads in
// the images' place is in the request itself.
func (a *Agent) requestImages(ctx context.Context, out chan<- Event, msgs []llm.Message) []llm.Message {
	view := a.resolveImages(msgs)
	if report := a.lastImageRetirement; report != nil {
		a.lastImageRetirement = nil
		a.emit(ctx, out, Event{Kind: EventImagesRetired, ImagesRetired: report})
	}
	return view
}

// rewriteImages returns a copy of msgs in which edit has been applied to every
// image block. Messages without images are shared with the input.
func rewriteImages(msgs []llm.Message, slots []imageSlot, edit func(i int, s imageSlot, block *llm.Block)) []llm.Message {
	out := append([]llm.Message(nil), msgs...)
	copied := make(map[int]bool)
	copiedImages := make(map[[2]int]bool)
	for i, s := range slots {
		if !copied[s.msg] {
			out[s.msg].Content = append([]llm.Block(nil), msgs[s.msg].Content...)
			copied[s.msg] = true
		}
		if s.img >= 0 && !copiedImages[[2]int{s.msg, s.blk}] {
			block := &out[s.msg].Content[s.blk]
			block.Images = append([]llm.Block(nil), block.Images...)
			copiedImages[[2]int{s.msg, s.blk}] = true
		}
		edit(i, s, s.in(out))
	}
	return out
}

// estimatedPixels marks an image as "will be sent as pixels" in a view that
// exists only to be measured. It is never a real payload and never reaches a
// request: imageEstimateView's result goes to the estimator and nowhere else.
const estimatedPixels = "data:,"

// imageEstimateView returns msgs with every image marked the way the next
// request is expected to send it, for size estimates.
//
// The estimates the loop makes between requests — how full the prompt is, how
// much room a tool batch has — are made on the history as stored, where an
// image is a reference and weighs only its description. That left pictures out
// of every figure the triggers are compared against: twenty screenshots are
// some 27,000 tokens the estimate did not know about.
//
// No file is read for this. An image that was in the last request is counted as
// it went then; a retired one as its note; one that has arrived since is
// assumed to go as pixels if the last request sent any, which is the same
// decision resolveImages will make unless its file has vanished meanwhile.
func (a *Agent) imageEstimateView(msgs []llm.Message) []llm.Message {
	if a.imageResolver == nil {
		return msgs
	}
	slots := imageSlots(msgs)
	if len(slots) == 0 {
		return msgs
	}
	unseen := a.expectsPixels()
	return rewriteImages(msgs, slots, func(_ int, s imageSlot, block *llm.Block) {
		if a.imagesRetired[s.key] {
			block.DataURL, block.ImageNote = "", a.retiredImageNote(*block)
			return
		}
		pixels, seen := a.imagesSent[s.key]
		if !seen {
			pixels = unseen
		}
		if pixels {
			block.DataURL = estimatedPixels
		}
	})
}

// expectsPixels is the estimate's guess for an image no request has carried
// yet. A request that sent pixels settles it; so does one that had images and
// sent none, which is a model that does not see them. Before either, a session
// with a resolver is assumed to send pixels: the guess that keeps an estimate
// on the high side until the first request corrects it.
func (a *Agent) expectsPixels() bool {
	if a.imageResolver == nil {
		return false
	}
	for _, pixels := range a.imagesSent {
		if pixels {
			return true
		}
	}
	return len(a.imagesSent) == 0
}

// clearedImageCost is ContextEditConfig.images for this agent: what clearing a
// tool result would free in pixels. It counts an image the way the estimates
// do — as the last request sent it, or as the next is expected to — and only
// what pixels cost over the text that would stand in for them, because that
// text is already in the result's own count. A retired image frees nothing:
// it is a line of text now.
func (a *Agent) clearedImageCost() func(msg int, result llm.Block) (int, int64) {
	if a.imageResolver == nil {
		return nil
	}
	unseen := a.expectsPixels()
	return func(msg int, result llm.Block) (count int, tokens int64) {
		for k, im := range result.Images {
			if im.Type != llm.BlockImage {
				continue
			}
			key := imageKey{msg: msg, call: result.ToolUseID, n: k}
			if a.imagesRetired[key] {
				continue
			}
			pixels, seen := a.imagesSent[key]
			if !seen {
				pixels = unseen
			}
			if pixels {
				count++
				tokens += max(0, llm.ImageTokens(im)-int64(len(llm.ImageStandIn(im)))/llm.BytesPerToken)
			}
		}
		return count, tokens
	}
}

// batchImageTokens is what the images of a finished tool batch are expected to
// cost in the next request. The batch is not in the history yet when its text
// is budgeted, and its images ride along however that text is cut, so this
// comes out of the room the text is planned into (see cacheToolResults).
func (a *Agent) batchImageTokens(results []llm.Block) int64 {
	if a.imageResolver == nil {
		return 0
	}
	pixels := a.expectsPixels()
	var tokens, text int64
	for _, result := range results {
		for _, im := range result.Images {
			if im.Type != llm.BlockImage {
				continue
			}
			if pixels {
				tokens += llm.ImageTokens(im)
			} else {
				text += int64(len(llm.ImageStandIn(im)))
			}
		}
	}
	return tokens + text/llm.BytesPerToken
}

// retiredImageNote is what the model reads where a retired image was.
//
// It has to do what the pixels no longer can: say that there was an image, name
// it by the path a tool can open, pass on whatever description it carried, and
// say how to see it again. It is a pure function of the block and of whether
// the session can look at images through a helper, so the same image yields the
// same bytes on every later request and the prompt prefix settles.
func (a *Agent) retiredImageNote(b llm.Block) string {
	name := b.ImageRef
	if b.ImageName != "" && b.ImageName != b.ImageRef {
		name = fmt.Sprintf("%s（%s）", b.ImageName, b.ImageRef)
	}
	again := "需要时请重新获取这张图（例如重新截图）"
	if a.registry != nil {
		if _, ok := a.registry.Get("analyze_image"); ok {
			again = "需要再看时调用 analyze_image，image 填 " + b.ImageRef
		}
	}
	if b.ImageAlt != "" {
		return fmt.Sprintf("[较早的图片 %s：本次请求不再附带原图。当时的描述：%s。%s]", name, b.ImageAlt, again)
	}
	return fmt.Sprintf("[较早的图片 %s：本次请求不再附带原图。%s]", name, again)
}
