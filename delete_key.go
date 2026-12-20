package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Docker deployments receive only the digest from deploy.sh. A standalone
// server may instead use a private file outside its Agent workspaces.
func agentDeleteDigest(digest, path string) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	if digest != "" {
		if path != "" {
			return zero, errors.New("configure only one of POGO_AGENT_DELETE_KEY_SHA256 and POGO_AGENT_DELETE_KEY_FILE")
		}
		b, err := hex.DecodeString(digest)
		if err != nil || len(b) != sha256.Size || [sha256.Size]byte(b) == zero {
			return zero, errors.New("invalid POGO_AGENT_DELETE_KEY_SHA256")
		}
		return [sha256.Size]byte(b), nil
	}
	if path == "" {
		return zero, nil // Unconfigured servers fail closed at the deletion endpoint.
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := createAgentDeleteKey(path); err != nil {
			return zero, err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return zero, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return zero, errors.New("expected a private regular key file (chmod 600)")
	}
	f, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	if current, err := f.Stat(); err != nil || !os.SameFile(info, current) {
		return zero, errors.New("key file changed while opening")
	}
	b, err := io.ReadAll(io.LimitReader(f, 67))
	if err != nil {
		return zero, err
	}
	key := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if _, err := hex.DecodeString(key); err != nil || len(key) != 64 {
		return zero, errors.New("expected 64 hex characters in the deletion key file")
	}
	return sha256.Sum256([]byte(key)), nil
}

func createAgentDeleteKey(path string) error {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agent-delete.key.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(hex.EncodeToString(secret[:]) + "\n")
	if closeErr := tmp.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	// Publish only a complete file, without overwriting a concurrent startup.
	if err := os.Link(tmp.Name(), path); !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}
