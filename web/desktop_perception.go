package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// One observation, in its own image coordinates. Never retain the action
// table, the underlying UIA tree, an earlier image, or the window title.
// The private frame ID is only used to check a same-frame detail request.
type desktopPerception struct {
	frame              string
	size               [2]int
	surface, app, mode string
	window, location   string
	StatusItems        string
	statusBox          perceptionBox
	readOnlyBox        perceptionBox
	readOnly           bool
	change             string
	region             perceptionBox
	zoom               [11]string
	zoomCount          int
	hints              [8]perceptionHint
	hintCount          int
	dock, popup        []desktopLandmark
}

type perceptionHint struct {
	Kind    string        `json:"kind"`
	Label   string        `json:"label"`
	Box     perceptionBox `json:"xywh"`
	Overlap bool          `json:"overlaps_change,omitempty"`
}

type perceptionBox [4]int

func (b perceptionBox) rect() image.Rectangle {
	return image.Rect(b[0], b[1], b[0]+b[2], b[1]+b[3])
}

func (p *desktopPerception) box(bounds []int) perceptionBox {
	if len(bounds) != 4 || bounds[0] < 0 || bounds[1] < 0 || bounds[2] < 1 || bounds[3] < 1 ||
		bounds[0] > p.size[0]-bounds[2] || bounds[1] > p.size[1]-bounds[3] {
		return perceptionBox{}
	}
	return perceptionBox(bounds)
}

// Mirror the foreground worker's name exclusions, also dropping paths,
// URLs, opaque credentials, control characters and direction overrides.
// These are still untrusted UI labels even after filtering.
var privateDesktopLabel = regexp.MustCompile(`(?i)password|passcode|passphrase|验证码|口令|密码|密钥|支付|银行卡|身份证|机密|保密|令牌|登录|sign.?in|log.?in|secret|credential|private.?key|api.?key|token|one.?time|credit.?card|cvv|\b(pin|otp|mfa|2fa)\b|[\\/@\p{Cc}\p{Cf}]|[a-z0-9_-]{28}`)

func desktopLabel(text string) string {
	text = strings.TrimSpace(text)
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > 64 || privateDesktopLabel.MatchString(text) {
		return ""
	}
	return text
}

// DesktopZoom.Regions advertises names relative to the foreground window.
// Never treat them as coordinates in a multi-monitor overview.
var desktopZoomRegion = regexp.MustCompile(`^(?:(?:left|right) pane|(?:top|bottom) (?:left|center|right)|middle (?:left|right)|center)$`)

// A surface label can contain a document title. Keep only the foreground
// app name at its known position, never the unparsed remainder.
func foregroundLabel(surface, text string) string {
	header, rest, ok := strings.Cut(text, " · ")
	if !ok || (surface == "desktop" && header != "Desktop") || (surface != "desktop" && header != "Foreground detail") {
		return ""
	}
	if surface == "zoom" {
		zoom, ok := strings.CutPrefix(rest, "Zoom · ")
		region, app, found := strings.Cut(zoom, " · ")
		if !ok || !found || !desktopZoomRegion.MatchString(region) {
			return ""
		}
		rest = app
	}
	app, _, ok := strings.Cut(rest, " · ")
	if !ok {
		return ""
	}
	return desktopLabel(app)
}

