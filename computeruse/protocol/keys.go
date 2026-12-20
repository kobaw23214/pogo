package protocol

import "slices"

// The synthetic keyboard is bound to a fresh desktop observation. Its name
// alone is not authority: both peers must also have negotiated full_desktop.
const KeyboardRef = "keyboard"

func keySets(kind string) (window, desktop []string) {
	switch kind {
	case "press":
		return []string{"home", "end", "left", "right", "backspace", "delete"},
			[]string{"enter", "escape", "tab", "up", "down", "space", "win"}
	case "hotkey":
		return []string{"ctrl+a", "ctrl+left", "ctrl+right", "shift+left", "shift+right", "shift+home", "shift+end"},
			[]string{"ctrl+l", "ctrl+t", "ctrl+f", "alt+left", "alt+tab"}
	}
	return nil, nil
}

// Extended desktop navigation is available on managed v11 connections only.
func extendedKeys(kind string) []string {
	switch kind {
	case "press":
		return []string{"pageup", "pagedown", "f1", "f3", "f5", "f6", "f11"}
	case "hotkey":
		return []string{"shift+tab", "ctrl+tab", "ctrl+shift+tab", "ctrl+home", "ctrl+end",
			"alt+right", "ctrl+r", "ctrl+pageup", "ctrl+pagedown",
			"shift+up", "shift+down", "ctrl+up", "ctrl+down"}
	}
	return nil
}

// systemKeys is the additional v15 full desktop vocabulary. No free-form
// key sequences or virtual key codes cross the protocol.
func systemKeys(kind string) []string {
	switch kind {
	case "press":
		return []string{"f2", "f4", "f7", "f8", "f9", "f10", "f12"}
	case "hotkey":
		return []string{"ctrl+shift+escape", "win+e", "win+d", "win+up", "win+down", "win+left", "win+right", "win+tab", "win+s", "win+i", "alt+up", "alt+shift+tab", "alt+space", "ctrl+escape", "shift+f10", "ctrl+shift+left", "ctrl+shift+right", "ctrl+0", "ctrl+plus", "ctrl+minus"}
	}
	return nil
}

// IsSystemKey is also used at the gateway, independently of the model schema.
func IsSystemKey(kind, key string) bool {
	return slices.Contains(systemKeys(kind), key)
}

// IsLaunchKey classifies direct system launch chords, not navigation,
// search, or toggles. It never authorizes a key or selects an application.
func IsLaunchKey(key string) bool {
	switch key {
	case "ctrl+shift+escape", "win+e", "win+i":
		return true
	}
	return false
}

func KeysForGrant(kind string, fullDesktop, extended, system bool) []string {
	keys := KeysForSession(kind, fullDesktop, extended)
	if fullDesktop && extended && system {
		keys = append(keys, systemKeys(kind)...)
	}
	return keys
}

// AllowedKeys returns the original window or v10 desktop key set.
func AllowedKeys(kind string, fullDesktop bool) []string {
	window, desktop := keySets(kind)
	if fullDesktop {
		return append(window, desktop...)
	}
	return window
}

// KeysForSession returns a fresh list for the negotiated scope. An extended
// keyboard never enables additional keys in a window-only grant.
func KeysForSession(kind string, fullDesktop, extended bool) []string {
	keys := AllowedKeys(kind, fullDesktop)
	if fullDesktop && extended {
		return append(keys, extendedKeys(kind)...)
	}
	return keys
}

// IsExtendedDesktopKey identifies commands requiring a v11 desktop grant.
func IsExtendedDesktopKey(kind, key string) bool {
	return slices.Contains(extendedKeys(kind), key) || IsSystemKey(kind, key)
}

// IsDesktopOnlyKey is false for unknown keys. Validate the operation before
// using this narrower property to check a grant.
func IsDesktopOnlyKey(kind, key string) bool {
	_, desktop := keySets(kind)
	return slices.Contains(desktop, key) || IsExtendedDesktopKey(kind, key)
}
