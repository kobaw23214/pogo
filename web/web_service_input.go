package web

import (
	"context"
	"strings"
)

// In a composed input only the user's own prose can name their service.
// Attachments, selected elements and the text inside shortcuts are separate.
func webServiceInputText(prompt string, parts []MessageInputPart) string {
	if parts == nil {
		return prompt
	}
	var prose strings.Builder
	separate := false
	for _, part := range parts {
		if part.Type != "text" {
			separate = true
		} else if part.Text != "" {
			if separate && prose.Len() > 0 {
				prose.WriteByte('\n')
			}
			prose.WriteString(part.Text)
			separate = false
		}
	}
	return prose.String()
}

func (s *Session) webServiceInputSuffix(text string) func(context.Context) string {
	if !s.personalWebUnits || s.studioID == "" || text == "" {
		return nil
	}
	return func(ctx context.Context) string {
		if id := s.mgr.webUnitMessageReference(ctx, s, text); id != "" {
			return "\nservice_id: " + id
		}
		return ""
	}
}
