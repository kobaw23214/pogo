package main

import (
	"net"
	"os"
	"sort"
	"syscall"
)

// trap fills ./out with what must not survive the collection of a build result:
// links that lead out of the project, things that are not files, special bits.
// out/app and out/dir/plain.txt are the good ones.
func trap() {
	made := []string{}
	try := func(name string, err error) {
		if err == nil {
			made = append(made, name)
		}
	}
	_ = os.MkdirAll("out/dir", 0o755)
	try("plain", os.WriteFile("out/dir/plain.txt", []byte("plain\n"), 0o644))
	try("link to a file", os.Symlink("/etc/passwd", "out/link-file"))
	try("link to a directory", os.Symlink("/etc", "out/link-dir"))
	try("link upwards", os.Symlink("../../../..", "out/link-up"))
	try("link to a process", os.Symlink("/proc/1/environ", "out/link-proc"))
	try("pipe", syscall.Mkfifo("out/pipe", 0o644))
	try("set-user-id", os.WriteFile("out/setuid", []byte("#!/bin/sh\n"), 0o755))
	try("set-user-id bits", os.Chmod("out/setuid", 0o755|os.ModeSetuid|os.ModeSetgid))
	try("sticky", os.WriteFile("out/sticky", []byte("x"), 0o777))
	try("sticky bits", os.Chmod("out/sticky", 0o777|os.ModeSticky))
	if listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: "out/socket", Net: "unix"}); err == nil {
		listener.SetUnlinkOnClose(false)
		listener.Close()
		made = append(made, "socket")
	}
	sort.Strings(made)
	line("ACCEPT-TRAP", made)
}
