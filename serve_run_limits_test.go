package main

import (
	"testing"
	"time"

	"github.com/yosukeno/pogo/web"
)

// On the command line a zero idle timeout means "off", which is what a person
// typing 0 means. The Manager reads zero as "not set, use the default", so the
// flag's zero has to reach it as something else.
func TestRunIdleFlagZeroTurnsTheRuleOff(t *testing.T) {
	if got := runIdleSetting(0); got >= 0 {
		t.Fatalf("-run-idle-timeout 0 reaches the manager as %s, which it would read as the default", got)
	}
	if got := runIdleSetting(web.DefaultRunIdleTimeout); got != web.DefaultRunIdleTimeout {
		t.Fatalf("the default reaches the manager as %s", got)
	}
	// A value that will stop working runs is passed on — with a warning — not
	// silently replaced: the operator asked for it.
	if got := runIdleSetting(30 * time.Second); got != 30*time.Second {
		t.Fatalf("a short idle timeout reaches the manager as %s", got)
	}
	if web.DefaultRunIdleTimeout <= web.LongestQuietStretch() || web.LongestQuietStretch() != 10*time.Minute {
		t.Fatalf("default idle timeout %s against a longest quiet stretch of %s", web.DefaultRunIdleTimeout, web.LongestQuietStretch())
	}
}
