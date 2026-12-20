package web

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

func TestComputerNaturalRouting(t *testing.T) {
	pc := func(id, name, state string) cu.Item {
		return cu.Item{ID: id, Name: name, State: state, Capabilities: []string{"tree", "set_value"}}
	}
	a := pc("a", "ABC · Windows PC", "ready")
	a.Address = "192.168.75.198"
	b := pc("b", "办公机", "ready")
	offline := b
	offline.State = "offline"
	busy := a
	busy.Busy = true
	for _, tc := range []struct {
		text    string
		devices []cu.Item
		want    string
	}{
		{"看看当前电脑的前台窗口", []cu.Item{a}, "a"},
		{"用windows电脑编辑表格", []cu.Item{a, offline}, "a"},
		{"用这台电脑看下前台窗口", []cu.Item{a, b}, ""},
		{"操作abc 的 Excel", []cu.Item{a, b}, "a"},
		{"看下办公机上的窗口", []cu.Item{a, b}, "b"},
		{"用 192.168.75.198 查看窗口", []cu.Item{a, b}, "a"},
		{"用 192.168.75.197 查看窗口", []cu.Item{a}, ""},
		{"操作办公机", []cu.Item{a, offline}, ""},
		{"用电脑查看前台窗口", []cu.Item{busy, b}, ""},
		{"用电脑查看前台窗口", []cu.Item{busy}, ""},
		{"选择" + computerAlias("b"), []cu.Item{a, b}, "b"},
		{"用ABC操作", []cu.Item{a, pc("c", "ABC · Windows PC", "ready")}, ""},
		{"查看“其它电脑”的前台窗口", []cu.Item{a}, ""},
		{"read the window on ABC-2", []cu.Item{a, b}, ""},
		{"同时查看abc和办公机的窗口", []cu.Item{a, b}, ""},
	} {
		text := strings.ToLower(tc.text)
		got, _ := routeDevice(text, tc.devices, namedComputers(text, tc.devices))
		if got.ID != tc.want {
			t.Errorf("route %q = %q, want %q", tc.text, got.ID, tc.want)
		}
	}
}

type computerAdmission struct {
	Run      string        `json:"run_id"`
	Computer *autoComputer `json:"computer"`
}

func admitComputer(t *testing.T, h *harness, sid, text string) computerAdmission {
	t.Helper()
	var out computerAdmission
	body := studioBody(map[string]any{"prompt": text, "parts": []MessageInputPart{{Type: "text", Text: text}}, "input_layout": "top"})
	computerRead(t, h.do("POST", "/api/sessions/"+sid+"/messages", body), http.StatusAccepted, &out)
	if out.Run == "" {
		t.Fatal("missing run")
	}
	return out
}
func dirCall(action, device, id string) llm.Response {
	args := map[string]any{"action": action}
	if device != "" {
		args["device"] = device
	}
	r := toolTurn("computer", studioBody(args))
	r.Message.Content[0].ID = id
	return r
}

func TestComputerDirectoryNoWindow(t *testing.T) {
	for i, text := range []string{"看下现在连接的客户端有哪些", "有哪些可操作的电脑", "现在连了几台能控制的客户端", "Show my online devices", "查看 Lab PC 的设备状态", "查看电脑控制通道状态"} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			d := newComputerLab(t)
			h, cap := newStudioHarness(t, []llm.Response{dirCall("list_devices", "", "list"), dirCall("device_info", "Lab PC", "info"), dirCall("observe", "", "bad"), textTurn("done")}, d.enable)
			d.connectVersion(h, "pogo-win/2")
			_, sid := computerSession(t, h)
			x := admitComputer(t, h, sid, text)
			if x.Computer != nil {
				t.Fatal("directory request issued a controller ticket")
			}
			s := h.session(sid)
			waitFor(t, 3*time.Second, func() bool { return !s.Active() })
			_, _, hist, _ := cap.snapshot()
			if len(hist) != 4 || !strings.Contains(studioBody(hist[1]), "Lab PC") || !strings.Contains(studioBody(hist[2]), "capabilities") || !strings.Contains(studioBody(hist[3]), "Directory only") {
				t.Fatal("missing scoped directory, info or observe rejection")
			}
			if strings.Contains(studioBody(hist), d.device) {
				t.Fatal("internal device identifier sent to model")
			}
			file, err := os.ReadFile(s.store.Path())
			checkComputer(t, err)
			if strings.Contains(string(file), "Lab PC") && !strings.Contains(text, "Lab PC") || strings.Contains(string(file), computerAlias(d.device)) {
				t.Fatal("private device label or handle persisted")
			}
			rows, err := d.cu.List(d.principal)
			checkComputer(t, err)
			if rows[0].Busy || rows[0].Pending != 0 {
				t.Fatal("query took control")
			}
		})
	}
}

