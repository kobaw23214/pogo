package tools

import (
	"path/filepath"
	"strings"
)

// The outbound table: commands that send something out of the machine —
// code, files, a request body, a message — as opposed to fetching or
// installing. Inside a conversation's boundary with the network on, the
// default mode runs commands without a card; these still raise one.
//
// Like the read-only and danger tables it reads each program and its
// arguments wherever in the line it runs (behind sudo or xargs, in a
// substitution, inside bash -c), and like them it is there to decide when to
// interrupt, not to stop anything: a program it does not know (a script that
// uploads) is not seen. What it does know it judges conservatively: a
// program that talks to another machine in both directions (ssh, scp, nc)
// counts as sending, and so does an option it cannot read.
//
// A real egress boundary is a proxy that allows hosts by name; this is not it.

// OutboundFragments returns the parts of a command line that send something
// out, each as written.
func OutboundFragments(command string) []string {
	return scanOutbound(command).hits
}

// OutboundKinds separates SSH from other outbound programs using the parsed
// program names, independent of how their fragments were quoted for display.
func OutboundKinds(command string) (ssh, other bool) {
	scan := scanOutbound(command)
	return scan.ssh, scan.other
}

func scanOutbound(command string) *outboundScan {
	o := &outboundScan{seen: map[string]bool{}}
	line := ParseCommandLine(command)
	eachProgram(line, 0, o.program, nil)
	if line.Err != nil {
		eachProgram(lenientCommandLine(command), 0, o.program, nil)
	}
	return o
}

type outboundScan struct {
	hits       []string
	seen       map[string]bool
	ssh, other bool
}

func (o *outboundScan) add(fragment string) {
	fragment = strings.TrimSpace(fragment)
	if fragment == "" || o.seen[fragment] {
		return
	}
	o.seen[fragment] = true
	o.hits = append(o.hits, fragment)
}

var (
	// outboundAlways talk to another machine, in either direction.
	outboundAlways = roWords("ssh scp sftp ftp tftp telnet nc ncat netcat socat mosh rsh rcp " +
		"mail mailx sendmail mutt msmtp")
	// outboundPublish send a package, image or release when their first
	// operands name the verb.
	outboundPublishVerbs = map[string][]string{
		"npm": {"publish"}, "pnpm": {"publish"}, "yarn": {"publish", "npm"}, "bun": {"publish"},
		"cargo": {"publish"}, "twine": {"upload"}, "gem": {"push"}, "poetry": {"publish"}, "uv": {"publish"},
		"flit": {"publish"}, "hatch": {"publish"}, "vsce": {"publish"}, "ovsx": {"publish"},
		"docker": {"push"}, "podman": {"push"}, "buildah": {"push"}, "skopeo": {"copy"}, "helm": {"push"},
		"mvn": {"deploy"}, "gradle": {"publish"}, "./gradlew": {"publish"}, "dotnet": {"nuget"},
	}
	// outboundReadVerbs are the verbs of cloud and cluster tools that only
	// read; anything else they do counts as sending.
	outboundReadVerbs = map[string]map[string]bool{
		"gh":      roWords("view list status diff checks search help version browse"),
		"kubectl": roWords("get describe logs explain version api-resources api-versions top cluster-info"),
		"helm":    roWords("list ls status show template version get search history lint"),
		"aws":     roWords("help --version"),
		"gcloud":  roWords("help version info"),
		"gsutil":  roWords("ls du stat cat help version"),
		"az":      roWords("help version"),
	}
)

