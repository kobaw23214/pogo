package web

import (
	"image"
	"regexp"
	"slices"
	"strings"
)

// The center is in the same coordinate space as the overview, never
// the enlarged detail. No handle or UIA invocation crosses this boundary.
type desktopLandmark struct {
	Label  string        `json:"label"`
	Center [2]int        `json:"center"`
	Box    perceptionBox `json:"-"`
}

func (p *desktopPerception) addLandmark(group, name string, bounds []int) {
	role, label, ok := strings.Cut(name, ": ")
	if !ok || desktopLabel(label) == "" || desktopLabel(name) == "" {
		return
	}
	switch role {
	case "Button", "Edit", "MenuItem", "ListItem", "TabItem", "SplitButton", "Custom", "Group":
	default:
		return
	}
	b := p.box(bounds)
	if b[2] < 2 || b[3] < 2 {
		return
	}
	list, limit := &p.dock, 30
	if group == "Popup" {
		list, limit = &p.popup, 12
	}
	center := [2]int{b[0] + b[2]/2, b[1] + b[3]/2}
	if len(*list) >= limit || slices.ContainsFunc(*list, func(l desktopLandmark) bool { return l.Center == center }) {
		return
	}
	*list = append(*list, desktopLandmark{Label: name, Center: center, Box: b})
}

var (
	edgeDetail   = regexp.MustCompile(`(?i)任务栏|工作列|搜索框|搜尋框|搜索栏|工具栏|折叠|收起|预览|缩略图|展开|taskbar|toolbar|collapsed|search (?:box|bar)|preview`)
	searchAnchor = regexp.MustCompile(`(?i)搜[索尋]|search`)
)

func (p desktopPerception) landmarkDetail(text string) perceptionBox {
	// A visible preview is stronger readback evidence than the launcher.
	// Include its labels at native geometry even if a crop would be too large.
	if len(p.popup) > 0 && (edgeDetail.MatchString(text) || detailCorner.MatchString(text) || readContents.MatchString(text)) {
		var area image.Rectangle
		for _, l := range p.popup {
			area = area.Union(l.Box.rect())
		}
		if area.Dx() <= 460 && area.Dy() <= 250 {
			return perceptionBox{area.Min.X, area.Min.Y, area.Dx(), area.Dy()}
		}
	}
	corners := detailCorner.FindAllString(strings.ToLower(text), 2)
	if len(corners) > 1 || len(corners) == 0 && !edgeDetail.MatchString(text) {
		return perceptionBox{}
	}
	w, h := min(p.size[0], 450), min(p.size[1], 165)
	if searchAnchor.MatchString(text) {
		var anchor perceptionBox
		for _, l := range p.dock {
			if !searchAnchor.MatchString(l.Label) {
				continue
			}
			if anchor != (perceptionBox{}) {
				anchor = perceptionBox{}
				break
			}
			anchor = l.Box
		}
		if anchor != (perceptionBox{}) {
			x, y := anchor[0]+anchor[2]/2, anchor[1]+anchor[3]/2
			if strings.Contains(text, "右") || strings.Contains(strings.ToLower(text), "right") {
				x = anchor[0] + anchor[2] + w/4
			}
			return perceptionBox{max(0, min(x-w/2, p.size[0]-w)), max(0, min(y-h/2, p.size[1]-h)), w, h}
		}
	}
	if len(corners) != 1 || !edgeDetail.MatchString(text) && len(p.dock) == 0 {
		return perceptionBox{}
	}
	x, y := 0, 0
	if strings.Contains(corners[0], "右") || strings.Contains(corners[0], "right") {
		x = p.size[0] - w
	}
	if strings.Contains(corners[0], "下") || strings.Contains(corners[0], "bottom") {
		y = p.size[1] - h
	}
	return perceptionBox{x, y, w, h}
}
