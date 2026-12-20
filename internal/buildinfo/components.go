package buildinfo

import (
	"regexp"
	"strings"
)

// Component identifies a deployed platform image. Do not expose arbitrary
// Docker labels, registry paths, or the environment through the status API.
type Component struct {
	Role    string `json:"role"`
	Version string `json:"version"`
	ImageID string `json:"image_id,omitempty"`
}

var componentEntry = regexp.MustCompile(`^([a-z-]+)=([a-zA-Z0-9][a-zA-Z0-9_.+-]{0,63})@([0-9a-f]{12})$`)

// Components reads the deployment snapshot made by deploy.sh. The application
// has its own authoritative linker version, even in a partial upgrade or when
// started outside Compose. Never assign its version to a different image.
func (info Info) Components(snapshot string) []Component {
	entries := make(map[string]Component)
	if len(snapshot) <= 1024 {
		for _, entry := range strings.Split(snapshot, ",") {
			if m := componentEntry.FindStringSubmatch(entry); m != nil {
				entries[m[1]] = Component{Role: m[1], Version: m[2], ImageID: m[3]}
			}
		}
	}
	app := Component{Role: "app", Version: info.Version}
	if entries["app"].Version == info.Version {
		app.ImageID = entries["app"].ImageID
	}
	result := []Component{app}
	for _, role := range []string{"worker", "office", "web-gateway", "web-runner", "web-deps", "web-egress", "plugin-runtime"} {
		if c, ok := entries[role]; ok {
			result = append(result, c)
		}
	}
	return result
}
