package agent

import (
	"strings"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Keep the Agent owner's instructions. Skill inventories, personal memory,
// workspace paths and tool catalogues have no place on the vision route.
func (a *Agent) visionSystem() string {
	var base strings.Builder
	for _, p := range a.systemPromptParts {
		switch p.Key {
		case PromptPartAgent, PromptPartOther:
			base.WriteString(p.Text)
		}
	}
	return base.String()
}

// The private vision route is stateless. Send only the validated goal,
// the current semantic view and the ordered sample(s). It needs no fake
// assistant tool calls, private frame handles or stale reasoning blocks.
func visionPrompt(msgs []llm.Message, fullDesktop, detail, restricted bool) []llm.Message {
	if len(msgs) == 0 {
		return nil
	}
	m := msgs[0]
	m.Content = append([]llm.Block(nil), m.Content...)
	for _, msg := range msgs[1:] {
		for _, b := range msg.Content {
			if b.Type != llm.BlockToolResult {
				continue
			}
			m.Content = append(m.Content, llm.Block{Type: llm.BlockText, Text: "\n" + b.Text})
			for i, im := range b.Images {
				label := "\nCurrent frame. Only the authorized foreground target is actionable."
				if fullDesktop && im.ImageRef == tools.ComputerDetailMarker {
					label = "\nEnlarged detail from the following current desktop image. Same instant, not a previous observation. Read-only. Never use coordinates from this crop."
				} else if i+1 < len(b.Images) {
					label = "\nPrevious image for comparison only."
				} else if fullDesktop && restricted {
					label = "\nCurrent desktop image. No coordinates or keyboard input."
				} else if fullDesktop {
					label = "\nLatest image of all displays. Current coordinates only."
					if detail {
						label = "\nLatest foreground detail. Use coordinates within this image only."
					}
				}
				im.ImageRef = ""
				m.Content = append(m.Content, llm.Block{Type: llm.BlockText, Text: label}, im)
			}
		}
	}
	return []llm.Message{m}
}
