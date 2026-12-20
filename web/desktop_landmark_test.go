package web

import (
	"github.com/yosukeno/pogo/computeruse/protocol"
	"strings"
	"testing"
)

func TestDesktopLandmarkScope(t *testing.T) {
	v, nodes, change := perceptionFixture()
	node := func(name string, x int) protocol.Node {
		return protocol.Node{Role: "Text", Name: name, Bounds: []int{x, 397, 48, 38}}
	}
	for i := 0; i < 24; i++ {
		nodes = append(nodes, node("Button · item", i*10))
	}
	nodes = append(nodes, node("Dock · Edit: 搜索", 380), node("Dock · Button: 演示工具", 520),
		node("Dock · Button: password", 12), node("Dock · Button: secret", 16), node("Dock · Button: out", 790),
		node("Popup · Document: document", 500), node("Dock · Button: duplicate", 520))
	p := currentDesktopPerception(v, nodes, change)
	if len(p.dock) != 2 || len(p.popup) != 0 || !strings.Contains(p.report(), `"center":[544,416]`) {
		t.Fatal(p.report())
	}
	loc := p.detailBox("在搜索框右边的那个图标")
	if loc[0] > 380 || loc[0]+loc[2] < 544 || loc[1]+loc[3] < 416 {
		t.Fatal("missing search anchor or neighboring icon", loc)
	}
	nodes = append(nodes, node("Popup · ListItem: 预览项", 500))
	p = currentDesktopPerception(v, nodes, change)
	if len(p.popup) != 1 || p.detailBox("展开看一下") != p.popup[0].Box {
		t.Fatal("missing same-view preview")
	}
	v.ForegroundDetail = true
	p = currentDesktopPerception(v, nodes, change)
	if len(p.dock)+len(p.popup) > 0 {
		t.Fatal("unexpected landmarks in another coordinate space")
	}
}
