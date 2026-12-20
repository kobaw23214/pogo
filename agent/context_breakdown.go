package agent

import (
	"html"
	"regexp"
	"sort"
	"strings"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// The context breakdown: how the next request's prompt divides into what a
// person can act on — the conversation, the system prompt, each kind of tool
// declaration, Skills, memory — and how far it is from the compaction
// threshold. It is the panel's data, the way Claude Code's /context is.
//
// Every figure is the estimate the threshold is judged against (promptTokens),
// divided into parts. The raw parts are what promptTokens adds up: the
// message view's estimate (the same view: cached tool results, clearing,
// image estimates, state notes) and the fixed cost (system prompt bytes as
// sent, declarations through llm.ToolsWireJSON, both over
// llm.BytesPerToken). When the provider has measured a recent prompt, the
// threshold's figure is that measurement plus the estimated change since,
// and the parts are scaled by the one ratio between it and their raw sum,
// so that they add up to it exactly. Estimate and Measured say which.

// Context share keys: the used categories, then the two that fill the bar
// up to the working window. Stable; interfaces localize them.
const (
	ContextMessages        = "messages"         // the conversation: messages and tool results
	ContextState           = "state"            // state notes the request carries as messages
	ContextSystemPrompt    = "system_prompt"    // base prompt, UI, Agent, runtime state, citation and tool rules
	ContextInstructions    = "instructions"     // instruction files (AGENTS.md, CLAUDE.md)
	ContextMemory          = "memory"           // the memory listing
	ContextMemoryRead      = "memory_read"      // memory bodies still retained in tool results
	ContextSkills          = "skills"           // the Skill listing, loaded Skill bodies, tools a Skill declares
	ContextBuiltinTools    = "builtin_tools"    // native tool declarations
	ContextMCPTools        = "mcp_tools"        // MCP tool declarations
	ContextMCPInstructions = "mcp_instructions" // how to reach deferred MCP tools
	ContextCompactReserve  = "compact_reserve"  // from the compaction threshold to the working window
	ContextFree            = "free"             // what is left below the threshold
)

// ContextShare is one category's tokens; Count is how many things it holds
// where that is meaningful (declarations, notes).
type ContextShare struct {
	Key    string `json:"key"`
	Tokens int64  `json:"tokens"`
	Count  int    `json:"count,omitempty"`
}

// ContextItem is one entry of a category's detail: an MCP server, a Skill, a
// memory note, a deferred tool group, a system-prompt part.
type ContextItem struct {
	Name   string `json:"name"`
	Tokens int64  `json:"tokens"`
	Count  int    `json:"count,omitempty"`
	// OnDemand: declarations that are not sent until asked for (an MCP
	// server's tools behind mcp_describe, a Skill's tools until it is read).
	OnDemandTokens int64 `json:"on_demand_tokens,omitempty"`
	OnDemandCount  int   `json:"on_demand_count,omitempty"`
	// Scope and Size are a memory note's directory scope and its size as the
	// listing shows it; reading the note is what costs its content.
	Scope       string `json:"scope,omitempty"`
	Size        string `json:"size,omitempty"`
	Path        string `json:"path,omitempty"`
	Description string `json:"description,omitempty"`
	DetailID    string `json:"detail_id,omitempty"`
	Status      string `json:"status,omitempty"`
}

// ContextBreakdown is the panel's data for the next request.
type ContextBreakdown struct {
	// ModelWindow is the model's context limit and WorkingWindow the share of
	// it the session works in (WorkingWindow); 0 when unknown.
	ModelWindow   int64 `json:"model_window,omitempty"`
	WorkingWindow int64 `json:"working_window,omitempty"`
	// CompactAt is the automatic compaction threshold, absent when
	// compaction is off; ClearAt the context-clearing trigger likewise.
	CompactAt int64 `json:"compact_at,omitempty"`
	ClearAt   int64 `json:"clear_at,omitempty"`
	// Used is the prompt size the threshold is compared with; ToCompact what
	// is left before compaction (absent when it is off).
	Used      int64 `json:"used"`
	ToCompact int64 `json:"to_compact,omitempty"`
	// Measured: Used rests on the provider's count of a recent prompt plus
	// the estimated change since; otherwise it is the estimate alone.
	// Estimate is the parts' raw sum before they were scaled to Used.
	Measured bool  `json:"measured,omitempty"`
	Estimate int64 `json:"estimate"`
	// SystemBytes and ToolBytes are the exact sizes of the system prompt and
	// of the declarations as the request carries them.
	SystemBytes int `json:"system_bytes"`
	ToolBytes   int `json:"tool_bytes"`
	// SystemFP and ToolsFP fingerprint them the way each model call's record
	// does (fingerprint.go): equal to the last call's system_fp and tools_fp
	// when the breakdown describes what that call sent.
	SystemFP string `json:"system_fp,omitempty"`
	ToolsFP  string `json:"tools_fp,omitempty"`
	// Categories add up to Used, then the reserve and the free space fill the
	// bar to the working window: their sum is max(WorkingWindow, Used), or
	// Used when no window is known.
	Categories []ContextShare `json:"categories"`
	// OnDemand are declarations not in the request, not counted in Used.
	OnDemand []ContextShare `json:"on_demand,omitempty"`
	// The details.
	MCPServers        []ContextItem `json:"mcp_servers,omitempty"`
	Skills            []ContextItem `json:"skills,omitempty"`
	Memory            []ContextItem `json:"memory,omitempty"`
	MemoryRead        []ContextItem `json:"memory_read,omitempty"`
	MemoryTotal       int           `json:"memory_total,omitempty"`
	MemoryOmitted     int           `json:"memory_omitted,omitempty"`
	MemoryPreferences int           `json:"memory_preferences,omitempty"`
	BuiltinTools      []ContextItem `json:"builtin_tools,omitempty"`
	DeferredSet       []ContextItem `json:"deferred_tools,omitempty"`
	SystemParts       []ContextItem `json:"system_parts,omitempty"`
	// Details belong to this exact prompt snapshot. The web endpoint serves
	// only ids in this map; prompt bodies are not duplicated in /context.
	Details map[string]ContextDetail `json:"-"`
}

// ContextBreakdown divides the next request. modelWindow is the model's
// limit and working the working window (both 0 when unknown).
//
// The history is the run's own: call it only while no run, compaction or
// queued start holds the conversation.
func (a *Agent) ContextBreakdown(modelWindow, working int64) ContextBreakdown {
	b := ContextBreakdown{ModelWindow: modelWindow, WorkingWindow: working, CompactAt: a.compactCfg.Threshold, ClearAt: a.contextEdit.Trigger, Details: map[string]ContextDetail{}}

	// The messages, in the view promptTokens estimates.
	view := a.cachedToolPrompt(a.messages)
	view, _ = editContext(view, a.activeContextEditConfig(), a.cleared, 0)
	view = a.imageEstimateView(view)
	withState := a.withStateNotes(view)
	messages := max(int64(0), llm.EstimateTokensFor(a.client, withState))
	state := max(int64(0), messages-max(int64(0), llm.EstimateTokensFor(a.client, view)))
	skillBodies := a.contextSkillBodies(view)
	var bodies int64
	for _, s := range skillBodies {
		bodies += s.Tokens
	}
	bodies = min(bodies, messages-state)

	// The system prompt, part by part, in bytes.
	raw := map[string]int64{}
	prompt := a.modelSystemPrompt()
	b.SystemBytes = len(prompt)
	b.SystemFP, b.ToolsFP = llm.Fingerprint([]byte(prompt)), llm.ToolsFingerprint(a.schemas)
	partBytes := map[string]int{}
	partText := map[string]string{}
	var partOrder []string
	var memoryText string
	for _, p := range append(append([]PromptPart(nil), a.systemPromptParts...), a.systemPromptHints()...) {
		if _, ok := partBytes[p.Key]; !ok {
			partOrder = append(partOrder, p.Key)
		}
		partBytes[p.Key] += len(p.Text)
		partText[p.Key] += p.Text
		if p.Key == PromptPartMemory {
			memoryText += p.Text
		}
	}
	promptTokens := int64(len(prompt) / llm.BytesPerToken)
	var promptSum int64
	for _, key := range partOrder {
		tokens := int64(partBytes[key] / llm.BytesPerToken)
		raw[promptCategory(key)] += tokens
		promptSum += tokens
		it := ContextItem{Name: key, Tokens: tokens, Status: "included"}
		b.addDetail(&it, ContextDetail{Title: key, Kind: ContextSystemPrompt, Content: partText[key]}, key)
		b.SystemParts = append(b.SystemParts, it)
	}
	// Flooring each part loses a little; what the whole prompt costs is the
	// figure the fixed cost uses.
	raw[ContextSystemPrompt] += promptTokens - promptSum

	// The declarations, each measured as the request renders it.
	declared := map[string]bool{}
	servers := map[string]*ContextItem{}
	skills := map[string]*ContextItem{}
	toolDetails := map[string][]llm.ToolSchema{}
	deferredDetails := map[string][]llm.ToolSchema{}
	skillContent := map[string][]string{}
	server := func(name string) *ContextItem {
		if servers[name] == nil {
			servers[name] = &ContextItem{Name: name}
		}
		return servers[name]
	}
	skill := func(name string) *ContextItem {
		if skills[name] == nil {
			skills[name] = &ContextItem{Name: name}
		}
		return skills[name]
	}
	counts := map[string]int{}
	var toolSum int64
	for _, s := range a.schemas {
		declared[s.Name] = true
		tokens := int64(schemaBytes(s) / llm.BytesPerToken)
		toolSum += tokens
		switch kind, group := a.contextToolGroup(s.Name); kind {
		case ContextMCPTools:
			it := server(group)
			it.Tokens += tokens
			it.Count++
			raw[ContextMCPTools] += tokens
			counts[ContextMCPTools]++
			toolDetails[ContextMCPTools+"/"+group] = append(toolDetails[ContextMCPTools+"/"+group], s)
		case ContextSkills:
			it := skill(group)
			it.Status = "declared"
			it.Tokens += tokens
			it.Count++
			raw[ContextSkills] += tokens
			counts[ContextSkills]++
			toolDetails[ContextSkills+"/"+group] = append(toolDetails[ContextSkills+"/"+group], s)
		default:
			raw[ContextBuiltinTools] += tokens
			counts[ContextBuiltinTools]++
			it := ContextItem{Name: s.Name, Description: s.Description, Tokens: tokens, Count: 1, Status: "declared"}
			b.addDetail(&it, ContextDetail{Title: s.Name, Kind: ContextBuiltinTools, Content: contextSchemas([]llm.ToolSchema{s}), Description: s.Description}, s.Name)
			b.BuiltinTools = append(b.BuiltinTools, it)
		}
	}
	b.ToolBytes = toolSchemaBytes(a.schemas)
	// The list's brackets and commas, like the flooring above.
	raw[ContextBuiltinTools] += int64(b.ToolBytes/llm.BytesPerToken) - toolSum

	// Not declared, but declared on request.
	deferred := map[string]*ContextItem{}
	onDemand := map[string]*ContextShare{}
	for _, t := range a.registry.All() {
		if declared[t.Name()] {
			continue
		}
		mt, isMCP := t.(*tools.MCPTool)
		if !isMCP && !tools.Declared(t) {
			continue
		}
		tokens := int64(schemaBytes(modelToolSchema(t)) / llm.BytesPerToken)
		key := ContextBuiltinTools
		if isMCP {
			key = ContextMCPTools
			it := server(mt.ServerName())
			it.OnDemandTokens += tokens
			it.OnDemandCount++
			deferredDetails[ContextMCPTools+"/"+mt.ServerName()] = append(deferredDetails[ContextMCPTools+"/"+mt.ServerName()], modelToolSchema(t))
		} else {
			group := tools.SkillBindingForTool(t.Name())
			if group == "" {
				group = t.Name()
			}
			if deferred[group] == nil {
				deferred[group] = &ContextItem{Name: group}
			}
			deferred[group].Tokens += tokens
			deferred[group].Count++
			deferredDetails[ContextBuiltinTools+"/"+group] = append(deferredDetails[ContextBuiltinTools+"/"+group], modelToolSchema(t))
		}
		if onDemand[key] == nil {
			onDemand[key] = &ContextShare{Key: key}
		}
		onDemand[key].Tokens += tokens
		onDemand[key].Count++
	}

	// Loaded Skill bodies come out of the messages.
	for _, entry := range contextSkillCatalog(partText[PromptPartSkills]) {
		it := skill(entry.Name)
		it.Path, it.Description, it.Status = entry.Path, entry.Description, "available"
		if it.Count > 0 {
			it.Status = "declared"
		}
		it.Tokens += entry.Tokens
		skillContent[entry.Name] = append(skillContent[entry.Name], entry.Content)
	}
	for _, s := range skillBodies {
		it := skill(s.Name)
		it.Tokens += s.Tokens
		it.Status = s.Status
		if it.Path == "" {
			it.Path = s.Path
		}
		skillContent[s.Name] = append(skillContent[s.Name], s.Content)
	}
	memoryReads := a.contextMemoryBodies(view, memoryText)
	var memoryBodies int64
	for _, it := range memoryReads {
		memoryBodies += it.Tokens
	}
	memoryBodies = min(memoryBodies, max(int64(0), messages-state-bodies))
	raw[ContextMessages] = messages - state - bodies - memoryBodies
	raw[ContextState] = state
	raw[ContextSkills] += bodies
	raw[ContextMemoryRead] = memoryBodies
	counts[ContextMemoryRead] = len(memoryReads)

	b.Estimate = toolBudgetAdd(messages, max(int64(0), a.fixedCostTokens))
	if sum := sumShares(raw); sum != b.Estimate {
		// fixedCostTokens was taken when the view was installed; the parts
		// were measured now. They describe the same view, so this is the
		// flooring of a sum against a sum of floors — kept in the system
		// prompt, where the fixed cost's own rounding is.
		raw[ContextSystemPrompt] += b.Estimate - sum
	}
	// As promptTokens: the provider's count of the last prompt plus the
	// estimated change since, when that count describes this history.
	b.Used = b.Estimate
	if a.lastInput > 0 && a.measuredThrough > 0 && a.measuredThrough <= len(a.messages) {
		b.Measured = true
		if b.Estimate >= a.lastPromptEstimate {
			b.Used = toolBudgetAdd(a.lastInput, b.Estimate-a.lastPromptEstimate)
		} else {
			b.Used = max(int64(0), a.lastInput-(a.lastPromptEstimate-b.Estimate))
		}
	}
	scale := func(n int64) int64 {
		if b.Estimate <= 0 || b.Used == b.Estimate {
			return n
		}
		return int64(float64(n)*float64(b.Used)/float64(b.Estimate) + 0.5)
	}

	order := []string{ContextMessages, ContextState, ContextSystemPrompt, ContextInstructions, ContextMemory, ContextMemoryRead, ContextSkills, ContextBuiltinTools, ContextMCPTools, ContextMCPInstructions}
	var used int64
	for _, key := range order {
		share := ContextShare{Key: key, Tokens: max(int64(0), scale(raw[key])), Count: counts[key]}
		used += share.Tokens
		b.Categories = append(b.Categories, share)
	}
	// Rounding is settled in messages first. A prompt made entirely of fixed
	// parts can have no message tokens to absorb a downward correction.
	if used <= b.Used {
		b.Categories[0].Tokens += b.Used - used
	} else {
		remaining := used - b.Used
		for i := range b.Categories {
			remove := min(remaining, b.Categories[i].Tokens)
			b.Categories[i].Tokens -= remove
			remaining -= remove
			if remaining == 0 {
				break
			}
		}
	}

	// The rest of the bar: the reserve above the threshold, the free space
	// below it.
	if total := b.bar(); total > 0 {
		var reserve, free int64
		if b.CompactAt > 0 {
			reserve = max(0, total-max(b.CompactAt, b.Used))
			free = max(0, min(b.CompactAt, total)-b.Used)
			b.ToCompact = max(0, b.CompactAt-b.Used)
		} else {
			free = max(0, total-b.Used)
		}
		b.Categories = append(b.Categories, ContextShare{Key: ContextCompactReserve, Tokens: reserve}, ContextShare{Key: ContextFree, Tokens: free})
	} else if b.CompactAt > 0 {
		b.ToCompact = max(0, b.CompactAt-b.Used)
	}

	for _, key := range []string{ContextBuiltinTools, ContextMCPTools} {
		if s := onDemand[key]; s != nil {
			s.Tokens = scale(s.Tokens)
			b.OnDemand = append(b.OnDemand, *s)
		}
	}
	b.MCPServers = scaledItems(servers, scale)
	b.Skills = scaledItems(skills, scale)
	b.DeferredSet = scaledItems(deferred, scale)
	for i := range b.BuiltinTools {
		b.BuiltinTools[i].Tokens = scale(b.BuiltinTools[i].Tokens)
	}
	for i := range b.SystemParts {
		b.SystemParts[i].Tokens = scale(b.SystemParts[i].Tokens)
	}
	b.Memory = memoryItems(memoryText, scale)
	b.MemoryTotal, b.MemoryOmitted, b.MemoryPreferences = contextMemoryCounts(memoryText, len(b.Memory))
	for i := range b.Memory {
		it := &b.Memory[i]
		b.addDetail(it, ContextDetail{Title: it.Name, Kind: ContextMemory, Path: it.Path, Description: it.Description}, it.Scope+"/"+it.Path+"/"+it.Name)
	}
	for _, body := range memoryReads {
		it := body.ContextItem
		it.Tokens = scale(it.Tokens)
		b.addDetail(&it, ContextDetail{Title: it.Name, Kind: ContextMemoryRead, Content: body.Content, Path: it.Path}, it.Scope+"/"+it.Path)
		b.MemoryRead = append(b.MemoryRead, it)
	}
	for i := range b.MCPServers {
		it := &b.MCPServers[i]
		key := ContextMCPTools + "/" + it.Name
		it.Status = "available"
		if it.Count > 0 {
			it.Status = "declared"
		}
		b.addDetail(it, ContextDetail{Title: it.Name, Kind: ContextMCPTools, Content: contextDeclarationDetail(toolDetails[key], deferredDetails[key])}, key)
	}
	for i := range b.DeferredSet {
		it := &b.DeferredSet[i]
		it.Status = "available"
		key := ContextBuiltinTools + "/" + it.Name
		b.addDetail(it, ContextDetail{Title: it.Name, Kind: ContextBuiltinTools, Content: contextDeclarationDetail(nil, deferredDetails[key])}, key)
	}
	for i := range b.Skills {
		it := &b.Skills[i]
		content := append([]string(nil), skillContent[it.Name]...)
		if schemas := toolDetails[ContextSkills+"/"+it.Name]; len(schemas) > 0 {
			content = append(content, contextSchemas(schemas))
		}
		kind := ContextSkills
		if it.Status == "available" {
			kind = "skill_available"
		}
		b.addDetail(it, ContextDetail{Title: it.Name, Kind: kind, Content: strings.Join(content, "\n\n"), Path: it.Path, Description: it.Description}, it.Name)
	}
	if c := len(b.Memory); c > 0 {
		for i := range b.Categories {
			if b.Categories[i].Key == ContextMemory {
				b.Categories[i].Count = c
			}
		}
	}
	return b
}

// bar is what the categories fill: the working window, else the model's.
func (b ContextBreakdown) bar() int64 {
	if b.WorkingWindow > 0 {
		return b.WorkingWindow
	}
	return b.ModelWindow
}

// promptCategory is the category a system-prompt part counts under.
func promptCategory(key string) string {
	switch key {
	case PromptPartProject:
		return ContextInstructions
	case PromptPartMemory:
		return ContextMemory
	case PromptPartSkills, PromptPartSkillTools:
		return ContextSkills
	case PromptPartMCPDeferred:
		return ContextMCPInstructions
	}
	return ContextSystemPrompt
}

// contextToolGroup is the category a declaration counts under, and its group
// within it: an MCP tool's server, the Skill that declared a tool.
func (a *Agent) contextToolGroup(name string) (category, group string) {
	if t, ok := a.registry.Get(name); ok {
		switch t := t.(type) {
		case *tools.MCPTool:
			return ContextMCPTools, t.ServerName()
		case *tools.SynthTool:
			if skill := t.SkillIdentity().Name; skill != "" {
				return ContextSkills, skill
			}
		}
	}
	return ContextBuiltinTools, name
}

// schemaBytes is one declaration as the request renders it, without the
// list's brackets.
func schemaBytes(s llm.ToolSchema) int {
	if wire, err := llm.ToolsWireJSON([]llm.ToolSchema{s}); err == nil {
		return max(0, len(wire)-2)
	}
	return len(s.Name) + len(s.Description)
}

var skillBlock = regexp.MustCompile(`<skill name="([^"]*)"`)

// memoryItems are the notes the memory listing names, each with what its
// line costs and its size as listed.
func memoryItems(listing string, scale func(int64) int64) []ContextItem {
	var out []ContextItem
	scope, directory := "", ""
	for _, line := range strings.Split(listing, "\n") {
		if m := memoryDir.FindStringSubmatch(line); m != nil {
			scope = html.UnescapeString(m[1])
			directory = contextAttrs(line)["path"]
			continue
		}
		m := memoryNote.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		attrs := contextAttrs(line)
		it := ContextItem{Name: html.UnescapeString(m[1]), Scope: scope, Description: attrs["about"], Status: "available", Tokens: scale(int64((len(line) + 1) / llm.BytesPerToken))}
		it.Path, _ = memoryReadPath([]contextMemoryRoot{{directory, scope}}, "", contextAbsolutePath(directory, it.Name))
		if attrs["kind"] == "preference" {
			it.Status = "preference"
		}
		if s := memorySize.FindStringSubmatch(line); s != nil {
			it.Size = html.UnescapeString(s[1])
		}
		out = append(out, it)
	}
	return out
}

var (
	memoryDir  = regexp.MustCompile(`<directory path="[^"]*" scope="([^"]*)">`)
	memoryNote = regexp.MustCompile(`<note path="([^"]*)"`)
	memorySize = regexp.MustCompile(` size="([^"]*)"`)
)

func scaledItems(m map[string]*ContextItem, scale func(int64) int64) []ContextItem {
	out := make([]ContextItem, 0, len(m))
	for _, it := range m {
		c := *it
		c.Tokens, c.OnDemandTokens = scale(c.Tokens), scale(c.OnDemandTokens)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tokens != out[j].Tokens {
			return out[i].Tokens > out[j].Tokens
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func sumShares(m map[string]int64) int64 {
	var n int64
	for _, v := range m {
		n += v
	}
	return n
}
