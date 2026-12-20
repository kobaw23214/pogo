package web

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/internal/buildinfo"
)

func authStatusForVersion(t *testing.T, client *http.Client, base, token string) map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+"/api/auth/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("auth status = %d, want 200", res.StatusCode)
	}
	var status map[string]any
	if err := json.NewDecoder(res.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func checkAuthStatusVersion(t *testing.T, status map[string]any, visible bool) {
	t.Helper()
	info := buildinfo.Current()
	components, present := status["components"].([]any)
	if present != visible {
		t.Errorf("components present = %v, want %v", present, visible)
	} else if visible {
		if len(components) == 0 {
			t.Fatal("missing application component")
		}
		app, ok := components[0].(map[string]any)
		if !ok || app["role"] != "app" || app["version"] != info.Version {
			t.Errorf("inconsistent application version: %v", app)
		}
	}
	for key, want := range map[string]string{
		"version":  info.Version,
		"commit":   info.Commit,
		"built_at": info.BuiltAt,
	} {
		got, present := status[key]
		if present != visible {
			t.Errorf("%q present = %v, want %v", key, present, visible)
		} else if visible && got != want {
			t.Errorf("%q = %v, want %q", key, got, want)
		}
	}
}

func TestAuthStatusVersionToken(t *testing.T) {
	front, _ := panelHarness(t, nil)
	for _, tt := range []struct {
		name, token string
		visible     bool
	}{
		{"without credentials", "", false},
		{"wrong token", "not-the-token", false},
		{"accepted token", "test-token", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status := authStatusForVersion(t, front.Client(), front.URL, tt.token)
			checkAuthStatusVersion(t, status, tt.visible)
			if status["mode"] != "token" || status["password"] != false || status["user"] != "" || status["admin"] != tt.visible {
				t.Errorf("original auth fields changed: %v", status)
			}
		})
	}
}

func TestAuthStatusVersionAccounts(t *testing.T) {
	for _, tt := range []struct{ name, token string }{
		{"with deployment token", "test-token"},
		{"without deployment token", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			front, _, _ := authHarnessWithToken(t, tt.token)
			client := front.Client()
			jar, err := cookiejar.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			client.Jar = jar

			t.Run("without session", func(t *testing.T) {
				status := authStatusForVersion(t, client, front.URL, "")
				checkAuthStatusVersion(t, status, false)
				if status["mode"] != "password" || status["password"] != true || status["user"] != "" || status["admin"] != false {
					t.Errorf("original auth fields changed: %v", status)
				}
			})

			res, err := client.Post(front.URL+"/api/login", "application/json", strings.NewReader(`{"username":"alice","password":"pw-test-1"}`))
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("login = %d, want 200", res.StatusCode)
			}
			t.Run("with session", func(t *testing.T) {
				status := authStatusForVersion(t, client, front.URL, "")
				checkAuthStatusVersion(t, status, true)
				if status["mode"] != "password" || status["password"] != true || status["user"] != "alice" || status["admin"] != false {
					t.Errorf("original auth fields changed: %v", status)
				}
			})

			res, err = client.Post(front.URL+"/api/logout", "application/json", nil)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("logout = %d, want 200", res.StatusCode)
			}
			t.Run("after logout", func(t *testing.T) {
				checkAuthStatusVersion(t, authStatusForVersion(t, client, front.URL, ""), false)
			})
		})
	}
}

func TestAuthStatusVersionOpenServer(t *testing.T) {
	front, _ := panelHarness(t, nil, func(o *ServerOptions) { o.Token = "" })
	status := authStatusForVersion(t, front.Client(), front.URL, "")
	checkAuthStatusVersion(t, status, true)
	if status["mode"] != "token" || status["password"] != false || status["user"] != "" || status["admin"] != true {
		t.Errorf("original auth fields changed: %v", status)
	}
}
