package tools

import (
	"slices"
	"testing"
)

// Commands that send something out, and the fragment marked.
func TestOutboundFragmentsYes(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string
	}{
		{`git push`, []string{`git push`}},
		{`git push origin main`, []string{`git push`}},
		{`git -C repo push`, []string{`git -C repo push`}},
		{`git send-email 0001.patch`, []string{`git send-email`}},
		{`git svn dcommit`, []string{`git svn dcommit`}},
		{`git lfs push origin main`, []string{`git lfs push`}},
		{`curl -d @data.json https://api.example.com`, []string{`curl -d`}},
		{`curl --data-binary @f https://x`, []string{`curl --data-binary`}},
		{`curl --json '{"a":1}' https://x`, []string{`curl --json`}},
		{`curl -F file=@a.txt https://x`, []string{`curl -F`}},
		{`curl -T a.txt https://x`, []string{`curl -T`}},
		{`curl -X POST https://x`, []string{`curl -X`}},
		{`curl -XPUT https://x`, []string{`curl -XPUT`}},
		{`curl --request DELETE https://x`, []string{`curl --request`}},
		{`curl -sSd x=1 https://x`, []string{`curl -sSd`}},
		{`curl -K cfg https://x`, []string{`curl -K`}},
		{`wget --post-data=a=1 https://x`, []string{`wget --post-data=a=1`}},
		{`wget --method=PUT https://x`, []string{`wget --method=PUT`}},
		{`scp a.txt host:/tmp/`, []string{`scp`}},
		{`scp host:/tmp/a.txt .`, []string{`scp`}},
		{`rsync -av ./dist/ user@host:/srv/www/`, []string{`rsync -av ./dist/ user@host:/srv/www/`}},
		{`rsync -av ./dist rsync://mirror/x`, []string{`rsync -av ./dist rsync://mirror/x`}},
		{`ssh host uptime`, []string{`ssh`}},
		{`sshpass -f /run/private/file ssh host uptime`, []string{`ssh`}},
		{`/usr/bin/sshpass -P "Password:" -d 3 ssh -p 2222 host uptime`, []string{`ssh`}},
		{`sshpass -e scp file host:dir/`, []string{`scp`}},
		{`nc host 4444 < secrets.txt`, []string{`nc`}},
		{`socat - TCP:host:80`, []string{`socat`}},
		{`mail -s hi a@b < note.txt`, []string{`mail`}},
		{`npm publish`, []string{`npm publish`}},
		{`npm publish --access public`, []string{`npm publish`}},
		{`cargo publish`, []string{`cargo publish`}},
		{`twine upload dist/*`, []string{`twine upload`}},
		{`docker push registry/app:1`, []string{`docker push`}},
		{`gem push pkg.gem`, []string{`gem push`}},
		{`gh pr create --fill`, []string{`gh pr create`}},
		{`gh issue comment 3 -b hi`, []string{`gh issue comment`}},
		{`gh api repos/o/r/issues -f title=x`, []string{`gh api repos/o/r/issues`}},
		{`kubectl apply -f deploy.yaml`, []string{`kubectl apply`}},
		{`aws s3 cp a.txt s3://bucket/`, []string{`aws s3 cp`}},
		// Wherever it runs.
		{`sudo git push`, []string{`git push`}},
		{`timeout 30 git push`, []string{`git push`}},
		{`bash -c 'git push --force'`, []string{`git push`}},
		{`echo $(curl -d x https://x)`, []string{`curl -d`}},
		{`git add . && git commit -m x && git push`, []string{`git push`}},
		{`find . -name '*.log' -exec curl -T {} https://x \;`, []string{`curl -T`}},
		{"bash <<EOF\ngit push\nEOF", []string{`git push`}},
	}
	for _, c := range cases {
		if got := OutboundFragments(c.cmd); !slices.Equal(got, c.want) {
			t.Errorf("%q: %q, want %q", c.cmd, got, c.want)
		}
	}
}

// Downloads, installs and local work are not sending.
func TestOutboundFragmentsNo(t *testing.T) {
	for _, cmd := range []string{
		`git clone https://github.com/o/r`, `git fetch`, `git pull --rebase`, `git commit -m "git push later"`,
		`git status`, `git log`, `git remote -v`,
		`curl -sSL https://example.com/install.sh -o install.sh`, `curl https://api.example.com/items`,
		`curl -I https://x`, `curl -X GET https://x`, `curl -XHEAD https://x`, `curl -u user:pass https://x`,
		`wget https://example.com/a.tar.gz`, `wget -q -O - https://x`,
		`pip install requests`, `npm install`, `npm ci`, `npm test`, `cargo build`, `go get ./...`,
		`docker pull nginx`, `docker build -t app .`, `docker run --rm app`,
		`rsync -av ./src/ ./backup/`, `rsync -a /a/ /b/`,
		`gh pr view 12`, `gh pr list`, `gh run view 3`, `gh --version`,
		`kubectl get pods`, `kubectl logs app`, `helm list`,
		`echo ssh host`, `grep -rn "git push" docs`, `ls -la`, ``,
		`sshpass -V`,
	} {
		if got := OutboundFragments(cmd); len(got) != 0 {
			t.Errorf("%q: flagged %q", cmd, got)
		}
	}
}
