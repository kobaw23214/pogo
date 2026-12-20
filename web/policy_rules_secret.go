package web

// A rule never keeps a credential.
//
// A rule is kept on disk and outlives the conversation, and an exact one is
// the command line character for character. A command that carries a
// credential (curl -H "Authorization: Bearer …", git clone
// https://user:token@…, GITHUB_TOKEN=… gh …, --password …) would leave the
// credential in the rules file for as long as the rule stays, and show it in
// the list of rules. So such a rule is not saved: the card does not offer it,
// an answer that asks for it anyway is kept for this conversation only (as
// for any rule that cannot be saved), and the endpoint refuses it. Claude
// Code does the same since 2026-11-12: an "always allow" that looks like it
// holds a secret lasts for the session only.
//
// What counts as a credential is, first, what the settings pages already
// hide (secretmask.go): an argument that carries one by its name or its place
// — a flag named for one, with its value attached or after it; a header named
// for one; a URL's password or credential query parameter; NAME=value with a
// credential's name — and the two common places a name does not give away:
// curl's -u user:password and mysql's -pPASSWORD. Second, a value shaped like
// a key of a well-known kind, wherever it sits (tokenShapes). The test is
// wide on purpose: a rule not saved costs a card in a later conversation, a
// credential saved cannot be taken back from the copies that have it.

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yosukeno/pogo/tools"
)

// tokenShapes are what keys of well-known kinds look like.
var tokenShapes = []*regexp.Regexp{
	regexp.MustCompile(`sk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}`),                            // OpenAI, Anthropic, DeepSeek, Kimi, DashScope
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}`),                                    // GitHub
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{30,}`),                                  // GitHub, fine-grained
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`),                                      // GitLab
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),                                  // Slack
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),                                   // AWS access key id
	regexp.MustCompile(`\bLTAI[0-9A-Za-z]{12,}`),                                          // Alibaba Cloud AccessKey id
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`),                                         // Google API key
	regexp.MustCompile(`\b[0-9a-f]{32}\.[0-9A-Za-z]{16}\b`),                               // Zhipu (GLM) API key
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), // a JWT
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
}

