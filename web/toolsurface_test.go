package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

// declarationCapture keeps the tool declarations of the last request that
// carried any, exactly as the loop handed them to the provider client.
type declarationCapture struct {
	mu      sync.Mutex
	schemas []llm.ToolSchema
	system  string
}

func (*declarationCapture) Model() string { return "declaration-fixture" }

func (c *declarationCapture) Stream(_ context.Context, system string, _ []llm.Message, schemas []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	c.mu.Lock()
	if len(schemas) > 0 {
		c.schemas, c.system = schemas, system
	}
	c.mu.Unlock()
	return plainTurn()
}

// What a conversation on the page declares to the model, measured on the
// request itself.
//
// agent.TestToolSchemasStaySmall pins fourteen tools: the file and shell
// built-ins with delegation, which is the registry a session starts from. No
// conversation on the page sends that. A conversation with a Studio Agent adds
// the tools the server gives every session (questions to the user, background
// shell tasks, the library, shortcuts, Skill lookup) and then whatever the
// Agent's own selection brings: the browser, the document tools of the office
// Skill, background tasks. Those arrive through web/manager.go, where no
// ceiling was watching, and on a real conversation they are a third again of
// what the pinned shape measures — 36.5 KB against 25 KB when this was written
// (docs/context-layering-review-2026-11-12.md).
//
// Two shapes are pinned, the ends of what an Agent can be:
//
//   - a default Agent: created with nothing selected, which is what every new
//     Agent's conversations pay from their first request;
//   - everything selected: every built-in tool and every bundled Skill, the
//     most a selection can declare before MCP servers and uploaded Skills,
//     which belong to a deployment rather than to pogo.
//
// Both are driven through the HTTP API the Studio uses and read from the
// request the loop sends, so they count what a provider receives, not what a
// registry could produce. Bytes are llm.ToolsWireJSON, the request path's own
// serialisation, as in the agent package's test.
//
// The ceilings sit just above what was measured on 2026-11-13 (35,871 bytes
// for 23 tools; 65,371 for 34; bash then grew by 288 bytes when a command at
// its time limit began to be handed to the background, to 36,159 and 65,659;
// plan mode's submit_plan, declared wherever the question tools are, added 996
// more, to 37,154 for 24 tools and 66,654 for 35), with the same sliver of
// headroom the other ceilings carry: about one reworded sentence.
//
// The tool-surface work keeps every tool declared for the whole conversation
// and takes bytes off by merging (docs/sota-agent-core-roadmap.md, item 5):
// one question tool instead of two brought them to 35,634 for 23 tools and
// 65,134 for 34; one docs_read instead of the office Skill's seven parse
// tools brought the second to 62,928 for 28. A shorter subagent description
// (every rule kept, the explanations around them gone) then brought them to
// 34,406 and 61,441, and a shorter tool_result (its query rules now ride on a
// refused query instead of every request) to 32,283 and 59,318; one
// shell_task instead of shell_tasks, shell_output and shell_stop to 31,869
// for 21 tools and 58,904 for 26. Sentences that concerned another tool then
// went to that tool (todo's on background setup, skill_read's on editing) and
// parameter notes that repeated their tool's description went: 31,172 and
// 58,475. With web_fetch (609 bytes, declared only by an Agent that ticks it)
// the second measures 58,926 for 27: what those bytes buy is reading a public
// page without a command, with the page marked as external data. The four
// shortcut tools then stopped repeating in each action what all of them share
// and spelling the card graph out twice (9,550 bytes to 4,990; a refused call
// is told what the declaration leaves out): 26,615 and 54,369. docs_office
// then stopped restating the contract its Skill carries (8,707 bytes to
// 4,281): 49,943 with everything selected; background_task likewise (7,512
// to 3,455): 45,886; skill_save's parameter notes stopped repeating its
// description: 45,467. They are
// meant to move, in one
// direction: the plan for the tool surface (docs/sota-agent-core-roadmap.md,
// item 5) takes the fixed cost of a request down in steps, and each step
// lowers these numbers to what it reached, so the saving cannot quietly grow
// back. Raising one is allowed too — deliberately, saying what the new bytes
// buy. Run with -v for the per-tool list.
//
// 2026-11-15, raised on purpose by 264 bytes: todo's description gained a
// paragraph and a clause about what a person asks to have done later (26,615
// to 26,879, and 45,529 to 45,793; the ceilings with them, the headroom no
// wider). What they buy is in the roadmap, section
// 8, item 15: on hard-longfeat-v4 such a request was acknowledged twelve times
// in twelve and carried out twice.
//
// 2026-11-23: project_git added a default declaration and the file tools gained
// literal-path guidance. Compacting those declarations and bash recovers the
// default budget with all 22 tools. The 27-tool budget follows the saving.
//
// 2026-12-16: workspace paths, attachment IDs and ZIP guidance are included
// in the current baseline (28,058 and 43,509). shell_describe adds 619
// bytes for offline discovery. Allow up to 300 more for the Bash summary
// with all supported hints present, keeping command details off the wire.
//
// 2026-12-21: the two scoped lookups add 381 bytes for workspace_info
// and 685 for memory_search. Cap their combined size separately. The
// remaining 300 bytes cover the revised directory, ZIP and glob guidance.
// The default and fully selected requests measured 30,335 and 45,786.
const lookupWireBudget = 1100
const newFileToolBudget = lookupWireBudget + 300

