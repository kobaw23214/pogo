package tools

import (
	"slices"
	"strings"
	"testing"
)

// The plain chains: lines that are only simple commands joined by &&, ||, ;,
// | or newlines. Each row gives the argument vectors the parser must find, in
// order, and the operator after each.
func TestParseCommandLinePlainChains(t *testing.T) {
	cases := []struct {
		src  string
		want []string // "argv…  <next>" per command
	}{
		{`ls -la`, []string{`ls -la <>`}},
		{`git status && git diff --stat | head -20`, []string{`git status <&&>`, `git diff --stat <|>`, `head -20 <>`}},
		{`echo '检查运行环境' && uname -sm && sleep 2 && ls -la`, []string{`echo 检查运行环境 <&&>`, `uname -sm <&&>`, `sleep 2 <&&>`, `ls -la <>`}},
		{`ls 2>/dev/null || echo none`, []string{`ls <||>`, `echo none <>`}},
		{`grep -rn "foo bar" src 2>&1 | head -5`, []string{`grep -rn foo·bar src <|>`, `head -5 <>`}},
		{"ls;pwd\nls -l # comment; touch x", []string{`ls <;>`, "pwd <\n>", `ls -l <>`}},
		{`echo a\ b 'c d' "e f"`, []string{`echo a·b c·d e·f <>`}},
		{`git log --format='%H %s' -n 5`, []string{`git log --format=%H·%s -n 5 <>`}},
		{`time ls`, []string{`ls <>`}},
		{`! grep -q x f`, []string{`grep -q x f <>`}},
		{`echo hi > /dev/null 2>&1 < /dev/null`, []string{`echo hi <>`}},
		{`ls &> /dev/null`, []string{`ls <>`}},
		{`cmd >&2`, []string{`cmd <>`}},
		{`cat file |& head`, []string{`cat file <|&>`, `head <>`}},
		{`sed -n '1,5p' file.txt`, []string{`sed -n 1,5p file.txt <>`}},
		{`awk '{print $1}' file`, []string{`awk {print·$1} file <>`}},
		{`echo '$LITERAL' \$ALSO "a\"b"`, []string{`echo $LITERAL $ALSO a"b <>`}},
		{`find . -name '*.go' -exec wc -l {} \;`, []string{`find . -name *.go -exec wc -l {} ; <>`}},
		{`bash -c 'touch "$HOME/x"'`, []string{`bash -c touch·"$HOME/x" <>`}},
		{`[ -f go.mod ] && cat go.mod`, []string{`[ -f go.mod ] <&&>`, `cat go.mod <>`}},
		{"ls \\\n  -la", []string{`ls -la <>`}},
	}
	for _, c := range cases {
		line := ParseCommandLine(c.src)
		if !line.PlainChain() {
			t.Errorf("%q: not a plain chain (kinds %v, err %v)", c.src, line.Kinds(), line.Err)
			continue
		}
		var got []string
		for _, cmd := range line.Commands {
			var words []string
			for _, w := range cmd.Words {
				words = append(words, strings.ReplaceAll(w.Value, " ", "·"))
			}
			got = append(got, strings.Join(words, " ")+" <"+cmd.Next+">")
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q:\n got %q\nwant %q", c.src, got, c.want)
		}
		for i, cmd := range line.Commands {
			if want := i > 0 && (line.Commands[i-1].Next == "|" || line.Commands[i-1].Next == "|&"); cmd.Piped != want {
				t.Errorf("%q: command %d piped=%v", c.src, i, cmd.Piped)
			}
		}
	}
}

