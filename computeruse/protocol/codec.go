package protocol

import (
	"bytes"
	_ "embed"
	"errors"
	"io"
	"sync"

	"github.com/go-json-experiment/json"
	"github.com/go-json-experiment/json/jsontext"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Go cannot embed a file above the package directory. TestSchemaSync checks
// the byte-for-byte copy of docs/design/computer-use-v1.schema.json.
//
//go:embed computer-use-v1.schema.json
var schemaJSON []byte

// Never include a decoder's diagnostics in logs or on the wire. They can
// contain control names, form text or a one-use image upload ticket.
var ErrInvalid = errors.New("invalid Pogo Computer Use v1 message")

// Compile only the embedded schema, without file or network reference
// resolution. Each oneOf branch requires a different type constant, so a
// heartbeat need not allocate validation errors for all the other branches.
var validators = sync.OnceValue(func() map[string]*jsonschema.Schema {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
	if err != nil {
		panic(err)
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(jsonschema.SchemeURLLoader{})
	const url = "https://pogo.example.invalid/schemas/computer-use-v1.schema.json"
	if err := c.AddResource(url, doc); err != nil {
		panic(err)
	}
	byType := make(map[string]*jsonschema.Schema)
	for _, branch := range c.MustCompile(url).OneOf {
		kind := (*branch.Ref.Properties["type"].Const).(string)
		if byType[kind] != nil {
			panic("duplicate message type in embedded schema")
		}
		byType[kind] = branch.Ref
	}
	return byType
})

// Decode accepts exactly one complete JSON object. It validates the original
// keys and field presence before binding to Go zero values.
func Decode(data []byte) (Message, error) {
	if !valid(data) {
		return Message{}, ErrInvalid
	}
	var m Message
	if err := json.Unmarshal(data, &m, json.RejectUnknownMembers(true)); err != nil {
		return Message{}, ErrInvalid
	}
	return m, nil
}

func valid(data []byte) bool {
	if len(data) == 0 || len(data) > MaxBytes {
		return false
	}
	// jsontext rejects duplicate names (including escaped equivalents),
	// malformed UTF-8 and unpaired UTF-16 surrogates. Bound nesting and token
	// count before building a tree. The deepest path is observed.nodes[].actions[]
	// and even 128 fully populated nodes require fewer than 2,100 tokens.
	d := jsontext.NewDecoder(bytes.NewReader(data))
	for n := 0; ; n++ {
		t, err := d.ReadToken()
		if err == io.EOF {
			break
		}
		if err != nil || d.StackDepth() > 4 || n >= 4096 {
			return false
		}
		if t.Kind() == '0' {
			// Integer wire representation only. Reject exponents, fractions
			// and lossy numbers before JSON decoding into float64.
			if v, err := t.Int(); err != nil || v < 0 || v > 1<<53-1 {
				return false
			}
		}
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return false
	}
	kind, _ := obj["type"].(string)
	s := validators()[kind]
	if s == nil || s.Validate(obj) != nil {
		return false
	}
	// Schema lengths count Unicode code points. Display payloads are also
	// bounded in UTF-8 bytes so both ends agree even for non-ASCII captions.
	if kind == "dive.display" {
		if entry, ok := obj["history_entry"].(map[string]any); ok && len(entry["text"].(string)) > MaxDivePartBytes {
			return false
		}
		return len(obj["user_text"].(string)) <= MaxDiveTextBytes && len(obj["agent_text"].(string)) <= MaxDiveTextBytes
	}
	// JSON Schema verifies the matching pair and numeric limits. Reserve
	// at least one column on the right for the read-only context.
	if frame, ok := obj["frame"].(map[string]any); ok {
		if width, ok := frame["target_width"].(float64); ok {
			if width >= frame["width"].(float64) || frame["target_height"].(float64) > frame["height"].(float64) {
				return false
			}
		}
	}
	if list, ok := obj["workspace"].([]any); ok {
		var apps []string
		for _, item := range list {
			apps = append(apps, item.(string))
		}
		return ValidWorkspace(apps)
	}
	return true
}

// Encode validates outgoing messages against the same wire contract as Decode.
// The v2 encoder emits nil slices as empty lists and rejects invalid UTF-8.
func Encode(m Message) ([]byte, error) {
	var data []byte
	var err error
	switch m.Type {
	case "dive.display":
		// This is a snapshot. Empty strings explicitly clear previous text.
		data, err = json.Marshal(struct {
			Message
			UserText  string `json:"user_text"`
			AgentText string `json:"agent_text"`
		}{m, m.UserText, m.AgentText})
	case "observed":
		// Both fields are required, even for an empty, complete observation.
		data, err = json.Marshal(struct {
			Message
			Nodes     []Node `json:"nodes"`
			Truncated bool   `json:"truncated"`
		}{m, m.Nodes, m.Truncated})
	case "desktop.snapshot":
		data, err = json.Marshal(struct {
			Message
			Apps      []DesktopApp `json:"apps"`
			Truncated bool         `json:"truncated"`
		}{m, m.Apps, m.Truncated})
	default:
		data, err = json.Marshal(m)
	}
	if err != nil || !valid(data) {
		return nil, ErrInvalid
	}
	return data, nil
}

// MarshalJSON preserves (0,0) for either endpoint of a frame gesture.
// Other kinds must omit the coordinates, including when they equal zero.
func (o Operation) MarshalJSON() ([]byte, error) {
	type plain Operation
	switch o.Kind {
	case "drag":
		return json.Marshal(struct {
			plain
			X   int `json:"x"`
			Y   int `json:"y"`
			ToX int `json:"to_x"`
			ToY int `json:"to_y"`
		}{plain(o), o.X, o.Y, o.ToX, o.ToY})
	case "point", "click", "double_click", "right_click", "move", "wheel":
	default:
		return json.Marshal(plain(o))
	}
	return json.Marshal(struct {
		plain
		X int `json:"x"`
		Y int `json:"y"`
	}{plain(o), o.X, o.Y})
}