// The prompt also explains the current workspace boundary, how to look up
// older decisions, and how to reference attachments across handoffs.
// Fixed totals with that guidance measured 41,434 and 61,595 bytes.
const fileAndLookupPromptBudget = 750

func TestPageSessionToolDeclarationsStayWithinBudget(t *testing.T) {
	for _, shape := range []struct {
		name    string
		ceiling int
		// selection builds the Agent's capability fields from the bundled
		// Skills; nil selects nothing, the Studio's default.
		selection func(bundled []skills.Skill) map[string]any
	}{
		{name: "default agent", ceiling: 29180 + newFileToolBudget},
		{name: "everything selected", ceiling: 44620 + newFileToolBudget, selection: everythingSelected},
	} {
		t.Run(shape.name, func(t *testing.T) {
			budgetTempRoot(t)
			dirs, err := skills.MaterializeEmbedded(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bundled, _ := skills.Load(skills.Options{Cwd: t.TempDir(), UserDir: t.TempDir(), Embedded: dirs})
			if len(bundled) == 0 {
				t.Fatal("no bundled Skills were loaded; the shape would be measured without them")
			}
			capture := &declarationCapture{}
			h := newHarness(t, func(int) (llm.Response, error) { return plainTurn() }, func(c *Config) {
				c.Skills = bundled
				// A browser and an office editor are part of a deployment; without
				// them the tools that drive them are never declared.
				c.BrowserURL, c.BrowserToken = "http://127.0.0.1:9", "test-only-token"
				c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return capture }
			})
			h.mgr.officeForSession = func(string, string, *identity.Scope, *Hub) tools.OfficeLink { return &registrationOfficeLink{} }

			var extra map[string]any
			if shape.selection != nil {
				extra = shape.selection(bundled)
			}
			def := postStudioAgent(t, h, studioAgentCapsBody("declarations", "ready", extra), http.StatusCreated)
			sid := startStudioConversation(t, h, def.ID)
			studioAsk(t, h, sid, "hello")

			capture.mu.Lock()
			schemas, system := capture.schemas, capture.system
			capture.mu.Unlock()
			if len(schemas) == 0 {
				t.Fatal("the conversation's request declared no tools")
			}
			wire, err := llm.ToolsWireJSON(schemas)
			if err != nil {
				t.Fatalf("tool declarations do not marshal, which would fail every request: %v", err)
			}
			t.Logf("%s: %d bytes of tool declarations across %d tools (fingerprint %s); the system prompt of this bare fixture is %d bytes",
				shape.name, len(wire), len(schemas), llm.Fingerprint(wire), len(system))
			var lookupBytes int
			for _, s := range schemas {
				one, err := llm.ToolsWireJSON([]llm.ToolSchema{s})
				if err != nil {
					t.Fatalf("marshalling %s: %v", s.Name, err)
				}
				if s.Name == tools.MemorySearchName || s.Name == tools.WorkspaceInfoName {
					lookupBytes += len(one)
				}
				t.Logf("  %-26s %5d bytes (description %d)", s.Name, len(one), len(s.Description))
			}
			if lookupBytes > lookupWireBudget {
				t.Errorf("context lookups cost %d bytes, over the %d limit", lookupBytes, lookupWireBudget)
			}
			if len(wire) > shape.ceiling {
				t.Errorf("a %s conversation declares %d bytes of tools, over the %d ceiling. Every request of every such "+
					"conversation carries them. Adding is allowed — raise this deliberately and say what the new bytes buy; "+
					"run this test with -v to see which tool moved", shape.name, len(wire), shape.ceiling)
			}
			// A ceiling far above the measurement has stopped watching.
			if slack := shape.ceiling - len(wire); slack > 2000 {
				t.Errorf("a %s conversation declares %d bytes of tools, %d under its %d ceiling: lower the ceiling to just above "+
					"the new size so the saving cannot grow back unnoticed", shape.name, len(wire), slack, shape.ceiling)
			}
		})
	}
}

