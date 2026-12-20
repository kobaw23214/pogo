package agentworkflow

// Layout is private presentation state, deliberately outside Definition and
// its revision/hash. Moving a node must never change an executable version.
import (
	"fmt"
	"math"
)

const LayoutInputNode = "__input"
const LayoutOutputNode = "__output"

// A full layout may include up to three connections per step, each keyed by
// both endpoint IDs along with the optional condition branch.
const MaxLayoutBytes = 192 << 10

type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type Viewport struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Zoom float64 `json:"zoom"`
}

type EdgePorts struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

type Layout struct {
	WorkflowID         string               `json:"workflow_id"`
	LayoutRevision     int64                `json:"layout_revision"`
	DefinitionRevision int                  `json:"definition_revision"`
	Positions          map[string]Position  `json:"positions"`
	Viewport           *Viewport            `json:"viewport,omitempty"`
	EdgePorts          map[string]EdgePorts `json:"edge_ports,omitempty"`
}

type LayoutSave struct {
	RequestID                  string              `json:"request_id"`
	ExpectedLayoutRevision     int64               `json:"expected_layout_revision"`
	ExpectedDefinitionRevision int                 `json:"expected_definition_revision"`
	Positions                  map[string]Position `json:"positions"`
	Viewport                   *Viewport           `json:"viewport,omitempty"`
	// Omission preserves the ports for older clients. An empty object clears them.
	EdgePorts map[string]EdgePorts `json:"edge_ports,omitzero"`
}

func ValidateEdgePorts(ports map[string]EdgePorts) error {
	if len(ports) > MaxSteps*3 {
		return fmt.Errorf("%w: too many layout connections", ErrInvalid)
	}
	validSide := func(side string) bool {
		return side == "left" || side == "right" || side == "top" || side == "bottom"
	}
	for _, pair := range ports {
		if !validSide(pair.Source) || !validSide(pair.Target) {
			return fmt.Errorf("%w: invalid connection side", ErrInvalid)
		}
	}
	return nil
}

func validCoordinate(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && math.Abs(v) <= 1_000_000
}

// ValidateLayout checks the bounded presentation shape. Membership is checked
// when saving; an old layout may retain a subsequently removed step's position.
func ValidateLayout(positions map[string]Position, viewport *Viewport) error {
	if positions == nil || len(positions) > MaxSteps+2 {
		return fmt.Errorf("%w: layout needs a bounded positions object", ErrInvalid)
	}
	for id, p := range positions {
		if id != LayoutInputNode && id != LayoutOutputNode && !ValidID(id) {
			return fmt.Errorf("%w: invalid layout node ID", ErrInvalid)
		}
		if !validCoordinate(p.X) || !validCoordinate(p.Y) {
			return fmt.Errorf("%w: invalid node coordinates", ErrInvalid)
		}
	}
	if viewport != nil && (!validCoordinate(viewport.X) || !validCoordinate(viewport.Y) || math.IsNaN(viewport.Zoom) || math.IsInf(viewport.Zoom, 0) || viewport.Zoom < 0.1 || viewport.Zoom > 4) {
		return fmt.Errorf("%w: invalid canvas viewport", ErrInvalid)
	}
	return nil
}

func LayoutNodes(d Definition) map[string]bool {
	nodes := map[string]bool{LayoutInputNode: true, LayoutOutputNode: true}
	for _, step := range d.Steps {
		nodes[step.ID] = true
	}
	return nodes
}

// ProjectEdgePorts retains overrides for the displayed graph, including the
// implicit edges of a sequential workflow. The key matches workflowEdgeKey in the UI.
func ProjectEdgePorts(ports map[string]EdgePorts, d Definition) map[string]EdgePorts {
	if len(ports) == 0 {
		return nil
	}
	projected := make(map[string]EdgePorts)
	include := func(source, branch, target string) {
		key := source + ":" + branch + ":" + target
		if pair, ok := ports[key]; ok {
			projected[key] = pair
		}
	}
	if d.Graph == nil {
		previous := LayoutInputNode
		for _, step := range d.Steps {
			include(previous, "", step.ID)
			previous = step.ID
		}
		include(previous, "", LayoutOutputNode)
	} else {
		for _, edge := range d.Graph.Edges {
			include(edge.Source, edge.Branch, edge.Target)
		}
	}
	return projected
}

// ProjectLayout removes stale coordinates from the response without writing
// anything or advancing either revision. Historical Runs use their own graph.
func ProjectLayout(layout Layout, d Definition) Layout {
	nodes := LayoutNodes(d)
	positions := make(map[string]Position, len(layout.Positions))
	for id, p := range layout.Positions {
		if nodes[id] {
			positions[id] = p
		}
	}
	layout.WorkflowID = d.ID
	layout.DefinitionRevision = d.Revision
	layout.Positions = positions
	layout.EdgePorts = ProjectEdgePorts(layout.EdgePorts, d)
	return layout
}
