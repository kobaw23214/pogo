package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Fixed choices isolate transport and prompt cost. They cannot measure a
// model's judgement. A separate pixel oracle scores what was actually sent.
var replayCalls = []string{
	`{"action":"act","op":{"kind":"invoke","ref":"r1x3"}}`,
	`{"action":"act","op":{"kind":"hotkey","key":"ctrl+l"}}`,
	`{"action":"act","op":{"kind":"type","text":"demo.example"}}`,
	`{"action":"act","op":{"kind":"press","key":"enter"}}`,
	`{"action":"act","op":{"kind":"click","x":320,"y":245}}`,
	`{"action":"watch"}`, `{"action":"watch"}`,
	`{"action":"act","op":{"kind":"wheel","x":320,"y":245,"steps":2,"direction":"down"}}`,
	`{"action":"act","op":{"kind":"invoke","ref":"r9x3"}}`,
	`{"action":"act","op":{"kind":"click","x":320,"y":245}}`,
	`{"action":"watch"}`, `{"action":"watch"}`, `{"action":"watch"}`,
	`{"action":"finish","text":"observed 0173"}`,
}

func replayFrame(i int) cu.Observation { return replayScene(i, false) }

func replayScene(i int, motion bool) cu.Observation {
	width, height, surface := 1440, 810, "Desktop · Demo"
	if i >= 9 {
		width, height, surface = 1920, 1080, "Foreground detail · Demo"
	}
	im := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(im, im.Bounds(), image.White, image.Point{}, draw.Src)
	// Sparse sheet, textured dashboard, focused panel and a full repaint.
	// 11 and 12 are identical. 13 changes two widely separated pixels.
	if i == 0 || i >= 4 && i <= 8 || i >= 10 {
		seed := uint32(8192)
		if i >= 11 {
			seed = 9201
		}
		for y := 0; y < height; y += 3 {
			for x := 0; x < width; x += 3 {
				seed = 1664525*seed + 1013904223
				v := uint8(seed >> 24)
				draw.Draw(im, image.Rect(x, y, x+3, y+3), image.NewUniform(color.RGBA{v, v ^ 31, v ^ 63, 255}), image.Point{}, draw.Src)
			}
		}
	}
	n := i
	if motion && i >= 5 && i <= 7 {
		n = 5
	}
	if i >= 11 {
		n = 13
	}
	b := visualProbeImage(fmt.Sprintf("%04d", 160+n))
	imBytes, _ := base64.StdEncoding.DecodeString(strings.SplitN(b.DataURL, ",", 2)[1])
	panel, _ := png.Decode(bytes.NewReader(imBytes))
	draw.Draw(im, image.Rect(80, 65, 580, 393), panel, image.Point{}, draw.Src)
	if motion && i >= 5 && i <= 7 {
		// Same tasks and texture. This sequence instead exposes a moving
		// fill boundary, a case where no earlier digits are overwritten.
		draw.Draw(im, image.Rect(600, 510, 1240, 610), image.White, image.Point{}, draw.Src)
		draw.Draw(im, image.Rect(600, 510, 700+120*(i-5), 610), image.NewUniform(color.RGBA{G: 157, B: 69, A: 255}), image.Point{}, draw.Src)
	}
	if i == 13 {
		im.SetRGBA(0, 0, color.RGBA{R: 1, A: 255})
		im.SetRGBA(width-1, height-1, color.RGBA{G: 1, A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		panic(err)
	}
	name := "Inspect foreground"
	if i == 0 {
		name = "Open · Demo"
	}
	if i >= 9 {
		name = "Show desktop view"
	}
	keyboard := "Keyboard"
	if i == 2 || i == 3 {
		keyboard = "Focused text field"
	}
	nodes := []protocol.Node{
		{Role: "Text", Name: surface, Ref: "surface", Actions: []string{}},
		{Role: "Edit", Name: keyboard, Ref: "keyboard", Actions: []string{"set_value"}},
		{Role: "Button", Name: name, Ref: "target", Actions: []string{"invoke"}},
	}
	for k := 0; k < 22; k++ {
		nodes = append(nodes, protocol.Node{Role: "Button", Name: fmt.Sprintf("Link · Item %02d", k), Ref: fmt.Sprint("link", k),
			Bounds: []int{600, 20 + 20*k, 90, 18}, Actions: []string{"invoke"}})
	}
	return cu.Observation{Edges: cu.InspectDesktopEdges(im), ID: fmt.Sprint("observation", i), MIME: "image/png", Nodes: nodes, Pixels: buf.Bytes(),
		Frame: &protocol.Frame{FrameID: fmt.Sprint("frame", i), Revision: int64(i + 1), Width: width, Height: height, SHA256: fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))}}
}

