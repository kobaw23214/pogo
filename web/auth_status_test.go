package web

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
)

// What the page reads before it asks for anything else (ui-details 43):
// GET /api/auth/status is the one question anyone may ask, and the page takes
// its answer at its word — told that nobody is signed in, it stops at its
// sign-in without trying anything behind the gate. So the answer has to agree
// with the gate, in every arrangement a server can be built in.

// signedInAndAccepted asks the status endpoint and one gated endpoint as the
// same caller: whether the status names someone, and whether the gate let the
// caller through.
func signedInAndAccepted(t *testing.T, client *http.Client, base, token string) (signedIn, accepted bool) {
	t.Helper()
	ask := func(path string) *http.Response {
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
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
		return res
	}
	res := ask("/api/auth/status")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status endpoint = %d, want 200 for any caller", res.StatusCode)
	}
	var st struct {
		User  string `json:"user"`
		Admin bool   `json:"admin"`
	}
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	gated := ask("/api/models")
	gated.Body.Close()
	if gated.StatusCode != http.StatusOK && gated.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/api/models = %d, want 200 or 401", gated.StatusCode)
	}
	// The page's own reading of the answer (web/ui/src/agent/signIn.ts).
	return st.User != "" || st.Admin, gated.StatusCode == http.StatusOK
}

func TestAuthStatusAgreesWithTheGateOnASharedToken(t *testing.T) {
	front, _ := panelHarness(t, nil)
	for _, c := range []struct {
		name, token string
		want        bool
	}{
		{"a visitor", "", false},
		{"a key the server does not take", "not-the-token", false},
		{"the operator's key", "test-token", true},
	} {
		signedIn, accepted := signedInAndAccepted(t, http.DefaultClient, front.URL, c.token)
		if signedIn != c.want || accepted != c.want {
			t.Errorf("%s: status says signed in = %v, the gate accepted = %v, want both %v", c.name, signedIn, accepted, c.want)
		}
	}
}

func TestAuthStatusAgreesWithTheGateWhereAccountsExist(t *testing.T) {
	srv, tok := authHarness(t)
	jar, _ := cookiejar.New(nil)
	alice := &http.Client{Jar: jar}

	if signedIn, accepted := signedInAndAccepted(t, alice, srv.URL, ""); signedIn || accepted {
		t.Fatalf("before signing in: status says signed in = %v, the gate accepted = %v, want neither", signedIn, accepted)
	}
	res, err := alice.Post(srv.URL+"/api/login", "application/json", strings.NewReader(`{"username":"alice","password":"pw-test-1"}`))
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("alice login: %v %v", err, res)
	}
	res.Body.Close()
	if signedIn, accepted := signedInAndAccepted(t, alice, srv.URL, ""); !signedIn || !accepted {
		t.Fatalf("after signing in: status says signed in = %v, the gate accepted = %v, want both", signedIn, accepted)
	}
	if signedIn, accepted := signedInAndAccepted(t, http.DefaultClient, srv.URL, tok); !signedIn || !accepted {
		t.Fatalf("the deployment's token: status says signed in = %v, the gate accepted = %v, want both", signedIn, accepted)
	}
	res, err = alice.Post(srv.URL+"/api/logout", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if signedIn, accepted := signedInAndAccepted(t, alice, srv.URL, ""); signedIn || accepted {
		t.Fatalf("after signing out: status says signed in = %v, the gate accepted = %v, want neither", signedIn, accepted)
	}
}

// A server built without a token and without accounts gates nothing. Its
// status has to say so — the caller is the operator — or the page would stop
// at a sign-in that has nothing to accept.
func TestAuthStatusOnAServerWithoutATokenNamesTheOperator(t *testing.T) {
	front, _ := panelHarness(t, nil, func(o *ServerOptions) { o.Token = "" })
	signedIn, accepted := signedInAndAccepted(t, http.DefaultClient, front.URL, "")
	if !accepted {
		t.Fatal("a server without a token refused a request: this test's premise no longer holds")
	}
	if !signedIn {
		t.Fatal("the gate lets the caller through but the status names nobody: the page would stop at its sign-in")
	}
}
