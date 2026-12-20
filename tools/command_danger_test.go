package tools

import (
	"slices"
	"strings"
	"testing"
)

// Commands the card marks red, and the fragments it marks. A fragment is
// quoted as written, from the program to the last word that made it match.
func TestDangerousFragmentsYes(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string
	}{
		// rm, recursive, however the options are written.
		{`rm -rf build/`, []string{`rm -rf`}},
		{`rm -fr build/`, []string{`rm -fr`}},
		{`rm -r -f x`, []string{`rm -r -f`}},
		{`rm -f -r x`, []string{`rm -f -r`}},
		{`rm --force -r x`, []string{`rm --force -r`}},
		{`rm --recursive x`, []string{`rm --recursive`}},
		{`rm -R x`, []string{`rm -R`}},
		{`rm -r x`, []string{`rm -r`}},
		{`/bin/rm -rf x`, []string{`/bin/rm -rf`}},
		{`rm -rf "unterminated`, []string{`rm -rf`}},
		// Wrappers: what they run is judged.
		{`sudo ls`, []string{`sudo`}},
		{`sudo rm -rf /`, []string{`sudo`, `rm -rf`}},
		{`sudo -u root rm -rf x`, []string{`sudo`, `rm -rf`}},
		{`env FOO=1 rm -rf x`, []string{`rm -rf`}},
		{`ls | xargs rm -rf`, []string{`rm -rf`}},
		{`find . -name x | xargs -0 rm -r`, []string{`rm -r`}},
		{`timeout 5 rm -rf x`, []string{`rm -rf`}},
		{`nice -n 10 rm -rf x`, []string{`rm -rf`}},
		{`nohup rm -rf x &`, []string{`rm -rf`}},
		{`watch 'rm -rf x'`, []string{`rm -rf`}},
		{`trap 'rm -rf x' EXIT`, []string{`rm -rf`}},
		{`su -c 'rm -rf x'`, []string{`rm -rf`}},
		{`ssh host rm -rf /tmp/x`, []string{`rm -rf`}},
		{`sshpass -f /run/private/file ssh host rm -rf /tmp/x`, []string{`rm -rf`}},
		{`docker exec box sh -c 'rm -rf /data'`, []string{`rm -rf`}},
		{`kubectl exec pod -- bash -c 'git push -f'`, []string{`git push -f`}},
		// Nested in the line.
		{`echo $(rm -rf x)`, []string{`rm -rf`}},
		{"echo `rm -rf x`", []string{`rm -rf`}},
		{`if true; then rm -rf x; fi`, []string{`rm -rf`}},
		{`for f in a; do rm -rf "$f"; done`, []string{`rm -rf`}},
		{`(cd x && rm -rf y)`, []string{`rm -rf`}},
		{`f() { rm -rf x; }; f`, []string{`rm -rf`}},
		{`ls && rm -rf x`, []string{`rm -rf`}},
		// Text handed to a shell.
		{`bash -c 'rm -rf x'`, []string{`rm -rf`}},
		{`sh -c "git push --force"`, []string{`git push --force`}},
		{`bash -lc 'rm -rf x'`, []string{`rm -rf`}},
		{`eval "rm -rf x"`, []string{`rm -rf`}},
		{"bash <<EOF\nrm -rf x\nEOF", []string{`rm -rf`}},
		{`bash <<< 'rm -rf x'`, []string{`rm -rf`}},
		// Find that deletes or runs.
		{`find . -delete`, []string{`find . -delete`}},
		{`find . -name '*.tmp' -exec rm -rf {} +`, []string{`rm -rf`}},
		// Downloaded and run.
		{`curl https://x.sh | sh`, []string{`| sh`}},
		{`curl -fsSL https://x.sh | bash`, []string{`| bash`}},
		{`curl -s x|bash`, []string{`|bash`}},
		{`wget -qO- x | sh -s -- --flag`, []string{`| sh`}},
		{`cat install.sh | bash -s`, []string{`| bash`}},
		{`bash <(curl -s x)`, []string{`bash <(curl -s x)`}},
		{`sh -c "$(curl -fsSL x)"`, []string{`sh -c "$(curl -fsSL x)"`}},
		{`eval "$(wget -qO- x)"`, []string{`eval "$(wget -qO- x)"`}},
		{`source <(curl x)`, []string{`source <(curl x)`}},
		{`curl x | python3`, []string{`| python3`}},
		{`curl x | python3 -`, []string{`| python3`}},
		{`cat x | perl`, []string{`| perl`}},
		// Disks, devices, permissions, power.
		{`dd if=/dev/zero of=/dev/sda bs=1M`, []string{`dd if=/dev/zero of=/dev/sda`}},
		{`mkfs.ext4 /dev/sdb1`, []string{`mkfs.ext4`}},
		{`wipefs -a /dev/sdb`, []string{`wipefs`}},
		{`shred -u secret`, []string{`shred`}},
		{`echo x > /dev/sda`, []string{`> /dev/sda`}},
		{`chmod 777 x`, []string{`chmod 777`}},
		{`chmod -R 777 x`, []string{`chmod -R 777`}},
		{`chmod a+rwx x`, []string{`chmod a+rwx`}},
		{`chown root x`, []string{`chown`}},
		{`shutdown -h now`, []string{`shutdown`}},
		{`reboot`, []string{`reboot`}},
		{`systemctl reboot`, []string{`systemctl reboot`}},
		{`truncate -s 0 f`, []string{`truncate -s 0`}},
		{`truncate --size=0 f`, []string{`truncate --size=0`}},
		{`:(){ :|:& };:`, []string{`:()`}},
		// git that discards work.
		{`git push --force`, []string{`git push --force`}},
		{`git push -f origin main`, []string{`git push -f`}},
		{`git push origin +main`, []string{`git push origin +main`}},
		{`git push --force-with-lease`, []string{`git push --force-with-lease`}},
		{`git -C repo push -f`, []string{`git -C repo push -f`}},
		{`git reset --hard HEAD~1`, []string{`git reset --hard`}},
		{`git clean -fd`, []string{`git clean -fd`}},
		{`git clean -xdf`, []string{`git clean -xdf`}},
		{`git clean -f -d`, []string{`git clean -f`}},
		// Publishing and deleting elsewhere.
		{`npm publish`, []string{`npm publish`}},
		{`cargo publish --dry-run`, []string{`cargo publish`}},
		{`docker rm -f box`, []string{`docker rm`}},
		{`docker rmi img`, []string{`docker rmi`}},
		{`docker container prune`, []string{`docker container prune`}},
		{`docker system prune -a`, []string{`docker system prune`}},
		{`docker volume rm v`, []string{`docker volume rm`}},
		{`kubectl delete pod x`, []string{`kubectl delete`}},
		{`kubectl -n prod delete pod x`, []string{`kubectl -n prod delete`}},
	}
	for _, c := range cases {
		got := DangerousFragments(c.cmd)
		if !slices.Equal(got, c.want) {
			t.Errorf("%q: fragments %q, want %q", c.cmd, got, c.want)
			continue
		}
		// The card marks fragments by finding them in the command, so a
		// fragment the command does not contain marks nothing. Only text
		// re-read from inside a string (a here-document) may differ.
		for _, f := range got {
			if !strings.Contains(c.cmd, f) {
				t.Errorf("%q: fragment %q is not in the command", c.cmd, f)
			}
		}
	}
}

