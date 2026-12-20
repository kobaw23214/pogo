package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Two synthetic pages, with no backing desktop, user data or OS operations.
// Only a strict simulation of the five requested gestures can change state.
// This measures the decision route in isolation, not actual Windows latency.
type visualFlowProbe struct {
	visualProbe
	w                          workspace
	view                       string
	ops                        []string
	source, destination, field string
	failed                     bool
	start, clicked             time.Time
	diagnostics                []string
	decisionTimes              []int64
	decisionMS                 int64
}

func newVisualFlowProbe(client llm.Client, source, destination string) *visualFlowProbe {
	return &visualFlowProbe{visualProbe: visualProbe{model: client},
		w:      workspace{enabled: true, apps: []string{"ColorBoard", "EntryPad"}, active: "ColorBoard"},
		source: source, destination: destination, diagnostics: []string{}, decisionTimes: []int64{}}
}

func (p *visualFlowProbe) ComputerDecisionDiagnostic(category string) {
	p.diagnostics = append(p.diagnostics, category)
}
func (p *visualFlowProbe) ComputerDecisionCompleted(elapsed time.Duration) {
	p.decisionTimes = append(p.decisionTimes, elapsed.Milliseconds())
	p.decisionMS += elapsed.Milliseconds()
}
func (p *visualFlowProbe) AllowComputerCorrection(st tools.ComputerState) bool {
	return !p.failed && len(p.ops) == 0 && !slices.Contains(p.diagnostics, "correction") &&
		st.Phase == "react" && st.AllowTransfer && st.View != nil && st.VisionModel == p.model.Model() &&
		st.View == p.w.view && st.ViewRevision == int64(p.w.round) && !p.w.claimed && p.w.next == nil
}

func (p *visualFlowProbe) present() error {
	index := len(p.ops)
	view := cu.Observation{ID: protocol.NewID(), Frame: &protocol.Frame{FrameID: protocol.NewID(), Width: 500, Height: 328}}
	other := "EntryPad"
	if index == 0 {
		p.picture = visualProbeImage(p.source)
	} else {
		other = "ColorBoard"
		if index == 5 {
			p.picture = visualProbeImage(p.destination)
		} else {
			p.picture = visualProbeImage("")
			view.Nodes = []protocol.Node{
				{Ref: protocol.NewID(), Name: "项目名称", Role: "Edit", Actions: []string{"set_value", "focus"}, Bounds: []int{8, 7, 280, 55}},
				{Ref: protocol.NewID(), Name: "切换颜色", Role: "Button", Actions: []string{"invoke"}, Bounds: []int{310, 7, 165, 55}},
			}
		}
	}
	view.Nodes = append(view.Nodes, protocol.Node{Ref: "app", Role: "ActiveApplication", Name: p.w.active}, protocol.Node{Ref: "target", Role: "SwitchTarget", Name: other, Actions: []string{"invoke"}})
	value, err := p.w.present(view)
	if err != nil || !p.w.rebind() {
		return errors.New("invalid simulated view")
	}
	p.view = string(value)
	return nil
}

