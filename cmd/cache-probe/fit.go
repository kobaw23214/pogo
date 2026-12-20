package main

import (
	"math"
	"sort"
	"strings"
)

// Reading a round.
//
// A provider's cache keys on a prefix of the request as it lays the request
// out, and the layout is not ours: the endpoints pogo uses put the tool
// declarations, the system prompt and the messages in an order of their own.
// A change to one layer costs everything the provider placed after it. So the
// order decides what each kind of change costs, and it is read from the round
// rather than assumed.
//
// Each step keeps, if the order is X, a share of the request that X predicts:
// appending a tool keeps everything up to the end of the tools, a new first
// line in the system prompt keeps everything in front of the system prompt,
// and so on. The layers' sizes come from the request itself, scaled to the
// provider's own token count of the cold request. Every order is scored by how
// far its predictions sit from what the steps kept, and the closest wins. One
// more hypothesis stands beside the six orders, because a provider was seen to
// behave that way: any change to the tools or the system prompt loses
// everything.
//
// The fit is reported with its error. A provider that caches in blocks of 64
// or 128 tokens keeps a little less than a prediction, which is noise of a
// percent or two; an error of more than about a tenth of the request means no
// order describes this line, and the per-step table is the finding.

// order names an arrangement of the three layers: T tools, S system prompt,
// M messages. fixedAllOrNothing is the extra hypothesis.
const fixedAllOrNothing = "fixed"

var orders = []string{"TSM", "TMS", "STM", "SMT", "MTS", "MST", fixedAllOrNothing}

// orderLabel says an order in words.
func orderLabel(o string) string {
	if o == fixedAllOrNothing {
		return "工具或系统提示有一处变动就全部不命中"
	}
	names := map[byte]string{'T': "工具声明", 'S': "系统提示", 'M': "消息"}
	parts := make([]string, 0, 3)
	for i := 0; i < len(o); i++ {
		parts = append(parts, names[o[i]])
	}
	return strings.Join(parts, " → ")
}

// sizes is a request's layers in the provider's tokens.
type sizes struct {
	T, S, M, Last, Head float64
}

// scaleLayers converts a request's layer bytes into tokens, in proportion to
// the provider's count of the whole request.
func scaleLayers(lb layerBytes, promptTokens int64) sizes {
	total := float64(lb.Tools + lb.System + lb.Messages)
	if total == 0 || promptTokens <= 0 {
		return sizes{}
	}
	k := float64(promptTokens) / total
	return sizes{
		T: float64(lb.Tools) * k, S: float64(lb.System) * k, M: float64(lb.Messages) * k,
		Last: float64(lb.Last) * k, Head: float64(lb.Head) * k,
	}
}

// predicted is how many tokens of a step's request order o says stay cached.
// ok is false for a step that says nothing about the order.
func predicted(o string, step string, z sizes) (float64, bool) {
	layerOrder := o
	if o == fixedAllOrNothing {
		layerOrder = "TSM"
		switch step {
		case stepSystemSuffix, stepSystemPrefix, stepToolAppended, stepToolEdited:
			return 0, true
		}
	}
	size := map[byte]float64{'T': z.T, 'S': z.S, 'M': z.M}
	before := func(layer byte) float64 {
		var sum float64
		for i := 0; i < len(layerOrder) && layerOrder[i] != layer; i++ {
			sum += size[layerOrder[i]]
		}
		return sum
	}
	switch step {
	case stepNewTurn:
		return before('M') + z.M, true
	case stepUserEdited:
		return before('M') + z.M - z.Last, true
	case stepSystemSuffix:
		return before('S') + z.S, true
	case stepSystemPrefix:
		return before('S'), true
	case stepToolAppended:
		return before('T') + z.T, true
	case stepToolEdited:
		return before('T'), true
	case stepHistoryClear:
		return before('M') + z.Head, true
	}
	return 0, false
}

// orderFit is one hypothesis's score: the root-mean-square distance between
// what it predicts and what the steps kept, as a share of the request.
type orderFit struct {
	Order string  `json:"order"`
	Label string  `json:"label"`
	Error float64 `json:"error"`
}

// fitOrder scores every order against one round. kept maps a step to the
// tokens it found cached; reach is the share of an identical request this
// provider serves from cache at all (the repeat step), by which every
// prediction is scaled. Nothing is returned without a usable repeat.
func fitOrder(kept map[string]float64, z sizes, prompt float64, reach float64) []orderFit {
	if prompt <= 0 || reach <= 0 {
		return nil
	}
	var fits []orderFit
	for _, o := range orders {
		var sum float64
		n := 0
		for _, s := range steps {
			k, measured := kept[s.name]
			p, informative := predicted(o, s.name, z)
			if !measured || !informative {
				continue
			}
			d := (k - p*reach) / prompt
			sum += d * d
			n++
		}
		if n == 0 {
			continue
		}
		fits = append(fits, orderFit{Order: o, Label: orderLabel(o), Error: math.Sqrt(sum / float64(n))})
	}
	sort.SliceStable(fits, func(i, j int) bool { return fits[i].Error < fits[j].Error })
	return fits
}

// goodFit is the largest error at which the best order is taken as the answer.
const goodFit = 0.1

// Verdicts on appending a tool, the premise behind not adding a dispatch tool
// (docs/sota-program.md §6, decision 2): a deferred group of tools arrives at
// the end of the list once per conversation, and that is cheap only if the
// history in front of it is not read again.
const (
	appendKeepsHistory   = "keeps_history"
	appendRereadsHistory = "rereads_history"
	appendPartly         = "partly"
	appendUnknown        = "unknown"
)

// appendVerdict reads the tool_appended step: of the history this request
// carried, how much the provider had to read again.
func appendVerdict(rereadTokens, historyTokens float64) string {
	if historyTokens <= 0 || rereadTokens < 0 {
		return appendUnknown
	}
	switch share := rereadTokens / historyTokens; {
	case share >= 0.8:
		return appendRereadsHistory
	case share <= 0.2:
		return appendKeepsHistory
	}
	return appendPartly
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}
