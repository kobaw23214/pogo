package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math/big"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Opt-in, billable provider check. No computer lease, real screenshot,
// local file, existing session, shell, or model-supplied endpoint is used.
type visualProbe struct {
	model   llm.Client
	picture llm.Block
}

func (p *visualProbe) ComputerState() tools.ComputerState {
	return tools.ComputerState{Phase: "watch", Actions: []string{"finish"}, Visual: true, Realtime: true, VisionModel: p.model.Model(),
		View: &tools.DecisionView{}, Remaining: 1, Goal: "只读识别图片里色块的颜色和四位数字。只回答颜色和数字。"}
}
func (p *visualProbe) ComputerVisionClient() (llm.Client, error) { return p.model, nil }
func (*visualProbe) ClaimComputerCommand() bool                  { return false }
func (*visualProbe) ExecuteComputer(context.Context, tools.ComputerRequest) (tools.Result, error) {
	return tools.Result{}, errors.New("no desktop")
}
func (p *visualProbe) ComputerPrompt(ctx context.Context, msgs []llm.Message) (context.Context, []llm.Message, context.CancelFunc) {
	return ctx, append(msgs, llm.Message{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, Text: "Synthetic visual test, no controls.", Images: []llm.Block{p.picture}}}}), func() {}
}

// Large seven-segment numerals. The answer never appears in image metadata.
func visualProbeImage(number string) llm.Block {
	return coloredProbeImage(number, color.RGBA{24, 87, 197, 255})
}
func coloredProbeImage(number string, background color.RGBA) llm.Block {
	img := image.NewRGBA(image.Rect(0, 0, 500, 328))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(30, 90, 470, 296), image.NewUniform(background), image.Point{}, draw.Src)
	digits := [10]byte{0x3f, 0x06, 0x5b, 0x4f, 0x66, 0x6d, 0x7d, 0x07, 0x7f, 0x6f}
	seg := []image.Rectangle{image.Rect(4, 0, 49, 8), image.Rect(45, 4, 53, 48), image.Rect(45, 52, 53, 96), image.Rect(4, 92, 49, 100), image.Rect(0, 52, 8, 96), image.Rect(0, 4, 8, 48), image.Rect(4, 46, 49, 54)}
	for i, d := range number {
		for k, r := range seg {
			if digits[d-'0']&(1<<k) != 0 {
				draw.Draw(img, r.Add(image.Pt(117+71*i, 143)), image.White, image.Point{}, draw.Src)
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return llm.Block{Type: llm.BlockImage, ImageW: 500, ImageH: 328, ImageMime: "image/png", DataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())}
}

func TestComputerVisionLiveSynthetic(t *testing.T) {
	names := os.Getenv("POGO_LIVE_VISION_MODELS")
	if names == "" {
		t.Skip("set POGO_LIVE_VISION_MODELS to opt into paid vision checks")
	}
	if _, err := config.Load(); err != nil {
		t.Fatal("model configuration unavailable")
	}
	number, err := rand.Int(rand.Reader, big.NewInt(9000))
	if err != nil {
		t.Fatal(err)
	}
	expected := fmt.Sprint(1000 + number.Int64())
	picture := visualProbeImage(expected)
	success := 0
	for _, name := range strings.Split(names, ",") {
		cfg, err := config.Resolve(name)
		if name == "" || err != nil || cfg.Model != name || !cfg.SeesImages || cfg.Placeholder {
			t.Fatal("unavailable vision model")
		}
		cfg = visionProfile(cfg)
		client := (&Session{mgr: &Manager{}}).newClient(cfg, nil, nil)
		desk := &visualProbe{client, picture}
		a := agent.New(agent.Config{Client: client, Registry: tools.NewRegistry(&tools.Computer{}), MaxTurns: 2, SystemPrompt: "只根据真实画面简洁回答。"})
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		var end string
		var failed error
		started := time.Now()
		for e := range a.Run(tools.WithComputer(ctx, desk), desk.ComputerState().Goal) {
			if e.Kind == agent.EventAgentEnd {
				end = string(e.EndReason)
				failed = e.Err
			}
		}
		cancel()
		result := map[string]any{"model": name, "expected": expected, "elapsed_ms": time.Since(started).Milliseconds(), "end": end, "passed": false}
		var providerError *llm.APIError
		if errors.As(failed, &providerError) {
			result["http_status"] = providerError.Status
			reason := strings.ToLower(providerError.Message)
			for _, word := range []string{"image", "vision", "multimodal", "thinking", "quota", "rate limit", "model", "balance", "余额", "图像", "模型", "图片", "并发", "限流", "权限"} {
				if strings.Contains(reason, word) {
					result["category"] = word
					break
				}
			}
		} else if errors.Is(failed, context.DeadlineExceeded) {
			result["category"] = "timeout"
		}
		msgs := a.Messages()
		if len(msgs) > 1 {
			last := msgs[len(msgs)-1]
			answer := last.Text()
			result["passed"] = end == "completed" && strings.Contains(answer, expected) && strings.Contains(answer, "蓝")
			if last.Call != nil {
				result["total_ms"] = last.Call.TotalMS
				result["ttft_ms"] = last.Call.TTFTMS
				result["tokens"] = last.Call.Usage.Output
			}
		}
		if result["passed"] == true {
			success++
		}
		raw, _ := json.Marshal(result)
		fmt.Println("VISION_PROBE", string(raw))
	}
	if success == 0 {
		t.Error("no model answered the visual probe correctly")
	}
}

// The production prompt uses the same ordered pair after a watch wakeup.
// This check isolates how well a real endpoint reads that temporal context.
type visualPairProbe struct {
	*visualProbe
	first llm.Block
}

func (p *visualPairProbe) ComputerState() tools.ComputerState {
	st := p.visualProbe.ComputerState()
	st.Continuous = true
	st.Goal = "只读比较前后两帧。按时间顺序写出两帧的颜色和对应四位数字，不解释。"
	return st
}
func (p *visualPairProbe) ComputerPrompt(ctx context.Context, msgs []llm.Message) (context.Context, []llm.Message, context.CancelFunc) {
	ctx, msgs, cancel := p.visualProbe.ComputerPrompt(ctx, msgs)
	last := &msgs[len(msgs)-1].Content[0]
	last.Images = []llm.Block{p.first, p.picture}
	return ctx, msgs, cancel
}

func TestComputerVisionLivePair(t *testing.T) {
	name := os.Getenv("POGO_LIVE_VISION_PAIR")
	if name == "" {
		t.Skip("set POGO_LIVE_VISION_PAIR to opt into a paid two-image test")
	}
	if _, err := config.Load(); err != nil {
		t.Fatal("configuration unavailable")
	}
	cfg, err := config.Resolve(name)
	if err != nil || cfg.Model != name || !cfg.SeesImages || cfg.Placeholder {
		t.Fatal("unavailable vision model")
	}
	client := (&Session{mgr: &Manager{}}).newClient(visionProfile(cfg), nil, nil)
	random := func() string {
		x, err := rand.Int(rand.Reader, big.NewInt(9000))
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(1000 + x.Int64())
	}
	first, second := random(), random()
	for first == second {
		second = random()
	}
	p := &visualPairProbe{&visualProbe{client, coloredProbeImage(second, color.RGBA{0, 123, 75, 255})}, visualProbeImage(first)}
	a := agent.New(agent.Config{Client: client, Registry: tools.NewRegistry(&tools.Computer{}), MaxTurns: 2, SystemPrompt: "只根据真实画面简洁回答。"})
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	var outcome string
	start := time.Now()
	for e := range a.Run(tools.WithComputer(ctx, p), p.ComputerState().Goal) {
		if e.Kind == agent.EventAgentEnd {
			outcome = string(e.EndReason)
		}
	}
	elapsed := time.Since(start).Milliseconds()
	answer := a.Messages()[len(a.Messages())-1].Text()
	ok := outcome == "completed" && strings.Index(answer, first) >= 0 && strings.Index(answer, first) < strings.Index(answer, second) && strings.Index(answer, "蓝") >= 0 && strings.Index(answer, "蓝") < strings.Index(answer, "绿")
	result, _ := json.Marshal(map[string]any{"model": name, "end": outcome, "elapsed_ms": elapsed, "passed": ok, "blue": first, "green": second, "synthetic_pair": true, "readback": regexp.MustCompile(`(?i)[0-9]{4}|蓝|绿|blue|green`).FindAllString(answer, 10)})
	fmt.Println("VISION_PROBE", string(result))
	if !ok {
		t.Fatal("two-frame reading not verified")
	}
}