// The "cannot be split" table. Every line here must report exactly these
// kinds, and none of them is a plain chain.
func TestParseCommandLineUnsplitKinds(t *testing.T) {
	sub, flow, group, bg := UnsplitSubstitution, UnsplitControlFlow, UnsplitGrouping, UnsplitBackground
	here, redir, exp, assign, syntax := UnsplitHereDoc, UnsplitRedirect, UnsplitExpansion, UnsplitAssignment, UnsplitSyntax
	cases := []struct {
		src  string
		want []UnsplitKind
	}{
		// Substitution: another command runs inside this one.
		{`echo $(touch marker)`, []UnsplitKind{sub}},
		{"echo `touch marker`", []UnsplitKind{sub}},
		{`diff <(sort a) <(sort b)`, []UnsplitKind{sub}},
		{`tee >(wc -l)`, []UnsplitKind{sub}},
		{`echo "a $(echo "nested $(echo deep)") b"`, []UnsplitKind{sub}},
		{`echo ${x:-$(touch y)}`, []UnsplitKind{sub, exp}},
		{`echo $((1 + $(echo 2)))`, []UnsplitKind{sub, exp}},
		// Control flow.
		{`if [ -f x ]; then touch y; fi`, []UnsplitKind{flow}},
		{`for f in a b; do wc -l f; done`, []UnsplitKind{flow}},
		{`for ((i=0;i<3;i++)); do echo hi; done`, []UnsplitKind{flow}},
		{`while true; do sleep 1; done`, []UnsplitKind{flow}},
		{`until false; do sleep 1; done`, []UnsplitKind{flow}},
		// The * of a case pattern counts as a glob; the line is not plain either way.
		{`case a in a|b) echo one ;; *) touch z ;; esac`, []UnsplitKind{flow, exp}},
		{`[[ -f a && -d b ]] && echo ok`, []UnsplitKind{flow}},
		{`((i++)); echo done`, []UnsplitKind{flow}},
		{`ls | while read f; do echo f; done`, []UnsplitKind{flow}},
		{`function f { touch /tmp/x; }; f`, []UnsplitKind{flow, group}},
		{`g() { touch /tmp/y; }`, []UnsplitKind{flow, group}},
		{`coproc cat`, []UnsplitKind{flow}},
		// Grouping.
		{`(cd sub && ls)`, []UnsplitKind{group}},
		{`{ ls; pwd; }`, []UnsplitKind{group}},
		{`(ls) > out`, []UnsplitKind{group, redir}},
		// Background.
		{`sleep 5 &`, []UnsplitKind{bg}},
		{`sleep 5 & ls`, []UnsplitKind{bg}},
		// Here-documents and here-strings.
		{"cat <<EOF\nhello\nEOF", []UnsplitKind{here}},
		{"cat <<'EOF'\n$(touch x)\nEOF", []UnsplitKind{here}},
		{"cat <<-EOF\n\thi\n\tEOF", []UnsplitKind{here}},
		{"cat <<EOF > out.txt\nhello $(whoami)\nEOF", []UnsplitKind{here, redir, sub}},
		{`grep x <<< "a x b"`, []UnsplitKind{here}},
		// Redirection to or from a file.
		{`cat a.txt > b.txt`, []UnsplitKind{redir}},
		{`echo x >> log`, []UnsplitKind{redir}},
		{`ls >| out`, []UnsplitKind{redir}},
		{`ls &> out.txt`, []UnsplitKind{redir}},
		{`ls &>> out.txt`, []UnsplitKind{redir}},
		{`ls 2> err.txt`, []UnsplitKind{redir}},
		{`cmd >& out.txt`, []UnsplitKind{redir}},
		{`wc -l < a.txt`, []UnsplitKind{redir}},
		{`cat 3<> a.txt`, []UnsplitKind{redir}},
		{`exec 3< a.txt`, []UnsplitKind{redir}},
		// Expansion: the program does not get what is written.
		{`echo $HOME`, []UnsplitKind{exp}},
		{`echo "$USER"`, []UnsplitKind{exp}},
		{`echo ${a[0]}`, []UnsplitKind{exp}},
		{`echo $((1+2))`, []UnsplitKind{exp}},
		{`echo $'a\nb'`, []UnsplitKind{exp}},
		{`echo $1 $? $$`, []UnsplitKind{exp}},
		{`ls *.go`, []UnsplitKind{exp}},
		{`cat src/?.go`, []UnsplitKind{exp}},
		{`cat [ab].txt`, []UnsplitKind{exp}},
		{`echo {a,b}`, []UnsplitKind{exp}},
		{`echo {1..3}`, []UnsplitKind{exp}},
		{`cat ~/x`, []UnsplitKind{exp}},
		// Assignment.
		{`FOO=bar make test`, []UnsplitKind{assign}},
		{`x=1; echo hi`, []UnsplitKind{assign}},
		{`a=(1 2 3)`, []UnsplitKind{assign}},
		{`PATH=. ls`, []UnsplitKind{assign}},
		{`x=$((1+2)); echo $x`, []UnsplitKind{exp, assign}},
		// Text this parser could not read.
		{`echo "unterminated`, []UnsplitKind{syntax}},
		{`echo 'unterminated`, []UnsplitKind{syntax}},
		{`echo $(unclosed`, []UnsplitKind{sub, syntax}},
		{"echo `unclosed", []UnsplitKind{sub, syntax}},
		{`echo ) stray`, []UnsplitKind{syntax}},
		{`echo a;;b`, []UnsplitKind{syntax}},
		{`ls >`, []UnsplitKind{syntax}},
	}
	for _, c := range cases {
		line := ParseCommandLine(c.src)
		if line.PlainChain() {
			t.Errorf("%q: read as a plain chain", c.src)
		}
		got := line.Kinds()
		slices.Sort(got)
		want := slices.Clone(c.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%q: kinds %v, want %v", c.src, line.Kinds(), c.want)
		}
	}
}