func currentDesktopPerception(v *tools.DecisionView, nodes []protocol.Node, change desktopChange) desktopPerception {
	if v == nil || v.DesktopProtected || v.DesktopRestricted != protocol.RestrictedDesktop(nodes) || (v.DesktopRestricted && !v.ReadOnlyPixels) ||
		v.Frame == "" || v.TargetWidth < 1 || v.TargetHeight < 1 || v.TargetWidth > 4096 || v.TargetHeight > 4096 ||
		v.TargetWidth*v.TargetHeight > 4_000_000 {
		return desktopPerception{}
	}
	p := desktopPerception{frame: v.Frame, size: [2]int{v.TargetWidth, v.TargetHeight}}
	if v.ScreenMode == "Windowed" || v.ScreenMode == "Monitor filled" {
		p.mode = v.ScreenMode
	}
	if statusBarTotal.MatchString("Status bar · " + v.StatusItems + " items") {
		p.StatusItems = v.StatusItems
	}
	m := change.last
	switch m.Kind {
	case "still":
		p.change = m.Kind
	case "minor", "local", "large", "motion":
		p.region = p.box([]int{m.X, m.Y, m.W, m.H})
		if p.region != (perceptionBox{}) {
			p.change = m.Kind
		}
	}
	if v.DesktopRestricted {
		// Share the current pixels and validated geometry only. No
		// raw UIA labels, keyboard, targets or other window metadata.
		p.surface = "desktop"
		p.readOnly = true
		p.StatusItems = ""
		label, box := readOnlyForeground(nodes, p.size[0], p.size[1])
		if label != "" && label == v.ElevatedForeground && box == v.ForegroundBox {
			p.app = label
			p.readOnlyBox = box
		}
		return p
	}
	if v.WindowState == "Normal" || v.WindowState == "Maximized" {
		p.window = v.WindowState
	}
	if rootLabel.MatchString("Location · " + v.CurrentLocation) {
		p.location = v.CurrentLocation
	}
	for _, n := range nodes {
		switch n.Ref {
		case "surface":
			if p.surface != "" || n.Role != "Text" || len(n.Actions) != 0 || n.Name == "" {
				return desktopPerception{}
			}
			p.surface = "desktop"
			if v.ForegroundDetail {
				p.surface = "foreground"
			}
			if v.ZoomedView {
				p.surface = "zoom"
			}
			p.app = foregroundLabel(p.surface, n.Name)
			continue
		case "status_count":
			if p.StatusItems != "" && p.statusBox == (perceptionBox{}) && foregroundTotal(n, v.TargetWidth, v.TargetHeight) == p.StatusItems {
				p.statusBox = p.box(n.Bounds)
			} else {
				p.StatusItems, p.statusBox = "", perceptionBox{}
			}
			continue
		}
		if n.State != "" || n.Parent != "" {
			continue
		}
		clickable := n.Role == "Button" && slices.Equal(n.Actions, []string{"invoke"})
		if !clickable && !(n.Role == "Text" && len(n.Actions) == 0) {
			continue
		}
		role, name, ok := strings.Cut(n.Name, " · ")
		if !ok {
			continue
		}
		// These are read-only annotations on the overview. They have
		// no actionable ref and don't consume the foreground UIA budget.
		if (role == "Dock" || role == "Popup") && !clickable && !v.ForegroundDetail && !v.ZoomedView {
			p.addLandmark(role, name, n.Bounds)
			continue
		}
		if role == "Zoom" && clickable && !v.ZoomedView && len(n.Bounds) == 0 &&
			p.zoomCount < len(p.zoom) && desktopZoomRegion.MatchString(name) && !slices.Contains(p.zoom[:p.zoomCount], name) {
			p.zoom[p.zoomCount] = name
			p.zoomCount++
			continue
		}
		switch role {
		case "Button", "Hyperlink", "MenuItem", "TabItem", "TreeItem", "DataItem", "ListItem":
		default:
			continue // includes edit fields, combo boxes, Open and Focus
		}
		box := p.box(n.Bounds)
		label := desktopLabel(name)
		if label == "" || box == (perceptionBox{}) {
			continue
		}
		// Keep stable UIA order within each priority. A late label in the
		// changed region can displace a static one, but conveys no proof.
		h := perceptionHint{role, label, box, box.rect().Overlaps(p.region.rect())}
		i := p.hintCount
		if h.Overlap {
			i = 0
			for i < p.hintCount && p.hints[i].Overlap {
				i++
			}
		}
		if i < len(p.hints) {
			copy(p.hints[i+1:], p.hints[i:])
			p.hints[i] = h
			p.hintCount = min(p.hintCount+1, len(p.hints))
		}
	}
	if p.surface == "" {
		return desktopPerception{}
	}
	return p
}

func (p desktopPerception) report() string {
	if p.frame == "" {
		return ""
	}
	b, _ := json.Marshal(struct {
		Size        [2]int            `json:"size"`
		View        string            `json:"view"`
		Foreground  string            `json:"foreground,omitempty"`
		ReadOnly    bool              `json:"read_only,omitempty"`
		ReadOnlyBox perceptionBox     `json:"foreground_xywh,omitzero"`
		Mode        string            `json:"mode,omitempty"`
		Window      string            `json:"window_state,omitempty"`
		Location    string            `json:"current_root,omitempty"`
		Items       string            `json:"status_items,omitempty"`
		Status      perceptionBox     `json:"status_xywh,omitzero"`
		Change      string            `json:"estimated_change,omitempty"`
		Region      perceptionBox     `json:"change_xywh,omitzero"`
		UIA         []perceptionHint  `json:"uia_sample,omitempty"`
		Dock        []desktopLandmark `json:"dock,omitempty"`
		Popup       []desktopLandmark `json:"popup,omitempty"`
		Zoom        []string          `json:"foreground_regions,omitempty"`
	}{p.size, p.surface, p.app, p.readOnly, p.readOnlyBox, p.mode, p.window, p.location, p.StatusItems, p.statusBox, p.change, p.region, p.hints[:p.hintCount], p.dock, p.popup, p.zoom[:p.zoomCount]})
	return string(b)
}

var (
	statusDetail = regexp.MustCompile(`(?i)状态栏|狀態列|几项|多少项|总数|条目数|status bar|how many items|item count`)
	motionDetail = regexp.MustCompile(`(?i)变[化动]|改变|哪里动|在动|闪烁|變化|changed?|motion|moving|blink`)
	textDetail   = regexp.MustCompile(`(?i)小字|文字|写[的着]|字样|放大|看不清|读[出一]|細節|细节|small (?:print|text)|zoom|read|what does`)
	detailCorner = regexp.MustCompile(`(?i)[左右][上下]角|(?:top|bottom)[ -](?:left|right)`)
	screenCorner = regexp.MustCompile(`(?i)屏幕|螢幕|画面|畫面|桌面|screen|desktop|image`)
)

