package skillruntime

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// PurgeSessionData removes only a conversation's private pkg inputs and
// artifacts. Callers must first revoke/delete the conversation, with no calls
// running. OpenRoot prevents parent symlinks from escaping the pkg store.
func (s *Service) PurgeSessionData(sessionID string) error {
	if sessionID == "" {
		return errors.New("session ID is required")
	}
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	key := strings.TrimPrefix(bytesDigest([]byte(sessionID)), "sha256:")
	for _, base := range []string{"session-files", "session-artifacts"} {
		if err := root.RemoveAll(filepath.Join(base, key)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// PurgeAgentBindings removes the published binding documents of one Agent
// (bindings/<digest>.json, each naming the Agent it was resolved for), when
// the Agent is deleted. Its conversations, whose locks named these documents,
// are deleted first. A document that cannot be read is left alone.
func (s *Service) PurgeAgentBindings(agentID string) error {
	if agentID == "" {
		return errors.New("agent ID is required")
	}
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer root.Close()
	dir, err := root.Open("bindings")
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	entries, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := filepath.Join("bindings", e.Name())
		raw, err := readRootFile(root, name, 8<<20)
		if err != nil {
			continue
		}
		var doc struct {
			AgentID string `json:"agentId"`
		}
		if json.Unmarshal(raw, &doc) != nil || doc.AgentID != agentID {
			continue
		}
		if err := root.Remove(name); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func readRootFile(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}
