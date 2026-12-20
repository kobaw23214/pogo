package web

import (
	"os"
	"path/filepath"

	"github.com/yosukeno/pogo/memory"
)

// memoryPins lists the memory directories under a workspace root that a
// command boundary is asked to hold in place (tools.CommandScope.Pinned): the
// root's own and one for each Agent directory under it.
//
// These directories are handed to the next conversation's file tools as
// writable roots, by path, with links followed. Where there are accounts the
// host refuses one that has come to lead out of the account's workspace
// (memory_held.go). Where there are none there is nothing to hold it to: an
// operator may well keep the directory on another disk behind a link. What
// can be said there is that a command inside a boundary is not the one to
// decide: it could otherwise move the directory aside, leave a link to
// anywhere in its place, and have the next conversation's write and edit
// follow it out of the boundary without a card. So the boundary mounts each
// of these at its own path, where a mount point cannot be renamed or removed.
// What is in them stays writable. The boundary leaves out what it cannot
// hold: a directory that is not there, or a link (the operator's own).
func memoryPins(root string) []string {
	pins := []string{memory.ProjectDir(root)}
	entries, err := os.ReadDir(filepath.Join(root, "agents"))
	if err != nil {
		return pins
	}
	for _, entry := range entries {
		if entry.IsDir() && validAgentDirName(entry.Name()) {
			pins = append(pins, memory.ProjectDir(filepath.Join(root, "agents", entry.Name())))
		}
	}
	return pins
}
