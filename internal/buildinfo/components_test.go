package buildinfo

import (
	"reflect"
	"strings"
	"testing"
)

func TestComponentVersions(t *testing.T) {
	info := Info{Version: "v26.12.14-rc.2"}
	app := Component{Role: "app", Version: info.Version}
	for _, raw := range []string{"", "app=stale@123456789abc", "office=secret@not-an-id", "unknown=foo@abcdef123456", "web-deps=https://private@abcdef123456", strings.Repeat("x", 1025)} {
		if got := info.Components(raw); !reflect.DeepEqual(got, []Component{app}) {
			t.Errorf("unexpected component in %v", got)
		}
	}
	raw := "web-egress=v26.12.12+r107@542aa805c0c6,app=v26.12.14-rc.2@abcd01234567,worker=v26.12.4+621adb02@621adb02b983"
	app.ImageID = "abcd01234567"
	want := []Component{app, {"worker", "v26.12.4+621adb02", "621adb02b983"}, {"web-egress", "v26.12.12+r107", "542aa805c0c6"}}
	if got := info.Components(raw); !reflect.DeepEqual(got, want) {
		t.Errorf("components = %v, want %v", got, want)
	}
	plugin := Component{"plugin-runtime", "0.1.0", "58acaa012456"}
	if got := info.Components(raw + ",plugin-runtime=0.1.0@58acaa012456"); !reflect.DeepEqual(got, append(want, plugin)) {
		t.Errorf("plugin runtime version missing: %v", got)
	}
}
