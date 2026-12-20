package mcpclient

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/net/http/httpguts"
)

type EventDescriptor struct {
	Name           string          `json:"name"`
	Description    string          `json:"description,omitempty"`
	Delivery       []string        `json:"delivery"`
	InputSchema    json.RawMessage `json:"inputSchema"`
	PayloadSchema  json.RawMessage `json:"payloadSchema"`
	input, payload *jsonschema.Schema
	headers        []eventHeader
}
type eventHeader struct {
	path       []string
	name, kind string
}

// No compiler is allowed to resolve a reference through disk or the network.
// Fragment references and resources already contained in the document work.
func compileEventSchema(raw json.RawMessage) (*jsonschema.Schema, any, error) {
	if len(raw) == 0 || len(raw) > 64<<10 {
		return nil, nil, invalidEvent("missing or oversized JSON Schema")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, invalidEvent("invalid JSON Schema")
	}
	var nodes int
	var bounded func(any, int) bool
	bounded = func(v any, depth int) bool {
		nodes++
		if depth > 64 || nodes > 4096 {
			return false
		}
		switch v := v.(type) {
		case map[string]any:
			for _, child := range v {
				if !bounded(child, depth+1) {
					return false
				}
			}
		case []any:
			for _, child := range v {
				if !bounded(child, depth+1) {
					return false
				}
			}
		}
		return true
	}
	if !bounded(doc, 0) {
		return nil, nil, invalidEvent("JSON Schema exceeds complexity limit")
	}
	comp := jsonschema.NewCompiler()
	comp.DefaultDraft(jsonschema.Draft2020)
	comp.UseLoader(jsonschema.SchemeURLLoader{})
	const url = "https://pogo.invalid/mcp-event-schema"
	if err := comp.AddResource(url, doc); err != nil {
		return nil, nil, invalidEvent("invalid JSON Schema resource")
	}
	s, err := comp.Compile(url)
	if err != nil {
		return nil, nil, invalidEvent("invalid or unsupported JSON Schema")
	}
	return s, doc, nil
}

func (d *EventDescriptor) prepare(checkHeaders bool) error {
	if len(d.Delivery) == 0 {
		return invalidEvent("missing delivery modes")
	}
	for _, mode := range d.Delivery {
		if mode != "push" && mode != "poll" && mode != "webhook" {
			return invalidEvent("invalid delivery mode")
		}
	}
	if d.input != nil && (!checkHeaders || d.headers != nil) {
		return nil
	}
	input, doc, err := compileEventSchema(d.InputSchema)
	if err != nil {
		return err
	}
	payload, _, err := compileEventSchema(d.PayloadSchema)
	if err != nil {
		return err
	}
	d.input, d.payload = input, payload
	if checkHeaders {
		d.headers, err = eventHeaderAnnotations(doc)
	}
	return err
}

func jsonEventValue(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(b))
}

