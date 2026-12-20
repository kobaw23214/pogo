package tools

import "testing"

func TestGitMetadataWrites(t *testing.T) {
	writes := []string{
		`echo '#!/bin/sh' > .git/hooks/pre-commit`, `cat hook.sh >> repo/.git/hooks/pre-push`,
		`printf x >| .GIT/config`, `make 2>&1 &> .git/log.txt`,
		`cp hook.sh .git/hooks/pre-commit`, `cp -t .git/hooks a b`, `cp --target-directory=.git/hooks a`,
		`install -m 755 hook.sh sub/.git/hooks/post-checkout`, `ln -sf ../../hook.sh .git/hooks/pre-commit`,
		`rsync -a hooks/ .git/hooks/`, `mv .git/hooks .git/hooks.off`, `rm -f .git/index.lock`,
		`chmod +x .git/hooks/pre-commit`, `echo x | tee -a .git/config`, `touch .git/hooks/pre-commit`,
		`sed -i 's/a/b/' .git/config`, `sed --in-place=.bak s/a/b/ .git/config`, `perl -pi -e s/a/b/ .git/config`,
		`dd if=hook of=.git/hooks/pre-commit`, `mkdir -p .git/hooks/extra`,
		// Wherever the program runs.
		`sudo cp hook.sh .git/hooks/pre-commit`, `bash -c 'echo x > .git/config'`,
		`find . -name '*.sample' -exec rm .git/hooks/x {} \;`, `env A=1 tee .git/config < new`,
		`eval "chmod +x .git/hooks/pre-commit"`, `go build ./... && echo ok > .git/description`,
	}
	for _, command := range writes {
		if len(GitMetadataWrites(command)) == 0 {
			t.Errorf("%s: not seen as a write to git's files", command)
		}
	}
	reads := []string{
		`cat .git/HEAD`, `ls -la .git/hooks`, `git --git-dir=.git status`, `cp .git/config /tmp/config.bak`,
		`cp -r .git /tmp/backup`, `grep -r name .git/config`, `sed -n 1,5p .git/config`, `sed 's/a/b/' .git/config`,
		`git commit -m "touch .git/hooks"`, `echo ".git/hooks/pre-commit"`, `rm -rf build`, `echo x > notes.git.txt`,
		`tee out.txt < .git/HEAD`, `dd if=.git/HEAD of=/tmp/head`, `git add .gitignore`, `mkdir .github`,
		`wc -l < .git/config`, `diff .git/config other`, `tar czf /tmp/repo.tgz .git`,
	}
	for _, command := range reads {
		if hits := GitMetadataWrites(command); len(hits) != 0 {
			t.Errorf("%s: seen as a write to git's files: %q", command, hits)
		}
	}
}
