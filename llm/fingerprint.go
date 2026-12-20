package llm

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
)

// Fingerprints name the parts of a request a provider's prompt cache keys on,
// so that a call which found no cache can be explained afterwards from the
// transcript alone: was it the tool declarations that changed, the system
// prompt, or the history in front of the new messages.
//
// A provider caches a request by prefix. On the endpoints pogo talks to the
// order is tool declarations, system prompt, messages (one of them puts the
// system prompt first), so a change anywhere re-reads everything behind it:
// one edited tool description costs the whole conversation. Nothing in a
// response says which layer moved. Recording a short hash of each layer with
// the call (CallStats) is what makes the question answerable.
//
// A fingerprint is twelve hex characters, the first six bytes of a SHA-256.
// It is compared only against the fingerprints of the calls next to it, never
// used as a key anyone could forge something against, so 48 bits is far more
// than the job needs and short enough to read in a transcript.

// fingerprintBytes is how much of the hash is kept.
const fingerprintBytes = 6

// Fingerprint is the short name of some bytes.
func Fingerprint(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:fingerprintBytes])
}

// ToolsFingerprint names a set of tool declarations exactly as a request
// serialises them (ToolsWireJSON), so it moves when and only when the bytes a
// provider receives move: a description, a parameter, the order of the tools.
// No tools at all is a fingerprint too — a request without declarations is a
// different prefix from one with them. Empty only when the declarations cannot
// be serialised, which would fail the request itself.
func ToolsFingerprint(tools []ToolSchema) string {
	wire, err := ToolsWireJSON(tools)
	if err != nil {
		return ""
	}
	return Fingerprint(wire)
}

// HistoryFingerprints names the message history of one request, and the part
// of it that an earlier request also carried.
//
// whole covers every message. atHead covers msgs[:head], and is empty when head
// is not a position inside msgs. The caller passes as head the index of the
// assistant message the previous request produced: that request's history was
// msgs[:head] as it looked then, so its whole and this request's atHead are
// equal exactly when nothing in front of the new messages was rewritten since.
// Clearing old tool results, retiring an image, compacting — anything that
// edits the view of earlier messages — shows up as the two differing.
//
// What is hashed is what convert.go sends and nothing else, field by field in
// the same way EstimateTokens counts it: text, tool calls, tool results, the
// pixels or the stand-in text of an image, the note that stands for a file.
// Local bookkeeping (Details, Source, durations, receipts, the call record
// itself) cannot reach a provider and is left out, so it can change without a
// history looking rewritten. Thinking is included although only some models
// have it replayed: a stored thinking block never changes, so it cannot cause
// a false difference, and leaving it out would miss a real one on the models
// that do receive it.
func HistoryFingerprints(msgs []Message, head int) (whole, atHead string) {
	k := newKeyWriter()
	for i, m := range msgs {
		if i == head {
			atHead = k.sum()
		}
		k.message(m)
	}
	if head == len(msgs) {
		atHead = k.sum()
	}
	return k.sum(), atHead
}

// MessageFingerprints names each message on its own, by the same rule as
// HistoryFingerprints. It is for comparing two views of a history position by
// position: the first index where they differ is where the shared prefix ends.
func MessageFingerprints(msgs []Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		k := newKeyWriter()
		k.message(m)
		out[i] = k.sum()
	}
	return out
}

// keyWriter feeds a hash the cache-relevant content of messages. Every field
// is length-prefixed, so two different sequences of fields can never produce
// the same byte stream by running into each other.
type keyWriter struct {
	h   hash.Hash
	buf []byte
}

func newKeyWriter() *keyWriter {
	return &keyWriter{h: sha256.New(), buf: make([]byte, 32<<10)}
}

// sum is the fingerprint of everything written so far; writing may continue.
func (k *keyWriter) sum() string {
	return hex.EncodeToString(k.h.Sum(nil)[:fingerprintBytes])
}

func (k *keyWriter) tag(b byte) {
	k.buf[0] = b
	k.h.Write(k.buf[:1])
}

// str writes one field. The copy through a fixed buffer is what keeps a
// megabyte of history from being allocated a second time on every call.
func (k *keyWriter) str(s string) {
	binary.LittleEndian.PutUint64(k.buf[:8], uint64(len(s)))
	k.h.Write(k.buf[:8])
	for len(s) > 0 {
		n := copy(k.buf, s)
		k.h.Write(k.buf[:n])
		s = s[n:]
	}
}

// pixelSample is how much of each end of an image payload is hashed.
const pixelSample = 8 << 10

// pixels writes an image payload: its length and both ends rather than all of
// it. A request may carry megabytes of base64, and hashing that on every call
// would cost more than everything else here together. The same file resolved
// the same way gives the same bytes; a different encoding or size changes the
// length or the header, which is what the sample holds.
func (k *keyWriter) pixels(dataURL string) {
	if len(dataURL) <= 2*pixelSample {
		k.str(dataURL)
		return
	}
	binary.LittleEndian.PutUint64(k.buf[:8], uint64(len(dataURL)))
	k.h.Write(k.buf[:8])
	k.str(dataURL[:pixelSample])
	k.str(dataURL[len(dataURL)-pixelSample:])
}

func (k *keyWriter) image(b Block) {
	if b.DataURL != "" {
		k.tag('P')
		k.pixels(b.DataURL)
		return
	}
	k.tag('p')
	k.str(ImageStandIn(b))
}

// message mirrors toWireMessagesWithReasoning: a field that function does not
// send must not be written here, and one it sends must be.
func (k *keyWriter) message(m Message) {
	k.tag('M')
	k.str(string(m.Role))
	for _, b := range m.Content {
		switch b.Type {
		case BlockText:
			if b.InputElement {
				k.tag('e')
			} else {
				k.tag('t')
			}
			k.str(b.Text)
		case BlockThinking:
			k.tag('h')
			k.str(b.Text)
		case BlockToolUse:
			k.tag('u')
			k.str(b.ID)
			k.str(b.Name)
			k.str(string(b.Input))
		case BlockToolResult:
			k.tag('r')
			k.str(b.ToolUseID)
			// What the request carries: the text, or for a blank result the
			// sentence that stands in for it (ToolResultContent).
			k.str(ToolResultContent(b))
			for _, im := range b.Images {
				if im.Type != BlockImage {
					continue
				}
				k.tag('o')
				k.str(im.ImageRef)
				k.image(im)
			}
		case BlockImage:
			k.tag('i')
			k.image(b)
		case BlockFile:
			k.tag('f')
			k.str(fileFallbackText(b))
		}
	}
}