func TestComputerAutoSelectionAndHistory(t *testing.T) {
	for _, named := range []bool{false, true} {
		t.Run(fmt.Sprint(named), func(t *testing.T) {
			d := newComputerLab(t)
			text := "请查看电脑前台窗口"
			steps := []llm.Response{dirCall("observe", "", "read"), textTurn("done")}
			if named {
				text = "请使用 Lab PC 看一下前台窗口"
				steps = append([]llm.Response{dirCall("list_devices", "", "list"), dirCall("select_device", "bad", "bad-select"), dirCall("observe", "", "too-early"), dirCall("select_device", "Lab PC", "choose")}, steps...)
			}
			h, cap := newStudioHarness(t, steps, d.enable)
			d.connectVersion(h, "pogo-win/2")
			a, sid := computerSession(t, h)
			x := admitComputer(t, h, sid, text)
			if x.Computer == nil || x.Computer.Ticket == "" || x.Computer.Device != d.device || x.Computer.Control || x.Computer.Visual {
				t.Fatal("automatic read-only admission wrong")
			}
			d.grant(a, sid, "tree")
			q := d.read("observe")
			if d.presence(h, sid, x.Computer.Ticket, "presence") != "active" {
				t.Fatal("automatic controller lost grant")
			}
			var catalog struct{ Devices []computerRow }
			computerRead(t, h.do("GET", "/api/computers", ""), 200, &catalog)
			if len(catalog.Devices) != 1 || catalog.Devices[0].Active == nil || catalog.Devices[0].Active.Session != sid || catalog.Devices[0].Active.Run != x.Run {
				t.Fatal("no current task")
			}
			r := computerReply(q, "observed")
			r.Window, r.Observation, r.ValidMS = q.Window, "obs1", 10000
			r.Nodes = []protocol.Node{{Ref: "r1", Name: "private-item-abc", Role: "Text", Actions: []string{}}}
			d.send(r)
			d.send(computerReply(d.read("stop"), "stopped"))
			s := h.session(sid)
			waitFor(t, 3*time.Second, func() bool { return !s.Active() })
			systems, _, hist, _ := cap.snapshot()
			if len(systems) == 0 || !strings.Contains(systems[len(systems)-1], "final answer automatically releases control") {
				t.Fatal("private read-only results must be reported before release")
			}
			if len(hist) != len(steps) || !strings.Contains(studioBody(hist[len(hist)-1]), "private-item-abc") {
				t.Fatal("automatic run lost private observation")
			}
			if named && (!strings.Contains(studioBody(hist[2]), "unique device") || !strings.Contains(studioBody(hist[3]), "select_device")) {
				t.Fatal("allowed a mismatched selection")
			}
			if named && !strings.Contains(studioBody(hist[4]), "Selection successful") {
				t.Fatal("a named choice needs an explicit durable success result")
			}
			if strings.Contains(studioBody(s.Hub().Snapshot()), x.Computer.Ticket) {
				t.Fatal("ticket escaped")
			}
			catalog.Devices = nil
			computerRead(t, h.do("GET", "/api/computers", ""), 200, &catalog)
			row := catalog.Devices[0]
			if row.Active != nil || len(row.History) != 2 || row.History[0].State != "stopped" || row.History[1].State != "active" {
				t.Fatal("activity history incomplete")
			}
			if !slices.Equal(cap.toolSchemas()[0], []string{"computer"}) {
				t.Fatal("desktop not isolated")
			}
		})
	}
}

func TestComputerAutoNoDevices(t *testing.T) {
	d := newComputerLab(t)
	h, cap := newStudioHarness(t, []llm.Response{dirCall("list_devices", "", "list"), textTurn("none")}, d.enable)
	_, sid := computerSession(t, h)
	if admitComputer(t, h, sid, "现在哪些设备在线？").Computer != nil {
		t.Fatal("empty inventory acquired")
	}
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	_, _, hist, _ := cap.snapshot()
	if len(hist) != 2 || !strings.Contains(hist[1][len(hist[1])-1].Content[0].Text, `"devices":[]`) {
		t.Fatal("empty list missing")
	}
}

func TestComputerConnectNewRun(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, []llm.Response{
		dirCall("connect", "", "connect1"), dirCall("release", "", "release1"), textTurn("ended"),
		dirCall("connect", "", "connect2"), dirCall("observe", "", "read2"), dirCall("release", "", "release2"), textTurn("done"),
	}, d.enable)
	d.connectVersion(h, "pogo-win/2")
	a, sid := computerSession(t, h)
	x := admitComputer(t, h, sid, "请重新连接这台电脑")
	if x.Computer == nil || x.Computer.Control || x.Computer.Visual {
		t.Fatal("expected a read-only session")
	}
	d.grant(a, sid, "tree")
	stop := d.read("stop")
	d.send(computerReply(stop, "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	y := admitComputer(t, h, sid, "请重新建立控制会话，查看电脑当前窗口")
	if y.Computer == nil || y.Computer.Control || y.Computer.Visual || y.Run == x.Run || y.Computer.Ticket == x.Computer.Ticket {
		t.Fatal("expected a fresh read-only session")
	}
	d.grant(a, sid, "tree")
	q := d.read("observe")
	if q.Fence == stop.Fence {
		t.Fatal("reused a previous fence")
	}
	r := computerReply(q, "observed")
	r.Window, r.Observation, r.ValidMS = q.Window, "fresh", 10000
	r.Nodes = []protocol.Node{{Ref: "r1", Name: "private", Role: "Text", Actions: []string{}}}
	d.send(r)
	d.send(computerReply(d.read("stop"), "stopped"))
	waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
}

func TestComputerNoImplicitReconnect(t *testing.T) {
	for _, prompt := range []string{"reconnect to database", "不要重新连接这台电脑", "不要重连电脑", "how to open a new control session"} {
		d := newComputerLab(t)
		h, _ := newStudioHarness(t, []llm.Response{textTurn("done")}, d.enable)
		d.connectVersion(h, "pogo-win/2")
		_, sid := computerSession(t, h)
		if x := admitComputer(t, h, sid, prompt); x.Computer != nil {
			t.Fatalf("unexpected connection for %q", prompt)
		}
		waitFor(t, 3*time.Second, func() bool { return !h.session(sid).Active() })
	}
}