var readContents = regexp.MustCompile(`(?i)里面|内容|可见|哪些|列表|读出|显示|栏目|数字|读数|小字|文字|放大|contents?|visible|labels?|list|showing|read|zoom`)

func (p desktopPerception) detailBox(question string) perceptionBox {
	if p.surface == "desktop" && !p.readOnly {
		if b := p.landmarkDetail(question); b != (perceptionBox{}) {
			return b
		}
	}
	if b := p.readOnlyBox; b != (perceptionBox{}) && !detailCorner.MatchString(question) {
		// Enlarge the upper part of a small foreground, not an
		// arbitrary area of the monitor. Keep the entire frame too.
		if statusDetail.MatchString(question) {
			h := min(112, b[3])
			return perceptionBox{b[0], b[1] + b[3] - h, min(448, b[2]), h}
		}
		if readContents.MatchString(question) {
			return perceptionBox{b[0], b[1], min(448, b[2]), min(208, b[3])}
		}
	}
	if statusDetail.MatchString(question) {
		return p.statusBox
	}
	if motionDetail.MatchString(question) {
		return p.region
	}
	if !textDetail.MatchString(question) {
		return perceptionBox{}
	}
	var match perceptionBox
	q := strings.ToLower(question)
	for _, h := range p.hints[:p.hintCount] {
		if utf8.RuneCountInString(h.Label) >= 2 && strings.Contains(q, strings.ToLower(h.Label)) {
			if match != (perceptionBox{}) {
				return perceptionBox{}
			}
			match = h.Box
		}
	}
	if match != (perceptionBox{}) {
		return match
	}
	// An explicit corner is relative to the depicted surface, not to a
	// guessed window rectangle in the overview. Do not combine corners.
	corners := detailCorner.FindAllString(q, 2)
	if len(corners) != 1 || (p.surface == "desktop") != screenCorner.MatchString(q) {
		return perceptionBox{}
	}
	x, y := 0, 0
	w, h := min(400, p.size[0]/3), min(240, p.size[1]/3)
	if strings.Contains(corners[0], "右") || strings.Contains(corners[0], "right") {
		x = p.size[0] - w
	}
	if strings.Contains(corners[0], "下") || strings.Contains(corners[0], "bottom") {
		y = p.size[1] - h
	}
	return p.box([]int{x, y, w, h})
}

// A read-only supplement to the same frame. It is never a new observation,
// a comparison image, or a coordinate space for the desktop controller.
// Decode outside the task lock. Doubling exact pixels avoids smoothing
// away strokes and cannot reveal details absent from the original capture.
func (p desktopPerception) detail(f llm.Block, question string) (llm.Block, string, bool) {
	if p.frame == "" || p.surface == "zoom" || f.Type != llm.BlockImage || p.frame != f.ImageRef ||
		f.ImageW != p.size[0] || f.ImageH != p.size[1] {
		return llm.Block{}, "", false
	}
	box := p.detailBox(question)
	if box == (perceptionBox{}) {
		return llm.Block{}, "", false
	}
	frame := image.Rect(0, 0, f.ImageW, f.ImageH)
	r := box.rect().Inset(-24).Intersect(frame)
	if r == frame || r.Dx() > 512 || r.Dy() > 320 || r.Dx()*r.Dy() > 128*1024 {
		return llm.Block{}, "", false
	}
	src := decodeDesktopPNG(f)
	if src == nil {
		return llm.Block{}, "", false
	}
	defer clear(src.Pix)
	crop := image.NewNRGBA(image.Rect(0, 0, 2*r.Dx(), 2*r.Dy()))
	defer clear(crop.Pix)
	for y := 0; y < r.Dy(); y++ {
		row := crop.Pix[2*y*crop.Stride : (2*y+1)*crop.Stride]
		for x := 0; x < r.Dx(); x++ {
			i := src.PixOffset(x+r.Min.X, y+r.Min.Y)
			copy(row[8*x:], src.Pix[i:i+4])
			copy(row[8*x+4:], src.Pix[i:i+4])
		}
		copy(crop.Pix[(2*y+1)*crop.Stride:], row)
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	err := enc.Encode(&buf, crop)
	defer clear(buf.Bytes())
	if err != nil || buf.Len() > 512<<10 {
		return llm.Block{}, "", false
	}
	out := llm.Block{Type: llm.BlockImage, ImageMime: "image/png", ImageW: crop.Bounds().Dx(), ImageH: crop.Bounds().Dy(), DataURL: computerDataURL("image/png", buf.Bytes())}
	return out, fmt.Sprintf("Same frame, 2x detail of xywh=[%d,%d,%d,%d]. Not a new sample.", r.Min.X, r.Min.Y, r.Dx(), r.Dy()), true
}