// fixedCostRoot stands in for a budget test's temporary root when it is
// measured. The working directory and every bundled Skill's location sit under
// that root, so the prompt carries it twice for a default Agent and nine times
// with everything selected, and read as it is the measure followed TMPDIR: a
// 168-character TMPDIR put the second shape 1,404 bytes over its ceiling
// (2026-11-15, the ./web run of a session whose TMPDIR is a long scratch path).
// With a fixed stand-in the ceilings watch the prompt and the declarations, not
// the machine.
const fixedCostRoot = "/tmp/pogo-fixed-cost"

// budgetTempRoot makes the test's temporary directories free of symlinks and
// returns the root they share; call it before anything else takes a
// t.TempDir(). macOS's default TMPDIR (/var/folders/…) runs through the /var
// symlink, and private storage refuses such a path (skillauthor's "must not
// traverse symlinks"), which failed the conversation before anything was
// measured.
func budgetTempRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", dir)
	return filepath.Dir(t.TempDir())
}

// pathFree is s with the test's temporary root replaced by fixedCostRoot.
func pathFree(s, root string) string { return strings.ReplaceAll(s, root, fixedCostRoot) }

// everythingSelected ticks every built-in tool and every bundled Skill: the
// most a selection can declare before MCP servers and uploaded Skills.
func everythingSelected(bundled []skills.Skill) map[string]any {
	var ids []string
	for _, sk := range bundled {
		ids = append(ids, skillIDOf(sk))
	}
	var names []string
	for name := range tools.BuiltinNameSet() {
		names = append(names, name)
	}
	sort.Strings(names)
	return map[string]any{"skills": ids, "tools": names}
}