func (d EventDescriptor) ValidateArguments(args map[string]any) error {
	if d.input == nil {
		s, _, err := compileEventSchema(d.InputSchema)
		if err != nil {
			return err
		}
		d.input = s
	}
	if args == nil {
		args = map[string]any{}
	}
	v, err := jsonEventValue(args)
	if err != nil || d.input.Validate(v) != nil {
		return invalidEvent("subscription arguments violate inputSchema")
	}
	return nil
}
func (d EventDescriptor) ValidatePayload(raw json.RawMessage) error {
	if d.payload == nil {
		s, _, err := compileEventSchema(d.PayloadSchema)
		if err != nil {
			return err
		}
		d.payload = s
	}
	if len(raw) > eventFrameLimit || !isEventObject(raw) {
		return invalidEvent("invalid event payload")
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil || d.payload.Validate(v) != nil {
		return invalidEvent("event data violates payloadSchema")
	}
	return nil
}

func eventHeaderAnnotations(schema any) ([]eventHeader, error) {
	out := []eventHeader{}
	seen := map[string]bool{}
	var walk func(any, []string, bool) error
	walk = func(value any, path []string, reachable bool) error {
		switch node := value.(type) {
		case map[string]any:
			if annotated, ok := node["x-mcp-header"]; ok {
				header, ok := annotated.(string)
				kind, _ := node["type"].(string)
				k := strings.ToLower(header)
				if !ok || !reachable || len(path) == 0 || !httpguts.ValidHeaderFieldName(header) || seen[k] || (kind != "integer" && kind != "boolean" && kind != "string") {
					return invalidEvent("invalid x-mcp-header annotation")
				}
				out = append(out, eventHeader{path: slices.Clone(path), name: header, kind: kind})
				seen[k] = true
			}
			for key, child := range node {
				// Annotations are schema keywords, not keys inside instance
				// examples, enum/const/default data, or user property names.
				switch key {
				case "properties", "patternProperties", "$defs", "definitions", "dependentSchemas":
					children, _ := child.(map[string]any)
					for prop, entry := range children {
						if err := walk(entry, append(slices.Clone(path), prop), reachable && key == "properties"); err != nil {
							return err
						}
					}
				case "allOf", "anyOf", "oneOf", "prefixItems", "items", "contains", "if", "then", "else", "not", "additionalProperties", "propertyNames", "unevaluatedItems", "unevaluatedProperties", "additionalItems", "contentSchema":
					if err := walk(child, nil, false); err != nil {
						return err
					}
				}
			}
		case []any:
			for _, child := range node {
				if err := walk(child, nil, false); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err := walk(schema, nil, true)
	return out, err
}

func eventHeaderValue(v string) string {
	wrap := strings.TrimSpace(v) != v || (strings.HasPrefix(v, "=?base64?") && strings.HasSuffix(v, "?="))
	for i := 0; i < len(v) && !wrap; i++ {
		wrap = v[i] < 0x20 || v[i] > 0x7e
	}
	if wrap {
		return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(v)) + "?="
	}
	return v
}

func (d EventDescriptor) routingHeaders(args map[string]any) (http.Header, error) {
	h := http.Header{}
	h.Set("Mcp-Name", eventHeaderValue(d.Name))
	canonical, err := jsonEventValue(args)
	if err != nil {
		return nil, invalidEvent("invalid subscription arguments")
	}
	for _, a := range d.headers {
		v := canonical
		for _, p := range a.path {
			obj, _ := v.(map[string]any)
			v = obj[p]
		}
		if v == nil {
			continue
		}
		var str string
		switch a.kind {
		case "string":
			s, ok := v.(string)
			if !ok {
				return nil, invalidEvent("expected header string")
			}
			str = s
		case "boolean":
			b, ok := v.(bool)
			if !ok {
				return nil, invalidEvent("expected header boolean")
			}
			str = strconv.FormatBool(b)
		case "integer":
			n, ok := v.(json.Number)
			if !ok {
				return nil, invalidEvent("expected header integer")
			}
			str, err = eventHeaderInteger(n.String())
			if err != nil {
				return nil, err
			}
		}
		h.Set("Mcp-Param-"+a.name, eventHeaderValue(str))
	}
	return h, nil
}

func eventHeaderInteger(s string) (string, error) {
	// JSON Schema also regards 2.0 and 2e2 as integers. Bound exponent work
	// before exact parsing so an untrusted number cannot allocate enormous ints.
	const safe = 1<<53 - 1
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f > safe || f < -safe || len(s) > 128 {
		return "", invalidEvent("unsafe header integer")
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exponent, err := strconv.ParseInt(s[i+1:], 10, 16)
		if err != nil || exponent < -128 || exponent > 128 {
			return "", invalidEvent("unsafe header integer")
		}
	}
	n, ok := new(big.Rat).SetString(s)
	if !ok || !n.IsInt() || n.Num().BitLen() > 53 {
		return "", invalidEvent("unsafe header integer")
	}
	return n.Num().String(), nil
}
