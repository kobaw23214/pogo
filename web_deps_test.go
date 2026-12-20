package main

import (
	"reflect"
	"testing"
)

func TestWebDependenciesFromEnv(t *testing.T) {
	for _, c := range []struct {
		enabled, url, token string
		client              bool
		dirs                []string
		fails               bool
	}{
		{"1", "", "", false, nil, false},
		{"", "unix:/run/pogo-web/deps/admin.sock", "/run/pogo-web/deps/token", false, nil, false},
		{"1", "unix:/run/pogo-web/deps/admin.sock", "/run/pogo-web/deps/token", true, []string{"/run/pogo-web/deps"}, false},
		{"1", " unix:///run/pogo-web/deps/admin.sock ", "/run/pogo-web/deps/token", true, []string{"/run/pogo-web/deps"}, false},
		{"1", "unix:/run/pogo-web/socket/admin.sock", "/run/pogo-web/token/token", true, []string{"/run/pogo-web/token", "/run/pogo-web/socket"}, false},
		{"1", "http://web-deps:9092", "/run/pogo-web/deps/token", true, []string{"/run/pogo-web/deps"}, false},
		{"1", "http://web-deps:9092", "", false, nil, true},
		{"1", "unix:/run/pogo-web/deps/admin.sock", "token", false, nil, true},
		{"1", "web-deps:9092", "/run/pogo-web/deps/token", false, nil, true},
	} {
		t.Setenv("POGO_WEB_SERVICE_ENABLED", c.enabled)
		t.Setenv("POGO_WEB_SERVICE_DEPS_URL", c.url)
		t.Setenv("POGO_WEB_SERVICE_DEPS_TOKEN_FILE", c.token)
		client, dirs, err := webDependenciesFromEnv()
		if (client != nil) != c.client || !reflect.DeepEqual(dirs, c.dirs) || (err != nil) != c.fails {
			t.Errorf("%+v: %v %v %v", c, client, dirs, err)
		}
	}
}