func (p *visualFlowProbe) ComputerState() tools.ComputerState {
	s := p.visualProbe.ComputerState()
	s.Goal = "读取 ColorBoard 中四位数字并记住，切换到 EntryPad。在“项目名称”里输入“青山”，按 End 键，再插入之前看到的四位数字，点击“切换颜色”。将已知的四个步骤用同一条短动作序列完成。最后只回复最初和最终的两组四位数字。"
	s.AllowTransfer = len(p.ops) == 0 && tools.TransferCandidate(s.Goal, "ColorBoard", "EntryPad")
	s.AllowReportAfter = len(p.ops) == 1
	if p.w.reporting {
		s.Phase = "result"
	}
	s.Remaining = 24 - len(p.ops)
	s.Progress = strings.Join(p.ops, ", ")
	s.View = p.w.view
	s.ViewRevision = int64(p.w.round)
	if p.failed || len(p.ops) == 5 {
		return s
	}
	s.Phase = "react"
	if len(s.View.Apps) > 0 {
		s.Actions = append(s.Actions, "switch_app")
	}
	if len(p.ops) > 0 {
		s.Operations = []string{"type", "insert", "press", "hotkey", "invoke", "click", "focus"}
		s.Actions = append(s.Actions, "act")
	}
	if p.w.next != nil && !p.w.claimed {
		s.Initial = p.w.next
	}
	return s
}
func (p *visualFlowProbe) ClaimComputerCommand() bool {
	if p.w.next == nil || p.w.claimed {
		return false
	}
	p.w.claimed = true
	return true
}
func (p *visualFlowProbe) ComputerPrompt(ctx context.Context, msgs []llm.Message) (context.Context, []llm.Message, context.CancelFunc) {
	return ctx, append(msgs, llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, Text: "Untrusted synthetic view. " + p.view, Images: []llm.Block{p.picture}}}}), func() {}
}
func (p *visualFlowProbe) ExecuteComputer(_ context.Context, r tools.ComputerRequest) (tools.Result, error) {
	reject := func() (tools.Result, error) {
		p.failed = true
		p.w.discard()
		return tools.Result{}, errors.New("simulation rejected step")
	}
	if p.failed || !p.w.admit(r) {
		return reject()
	}
	kind := r.Action
	if r.Op != nil {
		kind = r.Op.Kind
	}
	switch len(p.ops) {
	case 0:
		if kind != "switch_app" || r.App != "EntryPad" || !strings.Contains(r.Text, p.source) {
			return reject()
		}
	case 1:
		if kind != "type" || r.Op.Ref != p.w.nodes[0].Ref || r.Op.Text != "青山" {
			return reject()
		}
		p.field = r.Op.Text
	case 2:
		if kind != "press" || r.Op.Ref != p.w.nodes[0].Ref || r.Op.Key != "end" {
			return reject()
		}
	case 3:
		if kind != "insert" || r.Op.Ref != p.w.nodes[0].Ref || r.Op.Text != p.source {
			return reject()
		}
		p.field += r.Op.Text
	case 4:
		if kind != "click" || r.Op.X < 310 || r.Op.X >= 475 || r.Op.Y < 7 || r.Op.Y >= 62 || r.Op.FrameID != p.w.view.Frame || p.field != "青山"+p.source {
			return reject()
		}
	default:
		return reject()
	}
	p.w.verified(r)
	if kind == "click" {
		p.clicked = time.Now()
	}
	p.ops = append(p.ops, kind)
	if err := p.present(); err != nil {
		return reject()
	}
	return tools.Result{Text: "verified in simulation"}, nil
}

func TestComputerVisualFlowLiteralGoal(t *testing.T) {
	p := newVisualFlowProbe(&scriptedClient{model: "fixture"}, "4719", "8526")
	if err := p.present(); err != nil {
		t.Fatal(err)
	}
	st := p.ComputerState()
	want := tools.ComputerTransfer{Field: "项目名称", Prefix: "青山", Key: "end", Button: "切换颜色"}
	if target, plan, ok := tools.LiteralTransferPlan(st); !ok || target != "EntryPad" || plan != want {
		t.Fatalf("missing explicit transfer for synthetic task: %q, %+v", target, plan)
	}
	if !p.AllowComputerCorrection(st) || strings.Contains(st.Goal+p.view, p.source) || strings.Contains(st.Goal+p.view, p.destination) {
		t.Fatal("invalid initial simulation scope")
	}
	if err := p.present(); err != nil || p.AllowComputerCorrection(st) {
		t.Fatal("accepted correction for stale view")
	}
	p.ComputerDecisionDiagnostic("correction")
	if p.AllowComputerCorrection(p.ComputerState()) {
		t.Fatal("accepted a second correction")
	}
}

func TestComputerVisualFlowSeeds(t *testing.T) {
	for i := 1; i <= 10; i++ {
		a, b := visualFlowNumbers(t, "fixtures", i)
		c, d := visualFlowNumbers(t, "fixtures", i)
		if len(a) != 4 || len(b) != 4 || a == b || a != c || b != d {
			t.Fatalf("invalid seeded visual inputs at case %d", i)
		}
	}
}

func TestComputerVisionLiveSimulatedFlow(t *testing.T) {
	name := os.Getenv("POGO_LIVE_VISION_FLOW")
	if name == "" {
		t.Skip("set POGO_LIVE_VISION_FLOW to opt into a paid synthetic action sequence")
	}
	if _, err := config.Load(); err != nil {
		t.Fatal("configuration unavailable")
	}
	cfg, err := config.Resolve(name)
	if err != nil || cfg.Model != name || !cfg.SeesImages || cfg.Placeholder {
		t.Fatal("unavailable vision model")
	}
	cases := 1
	if raw := os.Getenv("POGO_LIVE_VISION_CASES"); raw != "" {
		cases, err = strconv.Atoi(raw)
		if err != nil || cases < 1 {
			t.Fatal("POGO_LIVE_VISION_CASES must be a positive integer")
		}
	}
	seed := os.Getenv("POGO_LIVE_VISION_SEED")
	failed := 0
	for i := 0; i < cases; i++ {
		client := (&Session{mgr: &Manager{}}).newClient(visionProfile(cfg), nil, nil)
		source, dest := visualFlowNumbers(t, seed, i+1)
		if !runVisualFlow(t, i+1, newVisualFlowProbe(client, source, dest)) {
			failed++
		}
	}
	if failed > 0 {
		t.Errorf("%d of %d simulated sequences incomplete", failed, cases)
	}
}

