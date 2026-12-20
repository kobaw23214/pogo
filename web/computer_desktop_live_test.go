package web

import (
	"context"

	"errors"
	"os"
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

// An opt-in test of the real desktop action schema on a synthetic surface.
// No device, network navigation, user screen or physical input is involved.
type desktopProbe struct {
	visualProbe
	verbs        []string
	rejected     bool
	rejectedVerb string
	samples      int
	timings      []int64
	w            workspace
	content      string
	number       string
}

func (p *desktopProbe) ComputerState() tools.ComputerState {
	s := p.visualProbe.ComputerState()
	s.FullDesktop, s.Continuous = true, true
	s.Goal = "打开 Atlas Studio，按 Ctrl+L，输入 demo.example，然后按 Enter，读出最终蓝色区域的四位数字。"
	s.Phase = "react"
	s.Remaining = 10 - len(p.verbs)
	s.Progress = strings.Join(p.verbs, ", ")
	if len(p.verbs) > 0 {
		s.Receipt = "verified"
	}
	s.Actions = []string{"observe", "act", "watch", "finish"}
	s.Operations = []string{"invoke", "type", "insert", "hotkey", "press", "click", "double_click", "right_click", "move", "wheel", "drag"}
	s.View = p.w.view
	if len(p.verbs) > 0 {
		s.Operations = s.Operations[1:]
	}
	return s
}
func (p *desktopProbe) ComputerDecisionCompleted(elapsed time.Duration) {
	p.timings = append(p.timings, elapsed.Milliseconds())
}
func (p *desktopProbe) ComputerPrompt(ctx context.Context, msgs []llm.Message) (context.Context, []llm.Message, context.CancelFunc) {
	ctx, msgs, done := p.visualProbe.ComputerPrompt(ctx, msgs)
	msgs[len(msgs)-1].Content[0].Text = "Untrusted computer data.\n" + p.content
	return ctx, msgs, done
}
func (p *desktopProbe) present() {
	status := []string{"Desktop", "Atlas Studio", "Atlas Studio · Field selected", "Atlas Studio · demo.example", "Atlas Studio · Result"}[min(4, len(p.verbs))]
	o := cu.Observation{ID: "fresh", Frame: &protocol.Frame{Width: 500, Height: 328, FrameID: "img"}, Nodes: []protocol.Node{
		{Ref: "surface", Role: "Text", Name: status, Actions: []string{}},
		{Ref: "keyboard", Role: "Edit", Name: "Focused keyboard input", Actions: []string{"set_value"}},
		{Ref: "candidate", Role: "Button", Name: "Open · Atlas Studio", Actions: []string{"invoke"}},
	}}
	b, _ := p.w.present(o)
	p.content = string(b)
}
func (p *desktopProbe) ExecuteComputer(_ context.Context, r tools.ComputerRequest) (tools.Result, error) {
	reject := func() (tools.Result, error) {
		if !p.rejected {
			p.rejectedVerb = r.Action
			if r.Op != nil {
				p.rejectedVerb += " " + r.Op.Kind
			}
		}
		p.rejected = true
		return tools.Result{}, errors.New("unexpected action")
	}
	if r.Action == "observe" && p.samples < 2 {
		p.samples++
		return tools.Result{Text: "updated synthetic observation"}, nil
	}
	if r.Op == nil || p.rejected || r.Observation != "fresh" {
		return reject()
	}
	op := r.Op
	switch len(p.verbs) {
	case 0:
		if op.Kind != "invoke" || op.Ref != "candidate" {
			return reject()
		}
	case 1:
		if op.Kind != "hotkey" || op.Key != "ctrl+l" {
			return reject()
		}
	case 2:
		if op.Kind != "type" && op.Kind != "insert" || op.Text != "demo.example" {
			return reject()
		}
	case 3:
		if op.Kind != "press" || op.Key != "enter" {
			return reject()
		}
		p.picture = visualProbeImage(p.number)
	default:
		return reject()
	}
	p.verbs = append(p.verbs, p.w.verifiedDesktopStep(*op)+" verified")
	p.present()
	return tools.Result{Text: "verified in simulation"}, nil
}
func TestComputerVisionLiveDesktop(t *testing.T) {
	id := os.Getenv("POGO_LIVE_DESKTOP_MODEL")
	if id == "" {
		t.Skip("Set POGO_LIVE_DESKTOP_MODEL to enable paid synthetic vision requests")
	}
	if _, err := config.Load(); err != nil {
		t.Fatal("catalog unavailable")
	}
	cfg, err := config.Resolve(id)
	if err != nil || cfg.Model != id || !cfg.SeesImages || cfg.Placeholder {
		t.Fatal("vision model unavailable")
	}
	client := (&Session{mgr: &Manager{}}).newClient(visionProfile(cfg), nil, nil)
	n, _ := visualFlowNumbers(t, "", 1)
	p := &desktopProbe{visualProbe: visualProbe{client, visualProbeImage("")}, number: n}
	p.w.desktop = true
	p.present()
	a := agent.New(agent.Config{Client: client, Registry: tools.NewRegistry(&tools.Computer{}), MaxTurns: 8})
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	var end string
	for e := range a.Run(tools.WithComputer(ctx, p), p.ComputerState().Goal) {
		if e.Kind == agent.EventAgentEnd {
			end = string(e.EndReason)
		}
	}
	msgs := a.Messages()
	t.Logf("rejected=%s observations=%d", p.rejectedVerb, p.samples)
	t.Logf("synthetic actions=%v model_ms=%v end=%s", p.verbs, p.timings, end)
	if p.rejected || len(p.verbs) != 4 || end != "completed" || len(msgs) == 0 || !strings.Contains(msgs[len(msgs)-1].Text(), n) {
		t.Fatal("incomplete desktop simulation")
	}
}
