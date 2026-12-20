package llm

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// Optional request fields.
//
// Some fields a caller adds to the body are an optimization, not a
// requirement: the assistant's dispatcher switches thinking off to answer
// sooner. A provider may refuse such a field outright — glm-5.3 behind one
// gateway answers 400 "The value of the enable_thinking parameter is
// restricted to True." — and a whole run used to fail on it. A field named in
// Options.Optional is therefore dropped when the provider refuses it with a
// parameter error that names it, and the same request is sent again at once:
// no retry is spent, no retry is reported, and nothing is shown, because
// nothing went wrong that the request could not do without. The refusal is
// remembered for the address and the model for the rest of the process, so
// later requests leave the field out from the start (FieldRefused).
//
// A field the configuration asked for is never optional: the provider's
// refusal of it is the answer, and is reported.

var refusedFields sync.Map // refusedKey -> struct{}

// logRefusal writes to the server's log. The resend is shown and reported
// nowhere else, so the first refusal for an address, a model and a field is
// written once: an operator can tell from the log that it happened, and that
// requests to that model go without the field from then on. A variable so
// that tests can read it.
var logRefusal = log.Printf

// hostOf is the host name of a base address, the one part of it the log
// line names: no scheme, path, port or anything that could carry a key.
func hostOf(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return "(unknown host)"
	}
	return u.Hostname()
}

func refusedKey(baseURL, model, field string) string {
	return strings.TrimSuffix(baseURL, "/") + "\x00" + model + "\x00" + field
}

// FieldRefused reports that the provider at baseURL refused field for model
// earlier in this process.
func FieldRefused(baseURL, model, field string) bool {
	_, ok := refusedFields.Load(refusedKey(baseURL, model, field))
	return ok
}

// withoutRefused is extra without the optional fields this provider has
// refused for this model. extra itself is not changed. optional is the
// configured list plus what this request added itself (a guard's stop words).
func (c *OpenAIClient) withoutRefused(extra map[string]any, optional []string) map[string]any {
	var out map[string]any
	for _, field := range optional {
		if _, present := extra[field]; !present || !FieldRefused(c.baseURL, c.model, field) {
			continue
		}
		if out == nil {
			out = make(map[string]any, len(extra))
			for k, v := range extra {
				out[k] = v
			}
		}
		delete(out, field)
	}
	if out == nil {
		return extra
	}
	return out
}

// refusedOptional is the optional field of extra that err, a provider's
// answer, refuses: a 400 whose error names the field (enable_thinking names
// thinking). It records the refusal and returns the field, or "" when err is
// not such a refusal.
func (c *OpenAIClient) refusedOptional(err error, extra map[string]any, optional []string) string {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest && !(apiErr.Status == http.StatusUnprocessableEntity && apiErr.computerIssue == "model_thinking") {
		return ""
	}
	if apiErr.computerIssue == "model_schema" || apiErr.ContextOverflow() {
		return ""
	}
	text := strings.ToLower(apiErr.Error())
	for _, field := range optional {
		if _, present := extra[field]; present && strings.Contains(text, strings.ToLower(field)) {
			if _, known := refusedFields.LoadOrStore(refusedKey(c.baseURL, c.model, field), struct{}{}); !known {
				logRefusal("pogo: model %s at %s refused the optional request field %q; the request was sent again without it, and so are later ones",
					c.model, hostOf(c.baseURL), field)
			}
			return field
		}
	}
	return ""
}