func tokenShaped(text string) bool {
	for _, re := range tokenShapes {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// mysqlPrograms take the password attached to -p.
var mysqlPrograms = map[string]bool{
	"mysql": true, "mysqldump": true, "mysqladmin": true, "mysqlimport": true, "mysqlshow": true,
	"mariadb": true, "mariadb-dump": true, "mariadb-admin": true,
}

// commandCarriesSecret reports a command line that carries a credential.
func commandCarriesSecret(command string) bool {
	if tokenShaped(command) {
		return true
	}
	line := tools.ParseCommandLine(command)
	for _, c := range line.Commands {
		words := make([]string, 0, len(c.Assigns)+len(c.Words))
		for _, w := range c.Assigns {
			words = append(words, w.Value)
		}
		for _, w := range c.Words {
			words = append(words, w.Value)
		}
		if wordsCarrySecret(filepath.Base(c.Name()), words) {
			return true
		}
	}
	if line.Err != nil || len(line.Commands) == 0 {
		// Text the parser could not finish: its words, quotes and all.
		fields := strings.Fields(command)
		if len(fields) > 0 && wordsCarrySecret(filepath.Base(fields[0]), fields) {
			return true
		}
	}
	return false
}

// wordsCarrySecret judges one command's words; program is its name.
func wordsCarrySecret(program string, words []string) bool {
	if _, hidden := maskArgs(words); hidden {
		return true
	}
	for i, w := range words {
		switch {
		case filepath.Base(w) == "sshpass" && sshpassPassword(words[i+1:]):
			return true
		case addressCarriesPassword(w):
			// psql postgresql://app:pw@db/app, redis-cli -u redis://:pw@cache,
			// DATABASE_URL=postgres://…, curl app:pw@host/…: maskArgs knows a
			// password in an address after http:// and https:// only.
			return true
		case innerHeaderCarriesSecret(w):
			// git -c http.extraHeader="Authorization: Bearer …": a header
			// written out as a setting's value.
			return true
		case strings.HasPrefix(w, "-") && innerAssignmentCarriesSecret(w):
			// --from-literal=password=…, --build-arg=API_TOKEN=…: NAME=value
			// as an option's value.
			return true
		case program == "curl" && (w == "-u" || w == "--user") && i+1 < len(words):
			if userPassword(words[i+1]) {
				return true
			}
		case program == "curl" && (strings.HasPrefix(w, "--user=") || strings.HasPrefix(w, "-u") && len(w) > 2):
			if userPassword(strings.TrimPrefix(strings.TrimPrefix(w, "--user="), "-u")) {
				return true
			}
		case mysqlPrograms[program] && strings.HasPrefix(w, "-p") && len(w) > 2 && !strings.HasPrefix(w, "--"):
			if !referenceOnly(w[2:]) {
				return true
			}
		}
	}
	return false
}

// Only inspect the wrapper's own flags. The -p following ssh is a port.
func sshpassPassword(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "--" {
			break
		}
		opt := strings.TrimLeft(arg[1:], "v")
		if strings.HasPrefix(opt, "p") {
			// Both -pVALUE and -p VALUE carry the password.
			return true
		}
		if opt == "f" || opt == "d" || opt == "P" {
			i++
		}
	}
	return false
}

// innerAssignmentCarriesSecret reports an option whose value is NAME=value
// with a credential's name and a value that is not only a reference.
func innerAssignmentCarriesSecret(option string) bool {
	_, value, ok := strings.Cut(option, "=")
	if !ok {
		return false
	}
	m := argAssignRE.FindStringSubmatch(value)
	return m != nil && (argCredNameRE.MatchString(m[1]) || sensitiveKey(m[1])) && m[2] != "" && !referenceOnly(m[2])
}

var (
	// schemePasswordRE is an address's password after any scheme:
	// postgres://app:pw@db, redis://:pw@cache, mongodb+srv://…, ssh://….
	schemePasswordRE = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s/:@]*:([^\s/@]+)@`)
	// schemelessPasswordRE is one with no scheme, a word or a value that
	// starts user:password@host and ends there or goes on with a path. Not
	// an image digest (nginx:1.25@sha256:…, where a non-number follows the
	// "host"), not git@host:path (no password before the @).
	schemelessPasswordRE = regexp.MustCompile(`^[^\s/:@=]+:([^\s/@]+)@[A-Za-z0-9][A-Za-z0-9.-]*(?::[0-9]+)?(?:/|$)`)
)

// addressCarriesPassword reports a word that holds an address with a
// password in it, the word itself or the value of NAME=… or --option=….
func addressCarriesPassword(word string) bool {
	for _, m := range schemePasswordRE.FindAllStringSubmatch(word, -1) {
		if !referenceOnly(m[1]) {
			return true
		}
	}
	values := []string{word}
	if _, value, ok := strings.Cut(word, "="); ok {
		values = append(values, value)
	}
	for _, v := range values {
		if m := schemelessPasswordRE.FindStringSubmatch(v); m != nil && !referenceOnly(m[1]) {
			return true
		}
	}
	return false
}

// innerHeaderCarriesSecret reports NAME=Header: value with a credential's
// header and a value that is not only a reference.
func innerHeaderCarriesSecret(word string) bool {
	_, value, ok := strings.Cut(word, "=")
	if !ok {
		return false
	}
	m := argHeaderRE.FindStringSubmatch(value)
	return m != nil && sensitiveName(m[1]) && m[3] != "" && !referenceOnly(m[3])
}

// userPassword reports user:password with a password in it.
func userPassword(v string) bool {
	user, password, ok := strings.Cut(v, ":")
	return ok && user != "" && password != "" && !referenceOnly(password)
}

// specCarriesSecret reports a rule that would keep a credential.
func specCarriesSecret(spec RuleSpec) bool {
	switch spec.Kind {
	case RuleExact:
		return commandCarriesSecret(spec.Command) || tokenShaped(spec.Workdir)
	case RulePrefix:
		// A prefix's words may hold one too: curl app:pw@host is offered
		// as "every curl app:pw@host … command".
		return tokenShaped(strings.Join(spec.Prefix, " ")) ||
			(len(spec.Prefix) > 0 && wordsCarrySecret(filepath.Base(spec.Prefix[0]), spec.Prefix))
	}
	return false
}