// The whole fixed cost of a request — the system prompt and the tool
// declarations — for a default Agent's page conversation with citations on.
// The roadmap's goal is 40 KB (docs/sota-agent-core-roadmap.md, item 5); the
// ceiling follows what has been reached, the same way the declaration
// ceilings do, so a saving cannot grow back. The fixture's system prompt is
// the server's own, without an Agent's instructions, memory notes or project
// files, which a real conversation adds on top.
//
// 2026-11-13, after the first merges and trims: 42,283 bytes (system prompt
// 10,000, 23 declarations 32,283), 2.3 KB above the goal; after shell_task,
// 41,871 (system prompt 10,002, 21 declarations 31,869). Then the prompt lost
// what only some conversations need or another place already says (the
// contract for quotations in a declared JSON answer, how a managed website
// serves its images, three sentences a declaration repeats) and so did the
// declarations: 39,930 (system prompt 8,758, 21 declarations 31,172). That is
// the goal reached with 70 bytes to spare, so the ceiling is the goal itself.
// The fixture's working directory is in the prompt twice and its temporary
// name varies by a digit or two, so the measure moves by a few bytes.
//
// What is left is mostly not prose to trim: the four shortcut tools are
// 9.5 KB of the declarations (shortcut_manage 5.9 KB) and tool_result 4 KB.
// Room for anything new has to come from there (roadmap item 5).
//
// 2026-11-14: it came from there. The shortcut tools went from 9,550 bytes to
// 4,990 and the fixed cost to 35,373 (system prompt 8,758, 21 declarations
// 26,615), 4.6 KB under the goal. The ceiling follows the measure down, as
// the declaration ceilings do, so the room is spent by decision.
//
// 2026-11-15: the temporary root is measured as fixedCostRoot, so TMPDIR no
// longer moves the number. The fixture's root under a short TMPDIR was 86
// bytes longer than the stand-in in its two places; measure and ceiling came
// down together (35,371 to 35,285, and 35,600 to 35,500), the headroom no wider.
//
// 2026-11-15, raised on purpose by 837 bytes, to 36,122: todo's description on
// requests for later (264) and the two sentences on what a fix owes that follow
// edit and write (agent/codefix.go, 573). What they buy is measured in the
// roadmap, section 8, item 15. Measure and ceiling went up together (the ceiling
// to 36,330), the headroom no wider.
//
// 2026-12-03: write's pointer to edit (112 bytes) and what read gives for a
// directory (56) had brought it to 36,280, 50 under the ceiling. The trims
// listed under the shape with everything selected bring it to 36,138.
//
// 2026-12-04: write's note on where scripts go stopped naming bash, which an
// Agent without bash read as having one (tools/write.go): 36,111.
//
// 2026-12-16: the workspace and attachment instructions bring this shape
// to 38,416 bytes before the shell inventory budgeted above (up to 919).
func TestPageSessionFixedCostStaysWithinBudget(t *testing.T) {
	const ceiling = 39530 + newFileToolBudget + fileAndLookupPromptBudget
	root := budgetTempRoot(t)
	capture := &declarationCapture{}
	h := newHarness(t, func(int) (llm.Response, error) { return plainTurn() }, func(c *Config) {
		c.Citations = true
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return capture }
	})
	def := postStudioAgent(t, h, studioAgentCapsBody("fixed cost", "ready", nil), http.StatusCreated)
	sid := startStudioConversation(t, h, def.ID)
	studioAsk(t, h, sid, "hello")

	capture.mu.Lock()
	schemas, system := capture.schemas, pathFree(capture.system, root)
	capture.mu.Unlock()
	raw, err := llm.ToolsWireJSON(schemas)
	if err != nil {
		t.Fatal(err)
	}
	wire := pathFree(string(raw), root)
	fixed := len(wire) + len(system)
	t.Logf("fixed cost %d bytes: system prompt %d, %d tool declarations %d", fixed, len(system), len(schemas), len(wire))
	if fixed > ceiling {
		t.Errorf("a default Agent's page conversation carries %d bytes of system prompt and tool declarations on every request, over the %d ceiling", fixed, ceiling)
	}
	if slack := ceiling - fixed; slack > 2000 {
		t.Errorf("the fixed cost is %d bytes, %d under its %d ceiling: lower the ceiling to just above it", fixed, slack, ceiling)
	}
}