// Commands nested in substitutions, groups, function bodies and backticks are
// all in the line, so the danger table sees them.
func TestParseCommandLineFindsNestedCommands(t *testing.T) {
	cases := map[string][]string{
		`echo $(rm -rf x)`:                    {"echo", "rm"},
		"echo `rm -rf x`":                     {"echo", "rm"},
		`if true; then rm -rf y; fi`:          {"true", "rm"},
		`function f { rm x; }; f`:             {"rm", "f"},
		`(cd a && rm b)`:                      {"cd", "rm"},
		`diff <(sort a) <(sort b)`:            {"diff", "sort", "sort"},
		"cat <<EOF\n$(rm -rf z)\nEOF":         {"cat", "rm"},
		`echo "$(echo "$(rm -rf deep)")"`:     {"echo", "echo", "rm"},
		`case x in *) rm -rf c ;; esac`:       {"rm"},
		`for f in a; do rm "$f"; done`:        {"rm"},
		`x=$(rm -rf a)`:                       {"rm"},
		`[[ -n $(rm -rf a) ]]`:                {"rm"},
		`ls | while read f; do rm "$f"; done`: {"ls", "read", "rm"},
	}
	for src, want := range cases {
		var got []string
		for _, c := range ParseCommandLine(src).Commands {
			if n := c.Name(); n != "" {
				got = append(got, n)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: commands %v, want %v", src, got, want)
		}
	}
}

// Hostile input must end, and must not be read as a plain chain.
func TestParseCommandLineTerminatesOnHostileInput(t *testing.T) {
	for _, src := range []string{
		strings.Repeat("$(", 200) + "ls",
		strings.Repeat("(", 500),
		strings.Repeat("`", 301),
		strings.Repeat("{ ", 300),
		"case x in " + strings.Repeat("a) ", 200),
		"for ((" + strings.Repeat(";", 100),
		strings.Repeat("\"$(", 100),
		"cat <<EOF",
		"$((",
		"${",
	} {
		if ParseCommandLine(src).PlainChain() {
			t.Errorf("%.30q…: read as a plain chain", src)
		}
	}
}