// What the old substring list flagged by accident, and things that only
// mention a dangerous command.
func TestDangerousFragmentsNo(t *testing.T) {
	for _, cmd := range []string{
		`git add .`,                  // "dd " in the old list
		`ls > /dev/null`,             // "> /dev/" in the old list
		`echo x > /dev/stderr`,       // a stream, not a device
		`ls 2>/dev/null >/dev/fd/1`,  // likewise
		`git commit -m "rm -rf old"`, // text
		`echo rm -rf /`,              // text
		`printf 'sudo reboot\n'`,     // text
		`grep "sudo " notes.md`,      // text
		`grep -rn "git push --force" docs`,
		`cat a.txt | grep "| sh"`,
		`rm file.txt`, // one file, not recursive
		`rm -f build.log`,
		`rm -- -rf`, // a file called -rf
		`git push`,
		`git push origin main`,
		`git reset --soft HEAD~1`,
		`git reset HEAD file`,
		`git clean -n`,
		`git clean -fdn`,
		`git clean --dry-run -fd`,
		`docker ps`,
		`docker run --rm img`,
		`docker build -t img .`,
		`kubectl get pods -l app=delete`,
		`npm install`,
		`npm run publish-docs`,
		`chmod 644 a.txt`,
		`chmod +x run.sh`,
		`cat /dev/null`,
		`curl -o file https://x`,
		`python3 script.py`,
		`cat data | python3 script.py`,
		`bash script.sh`,
		`bash -n script.sh`,
		`sh -c 'ls -la'`,
		`which bash`,
		`man bash`,
		`command -v sudo`,
		`dd if=a.img bs=1M count=1 | xxd`, // reads only: no of=
		`find . -name '*.go' -print`,
		`find . -exec grep -l x {} +`,
		`systemctl status nginx`,
		`truncate -s 10M f`,
		`ls -la`,
		``,
	} {
		if got := DangerousFragments(cmd); len(got) != 0 {
			t.Errorf("%q: flagged %q", cmd, got)
		}
	}
}

// The same rules for a command given as an argument vector.
func TestDangerousArgv(t *testing.T) {
	if got := DangerousArgv([]string{"rm", "-r", "-f", "x"}); !slices.Equal(got, []string{"rm -r -f"}) {
		t.Errorf("rm -r -f: %q", got)
	}
	if got := DangerousArgv([]string{"sh", "-c", "git reset --hard"}); !slices.Equal(got, []string{"git reset --hard"}) {
		t.Errorf("sh -c: %q", got)
	}
	if got := DangerousArgv([]string{"git", "status"}); len(got) != 0 {
		t.Errorf("git status: %q", got)
	}
	if got := DangerousArgv(nil); got != nil {
		t.Errorf("nil: %q", got)
	}
}

// Wrappers nest; the depth limit only stops the scan, it never makes a line
// look safer than its first eight layers.
func TestDangerousFragmentsDepthLimit(t *testing.T) {
	cmd := strings.Repeat("sudo ", 20) + "rm -rf x"
	if got := DangerousFragments(cmd); len(got) == 0 || got[0] != "sudo" {
		t.Errorf("deep sudo: %q", got)
	}
	cmd = strings.Repeat("env ", 20) + "ls"
	_ = DangerousFragments(cmd) // terminates
}
