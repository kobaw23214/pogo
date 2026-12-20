package web

import (
	"slices"
	"strings"

	"github.com/yosukeno/pogo/skills"
)

// The look an Agent (or an Agent template) can be given: the mark on its tile
// and the tile's colour. The page draws them — web/ui/src/components/agentIcons.ts
// and web/ui/src/theme/agentColors.ts, whose tests read these two lists and
// hold the page's to them. The server only keeps what is stored to names the
// page can draw, so neither a hand-written file nor an older page can store
// markup or a colour no skin was made for.
//
// Until 2026-12-04 there were six icons and six colours. A version from before
// then still reads an Agent with a newer look (it stores plain strings) and
// its page draws the spark in indigo for it; the first time the Agent is saved
// there, the old version stores "spark" and "#5965e8" in their place.
var studioAgentIcons = []string{
	"spark", "search", "pen", "code", "compass", "chart",
	"file", "table", "mail", "message", "calendar", "translate",
	"database", "server", "terminal", "network", "globe", "bolt",
	"shield", "lock", "bug", "lab", "tool", "money",
	"image", "music", "video", "map", "cart", "heart",
}

// The colours, as stored: lower-case hex, in the order the editor shows them.
// What is painted is each colour's step for the skin in use, not this value.
var studioAgentColors = []string{
	"#5965e8", "#2fa37c", "#e8734a", "#4a90c2", "#d6474b",
	"#1f9aa5", "#d9a036", "#6b7a8f", "#c65d8f", "#9061d8",
}

const (
	studioDefaultIcon  = "spark"
	studioDefaultColor = "#5965e8"
)

func studioAgentIconOK(name string) bool { return slices.Contains(studioAgentIcons, name) }

// normalizeStudioLook keeps a look to what the page can draw: a colour that is
// not one of the ten becomes the first, and an icon that is neither one of the
// thirty nor an icon of the shared library becomes the spark.
func normalizeStudioLook(icon, color *string) {
	*color = strings.ToLower(*color)
	if !slices.Contains(studioAgentColors, *color) {
		*color = studioDefaultColor
	}
	if !studioAgentIconOK(*icon) && !skills.CustomIconIDOK(*icon) {
		*icon = studioDefaultIcon
	}
}
