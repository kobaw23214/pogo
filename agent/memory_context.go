package agent

import (
	"fmt"
	"math"
	"strings"
)

// ReplaceMemoryContext updates only the memory listing. The host serializes
// this with runs and compaction; history and the visible tool set are kept.
// Already-read note bodies belong to history, not to this listing.
func (a *Agent) ReplaceMemoryContext(section string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running {
		return fmt.Errorf("cannot replace memory during an active run")
	}
	text := strings.TrimSpace(section)
	parts := make([]PromptPart, 0, len(a.systemPromptParts)+1)
	replaced := false
	for _, part := range a.systemPromptParts {
		if part.Key != PromptPartMemory {
			parts = append(parts, part)
			continue
		}
		if !replaced && text != "" {
			parts = append(parts, PromptPart{Key: PromptPartMemory, Text: "\n" + text + "\n"})
		}
		replaced = true
	}
	if !replaced && text != "" {
		parts = append(parts, PromptPart{Key: PromptPartMemory, Text: "\n" + text + "\n"})
	}
	prompt := JoinPromptParts(parts)
	if prompt == a.systemPrompt {
		return nil
	}
	a.systemPrompt, a.systemPromptParts = prompt, parts
	// Recompute fixed costs without resetting MCP/Skill selection. Even a
	// same-sized edit invalidates the provider's earlier prompt measurement.
	a.applyMCPView(a.schemas, a.mcpViewKey)
	a.measuredThrough = math.MaxInt
	return nil
}
