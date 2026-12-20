//go:build linux

package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// WrapScopedCommand does not alter process-group/PTY attributes, cancellation,
// stdin/stdout or stderr. Call it before starting the command or PTY. Any
// namespace setup error fails the command; there is no weaker fallback.
func WrapScopedCommand(cmd *exec.Cmd, scope *CommandScope) error {
	if cmd == nil || cmd.Process != nil || len(cmd.ExtraFiles) != 0 {
		return scopeError(errors.New("command must be unstarted and must not inherit extra file descriptors"))
	}
	spec, err := normalizedCommandScope(scope, cmd.Dir)
	if err != nil {
		return scopeError(err)
	}
	var bwrap string
	for _, candidate := range []string{"/usr/bin/bwrap", "/bin/bwrap", "/usr/local/bin/bwrap"} {
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			bwrap, err = filepath.EvalSymlinks(candidate)
			if err == nil {
				break
			}
		}
	}
	if bwrap == "" {
		return ErrScopedCommandUnavailable
	}
	// /etc is intentionally not mounted wholesale: no shadow, no other
	// accounts, private TLS keys, user config, signing configuration or
	// service secrets. scopeSystemFiles is the list of what is: public, the
	// same on every installation of the distribution, and what ordinary
	// programs look up.
	paths := append([]string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/opt/venv"}, scopeSystemFiles...)
	paths = append(paths, ScopeSystemDirs()...)
	var binds []scopeBind
	for _, target := range paths {
		if _, err := os.Stat(target); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return scopeError(errors.New("runtime directory is unavailable"))
		}
		source, err := filepath.EvalSymlinks(target)
		if err != nil {
			return scopeError(errors.New("runtime mount cannot be resolved"))
		}
		binds = append(binds, scopeBind{source: source, target: target})
	}
	// Of /etc/passwd and /etc/group, a line for the user the command runs
	// as, so that whoami and id print a name. Without them the command
	// still runs, so a host where they cannot be written is not refused.
	if passwd, group, ok := scopeIdentityFiles(spec.homeDir()); ok {
		binds = append(binds, scopeBind{source: passwd, target: "/etc/passwd"}, scopeBind{source: group, target: "/etc/group"})
	}
	inner := append([]string(nil), cmd.Args...)
	if len(inner) == 0 {
		inner = []string{cmd.Path}
	}
	if inner[0] == "" {
		return scopeError(errors.New("command executable is required"))
	}
	// Behind the egress proxy: no network of its own (spec.network is
	// false), the proxy's socket and this program bound in, and the command
	// started by this program as the bridge (egress_bridge.go). A command
	// approved to escalate has Network set and goes direct.
	egress := scope.Egress != "" && !scope.Network
	if egress {
		bridge, err := os.Executable()
		if err == nil {
			bridge, err = filepath.EvalSymlinks(bridge)
		}
		if err != nil {
			return scopeError(errors.New("the egress bridge program cannot be found"))
		}
		if info, err := os.Stat(scope.Egress); err != nil || info.Mode()&os.ModeSocket == 0 {
			return scopeError(errors.New("the egress proxy is unavailable"))
		}
		binds = append(binds, scopeBind{source: scope.Egress, target: egressInsideSocket}, scopeBind{source: bridge, target: egressInsideBridge})
		inner = append([]string{egressInsideBridge}, inner...)
	}
	// Started before everything else, the bridge included, so that the
	// limits hold for all of it (command_limits.go).
	if exe := commandSupervisorExe(); scope.Limits.Active() && exe != "" {
		binds = append(binds, scopeBind{source: exe, target: commandSupervisorInside})
		inner = append(supervisorArgv(commandSupervisorInside, scope.Limits), inner...)
	}
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	spec.env = scopedEnvironment(env, spec.homeDir())
	spec.egress = egress
	cmd.Path = bwrap
	cmd.Args = append([]string{bwrap}, scopedBwrapArgs(spec, binds, inner)...)
	cmd.Env = append([]string(nil), spec.env...)
	cmd.Dir = spec.workdir
	return nil
}

var scopeIdentity struct {
	once sync.Once
	dir  string
}

// scopeIdentityFiles returns a passwd and a group file to show inside a
// boundary whose home is home (scopePasswdGroup), written once per home into
// a directory of this process's own under the host's temporary directory.
// That directory is beside, never inside, what a boundary mounts as /tmp.
func scopeIdentityFiles(home string) (passwd, group string, ok bool) {
	scopeIdentity.once.Do(func() {
		if dir, err := os.MkdirTemp("", "pogo-scope-etc-"); err == nil {
			scopeIdentity.dir = dir
		}
	})
	if scopeIdentity.dir == "" || strings.ContainsAny(home, ":\n\r") {
		return "", "", false
	}
	sum := sha256.Sum256([]byte(home))
	dir := filepath.Join(scopeIdentity.dir, hex.EncodeToString(sum[:8]))
	passwd, group = filepath.Join(dir, "passwd"), filepath.Join(dir, "group")
	if _, err := os.Stat(group); err == nil {
		return passwd, group, true
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", false
	}
	passwdText, groupText := scopePasswdGroup(os.Getuid(), os.Getgid(), home)
	// group last: it is the one whose presence says both are complete.
	for _, f := range []struct{ path, text string }{{passwd, passwdText}, {group, groupText}} {
		tmp, err := os.CreateTemp(dir, ".new-")
		if err != nil {
			return "", "", false
		}
		_, werr := tmp.WriteString(f.text)
		cerr := tmp.Close()
		if werr != nil || cerr != nil || os.Chmod(tmp.Name(), 0o444) != nil || os.Rename(tmp.Name(), f.path) != nil {
			_ = os.Remove(tmp.Name())
			return "", "", false
		}
	}
	return passwd, group, true
}
