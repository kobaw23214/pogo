package web

import (
	"errors"
	"fmt"
)

// Capability dimensions apply independently at the same idle boundaries. A
// failed Skill preparation must not prevent a native or MCP grant revocation.
func (s *Session) syncStudioCapabilities(startingInput string) error {
	if s.studioID == "" {
		return nil
	}
	// A conversation with a role (keepsRoleTools) goes through these too:
	// the tool sync leaves it the tools of its role, and the Skill and MCP
	// syncs bring it its Agent's selection as lists only, which is what is
	// applied here when a sync of them was deferred during a run.
	var failures []error
	if _, err := s.syncStudioSkillPolicy(startingInput); err != nil {
		failures = append(failures, fmt.Errorf("技能配置尚未同步：%w", err))
	}
	if _, err := s.syncStudioToolPolicy(startingInput); err != nil {
		failures = append(failures, fmt.Errorf("工具配置尚未同步：%w", err))
	}
	if _, err := s.syncStudioMCPPolicy(startingInput); err != nil {
		failures = append(failures, fmt.Errorf("MCP 配置尚未同步：%w", err))
	}
	err := errors.Join(failures...)
	// For a conversation with a role these are lists: when they cannot be
	// brought up to date they stay as they were, its page is told, and its
	// run goes on. An ordinary conversation does not start on a selection
	// that could not be applied, since its tools would not be its Agent's.
	if err != nil && s.isAssistantRouter() {
		s.hub.Publish(Event{Type: EvError, Error: err.Error()})
		return nil
	}
	return err
}

func (s *Session) syncStudioCapabilitiesAtIdle() {
	if err := s.syncStudioCapabilities(""); err != nil {
		s.hub.Publish(Event{Type: EvError, Error: err.Error()})
	}
}
