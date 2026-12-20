package web

import (
	"slices"

	"github.com/yosukeno/pogo/tools"
)

// Called only after the verified switch and a complete new foreground
// observation. A plan cannot carry source refs or coordinates. Preflight
// every target, then recheck the unique identity on every individual step.
func (w *workspace) bindTransfer(p tools.ComputerTransfer) bool {
	if !w.enabled || w.view == nil || w.memory == "" || w.previous == "" || w.previous == w.active ||
		len(w.remaining) > 0 || w.next != nil || w.reporting {
		return false
	}
	field, ok := w.unique("Edit", p.Field)
	if !ok || !suitable(field, "type") {
		return false
	}
	button, ok := w.unique("Button", p.Button)
	if !ok || !suitable(button, "click") || field.Ref == button.Ref || w.view.Frame == "" {
		return false
	}
	var steps []proposal
	add := func(kind, text, key string) {
		steps = append(steps, proposal{tools.ComputerStep{Kind: kind, Text: text, Key: key}, field.Role, field.Name, slices.Clone(field.Bounds)})
	}
	if p.Prefix == "" {
		add("type", w.memory, "")
	} else {
		add("type", p.Prefix, "")
		add("press", "", p.Key)
		add("insert", w.memory, "")
	}
	steps = append(steps, proposal{tools.ComputerStep{Kind: "click"}, button.Role, button.Name, slices.Clone(button.Bounds)})
	w.remaining = steps
	w.finalSequence = true
	return true
}
