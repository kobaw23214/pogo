package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentDeleteKeyStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-delete.key")
	first, err := agentDeleteDigest("", path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("key file is not private")
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) != 65 || sha256.Sum256(raw[:64]) != first {
		t.Fatal("unexpected key format or digest")
	}
	for _, config := range [][2]string{{"", path}, {hex.EncodeToString(first[:]), ""}} {
		if got, err := agentDeleteDigest(config[0], config[1]); err != nil || got != first {
			t.Fatal("deletion key changed on restart")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got, err := agentDeleteDigest("", path); err != nil || got == first {
		t.Fatal("missing key was not replaced")
	}
}

func TestAgentDeleteKeyFailClosed(t *testing.T) {
	if d, err := agentDeleteDigest("", ""); err != nil || d != ([32]byte{}) {
		t.Fatal("unconfigured deletion enabled")
	}
	path := filepath.Join(t.TempDir(), "invalid")
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+".symlink"); err != nil {
		t.Fatal(err)
	}
	for i, config := range [][2]string{{"", path}, {"", path + ".symlink"}, {"", filepath.Dir(path)}, {"broken", ""}, {strings.Repeat("0", 64), ""}, {strings.Repeat("f", 64), path}} {
		if _, err := agentDeleteDigest(config[0], config[1]); err == nil || strings.Contains(fmt.Sprint(err), "broken") {
			t.Fatalf("invalid configuration %d accepted or exposed", i)
		}
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "broken" {
		t.Fatal("invalid key file overwritten")
	}
}
