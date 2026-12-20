//go:build !linux

package tools

// The non-Linux twin of sandbox_linux.go. Same shape as procgroup_other.go: the
// package has to build and behave sensibly where the mechanism does not exist.
//
// macOS has a mechanism — Seatbelt, through sandbox-exec, which is what both
// Codex and Anthropic's sandbox-runtime use there — and this is where it would
// go. It is deliberately not started here: a half-written deny-default SBPL
// profile is worse than none, because it invites the same mistake the approval
// gate already warns about, which is trusting something that reads like a
// boundary without being one. Until then macOS is a degrade-mode platform and
// says so out loud.

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
)

var (
	sandboxPolicies sandboxPolicyCache
	sandboxReport   sync.Once
)

// InitSandbox resolves the mode and reports that no sandbox is available here.
//
// It still honours enforce. That is the whole reason this is not simply a
// function returning nil: a deployment that asked for enforce and got silently
// unconfined execution because it happened to be running on a platform without
// an implementation is exactly the failure the mode exists to prevent.
func InitSandbox() SandboxPolicy {
	policy := sandboxPolicies.resolve(SandboxPolicyFromEnv, func(p SandboxPolicy) SandboxPolicy {
		p.Unavailable = "no OS sandbox is implemented for " + runtime.GOOS
		return p
	})
	policy.PrivateDirs = runtimeSkillPrivateDirs()
	sandboxReport.Do(func() {
		p := policy
		switch {
		case p.Refuses():
			fmt.Fprintf(os.Stderr, "pogo: %v\n", p.RefusalError())
		case p.Mode == SandboxOff:
			// Nothing to say: off on a platform with nothing to turn off.
		default:
			fmt.Fprintf(os.Stderr, "pogo: %s — bash and declared tools run unconfined "+
				"(the container, where there is one, is the only boundary).\n", p.Unavailable)
		}
	})
	return policy
}

// wrapCommand leaves the command alone, unless enforce was asked for.
func wrapCommand(cmd *exec.Cmd) error {
	return wrapCommandWithProtection(cmd, inheritedCommandProtection(cmd))
}

func wrapCommandWithProtection(cmd *exec.Cmd, manifest string) error {
	protection, err := documentCommandProtection(cmd, manifest)
	if err != nil {
		return fmt.Errorf("managed document protection: %w", err)
	}
	if len(protection.files) > 0 || len(protection.privateRoots) > 0 {
		return fmt.Errorf("managed documents require an active OS sandbox; use docs_office transform instead of an unconfined command")
	}
	p := InitSandbox()
	if p.Refuses() {
		return p.RefusalError()
	}
	return nil
}

// wrapCommandLimited is wrapCommandWithProtection: there is no sandbox here
// to start a supervisor in.
func wrapCommandLimited(cmd *exec.Cmd, manifest string, _ CommandLimits) error {
	return wrapCommandWithProtection(cmd, manifest)
}

// ModelCommandLimits: none where commands are not confined.
func ModelCommandLimits() CommandLimits { return CommandLimits{} }

// annotateSandboxFailure has nothing to add where nothing was confined.
func annotateSandboxFailure(string) string { return "" }
