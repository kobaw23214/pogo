package web

import (
	"encoding/json"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// A password in an address is a credential whatever the scheme and wherever
// the address sits, and so is a credential's header written out as a
// setting's value: a rule that would keep one is neither offered nor saved,
// "always deny" no more than "always allow". The look-alikes are not.
func TestRulesKeepNoPasswordInAnAddress(t *testing.T) {
	for _, c := range []struct {
		command string
		secret  bool
	}{
		{"psql postgresql://app:s3cretPass@db.internal:5432/app", true},
		{"redis-cli -u redis://:s3cretPass@cache:6379", true},
		{"mongosh 'mongodb+srv://app:s3cretPass@cluster0.example.net/db'", true},
		{"git clone ssh://app:s3cretPass@git.example.com/r.git", true},
		{"DATABASE_URL=postgres://app:s3cretPass@db/app ./migrate up", true},
		{"curl app:s3cretPass@example.com/x", true},
		{"curl app:s3cretPass@example.com", true},
		{"./sync --target=app:s3cretPass@host.example.com/", true},
		{"git -c http.extraHeader='Authorization: Bearer abc123' push origin main", true},

		{"git -c http.extraHeader='Authorization: Bearer $TOKEN' push origin main", false},
		{"psql postgresql://app:$PGPASSWORD@db/app", false},
		{"psql postgresql://app@db.internal:5432/app", false},
		{"redis-cli -u redis://cache:6379", false},
		{"docker pull nginx:1.25@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", false},
		{"git clone git@github.com:org/repo.git", false},
		{"ssh -p 2222 deploy@host.example.com", false},
		{"sshpass -p 'test value' ssh host", true},
		{"env /usr/bin/sshpass -v -pfixture ssh host", true},
		{"SSHPASS=fixture sshpass -e ssh host", true},
		{"sshpass -f password-file ssh -p 2222 host", false},
		{"sshpass -P 'Password:' -d 3 ssh -p 2222 host", false},
		{"git -c http.extraHeader='X-Request-Id: 42' fetch", false},
		{"rm -rf build", false},
	} {
		if got := commandCarriesSecret(c.command); got != c.secret {
			t.Errorf("commandCarriesSecret(%q) = %v, want %v", c.command, got, c.secret)
		}
	}

	// A prefix's words are judged too: "every curl app:pw@host … command".
	for _, prefix := range [][]string{{"curl", "app:s3cretPass@example.com"}, {"sync", "postgres://app:s3cretPass@db"}} {
		if !specCarriesSecret(RuleSpec{Kind: RulePrefix, Prefix: prefix}) {
			t.Errorf("prefix %q keeps a password and was not seen", prefix)
		}
	}
	if specCarriesSecret(RuleSpec{Kind: RulePrefix, Prefix: []string{"git", "push"}}) {
		t.Error("git push is no credential")
	}

	// What a card offers to deny for such a command: nothing that holds it.
	for _, command := range []string{
		"psql postgresql://app:s3cretPass@db.internal:5432/app",
		"curl app:s3cretPass@example.com",
	} {
		args, _ := json.Marshal(map[string]string{"command": command})
		for _, o := range denyOptions(agent.GateRequest{ToolName: "bash", Args: args}, tools.ReadScope{}, false) {
			if specCarriesSecret(o.RuleSpec) || o.RuleSpec.Command == command {
				t.Errorf("%q: the card offers to deny %q", command, o.Label)
			}
		}
	}
}
