package tools

import (
	"net/netip"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/addrscan"
)

// The fetch table: commands that bring what another machine serves into
// their own output, where the model reads it — a page, an API's answer, an
// issue somebody else wrote. A conversation that ran one has read content
// from outside it, exactly as one that used web_fetch has, and is treated
// the same afterwards (web/external_input.go).
//
// It is short on purpose. What is listed are the programs whose output is
// another party's words: the HTTP clients and the text browsers, and the
// command-line clients of the code hosts, whose every verb prints issues,
// reviews and comments other people wrote. What is not listed is what
// brings files rather than words (git clone and pull, the package managers):
// counting those would mark nearly every conversation that builds anything,
// and a mark every conversation carries says nothing.
//
// A request that goes only to this machine is not a fetch: `curl
// localhost:3000/health` reads the conversation's own server.
//
// Like the other tables it reads the programs a line runs, wherever in the
// line they run, and it is there to decide when a card comes up, not to stop
// anything: a script that fetches, or an interpreter told to, is not seen.

// FetchFragments returns the parts of a command line that fetch from another
// machine, each as written.
func FetchFragments(command string) []string {
	if !mentionsFetcher(command) {
		return nil
	}
	f := &fetchScan{seen: map[string]bool{}}
	line := ParseCommandLine(command)
	eachProgram(line, 0, f.program, nil)
	if line.Err != nil {
		// As the other tables: text the parser could not finish is read
		// again the crude way rather than not at all.
		eachProgram(lenientCommandLine(command), 0, f.program, nil)
	}
	return f.hits
}

var (
	// fetchClients print, or save, what a URL serves.
	fetchClients = roWords("curl wget fetch http https xh lynx w3m links links2 elinks")
	// fetchForges are the code hosts' own clients. Every verb of theirs asks
	// the host, except the ones below, which are about the client itself.
	fetchForges      = roWords("gh glab")
	fetchForgeLocal  = roWords("help version completion config alias auth extension")
	fetchInfoOptions = roWords("-h --help -V --version -M --manual")
)

// mentionsFetcher is the cheap question asked before a line is parsed: no
// name on the list is written in it anywhere, so nothing on the list runs.
func mentionsFetcher(command string) bool {
	for name := range fetchClients {
		if strings.Contains(command, name) {
			return true
		}
	}
	for name := range fetchForges {
		if strings.Contains(command, name) {
			return true
		}
	}
	return false
}

type fetchScan struct {
	hits []string
	seen map[string]bool
}

// program judges one program invocation (eachProgram finds them).
func (f *fetchScan) program(c *SimpleCommand, words []Word) {
	name := filepath.Base(words[0].Value)
	args := words[1:]
	last := words[0]
	switch {
	case fetchClients[name]:
		if fetchAsksNothing(args) || fetchStaysHere(args) {
			return
		}
		last = words[len(words)-1]
	case fetchForges[name]:
		ops := firstOperands(args, 1)
		if len(ops) == 0 || fetchForgeLocal[ops[0].Value] {
			return
		}
		last = ops[0]
	default:
		return
	}
	fragment := strings.TrimSpace(c.Text(words[0].Start, last.End))
	if fragment == "" || f.seen[fragment] {
		return
	}
	f.seen[fragment] = true
	f.hits = append(f.hits, fragment)
}

// fetchAsksNothing reports a client run for its own help or version.
func fetchAsksNothing(args []Word) bool {
	for _, a := range args {
		if !fetchInfoOptions[a.Value] {
			return false
		}
	}
	return true
}

// fetchStaysHere reports a request that names somewhere to go and names only
// this machine: every address written in its arguments is a loopback one. An
// argument the shell expands could be any address, and a line that names none
// (the URL is in a variable, or a config file) is not known to stay.
func fetchStaysHere(args []Word) bool {
	named := false
	for _, a := range args {
		if !a.Literal {
			return false
		}
		if a.Value == "localhost" {
			named = true
			continue
		}
		for _, found := range addrscan.Scan(a.Value) {
			host := found.Host()
			if host == "" {
				continue
			}
			if !loopbackHost(host) {
				return false
			}
			named = true
		}
	}
	return named
}

// loopbackHost reports a name or address that is this machine.
func loopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && (addr.IsLoopback() || addr.IsUnspecified())
}
