package buildinfo

import (
	"strings"
	"testing"
)

func TestCurrentDefaults(t *testing.T) {
	want := Info{Version: "v1.0.0-dev"}
	if got := Current(); got != want {
		t.Fatalf("Current() = %+v, want %+v", got, want)
	}
}

func TestCurrentMetadata(t *testing.T) {
	for _, tt := range []struct {
		name    string
		version string
		commit  string
		builtAt string
		want    Info
	}{
		{name: "empty version", want: Info{Version: DevVersion}},
		{name: "blank version", version: " \t\n", want: Info{Version: DevVersion}},
		{name: "trim version and time", version: " v1.0.0-rc.64\n", builtAt: "\t2026-11-16T08:00:00Z \n", want: Info{Version: "v1.0.0-rc.64", BuiltAt: "2026-11-16T08:00:00Z"}},
		{name: "unparsed time", builtAt: " unknown ", want: Info{Version: DevVersion, BuiltAt: "unknown"}},
		{name: "short commit", commit: "abc1234", want: Info{Version: DevVersion, Commit: "abc1234"}},
		{name: "twelve digit commit", commit: "abc1234def56", want: Info{Version: DevVersion, Commit: "abc1234def56"}},
		{name: "full commit", commit: "abc1234def567890abc1234def567890abc1234d", want: Info{Version: DevVersion, Commit: "abc1234def56"}},
		{name: "uppercase commit", commit: "ABC1234DEF567", want: Info{Version: DevVersion, Commit: "ABC1234DEF56"}},
		{name: "too short", commit: "abc123", want: Info{Version: DevVersion}},
		{name: "too long", commit: strings.Repeat("a", 41), want: Info{Version: DevVersion}},
		{name: "non hex commit", commit: "not-a-commit", want: Info{Version: DevVersion}},
		{name: "non hex after prefix", commit: "abc1234def56g", want: Info{Version: DevVersion}},
		{name: "commit whitespace", commit: " abc1234 ", want: Info{Version: DevVersion}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			version, commit, builtAt := Version, Commit, BuiltAt
			t.Cleanup(func() { Version, Commit, BuiltAt = version, commit, builtAt })
			Version, Commit, BuiltAt = tt.version, tt.commit, tt.builtAt
			if got := Current(); got != tt.want {
				t.Errorf("Current() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