type replayMeasure struct {
	System, Tools, Text         string
	Images                      [][2]int
	Wire, PNG                   int
	Prepare, Build, TTFT, Total int64
}
type replayHTTP struct {
	llm.Client
	records []replayMeasure
	bodies  chan int
	start   time.Time
	first   [][]llm.Block
}

func (c *replayHTTP) Stream(ctx context.Context, sys string, msgs []llm.Message, schemas []llm.ToolSchema, delta func(llm.Delta)) (llm.Response, error) {
	before := time.Now()
	out, err := c.Client.Stream(ctx, sys, msgs, schemas, delta)
	elapsed := time.Since(before)
	if err != nil {
		return out, err
	}
	decl, _ := llm.ToolsWireJSON(schemas)
	m := replayMeasure{System: sys, Tools: string(decl), Wire: <-c.bodies, Prepare: before.Sub(c.start).Nanoseconds(),
		Build: (elapsed - out.Timing.Total).Nanoseconds(), TTFT: out.Timing.TTFT.Nanoseconds(), Total: elapsed.Nanoseconds()}
	var images []llm.Block
	for _, msg := range msgs {
		for _, b := range msg.Content {
			switch b.Type {
			case llm.BlockText:
				m.Text += b.Text
			case llm.BlockImage:
				m.Images = append(m.Images, [2]int{b.ImageW, b.ImageH})
				raw := strings.TrimPrefix(b.DataURL, "data:image/png;base64,")
				m.PNG += len(raw)*3/4 - strings.Count(raw, "=")
				images = append(images, b)
			}
		}
	}
	if len(c.records) < len(replayCalls) {
		c.first = append(c.first, images)
	}
	c.records = append(c.records, m)
	return out, nil
}

type replayDriver struct {
	visualProbe
	c        *replayHTTP
	task     *computerTask
	frames   []cu.Observation
	i        int
	progress []string
}

func (d *replayDriver) ComputerState() tools.ComputerState {
	return tools.ComputerState{FullDesktop: true, Realtime: true, Continuous: true, ExtendedKeyboard: true, Visual: true, Phase: "react",
		Goal:      "打开 Demo，访问 demo.example，点击蓝色区域，观察变化并滚动，精看前台，读出最后四位数字。",
		Remaining: 64 - 2*d.i, VisionModel: d.c.Model(), Actions: []string{"finish", "observe", "watch", "act"},
		Operations: []string{"click", "double_click", "right_click", "move", "drag", "wheel", "type", "insert", "press", "hotkey", "invoke"},
		View:       d.task.workspace.view, Progress: strings.Join(d.progress, ", "), Receipt: d.task.live.lastAction}
}
func (d *replayDriver) ComputerPrompt(ctx context.Context, m []llm.Message) (context.Context, []llm.Message, context.CancelFunc) {
	d.c.start = time.Now()
	b := llm.Block{Type: llm.BlockToolResult, ToolUseID: d.task.callID, Text: d.task.marker}
	return d.task.ComputerPrompt(ctx, append(m, llm.Message{Role: llm.RoleUser, Content: []llm.Block{b}}))
}
func (d *replayDriver) next() error {
	o := d.frames[d.i]
	if !d.task.realtime.Present(o.Frame.Revision) {
		return fmt.Errorf("stale sample %d", d.i)
	}
	return d.task.storeObservationLocked(o, nil, fmt.Sprint("call", d.i))
}
func (d *replayDriver) ExecuteComputer(_ context.Context, r tools.ComputerRequest) (tools.Result, error) {
	if d.i >= len(replayCalls)-1 {
		return tools.Result{}, fmt.Errorf("extra action")
	}
	var expected tools.ComputerRequest
	if err := json.Unmarshal([]byte(replayCalls[d.i]), &expected); err != nil {
		return tools.Result{}, err
	}
	k := r.Action
	if k != expected.Action {
		return tools.Result{}, fmt.Errorf("unexpected action %d", d.i)
	}
	if k == "watch" {
		d.task.rememberViewLocked()
		d.task.vision.waits++
	} else {
		d.task.vision.forget()
		if r.Op == nil || r.Op.Kind != expected.Op.Kind || r.Observation != d.frames[d.i].ID ||
			r.Op.Kind == "invoke" && r.Op.Ref != "target" || r.Op.X != expected.Op.X || r.Op.Y != expected.Op.Y ||
			r.Op.X != 0 && r.Op.FrameID != d.frames[d.i].Frame.FrameID {
			return tools.Result{}, fmt.Errorf("invalid binding %d", d.i)
		}
		d.task.live.lastAction = "verified"
		d.progress = append(d.progress, desktopStep(*r.Op)+" verified")
	}
	d.i++
	return tools.Result{Text: "verified"}, d.next()
}

