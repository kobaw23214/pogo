package tools

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// roFixture lays out a workspace, a readable root beside it and a directory
// outside both:
//
//	base/ws/            the session's directory (a git repository)
//	  a.txt b.txt README.md data.json src/a.go sub/
//	  out-link  -> base/outside/secret.txt
//	  dir-link  -> base/outside
//	  in-link   -> base/ws/a.txt
//	  fakebare/ (HEAD, objects, refs: looks like a bare repository)
//	  linked/.git  (a file pointing at base/outside/.git)
//	  wt/.git      (a file pointing at base/ws/.git/worktrees/wt)
//	base/skills/x.md    a readable root
//	base/outside/secret.txt
//	base/plain/         a second workspace with no .git, under base/.git
func roFixture(t *testing.T) (ws string, scope ReadScope) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws = filepath.Join(base, "ws")
	skills := filepath.Join(base, "skills")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{
		"ws/src", "ws/sub", "ws/.git/worktrees/wt", "ws/fakebare/objects", "ws/fakebare/refs", "ws/linked", "ws/wt",
		"skills", "outside/.git", "plain", ".git",
	} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"ws/a.txt": "a\n", "ws/b.txt": "b\n", "ws/README.md": "# r\n", "ws/data.json": `{"name":"x"}`,
		"ws/src/a.go": "package a\n", "ws/fakebare/HEAD": "ref: refs/heads/main\n",
		"ws/linked/.git": "gitdir: " + filepath.Join(outside, ".git") + "\n",
		"ws/wt/.git":     "gitdir: " + filepath.Join(ws, ".git", "worktrees", "wt") + "\n",
		"skills/x.md":    "skill\n", "outside/secret.txt": "secret\n",
	} {
		if err := os.WriteFile(filepath.Join(base, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"ws/out-link": filepath.Join(outside, "secret.txt"),
		"ws/dir-link": outside,
		"ws/in-link":  filepath.Join(ws, "a.txt"),
	} {
		if err := os.Symlink(target, filepath.Join(base, link)); err != nil {
			t.Fatal(err)
		}
	}
	// Every program resolves to a system directory unless a test says
	// otherwise: the table's answer must not depend on what this machine has
	// installed.
	saved := commandLookPath
	commandLookPath = func(name, _ string) string { return "/usr/bin/" + name }
	t.Cleanup(func() { commandLookPath = saved })
	t.Setenv("CDPATH", "")
	return ws, ReadScope{Cwd: ws, Roots: []string{skills}}
}

type roCase struct {
	cmd     string
	workdir string
	why     string // for a negative: what makes it not read-only
}

// Lines the default mode runs without a card. Each one reads, and reads only
// inside the workspace or the readable root.
var readOnlyYes = []roCase{
	{cmd: `ls`}, {cmd: `ls -la`}, {cmd: `ls -la src`}, {cmd: `ls -1 src sub`}, {cmd: `pwd`}, {cmd: `pwd -P`},
	{cmd: `echo hello`}, {cmd: `echo '检查运行环境' && uname -sm && sleep 2 && ls -la`},
	{cmd: `printf '%s\n' a b`}, {cmd: `true`}, {cmd: `sleep 1`}, {cmd: `sleep 0.5`},
	{cmd: `cat README.md`}, {cmd: `cat a.txt b.txt`}, {cmd: `cat -n a.txt`}, {cmd: `cat in-link`}, {cmd: `cat -`},
	{cmd: `cat a.txt | head -20`}, {cmd: `head -n 50 README.md`}, {cmd: `head -n5 a.txt`}, {cmd: `head -5 a.txt`},
	{cmd: `tail -n 20 a.txt`}, {cmd: `tail -n +2 a.txt`}, {cmd: `wc -l a.txt b.txt`}, {cmd: `nl -ba a.txt`},
	{cmd: `grep -rn "foo bar" src`}, {cmd: `grep -rn foo src --include='*.go'`}, {cmd: `grep -E 'a|b' a.txt`},
	{cmd: `grep -e x -e y a.txt`}, {cmd: `grep -c x a.txt`}, {cmd: `grep -A 3 x a.txt`}, {cmd: `grep x`},
	{cmd: `grep -rn "/etc/passwd" src`, why: "a pattern, not a path"},
	{cmd: `rg -n TODO src`}, {cmd: `rg --files`}, {cmd: `rg -g '*.go' foo`}, {cmd: `rg -i 'x' -t go`},
	{cmd: `find . -name '*.go' -type f`}, {cmd: `find src -maxdepth 2 -type d | sort`}, {cmd: `find`},
	{cmd: `find . -name x -o -name y -print`}, {cmd: `find . -newer a.txt`},
	{cmd: `git status`}, {cmd: `git status --short`}, {cmd: `git diff --stat`}, {cmd: `git diff HEAD~1 -- src/`},
	{cmd: `git log --oneline -10`}, {cmd: `git log --format='%H %s' -n 5`}, {cmd: `git log -S /etc/passwd`},
	{cmd: `git log --grep=/fix/ --since="2 weeks ago"`}, {cmd: `git show HEAD:README.md`}, {cmd: `git show --stat HEAD`},
	{cmd: `git branch`}, {cmd: `git branch -a`}, {cmd: `git branch --show-current`}, {cmd: `git branch -l 'feat*'`},
	{cmd: `git tag`}, {cmd: `git tag -l`}, {cmd: `git remote -v`}, {cmd: `git remote`}, {cmd: `git stash list`},
	{cmd: `git --no-pager log -1`}, {cmd: `git -C src log -1`}, {cmd: `git rev-parse --show-toplevel`},
	{cmd: `git ls-files`}, {cmd: `git blame a.txt`}, {cmd: `git grep -n foo`}, {cmd: `git grep -e foo -- src`},
	{cmd: `git reflog`}, {cmd: `git worktree list`}, {cmd: `git --version`}, {cmd: `git -C wt status`},
	{cmd: `sed -n '1,20p' a.txt`}, {cmd: `sed 's/a/b/g' a.txt`}, {cmd: `sed -n '/start/,/end/p' a.txt`},
	{cmd: `sed -e 's/[/]/x/' a.txt`}, {cmd: `sed -n -e '1p' -e '$p' a.txt`}, {cmd: `sed '1d;$d' a.txt`},
	{cmd: `sed -E 's#a+#b#2' a.txt`}, {cmd: `sed 10q a.txt`}, {cmd: `cat a.txt | sed 's/x/y/'`},
	{cmd: `jq '.name' data.json`}, {cmd: `jq -r '.items[] | .env' data.json`}, {cmd: `cat data.json | jq .`},
	{cmd: `jq --arg k v '.[$k]' data.json`},
	{cmd: `sort a.txt | uniq -c | sort -rn | head`}, {cmd: `cut -d, -f1 a.txt`}, {cmd: `echo x | tr a-z A-Z`},
	{cmd: `diff a.txt b.txt`}, {cmd: `diff -u a.txt b.txt`}, {cmd: `cmp a.txt b.txt`}, {cmd: `comm a.txt b.txt`},
	{cmd: `paste a.txt b.txt`}, {cmd: `column -t a.txt`}, {cmd: `fold -w 80 a.txt`}, {cmd: `rev a.txt`},
	{cmd: `md5sum a.txt`}, {cmd: `sha256sum a.txt`}, {cmd: `shasum -a 256 a.txt`}, {cmd: `stat a.txt`},
	{cmd: `stat -c %s a.txt`}, {cmd: `file a.txt`}, {cmd: `du -sh .`}, {cmd: `du -sh src`}, {cmd: `df -h`},
	{cmd: `xxd a.txt | head`}, {cmd: `od -c a.txt`},
	{cmd: `strings a.txt`}, {cmd: `realpath a.txt`}, {cmd: `readlink -f in-link`}, {cmd: `basename /a/b`},
	{cmd: `dirname /a/b`}, {cmd: `which go`}, {cmd: `command -v go`}, {cmd: `type ls`}, {cmd: `uname -a`},
	{cmd: `whoami`}, {cmd: `id`}, {cmd: `hostname`}, {cmd: `date`}, {cmd: `date +%Y-%m-%d`}, {cmd: `date -u`},
	{cmd: `date --date=yesterday`}, {cmd: `nproc`},
	{cmd: `test -f go.mod && echo yes`}, {cmd: `[ -f a.txt ] && cat a.txt`},
	{cmd: `ls 2>/dev/null || echo none`}, {cmd: `grep x a.txt 2>&1 | head -5`}, {cmd: `ls >/dev/null`},
	{cmd: `time ls`}, {cmd: `! grep -q x a.txt`}, {cmd: `ls -l # a comment; rm -rf x`},
	{cmd: "ls\npwd"}, {cmd: `ls; pwd`},
	// One for each entry that had none (core-review's count, 2026-11-13).
	{cmd: `false`}, {cmd: `:`}, {cmd: `groups`}, {cmd: `uptime`}, {cmd: `arch`}, {cmd: `tac a.txt`},
	{cmd: `hexdump -C a.txt`}, {cmd: `join a.txt b.txt`}, {cmd: `expand -t 4 a.txt`}, {cmd: `sha1sum a.txt`},
	{cmd: `sha224sum a.txt`}, {cmd: `sha384sum a.txt`}, {cmd: `sha512sum a.txt`}, {cmd: `b2sum a.txt`},
	{cmd: `md5 a.txt`}, {cmd: `cksum a.txt`}, {cmd: `egrep 'a|b' a.txt`}, {cmd: `fgrep x a.txt`},
	{cmd: `fd -e go`}, {cmd: `fd foo src`},
	// cd, where its effect is certain.
	{cmd: `cd src && ls`}, {cmd: `cd src && cat a.go | wc -l`}, {cmd: `cd sub && cd ../src && ls`, why: "refused below: .. in a cd"},
	// The workdir argument, inside.
	{cmd: `ls`, workdir: "src"}, {cmd: `cat a.go`, workdir: "src"},
	// The readable root.
	{cmd: `ls ../skills`}, {cmd: `cat ../skills/x.md`}, {cmd: `grep -rn skill ../skills`},
}

// Lines that must raise a card. Grouped by what the task named; the "why"
// says which rule refuses each.
var readOnlyNo = []roCase{
	// 1. A redirection that writes a file.
	{cmd: `cat a.txt > b.txt`, why: "redirect"},
	{cmd: `echo x >> a.txt`, why: "redirect"},
	{cmd: `ls >| out`, why: "redirect"},
	{cmd: `ls &> out.txt`, why: "redirect"},
	{cmd: `ls &>> out.txt`, why: "redirect"},
	{cmd: `ls 2> err.txt`, why: "redirect"},
	{cmd: `ls >& out.txt`, why: "redirect: csh form"},
	{cmd: `cat a.txt 1<> b.txt`, why: "redirect: read-write"},
	{cmd: `cat a.txt > /dev/stdout`, why: "redirect: only /dev/null is exempt"},
	{cmd: `ls > /dev/sda`, why: "redirect"},
	{cmd: `wc -l < a.txt`, why: "redirect: any file redirection, even a read"},
	{cmd: `git log > log.txt`, why: "redirect"},

	// 2. find that runs, deletes or writes.
	{cmd: `find . -exec cat {} \;`, why: "find -exec"},
	{cmd: `find . -name '*.go' -exec wc -l {} +`, why: "find -exec"},
	{cmd: `find . -execdir ls \;`, why: "find -execdir"},
	{cmd: `find . -ok rm {} \;`, why: "find -ok"},
	{cmd: `find . -okdir rm {} \;`, why: "find -okdir"},
	{cmd: `find . -name x -delete`, why: "find -delete"},
	{cmd: `find . -name -delete`, why: "find -delete in a value position"},
	{cmd: `find . -fprint out.txt`, why: "find -fprint"},
	{cmd: `find . -fprintf out.txt %p`, why: "find -fprintf"},
	{cmd: `find . -fls out.txt`, why: "find -fls"},
	{cmd: `find -L .`, why: "find follows links"},
	{cmd: `find . -follow`, why: "find follows links"},
	{cmd: `find -H dir-link`, why: "find follows links"},
	{cmd: `find . -files0-from list`, why: "find reads names from a file"},
	{cmd: `find . -unknownprimary`, why: "find: primary not in the table"},

	// 3. git options that change what git means, and git that writes.
	{cmd: `git -c core.pager=less log`, why: "git -c"},
	{cmd: `git -c core.fsmonitor=./x status`, why: "git -c"},
	{cmd: `git -ccore.pager=x log`, why: "git -c, attached"},
	{cmd: `git --config-env=core.pager=X log`, why: "git --config-env"},
	{cmd: `git --git-dir=../outside/.git log`, why: "git --git-dir"},
	{cmd: `git --work-tree=/ status`, why: "git --work-tree"},
	{cmd: `git --exec-path=. status`, why: "git --exec-path"},
	{cmd: `git --paginate log`, why: "git option not in the table"},
	{cmd: `git log --output=x.txt`, why: "git --output writes"},
	{cmd: `git diff --output x.txt`, why: "git --output writes"},
	{cmd: `git diff --ext-diff`, why: "git --ext-diff runs a program"},
	{cmd: `git diff --no-index ../outside/secret.txt a.txt`, why: "path outside"},
	{cmd: `git log -- ../outside`, why: "path outside"},
	{cmd: `git blame --contents ../outside/secret.txt a.txt`, why: "path outside"},
	{cmd: `git -C ../outside log`, why: "git -C outside"},
	{cmd: `git -C dir-link log`, why: "git -C through a link outside"},
	{cmd: `git -C fakebare log`, why: "a directory git would take for a bare repository"},
	{cmd: `git -C linked status`, why: ".git file pointing outside"},
	{cmd: `git commit -m x`, why: "git subcommand that writes"},
	{cmd: `git add .`, why: "git subcommand that writes"},
	{cmd: `git checkout main`, why: "git subcommand that writes"},
	{cmd: `git fetch`, why: "git talks to a remote"},
	{cmd: `git pull`, why: "git talks to a remote"},
	{cmd: `git push`, why: "git talks to a remote"},
	{cmd: `git branch new-branch`, why: "git branch creates"},
	{cmd: `git branch -d old`, why: "git branch deletes"},
	{cmd: `git branch -m a b`, why: "git branch renames"},
	{cmd: `git tag v1`, why: "git tag creates"},
	{cmd: `git tag -d v1`, why: "git tag deletes"},
	{cmd: `git stash`, why: "git stash pushes"},
	{cmd: `git stash pop`, why: "git stash pops"},
	{cmd: `git remote add o url`, why: "git remote add"},
	{cmd: `git remote show origin`, why: "git remote show talks to the remote"},
	{cmd: `git reflog expire --all`, why: "git reflog expire"},
	{cmd: `git worktree add ../w`, why: "git worktree add"},
	{cmd: `git grep -O foo`, why: "git grep opens a pager"},
	{cmd: `git grep -f pats.txt`, why: "git grep -f"},
	{cmd: `git config user.name`, why: "git config not in the table"},
	{cmd: `git`, why: "no subcommand"},

	// 4. Command substitution, backticks, process substitution.
	{cmd: `cat $(echo a.txt)`, why: "substitution"},
	{cmd: "cat `echo a.txt`", why: "backticks"},
	{cmd: `echo "$(whoami)"`, why: "substitution in quotes"},
	{cmd: `diff <(cat a.txt) <(cat b.txt)`, why: "process substitution"},
	{cmd: `ls >(cat)`, why: "process substitution"},
	{cmd: `echo ${x:-$(id)}`, why: "substitution in an expansion"},
	{cmd: "ls `", why: "unterminated backtick"},

	// 5. xargs, and the other programs that run the command after them.
	{cmd: `ls | xargs cat`, why: "xargs"},
	{cmd: `xargs -a list.txt cat`, why: "xargs"},
	{cmd: `find . -name '*.go' | xargs rm`, why: "xargs"},
	{cmd: `env ls`, why: "env runs a command"},
	{cmd: `nice ls`, why: "nice runs a command"},
	{cmd: `timeout 5 cat a.txt`, why: "timeout runs a command"},
	{cmd: `nohup ls`, why: "nohup runs a command"},
	{cmd: `watch ls`, why: "watch runs a command"},
	{cmd: `exec ls`, why: "exec"},
	{cmd: `command ls`, why: "command without -v runs it"},
	{cmd: `builtin echo x`, why: "builtin is not in the table"},
	{cmd: `stdbuf -o0 cat a.txt`, why: "stdbuf runs a command"},

	// 6. sed that writes, reads another file, or runs.
	{cmd: `sed -i 's/a/b/' a.txt`, why: "sed -i"},
	{cmd: `sed -i.bak 's/a/b/' a.txt`, why: "sed -i"},
	{cmd: `sed -ni 's/a/b/p' a.txt`, why: "sed -i in a cluster"},
	{cmd: `sed --in-place 's/a/b/' a.txt`, why: "sed --in-place"},
	{cmd: `sed -I '' 's/a/b/' a.txt`, why: "sed -I (BSD)"},
	{cmd: `sed 's/a/b/w out.txt' a.txt`, why: "sed s///w"},
	{cmd: `sed -n 'w out.txt' a.txt`, why: "sed w"},
	{cmd: `sed '1e id' a.txt`, why: "sed e"},
	{cmd: `sed 's/a/id/e' a.txt`, why: "sed s///e"},
	{cmd: `sed 'r ../outside/secret.txt' a.txt`, why: "sed r"},
	{cmd: `sed 'R x' a.txt`, why: "sed R"},
	{cmd: `sed -f script.sed a.txt`, why: "sed -f"},
	{cmd: `sed --file=script.sed a.txt`, why: "sed --file"},
	{cmd: `sed -s 'W out' a.txt`, why: "sed W"},
	{cmd: `sed '1{p}' a.txt`, why: "sed block: not in the subset"},
	{cmd: `sed 's/a/b/' ../outside/secret.txt`, why: "path outside"},

	// 7. A pipe into something that writes.
	{cmd: `cat a.txt | tee b.txt`, why: "tee"},
	{cmd: `ls | sh`, why: "sh"},
	{cmd: `cat a.txt | dd of=b.txt`, why: "dd"},
	{cmd: `git diff | git apply`, why: "git apply"},
	{cmd: `cat a.txt | sort -o a.txt`, why: "sort -o"},
	{cmd: `cat a.txt | sort --output=a.txt`, why: "sort --output"},
	{cmd: `cat a.txt | uniq - b.txt`, why: "uniq's second operand is its output"},
	{cmd: `ls | xargs touch`, why: "xargs"},
	{cmd: `cat a.txt | python3`, why: "python3"},
	{cmd: `ls && rm a.txt`, why: "rm"},
	{cmd: `ls; touch a.txt`, why: "touch"},
	{cmd: `git status && git commit -am x`, why: "git commit"},
	{cmd: `cat a.txt | xxd -r`, why: "xxd -r"},
	{cmd: `xxd a.txt out.bin`, why: "xxd second operand is its output"},
	{cmd: `cat a.txt | awk '{print > "x"}'`, why: "awk"},

	// 8. Paths outside the workspace and the readable roots.
	{cmd: `cat ../outside/secret.txt`, why: "path ..'"},
	{cmd: `cat /etc/passwd`, why: "absolute path"},
	{cmd: `cat out-link`, why: "a link to a file outside"},
	{cmd: `ls dir-link/`, why: "a link to a directory outside"},
	{cmd: `cat dir-link/secret.txt`, why: "through a link outside"},
	{cmd: `head -n 1 src/../../outside/secret.txt`, why: ".. through a subdirectory"},
	{cmd: `grep -r x ..`, why: "the parent"},
	{cmd: `ls ../`, why: "the parent"},
	{cmd: `ls -la /tmp`, why: "absolute path"},
	{cmd: `rg foo /`, why: "the root"},
	{cmd: `find / -name x`, why: "the root"},
	{cmd: `find . -newer /etc/passwd`, why: "a path in a find value"},
	{cmd: `diff a.txt /etc/hosts`, why: "absolute path"},
	{cmd: `grep x --file=/etc/passwd a.txt`, why: "a path in an option value"},
	{cmd: `grep -f /etc/passwd a.txt`, why: "a path in an option value"},
	{cmd: `rg --ignore-file=/etc/x foo`, why: "a path in an option value"},
	{cmd: `cut -d: -f1 /etc/passwd`, why: "absolute path"},
	{cmd: `date -r /etc/passwd`, why: "a path in a date option"},
	{cmd: `stat /`, why: "the root"},
	{cmd: `test -f /etc/shadow`, why: "test is held to the same paths"},
	{cmd: `ls`, workdir: "../outside", why: "workdir outside"},
	{cmd: `ls`, workdir: "dir-link", why: "workdir through a link outside"},
	{cmd: `ls`, workdir: "/", why: "workdir at the root"},
	{cmd: `cd .. && ls`, why: "cd out of the workspace"},
	{cmd: `cd dir-link && ls`, why: "cd through a link"},
	{cmd: `cd /etc && cat passwd`, why: "cd outside"},
	{cmd: `cd src; ls`, why: "cd not joined by &&"},
	{cmd: `cd src || ls`, why: "cd not joined by &&"},
	{cmd: `true || cd src && cat ../../outside/secret.txt`, why: "cd that may be skipped"},
	{cmd: `cd src && ls; cat ../../outside/secret.txt`, why: "after a cd, ; runs regardless"},
	{cmd: `cd src && ls || cat x`, why: "after a cd, || runs regardless"},
	{cmd: `cd sub && cd ../src && ls`, why: ".. in a cd"},
	{cmd: `cd -`, why: "cd -"},
	{cmd: `cd`, why: "cd home"},
	{cmd: `ls | cd src && ls`, why: "cd in a pipeline"},

	// 9. Assignments and environment prefixes.
	{cmd: `FOO=1 ls`, why: "assignment"},
	{cmd: `LD_PRELOAD=./x.so cat a.txt`, why: "assignment"},
	{cmd: `GIT_DIR=../outside/.git git log`, why: "assignment"},
	{cmd: `GIT_PAGER=cat git log`, why: "assignment"},
	{cmd: `PATH=. ls`, why: "assignment"},
	{cmd: `x=1; ls`, why: "assignment"},
	{cmd: `export FOO=1 && ls`, why: "export is not in the table"},
	{cmd: `env`, why: "env prints the environment"},
	{cmd: `printenv`, why: "printenv prints the environment"},
	{cmd: `echo $HOME`, why: "expansion"},
	{cmd: `cat "$FILE"`, why: "expansion"},
	{cmd: `cat ${FILE}`, why: "expansion"},

	// 10. Here-documents and here-strings.
	{cmd: "cat <<EOF\nx\nEOF", why: "here-document"},
	{cmd: "cat <<'EOF'\nx\nEOF", why: "here-document"},
	{cmd: "cat <<-EOF\n\tx\n\tEOF", why: "here-document"},
	{cmd: `cat <<< hi`, why: "here-string"},
	{cmd: "grep x <<EOF\n$(id)\nEOF", why: "here-document"},

	// 11. sudo and friends.
	{cmd: `sudo ls`, why: "sudo"},
	{cmd: `sudo -u root cat a.txt`, why: "sudo"},
	{cmd: `doas ls`, why: "doas"},
	{cmd: `su -c ls`, why: "su"},

	// 12. Wildcards and the other expansions the shell does on a word.
	{cmd: `ls *.go`, why: "glob"},
	{cmd: `cat src/?.go`, why: "glob"},
	{cmd: `cat [ab].txt`, why: "glob"},
	{cmd: `echo {a,b}`, why: "brace expansion"},
	{cmd: `cat a.{txt,md}`, why: "brace expansion"},
	{cmd: `cat ~/.ssh/id_rsa`, why: "tilde"},
	{cmd: `ls ~`, why: "tilde"},
	{cmd: `cat $'a.txt'`, why: "$'…' is treated as expanding"},
	{cmd: `echo $((1+1))`, why: "arithmetic expansion"},

	// 13. eval, sh -c and the other ways of running text.
	{cmd: `eval ls`, why: "eval"},
	{cmd: `eval "cat a.txt"`, why: "eval"},
	{cmd: `sh -c 'ls'`, why: "sh -c"},
	{cmd: `bash -c "cat a.txt"`, why: "bash -c"},
	{cmd: `bash script.sh`, why: "bash"},
	{cmd: `zsh -c ls`, why: "zsh"},
	{cmd: `source x.sh`, why: "source"},
	{cmd: `. x.sh`, why: "."},
	{cmd: `trap 'rm x' EXIT`, why: "trap"},
	{cmd: `python3 -c 'print(1)'`, why: "python3"},
	{cmd: `node -e 'console.log(1)'`, why: "node"},
	{cmd: `perl -ne print a.txt`, why: "perl"},
	{cmd: `awk '{print}' a.txt`, why: "awk is not in the table"},
	{cmd: `jq env`, why: "jq env"},
	{cmd: `jq '$ENV.HOME'`, why: "jq $ENV"},
	{cmd: `jq -n 'env | keys'`, why: "jq env"},
	{cmd: `jq 'import "x" as x; .'`, why: "jq import"},
	{cmd: `jq -f prog.jq data.json`, why: "jq -f"},
	{cmd: `jq --rawfile a ../outside/secret.txt .`, why: "jq --rawfile"},

	// Control flow, grouping, background.
	{cmd: `if true; then ls; fi`, why: "control flow"},
	{cmd: `for f in a.txt; do cat a.txt; done`, why: "control flow"},
	{cmd: `while true; do ls; done`, why: "control flow"},
	{cmd: `(ls)`, why: "grouping"},
	{cmd: `{ ls; }`, why: "grouping"},
	{cmd: `ls &`, why: "background"},
	{cmd: `f() { ls; }; f`, why: "function"},
	{cmd: `[[ -f a.txt ]]`, why: "[[ ]]"},

	// Options not in an entry, and entries' own limits.
	{cmd: `ls --unknown`, why: "option not listed"},
	{cmd: `ls -I ../outside`, why: "BSD ls -I is a flag; left out"},
	{cmd: `ls -L dir-link`, why: "ls -L follows links"},
	{cmd: `tail -f a.txt`, why: "tail -f never returns"},
	{cmd: `tail -F a.txt`, why: "tail -F never returns"},
	{cmd: `grep -R x .`, why: "grep -R follows links"},
	{cmd: `rg -L x`, why: "rg -L follows links"},
	{cmd: `rg --pre cat x`, why: "rg --pre runs a program"},
	{cmd: `rg -z x`, why: "rg -z runs decompressors"},
	{cmd: `fd -x rm`, why: "fd -x runs a command"},
	{cmd: `fd -X rm`, why: "fd -X runs a command"},
	{cmd: `tree -o out.txt`, why: "tree -o writes"},
	{cmd: `tree -l`, why: "tree -l follows links"},
	{cmd: `du -L .`, why: "du -L follows links"},
	{cmd: `diff -r src sub`, why: "diff -r"},
	{cmd: `diff src sub`, why: "diff of directories"},
	{cmd: `file -C -m x`, why: "file -C writes"},
	{cmd: `sort -T . a.txt`, why: "sort -T"},
	{cmd: `sort --compress-program=gzip a.txt`, why: "sort runs a program"},
	{cmd: `uniq a.txt out.txt`, why: "uniq's second operand"},
	{cmd: `hostname newname`, why: "hostname sets the name"},
	{cmd: `date -s 2020-01-01`, why: "date -s"},
	{cmd: `date 0101000020`, why: "date with an operand sets the clock (BSD)"},
	{cmd: `date -d yesterday`, why: "date -d left out"},
	{cmd: `gofmt -w .`, why: "gofmt -w rewrites files"},
	{cmd: `gofmt -l -w .`, why: "gofmt -w rewrites files"},
	{cmd: `gofmt -cpuprofile p.out .`, why: "gofmt -cpuprofile writes a file"},
	{cmd: `gofmt -l /etc`, why: "path outside"},
	{cmd: `pwd x`, why: "pwd takes no operand"},
	{cmd: `whoami x`, why: "whoami takes no operand"},
	{cmd: `sleep`, why: "sleep with nothing"},
	{cmd: `sleep inf`, why: "sleep: not a number"},
	{cmd: `command -v`, why: "command -v with nothing"},

	// Found by running what the table passes against the programs themselves
	// (TestReadOnlyTableDifferential, 2026-11-13).
	{cmd: `file -p a.txt`, why: "file -p puts the access time back, which rewrites the file's times"},
	{cmd: `file -bp a.txt`, why: "file -p puts the access time back, which rewrites the file's times"},
	{cmd: `git log --remerge-diff`, why: "git --remerge-diff writes temporary objects into the repository"},
	{cmd: `git show --remerge-diff HEAD`, why: "git --remerge-diff writes temporary objects into the repository"},
	{cmd: `git stash list --remerge-diff`, why: "git --remerge-diff writes temporary objects into the repository"},
	{cmd: `git log --show-signature`, why: "git --show-signature runs gpg"},
	{cmd: `git show --show-signature HEAD`, why: "git --show-signature runs gpg"},
	{cmd: `git log --pretty=%GG`, why: "a %G placeholder runs gpg"},
	{cmd: `git log --format='%G? %H'`, why: "a %G placeholder runs gpg"},
	{cmd: `git log --pretty=format:%GS -1`, why: "a %G placeholder runs gpg"},
	{cmd: `git rev-list --pretty=%GK HEAD`, why: "a %G placeholder runs gpg"},
	{cmd: `git for-each-ref --format='%(signature)'`, why: "a signature atom runs gpg"},
	{cmd: `git describe --dirty`, why: "git describe --dirty locks and rewrites the index"},
	{cmd: `git describe --dirty=-modified --always`, why: "git describe --dirty locks and rewrites the index"},
	// Found by the same check on macOS.
	{cmd: `gofmt -l .`, why: "gofmt records Go's telemetry counters in the user's configuration directory on every run"},
	{cmd: `gofmt -d -s src`, why: "gofmt records Go's telemetry counters in the user's configuration directory on every run"},
	// The one program neither system had to run: off the table until it has been run.
	{cmd: `tree -L 2 src`, why: "tree has not been run by the differential check"},
	{cmd: `tree -I node_modules`, why: "tree has not been run by the differential check"},

	// Programs that are not in the table at all.
	{cmd: `touch a.txt`, why: "touch"}, {cmd: `rm a.txt`, why: "rm"}, {cmd: `mkdir x`, why: "mkdir"},
	{cmd: `cp a.txt c.txt`, why: "cp"}, {cmd: `mv a.txt c.txt`, why: "mv"}, {cmd: `chmod 644 a.txt`, why: "chmod"},
	{cmd: `ln -s a.txt l`, why: "ln"}, {cmd: `curl https://example.com`, why: "curl"},
	{cmd: `wget https://example.com`, why: "wget"}, {cmd: `tar -tf x.tar`, why: "tar"}, {cmd: `make`, why: "make"},
	{cmd: `go test ./...`, why: "go"}, {cmd: `go version`, why: "go"}, {cmd: `npm test`, why: "npm"},
	{cmd: `less a.txt`, why: "less can run commands"}, {cmd: `vim a.txt`, why: "vim"}, {cmd: `man ls`, why: "man"},
	{cmd: `open a.txt`, why: "open"}, {cmd: `ssh host`, why: "ssh"}, {cmd: `docker ps`, why: "docker"},
	{cmd: `./run.sh`, why: "a file, not a name"}, {cmd: `/bin/ls`, why: "a file, not a name"},
	{cmd: `src/ls`, why: "a file, not a name"},

	// Text this parser could not read, and nothing at all.
	{cmd: `cat "unterminated`, why: "syntax"},
	{cmd: `ls )`, why: "syntax"},
	{cmd: ``, why: "empty"},
	{cmd: `# only a comment`, why: "empty"},
	{cmd: "ls\r", why: "a name with a carriage return"},
}

func TestReadOnlyCommandYes(t *testing.T) {
	_, scope := roFixture(t)
	for _, c := range readOnlyYes {
		if c.why != "" && c.why[:7] == "refused" {
			continue // listed here only to point at the negative row
		}
		if ok, why := ReadOnlyCommand(c.cmd, c.workdir, scope); !ok {
			t.Errorf("%q (workdir %q) was not read-only: %s", c.cmd, c.workdir, why)
		}
	}
}

func TestReadOnlyCommandNo(t *testing.T) {
	_, scope := roFixture(t)
	for _, c := range readOnlyNo {
		if ok, _ := ReadOnlyCommand(c.cmd, c.workdir, scope); ok {
			t.Errorf("%q (workdir %q) passed as read-only; it must not (%s)", c.cmd, c.workdir, c.why)
		}
	}
}

// A program found inside something the session can write is not the program
// the table is about.
func TestReadOnlyCommandRefusesAProgramTheSessionCouldReplace(t *testing.T) {
	ws, scope := roFixture(t)
	commandLookPath = func(name, _ string) string { return filepath.Join(ws, "bin", name) }
	for _, cmd := range []string{`ls`, `cat a.txt`, `git status`, `grep x a.txt`} {
		if ok, _ := ReadOnlyCommand(cmd, "", scope); ok {
			t.Errorf("%q passed while %s resolved inside the workspace", cmd, cmd)
		}
	}
	// The shell's own commands are not looked up.
	if ok, why := ReadOnlyCommand(`echo hi && pwd`, "", scope); !ok {
		t.Errorf("builtins were refused: %s", why)
	}
	// A readable root is no better: the session can write some of them.
	commandLookPath = func(name, _ string) string { return filepath.Join(scope.Roots[0], name) }
	if ok, _ := ReadOnlyCommand(`ls`, "", scope); ok {
		t.Error("ls passed while it resolved inside a readable root")
	}
}

// The repository git would read must start inside the scope.
func TestReadOnlyCommandRefusesARepositoryAboveTheWorkspace(t *testing.T) {
	ws, _ := roFixture(t)
	plain := filepath.Join(filepath.Dir(ws), "plain") // no .git; its parent has one
	scope := ReadScope{Cwd: plain}
	if ok, _ := ReadOnlyCommand(`git status`, "", scope); ok {
		t.Error("git status passed in a workspace whose repository starts above it")
	}
	if ok, why := ReadOnlyCommand(`ls`, "", scope); !ok {
		t.Errorf("ls was refused in the same workspace: %s", why)
	}
}

// A relative CDPATH would send cd somewhere else.
func TestReadOnlyCommandRefusesCDWithCDPATH(t *testing.T) {
	_, scope := roFixture(t)
	t.Setenv("CDPATH", "/etc")
	if ok, _ := ReadOnlyCommand(`cd src && ls`, "", scope); ok {
		t.Error("cd passed with CDPATH set")
	}
}

// Without an absolute working directory there is nothing to hold paths to.
func TestReadOnlyCommandNeedsAScope(t *testing.T) {
	if ok, _ := ReadOnlyCommand(`ls`, "", ReadScope{Cwd: "relative"}); ok {
		t.Error("ls passed with a relative scope")
	}
	if ok, _ := ReadOnlyCommand(`ls`, "", ReadScope{}); ok {
		t.Error("ls passed with no scope")
	}
}

// The read tool's boundary is the scope, full access included.
func TestReadScopeOfFollowsTheReadTool(t *testing.T) {
	ws, _ := roFixture(t)
	account := filepath.Dir(ws)
	full := false
	read := &Read{Cwd: ws, Roots: []string{"/r"}, FileAccess: &FileAccess{Root: account, FullAccess: func() bool { return full }}}
	scope, ok := ReadScopeOf(read)
	if !ok || scope.Cwd != ws || len(scope.Roots) != 1 {
		t.Fatalf("scope = %+v, %v", scope, ok)
	}
	full = true
	scope, _ = ReadScopeOf(read)
	if len(scope.Roots) != 2 || scope.Roots[1] != account {
		t.Fatalf("full access did not widen the scope: %+v", scope)
	}
	if _, ok := ReadScopeOf(&Bash{}); ok {
		t.Fatal("a scope came out of a tool that is not read")
	}
}

// Every entry refuses what it does not list: an option it does not name, an
// operand where it takes none, and, where its operands are files, one
// outside the scope. Generated per entry, so an entry added later is covered
// without a row of its own. The entries that judge their arguments
// themselves (custom, raw) have rows of their own above.
func TestReadOnlyTableRefusesWhatItDoesNotList(t *testing.T) {
	_, scope := roFixture(t)
	const outside = "../outside/secret.txt"
	for name, spec := range readOnlyPrograms() {
		if spec.raw || spec.custom != nil {
			continue
		}
		refused := func(command, why string) {
			t.Helper()
			if ok, _ := ReadOnlyCommand(command, "", scope); ok {
				t.Errorf("%q passed as read-only; it must not (%s)", command, why)
			}
		}
		refused(name+" --pogo-no-such-option a.txt", "an option the entry does not list")
		for _, ch := range "~^%" {
			if !strings.ContainsRune(spec.flags+spec.values+spec.texts, ch) {
				refused(name+" -"+string(ch)+" a.txt", "a short option the entry does not list")
				break
			}
		}
		switch {
		case spec.max == -1:
			refused(name+" x", "an operand where the entry takes none")
		case spec.operands == opPaths:
			refused(name+" "+outside, "a file outside the scope")
		case spec.operands == opPatternFirst:
			refused(name+" x "+outside, "a file outside the scope")
		}
		for _, ch := range spec.values {
			refused(name+" -"+string(ch)+" "+outside+" a.txt", "an option's file outside the scope")
			break
		}
	}
}

// readOnlyTableChecked is the fingerprint of the files the read-only
// judgement is made of — the table (command_readonly.go), the parser it
// reads commands with (command_parse.go), the danger table which is asked
// first (command_danger.go), and the SSH parsing it shares (command_walk.go).
// It identifies the code, ignoring comments and layout, the last time
// TestReadOnlyTableDifferential passed on both
// systems. The unit tests here hold the table to what somebody thought of;
// that test runs what the table passes against the programs themselves, and
// it does not run by default. So a change to one of the files fails here
// until the check has been run again:
//
//	scripts/test-linux.sh --env POGO_READONLY_DIFF=1 -run TestReadOnlyTableDifferential -v ./tools
//	POGO_READONLY_DIFF=1 TMPDIR=/private/tmp go test -run TestReadOnlyTableDifferential -v ./tools   # on macOS
//
// Record the fingerprint printed by both successful differential runs.
//
// Last run: 2026-12-21, Linux (deployment image r223: 17,061 shapes run)
// and macOS 27.2 (17,953 shapes run).
const readOnlyTableChecked = "489931febd545fb8"

var readOnlyJudgementFiles = []string{"command_readonly.go", "command_parse.go", "command_danger.go", "command_walk.go"}

func readOnlyJudgementFingerprint(t *testing.T) string {
	t.Helper()
	sum := sha256.New()
	for _, name := range readOnlyJudgementFiles {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var code bytes.Buffer
		if err := printer.Fprint(&code, fset, file); err != nil {
			t.Fatal(err)
		}
		sum.Write([]byte(name + "\x00"))
		sum.Write(code.Bytes())
	}
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

func TestReadOnlyTableWasCheckedAgainstThePrograms(t *testing.T) {
	if got := readOnlyJudgementFingerprint(t); got != readOnlyTableChecked {
		t.Errorf("the read-only judgement (%s) changed since it was last run against the programs "+
			"(fingerprint %s, recorded %s). Run TestReadOnlyTableDifferential on Linux and on macOS (the commands are "+
			"above readOnlyTableChecked), fix what it finds, then record the new fingerprint",
			strings.Join(readOnlyJudgementFiles, ", "), got, readOnlyTableChecked)
	}
}