// The same measure at the other end of what an Agent can be: every built-in
// tool and every bundled Skill ticked, citations on, a browser and a document
// editor configured. Nobody is expected to tick everything; the shape shows
// what the optional capabilities cost when they are all there, and the roadmap
// (docs/sota-agent-core-roadmap.md, item 5) lists where it could come down.
// Run with -v for the prompt's parts and the largest declarations.
//
// 2026-11-14: 70,471 bytes (system prompt 16,102, 27 declarations
// 54,369). The ceiling sits just above, so growth is a decision here too.
// The roadmap's goal for this shape is 56 KB; each step toward it lowers the
// ceiling to what it reached: docs_office, 66,045; background_task, 61,988;
// skill_save, 61,569; the download citation rule riding on its receipt
// instead of the prompt, 60,947. What is left before 56 KB is listed in the
// roadmap with what each piece would take: the browser tool (6.8 KB, already
// terse, its batch-step schema pinned by its own tests), the Skill list (4.2
// KB of descriptions and locations) and the citation rules (4.7 KB).
// The fixture has no managed web services, so web_service and its rules
// (5.2 KB and 3.5 KB) are not in the shape, and the agent-workflows group
// (7.9 KB) is declared only once its Skill is read.
//
// 2026-11-15: the roadmap's 56 KB goal for this shape was dropped (the cached
// prefix is cheap; trimming further would cost the descriptions), and the
// temporary root is measured as fixedCostRoot, so TMPDIR no longer moves the
// number. In nine places the stand-in is 441 bytes shorter than the fixture's
// root under a short TMPDIR; measure and ceiling came down together (61,018 to
// 60,577, and 61,200 to 60,750), the headroom no wider.
//
// 2026-11-15, raised on purpose by the same 837 bytes as the default shape, to
// 61,414 (see there); the ceiling to 61,580, the headroom no wider.
// Removing the scheduling Skill and its tools brings this fixture below 58.4 KB.
//
// 2026-12-03: three additions since November 23 took it from 56,177 to
// 56,419, 19 bytes over: write saying that part of a file is changed with
// edit, and why (112 bytes), the agent-workflows Skill naming its MCP event
// triggers, versions and templates (74), and read saying what it gives for a
// directory (56). The bytes came back without changing what anything says:
// bash's timeout no longer names one limit twice (43), write and read say
// theirs in fewer words (33), the base prompt no longer repeats write's rule
// about edit (48), and the path note the six file tools share is three bytes
// shorter (18): 56,277, the ceiling unchanged.
//
// 2026-12-04: the same note of write's, 27 bytes shorter: 56,250.
//
// 2026-12-16: 58,577 bytes with the updated workspace and attachment
// instructions, plus up to 919 for the same Bash summary and lookup.
func TestPageSessionFixedCostWithEverythingSelected(t *testing.T) {
	const ceiling = 59700 + newFileToolBudget + fileAndLookupPromptBudget
	root := budgetTempRoot(t)
	dirs, err := skills.MaterializeEmbedded(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bundled, _ := skills.Load(skills.Options{Cwd: t.TempDir(), UserDir: t.TempDir(), Embedded: dirs})
	if len(bundled) == 0 {
		t.Fatal("no bundled Skills were loaded; the shape would be measured without them")
	}
	capture := &declarationCapture{}
	h := newHarness(t, func(int) (llm.Response, error) { return plainTurn() }, func(c *Config) {
		c.Skills = bundled
		c.Citations = true
		c.BrowserURL, c.BrowserToken = "http://127.0.0.1:9", "test-only-token"
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return capture }
	})
	h.mgr.officeForSession = func(string, string, *identity.Scope, *Hub) tools.OfficeLink { return &registrationOfficeLink{} }
	def := postStudioAgent(t, h, studioAgentCapsBody("everything", "ready", everythingSelected(bundled)), http.StatusCreated)
	sid := startStudioConversation(t, h, def.ID)
	studioAsk(t, h, sid, "hello")

	capture.mu.Lock()
	schemas, system := capture.schemas, pathFree(capture.system, root)
	capture.mu.Unlock()
	raw, err := llm.ToolsWireJSON(schemas)
	if err != nil {
		t.Fatal(err)
	}
	wire := pathFree(string(raw), root)
	fixed := len(wire) + len(system)
	t.Logf("fixed cost with everything selected %d bytes: system prompt %d, %d tool declarations %d", fixed, len(system), len(schemas), len(wire))
	// The prompt's parts as the context meter itemizes them: tokens, so each
	// is within three bytes of its size.
	_, parts := h.session(sid).agent.OverheadBreakdown()
	for _, part := range parts {
		if part.Kind == agent.OverheadPrompt {
			t.Logf("  prompt %-16s about %5d bytes", part.Name, part.Tokens*llm.BytesPerToken)
		}
	}
	sizes := map[string]int{}
	var names []string
	for _, s := range schemas {
		one, _ := llm.ToolsWireJSON([]llm.ToolSchema{s})
		sizes[s.Name] = len(one)
		names = append(names, s.Name)
	}
	sort.Slice(names, func(i, j int) bool { return sizes[names[i]] > sizes[names[j]] })
	for _, name := range names {
		t.Logf("  tool   %-16s %5d bytes", name, sizes[name])
	}
	if fixed > ceiling {
		t.Errorf("a page conversation with everything selected carries %d bytes of system prompt and tool declarations on every request, over the %d ceiling. "+
			"Raise it deliberately and say what the new bytes buy", fixed, ceiling)
	}
	if slack := ceiling - fixed; slack > 2000 {
		t.Errorf("the fixed cost with everything selected is %d bytes, %d under its %d ceiling: lower the ceiling to just above it", fixed, slack, ceiling)
	}
}