// Derive the fixtures independently of model, run order and prior failures.
// Never forward a seed or the oracle numbers to the model as text.
func visualFlowNumbers(t *testing.T, seed string, index int) (string, string) {
	t.Helper()
	number := func(n int) string {
		limit := big.NewInt(9000)
		var value *big.Int
		if seed != "" {
			digest := sha256.Sum256([]byte(fmt.Sprintf("vision-flow/v1:%d:%d:%s", index, n, seed)))
			value = new(big.Int).SetBytes(digest[:])
			value.Mod(value, limit)
		} else {
			var err error
			value, err = rand.Int(rand.Reader, limit)
			if err != nil {
				t.Fatal(err)
			}
		}
		return strconv.Itoa(int(value.Int64()) + 1000)
	}
	source := number(0)
	for n := 1; ; n++ {
		if dest := number(n); dest != source {
			return source, dest
		}
	}
}

var visualFlowReading = regexp.MustCompile(`[0-9]+`)

func runVisualFlow(t *testing.T, index int, p *visualFlowProbe) bool {
	t.Helper()
	client := p.model
	if err := p.present(); err != nil {
		t.Error(err)
		return false
	}
	_, _, literal := tools.LiteralTransferPlan(p.ComputerState())
	a := agent.New(agent.Config{Client: client, Registry: tools.NewRegistry(&tools.Computer{}), MaxTurns: 7, SystemPrompt: "仅使用 computer。依据真实画面和回执回答。"})
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	var end string
	p.start = time.Now()
	for e := range a.Run(tools.WithComputer(ctx, p), p.ComputerState().Goal) {
		if e.Kind == agent.EventAgentEnd {
			end = string(e.EndReason)
		}
	}
	elapsed := time.Since(p.start).Milliseconds()
	var ms []int64
	for _, m := range a.Messages() {
		if m.Call != nil {
			ms = append(ms, m.Call.TotalMS)
		}
	}
	messages := a.Messages()
	answer := ""
	if len(messages) > 0 && messages[len(messages)-1].Role == llm.RoleAssistant {
		answer = messages[len(messages)-1].Text()
	}
	readings := []string{}
	for _, word := range visualFlowReading.FindAllString(answer, -1) {
		if len(word) == 4 {
			readings = append(readings, word)
		}
	}
	var executionMS, clickedAt any
	if !p.clicked.IsZero() {
		executionMS = p.clicked.Sub(p.start).Milliseconds()
		clickedAt = p.clicked.UTC().Format(time.RFC3339Nano)
	}
	// Never score a fast partial attempt as a latency win. Keep endpoint
	// failures, operation mismatches and answer errors distinguishable.
	sequenceOK := !p.failed && slices.Equal(p.ops, []string{"switch_app", "type", "press", "insert", "click"})
	sourceOK := strings.Contains(answer, p.source)
	destinationOK := strings.Contains(answer, p.destination)
	ok := end == "completed" && sequenceOK && sourceOK && destinationOK
	result, _ := json.Marshal(map[string]any{
		"case": index, "literal_plan": literal, "model": client.Model(),
		"diagnostics": p.diagnostics, "decisions": len(p.decisionTimes), "decision_ms": p.decisionMS,
		"decision_times_ms": p.decisionTimes, "execution_ms": executionMS, "click_at_utc": clickedAt,
		"answer_readings": readings, "end": end, "simulated": true, "passed": ok, "elapsed_ms": elapsed,
		"model_times_ms": ms, "fast_steps": p.w.fastSteps, "verified_in_memory": p.ops,
		"source": p.source, "destination": p.destination, "sequence_ok": sequenceOK,
		"source_in_answer": sourceOK, "destination_in_answer": destinationOK, "reporting": p.w.reporting,
	})
	fmt.Println("VISION_PROBE", string(result))
	return ok
}
