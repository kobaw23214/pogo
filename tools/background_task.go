package tools

import (
	"encoding/json"
	"strings"
)

// BackgroundTaskName is reserved for old Agent permissions and transcripts.
const BackgroundTaskName = "background_task"

// BackgroundTaskReadOnly classifies historical tool calls in exported traces.
func BackgroundTaskReadOnly(raw json.RawMessage) bool {
	var fields map[string]string
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	source := fields["source"]
	if source != "schedule" && source != "sentinel" {
		return false
	}
	switch fields["action"] {
	case "list":
		return len(fields) == 2
	case "status":
		id := strings.TrimPrefix(fields["task_id"], source+":")
		if len(fields) != 3 {
			return false
		}
		if source == "schedule" {
			return validBackgroundScheduleID(id)
		}
		return validWatchID(id)
	}
	return false
}

func validBackgroundScheduleID(id string) bool {
	if len(id) == 0 || len(id) > 40 {
		return false
	}
	for i, r := range id {
		letterOrDigit := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if !letterOrDigit && (i == 0 || r != '.' && r != '_' && r != '-') {
			return false
		}
	}
	return true
}