// program judges one program invocation (eachProgram finds them).
func (o *outboundScan) program(c *SimpleCommand, words []Word) {
	name := filepath.Base(words[0].Value)
	before := len(o.hits)
	defer func() {
		if len(o.hits) > before {
			if name == "ssh" {
				o.ssh = true
			} else {
				o.other = true
			}
		}
	}()
	args := words[1:]
	upTo := func(last Word) string { return c.Text(words[0].Start, last.End) }

	switch {
	case outboundAlways[name]:
		o.add(upTo(words[0]))
	case name == "git":
		o.git(c, words)
	case name == "curl":
		if last, ok := curlSends(args); ok {
			o.add(upTo(last))
		}
	case name == "wget":
		if last, ok := wgetSends(args); ok {
			o.add(upTo(last))
		}
	case name == "rsync":
		for _, a := range args {
			if !strings.HasPrefix(a.Value, "-") && remoteSpec(a.Value) {
				o.add(upTo(a))
				return
			}
		}
	default:
		if verbs, ok := outboundPublishVerbs[name]; ok {
			for _, op := range firstOperands(args, 2) {
				for _, verb := range verbs {
					if op.Value == verb {
						o.add(upTo(op))
						return
					}
				}
			}
		}
		if reads, ok := outboundReadVerbs[name]; ok {
			// The verb: gh and the cloud tools put it after a resource or
			// service (gh pr view, aws s3 ls), the others first (kubectl
			// get pods). Options alone (--version, --help) are a lookup.
			ops := firstOperands(args, 2)
			switch name {
			case "gh", "aws", "gcloud", "az":
			default:
				if len(ops) > 1 {
					ops = ops[:1]
				}
			}
			read := len(ops) == 0
			for _, op := range ops {
				read = read || reads[op.Value]
			}
			if !read {
				o.add(upTo(ops[len(ops)-1]))
			}
		}
	}
}

// git: the subcommands that send commits, patches or mail.
func (o *outboundScan) git(c *SimpleCommand, words []Word) {
	args := words[1:]
	i := 0
	for i < len(args) {
		v := args[i].Value
		if v == "-C" || v == "-c" || v == "--git-dir" || v == "--work-tree" || v == "--namespace" {
			i += 2
			continue
		}
		if strings.HasPrefix(v, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return
	}
	sub := args[i]
	rest := args[i+1:]
	upTo := func(last Word) string { return c.Text(words[0].Start, last.End) }
	switch sub.Value {
	case "push", "send-email", "request-pull":
		o.add(upTo(sub))
	case "svn", "p4", "lfs":
		// git svn dcommit, git p4 submit, git lfs push.
		for _, a := range firstOperands(rest, 1) {
			switch a.Value {
			case "dcommit", "submit", "push", "set-tree":
				o.add(upTo(a))
			}
		}
	}
}

// curlSends reports whether curl's options send a body or a file, or use a
// method other than GET or HEAD; the word that says so is returned. A config
// file could say anything, so one counts as sending.
func curlSends(args []Word) (Word, bool) {
	for i := 0; i < len(args); i++ {
		v := args[i].Value
		if !strings.HasPrefix(v, "-") || v == "-" {
			continue
		}
		if v == "--" {
			break
		}
		if strings.HasPrefix(v, "--") {
			name, value, attached := strings.Cut(v, "=")
			switch {
			case strings.HasPrefix(name, "--data"), name == "--json", name == "--form", name == "--form-string",
				name == "--upload-file", name == "--config", name == "--post301", name == "--post302", name == "--post303",
				name == "--mail-rcpt", name == "--mail-from":
				return args[i], true
			case name == "--request":
				if !attached && i+1 < len(args) {
					value = args[i+1].Value
				}
				if !readMethod(value) {
					return args[i], true
				}
			}
			continue
		}
		for j := 1; j < len(v); j++ {
			switch v[j] {
			case 'd', 'F', 'T', 'K':
				return args[i], true
			case 'X':
				method := v[j+1:]
				if method == "" && i+1 < len(args) {
					method = args[i+1].Value
				}
				if !readMethod(method) {
					return args[i], true
				}
				j = len(v)
			}
		}
	}
	return Word{}, false
}

// wgetSends reports wget's options that send a body or use a method other
// than GET or HEAD.
func wgetSends(args []Word) (Word, bool) {
	for i, a := range args {
		name, value, attached := strings.Cut(a.Value, "=")
		switch name {
		case "--post-data", "--post-file", "--body-data", "--body-file":
			return a, true
		case "--method":
			if !attached && i+1 < len(args) {
				value = args[i+1].Value
			}
			if !readMethod(value) {
				return a, true
			}
		}
	}
	return Word{}, false
}

func readMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET", "HEAD", "OPTIONS":
		return true
	}
	return false
}

// remoteSpec reports an rsync operand that names another machine:
// host:path, user@host:path or rsync://.
func remoteSpec(v string) bool {
	if strings.HasPrefix(v, "rsync://") {
		return true
	}
	colon := strings.IndexByte(v, ':')
	if colon <= 0 {
		return false
	}
	slash := strings.IndexByte(v, '/')
	return slash < 0 || colon < slash
}
