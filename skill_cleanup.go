package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/yosukeno/pogo/skillruntime"
	"github.com/yosukeno/pogo/skills"
)

// Startup cleanup is best-effort. Both stores share a local timestamp but keep
// independent completion markers so a failed store can retry on the next boot.
func cleanupUnusableSkills(options skills.Options, runtime *skillruntime.Service, now time.Time, log io.Writer) ([]skills.Skill, []skills.Diagnostic) {
	timestamp := now.Format("20060102-150405")
	moved, err := skills.BackupUnusable(options, timestamp)
	for _, move := range moved {
		var reasons []string
		for _, issue := range move.Issues {
			reasons = append(reasons, issue.Code+": "+issue.Message)
		}
		fmt.Fprintf(log, "skill cleanup: %s: %s → %s\n", move.Name, strings.Join(reasons, "；"), move.BackupPath)
	}
	if err != nil {
		fmt.Fprintf(log, "skill cleanup failed: %v\n", err)
	}
	if runtime != nil {
		moved, err := runtime.BackupUnusable(timestamp)
		for _, move := range moved {
			var reasons []string
			for _, issue := range move.Issues {
				reasons = append(reasons, issue.Code+": "+issue.Message)
			}
			fmt.Fprintf(log, "skill cleanup: %s (%s@%s): %s → %s\n", move.Name, move.ID, move.Version, strings.Join(reasons, "；"), move.BackupPath)
		}
		if err != nil {
			fmt.Fprintf(log, "runtime skill cleanup failed: %v\n", err)
		}
	}
	return skills.Load(options)
}