// Loopback only. No provider config, credentials, screenshots or device
// connection. Set POGO_DESKTOP_REPLAY to an empty local scratch directory.
func TestComputerLatencyReplay(t *testing.T) {
	dest := os.Getenv("POGO_DESKTOP_REPLAY")
	if dest == "" {
		t.Skip("offline comparison only")
	}
	t.Setenv("KIMI_API_KEY", "test-only")
	h, _ := newStudioHarness(t, nil, enableRealtimeVision)
	a, id := computerSession(t, h)
	s := h.session(id)
	frames := make([]cu.Observation, len(replayCalls))
	for i := range frames {
		frames[i] = replayScene(i, os.Getenv("POGO_DESKTOP_MOTION") == "1")
	}
	var sent atomic.Int32
	bodies := make(chan int, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		bodies <- int(n)
		raw := replayCalls[int(sent.Add(1)-1)%len(replayCalls)]
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"x\",\"type\":\"function\",\"function\":{\"name\":\"computer\",\"arguments\":%q}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", raw)
	}))
	defer server.Close()
	c := &replayHTTP{Client: demoSession().computerClient(config.Resolved{Provider: "custom", BaseURL: server.URL, Model: "loopback", MaxTokens: 1024, SeesImages: true}), bodies: bodies}
	var tasks []int64
	for round := 0; round < 9; round++ {
		task := &computerTask{server: &Server{mgr: h.mgr}, sess: s, agent: a.ID, revision: a.Revision, route: modelRoute(s.Model()), visual: true, ctx: t.Context(),
			expires: time.Now().Add(time.Minute), realtime: rt.New(), workspace: workspace{enabled: true, desktop: true},
			vision: computerVision{continuous: true, desktopFusion: true, fullDesktop: true}}
		if !task.authorized() {
			t.Fatal("test policy")
		}
		d := &replayDriver{visualProbe: visualProbe{model: c}, task: task, c: c, frames: frames}
		ag := agent.New(agent.Config{Client: c, Registry: tools.NewRegistry(&tools.Computer{}), MaxTurns: 20})
		start := time.Now()
		checkComputer(t, d.next())
		var end string
		for ev := range ag.Run(tools.WithComputer(t.Context(), d), d.ComputerState().Goal) {
			if ev.Kind == agent.EventAgentEnd {
				end = string(ev.EndReason)
			}
		}
		tasks = append(tasks, time.Since(start).Nanoseconds())
		ms := ag.Messages()
		if end != "completed" || d.i != 13 || len(ms) == 0 || !strings.Contains(ms[len(ms)-1].Text(), "0173") || len(c.records) != (round+1)*14 {
			t.Fatalf("round %d stopped at %d: %s calls=%d", round, d.i, end, len(c.records))
		}
	}
	for i, imgs := range c.first {
		if len(imgs) == 0 {
			t.Fatal("missing input", i)
		}
		for j, im := range imgs {
			data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(im.DataURL, "data:image/png;base64,"))
			checkComputer(t, err)
			checkComputer(t, os.WriteFile(filepath.Join(dest, fmt.Sprintf("%02d-%d.png", i, j)), data, 0600))
		}
	}
	data, err := json.Marshal(map[string]any{"requests": c.records, "tasks": tasks})
	checkComputer(t, err)
	checkComputer(t, os.WriteFile(filepath.Join(dest, "run.json"), data, 0600))
	t.Logf("completed %d synthetic tasks, %d loopback requests", len(tasks), len(c.records))
}
