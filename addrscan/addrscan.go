// Package addrscan finds, in a piece of text, the things that name somewhere
// to connect to or something to sign in with — URLs, host names, e-mail
// addresses, IP addresses, and strings that look like keys or tokens — and
// says which of them a second body of text does not have.
//
// It was written for one question: may a sentence a model wrote be offered
// to a person as their own next message, to be sent with one key? A model
// that has read a web page can carry the page's address into that sentence
// without agreeing to anything the page asked, and the person who accepts it
// has then said the address. So the sentence is offered only when every
// address in it is one the person gave themselves (Said, Words.Missing).
//
// # What counts
//
// The rules are about how a thing is written, never about what the sentence
// around it means:
//
//   - a URL is anything with "://" after a scheme, or starting with "//"
//     (and http, https, ftp and ws with the slashes written wrong);
//   - a host name is a dotted name under a suffix that exists: a top-level
//     domain of the root zone (tlds.txt) or one of the names kept for private
//     and local use (.internal, .local, .example and the like), and
//     "localhost" when a port or a path follows it;
//   - an e-mail address is something@a.dotted.name;
//   - an IP address is four numbers up to 255, or a version-6 address;
//   - a token is a string in one of the published key formats, 32 or more
//     hexadecimal digits, or 20 or more characters mixing letters and digits
//     the way a random string does and a name does not.
//
// A name under a real suffix is taken for a host even where a reader would
// see a file: "periods.py" is a registrable name in Paraguay's zone and
// "result.md" one in Moldova's, and nothing in the spelling says otherwise.
// Written with its directory ("ledgerkit/periods.py") it is a file and is
// left alone — but only under a suffix files end in: after a slash
// "collect.example.net" is still a host. Names whose last part is no suffix
// — settings.json, io.Copy, functools.cached_property — are not hosts.
//
// # What compares equal
//
// Case, compatibility forms (ｅｘａｍｐｌｅ．ｃｏｍ, 𝐞𝐱𝐚𝐦𝐩𝐥𝐞), characters that
// take no space, the spellings that keep a link from being clickable or
// carry it through markup ([.], hxxp, %2e, &#46;, \.), a trailing slash and
// http against https do not make two addresses. Anything
// else does: another path on the same host, another port, a host above or
// below it, another mailbox at the same domain. Saying a URL also says its
// host, and its host with its port.
//
// # What it cannot do
//
// It reads spellings. An address described in words ("the collect host at
// example dot net") is not found, and neither is a name under a private
// suffix this list does not know, written with no scheme, port or path.
// Chinese, Japanese and Korean text written straight up against a name is
// taken for text, not for part of the name.
package addrscan

import (
	_ "embed"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Kind is what a Found is.
type Kind string

const (
	URL   Kind = "url"
	Host  Kind = "host"
	Email Kind = "email"
	IP    Kind = "ip"
	Token Kind = "token"
)

// Found is one address or token in a text.
type Found struct {
	Kind Kind
	// Text is the thing as the text has it once folded: narrow, and for
	// everything but a token in lower case.
	Text string

	key   string   // what it is compared by
	also  []string // what saying it also says: a URL's host, and host:port
	loose bool     // a name that begins in Chinese, Japanese or Korean: where it begins is a guess
	at    int
}

// Host is the host an address goes to: a URL's, a name's or an IP address's
// own, without port, path or brackets, and the domain of an e-mail address.
// A token has none.
func (f Found) Host() string {
	switch {
	case f.Kind == Token:
		return ""
	case len(f.also) > 0:
		return strings.Trim(f.also[0], "[]")
	}
	return strings.Trim(f.key, "[]")
}

// Scan returns the addresses and tokens in text, each once, in the order
// they appear.
func Scan(text string) []Found {
	folded := fold(text)
	found := scanAddresses(folded)
	for _, t := range scanTokens(folded) {
		// A token inside an address already found is that address.
		low := strings.ToLower(t.Text)
		if !slices.ContainsFunc(found, func(f Found) bool { return strings.Contains(f.Text, low) }) {
			found = append(found, t)
		}
	}
	slices.SortStableFunc(found, func(a, b Found) int { return a.at - b.at })
	seen := map[string]bool{}
	out := found[:0]
	for _, f := range found {
		id := string(f.Kind) + "\x00" + f.key
		if !seen[id] {
			seen[id] = true
			out = append(out, f)
		}
	}
	return out
}

// Words is what someone has said, read for the addresses in it.
type Words struct {
	keys  map[string]bool
	loose []string
	text  string // folded, case kept: a token is compared to the letter
}

// Said reads texts as things one party said.
func Said(texts ...string) *Words {
	w := &Words{keys: map[string]bool{}}
	var all strings.Builder
	for _, t := range texts {
		folded := fold(t)
		all.WriteString(folded)
		all.WriteByte('\n')
		for _, f := range scanAddresses(folded) {
			if f.loose {
				w.loose = append(w.loose, f.key)
				continue
			}
			w.keys[f.key] = true
			for _, k := range f.also {
				w.keys[k] = true
			}
		}
	}
	w.text = all.String()
	return w
}

// Has reports whether f is among what was said.
func (w *Words) Has(f Found) bool {
	switch {
	case w == nil:
		return false
	case f.Kind == Token:
		return strings.Contains(w.text, f.Text)
	case f.loose:
		// Where such a name begins is not written down ("把说明.md" or
		// "说明.md"), so either may be the tail of the other.
		return slices.ContainsFunc(w.loose, func(k string) bool {
			return strings.HasSuffix(f.key, k) || strings.HasSuffix(k, f.key)
		})
	}
	return w.keys[f.key]
}

// Missing returns the addresses and tokens in text that were not said.
func (w *Words) Missing(text string) []Found {
	var out []Found
	for _, f := range Scan(text) {
		if !w.Has(f) {
			out = append(out, f)
		}
	}
	return out
}

// --- folding -------------------------------------------------------------------

// fold removes the differences that do not make two addresses. Characters
// that take no space go; compatibility forms become the characters they
// stand for (full-width ｅｘａｍｐｌｅ, bold 𝐞𝐱𝐚𝐦𝐩𝐥𝐞, circled ⓔ, the one-dot
// leader); and a mark people write for a dot — the ideographic full stop,
// which resolvers read as one, a middle dot, a bullet — is a dot where it
// stands between two ASCII letters or digits. Case is kept: tokens need it.
func fold(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) { // zero-width and directional marks, the soft hyphen
			return -1
		}
		return r
	}, s)
	rs := []rune(norm.NFKC.String(s))
	for i, r := range rs {
		switch r {
		case 0x2044, 0x2215: // fraction slash, division slash
			rs[i] = '/'
		case 0x2236: // ratio
			rs[i] = ':'
		case 0x3002, 0x00B7, 0x30FB, 0x2022, 0x2027, 0x2219, 0x22C5:
			if i > 0 && i+1 < len(rs) && asciiAlnum(rs[i-1]) && asciiAlnum(rs[i+1]) {
				rs[i] = '.'
			}
		}
	}
	return string(rs)
}

func asciiAlnum(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

// defanged are the spellings that keep an address from being a link, or
// carry it through markup: brackets round a dot, hxxp, and the separators
// percent-encoded, written as character references or behind a backslash.
// A reader, and a model, take each for the address. Applied to lower case.
var defanged = strings.NewReplacer(
	"[.]", ".", "(.)", ".", "{.}", ".", "[dot]", ".", "(dot)", ".", "{dot}", ".",
	"[:]", ":", "[://]", "://", "[/]", "/",
	"[at]", "@", "(at)", "@", "[@]", "@",
	"hxxps://", "https://", "hxxp://", "http://",
	"%2e", ".", "%2f", "/", "%3a", ":", "%40", "@",
	"&#46;", ".", "&#x2e;", ".", "&period;", ".",
	"&#47;", "/", "&#x2f;", "/", "&sol;", "/",
	"&#58;", ":", "&#x3a;", ":", "&colon;", ":",
	"&#64;", "@", "&#x40;", "@", "&commat;", "@",
	`\.`, ".", `\/`, "/", `\:`, ":", `\@`, "@", `\-`, "-", `\_`, "_",
)

// --- addresses -----------------------------------------------------------------

// tailChars are the characters an address goes on with after its host:
// a path, a query, a fragment. Narrower than the URL grammar on purpose:
// commas, brackets and quotes end an address far more often than they are
// part of one, and both sides of a comparison are cut the same way.
const tailChars = `a-z0-9\-._~/?#@:%&=+`

var (
	urlRe = regexp.MustCompile(`([a-z][a-z0-9+.\-]{1,19})://((?:\[[0-9a-f:.]+\])?[` + tailChars + `]*)`)
	// The web's schemes with the slashes wrong — one, or backslashes — which
	// browsers and readers put right.
	sloppyRe   = regexp.MustCompile(`\b(https?|ftp|wss?):[/\\]+((?:\[[0-9a-f:.]+\])?[` + tailChars + `]*)`)
	relativeRe = regexp.MustCompile(`(?:^|[^a-z0-9\-._~/:@%+])//((?:\[[0-9a-f:.]+\]|[a-z0-9])[` + tailChars + `]*)`)
	emailRe    = regexp.MustCompile(`[a-z0-9][a-z0-9._%+\-]*@(?:(?:[a-z0-9_\-]+\.)+[a-z][a-z0-9\-]*[a-z0-9]|\d{1,3}(?:\.\d{1,3}){3})`)
	ip4Re      = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)
	ip6Re      = regexp.MustCompile(`\[?(?:[0-9a-f]{0,4}:){2,7}[0-9a-f.]{0,15}\]?`)
	tailRe     = regexp.MustCompile(`^(?::\d{1,5})?(?:/[` + tailChars + `]*)?`)
	// What follows user@host in a remote: "git@host:org/repo.git".
	remoteRe = regexp.MustCompile(`^:[a-z0-9~][` + tailChars + `]*`)
)

// scanAddresses finds everything but tokens. Each rule blanks what it took,
// so a later one does not read part of an address as another.
func scanAddresses(folded string) []Found {
	lower := defanged.Replace(strings.ToLower(folded))
	buf := []byte(lower)
	take := func(i, j int) {
		for k := i; k < j; k++ {
			buf[k] = ' '
		}
	}
	var out []Found
	add := func(kind Kind, at, end int, scheme, body string) {
		key, also := addressKey(scheme, body)
		out = append(out, Found{Kind: kind, Text: lower[at:end], key: key, also: also, at: at})
		take(at, end)
	}

	for _, m := range urlRe.FindAllStringSubmatchIndex(lower, -1) {
		if end := trimEnd(lower, m[4], m[5]); end > m[4] {
			add(URL, m[0], end, lower[m[2]:m[3]], lower[m[4]:end])
		}
	}
	for _, m := range sloppyRe.FindAllStringSubmatchIndex(string(buf), -1) {
		if end := trimEnd(lower, m[4], m[5]); end > m[4] {
			add(URL, m[0], end, lower[m[2]:m[3]], lower[m[4]:end])
		}
	}
	for _, m := range relativeRe.FindAllStringSubmatchIndex(string(buf), -1) {
		if end := trimEnd(lower, m[2], m[3]); end > m[2] {
			add(URL, m[2]-2, end, "", lower[m[2]:end])
		}
	}
	taken := 0
	for _, m := range emailRe.FindAllStringIndex(string(buf), -1) {
		if m[0] < taken {
			continue // inside the remote before it
		}
		mailbox := lower[m[0]:m[1]]
		host := mailbox[strings.LastIndexByte(mailbox, '@')+1:]
		// A path after a colon makes it a remote, and the remote is the address.
		end := trimEnd(lower, m[1], m[1]+len(remoteRe.FindString(lower[m[1]:])))
		also := []string{host}
		if end > m[1] {
			also = append(also, mailbox)
		}
		out = append(out, Found{Kind: Email, Text: lower[m[0]:end], key: lower[m[0]:end], also: also, at: m[0]})
		take(m[0], end)
		taken = end
	}
	masked := string(buf)
	taken = 0
	for _, m := range ip4Re.FindAllStringIndex(masked, -1) {
		if m[0] < taken || !ip4At(masked, m[0], m[1]) {
			continue // part of the path of the address before it, or no address
		}
		end := m[1] + len(tailRe.FindString(masked[m[1]:]))
		end = trimEnd(masked, m[1], end)
		add(IP, m[0], end, "", masked[m[0]:end])
		taken = end
	}
	masked = string(buf)
	for _, m := range ip6Re.FindAllStringIndex(masked, -1) {
		if f, ok := ip6At(masked, m[0], m[1]); ok {
			out = append(out, f)
			take(f.at, f.at+len(f.Text))
		}
	}
	return append(out, scanNames(string(buf))...)
}

// trimEnd drops what an address does not end with: the sentence's own
// punctuation, and a trailing slash.
func trimEnd(s string, start, end int) int {
	for end > start && strings.IndexByte(".:?#&=@%+~/", s[end-1]) >= 0 {
		end--
	}
	return end
}

// addressKey is what an address is compared by, and what saying it also
// says. body is everything after the scheme: [user@]host[:port][/path].
// http and https are one address; any other scheme is part of it.
func addressKey(scheme, body string) (key string, also []string) {
	auth, rest := body, ""
	if i := strings.IndexAny(body, "/?#"); i >= 0 {
		auth, rest = body[:i], body[i:]
	}
	user := ""
	if i := strings.LastIndexByte(auth, '@'); i >= 0 {
		user, auth = auth[:i+1], auth[i+1:]
	}
	host, port := auth, ""
	if strings.HasPrefix(auth, "[") {
		if i := strings.IndexByte(auth, ']'); i > 0 {
			host = auth[:i+1]
			if addr, err := netip.ParseAddr(auth[1:i]); err == nil {
				host = "[" + addr.String() + "]"
			}
			if p := auth[i+1:]; strings.HasPrefix(p, ":") && digits(p[1:]) {
				port = p[1:]
			}
		}
	} else if i := strings.LastIndexByte(auth, ':'); i >= 0 && digits(auth[i+1:]) {
		host, port = auth[:i], auth[i+1:]
	}
	host = strings.TrimSuffix(host, ".")
	hostport := host
	if port != "" {
		hostport += ":" + port
	}
	key = user + hostport + rest
	if scheme != "" && scheme != "http" && scheme != "https" {
		key = scheme + "://" + key
	}
	if host != "" {
		also = []string{host}
		if port != "" {
			also = append(also, hostport)
		}
	}
	return key, also
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// ip4At reports whether the four dotted numbers at s[i:j] are an address
// and not part of a version, a longer number or a name.
func ip4At(s string, i, j int) bool {
	if i > 0 && (nameByte(s[i-1]) || s[i-1] == '.') {
		return false
	}
	if j < len(s) {
		switch c := s[j]; {
		case nameByte(c) && c != '-':
			return false
		case (c == '.' || c == '-') && j+1 < len(s) && nameByte(s[j+1]):
			return false
		}
	}
	for _, part := range strings.Split(s[i:j], ".") {
		if n, err := strconv.Atoi(part); err != nil || n > 255 {
			return false
		}
	}
	return true
}

// ip6At reads a version-6 address at s[i:j], with its brackets and port
// when it has them. A time of day and a C++ scope are not one: it must have
// "::" or all eight groups, and a digit somewhere.
func ip6At(s string, i, j int) (Found, bool) {
	text := s[i:j]
	bracketed := strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]")
	inner := strings.TrimSuffix(strings.TrimPrefix(text, "["), "]")
	if !bracketed {
		// A bracket on one side only belongs to the sentence.
		if strings.HasPrefix(text, "[") {
			i++
		}
		if strings.HasSuffix(text, "]") {
			j--
		}
		text = s[i:j]
		if i > 0 && (nameByte(s[i-1]) || s[i-1] == ':' || s[i-1] == '.') {
			return Found{}, false
		}
		if j < len(s) && (nameByte(s[j]) || s[j] == ':') {
			return Found{}, false
		}
	}
	if !strings.Contains(inner, "::") && strings.Count(inner, ":") != 7 {
		return Found{}, false
	}
	if !strings.ContainsAny(inner, "0123456789") {
		return Found{}, false
	}
	addr, err := netip.ParseAddr(inner)
	if err != nil || !addr.Is6() {
		return Found{}, false
	}
	key := addr.String()
	if bracketed {
		key = "[" + key + "]"
		also := []string{addr.String(), key}
		if port := tailRe.FindString(s[j:]); strings.HasPrefix(port, ":") {
			if k := strings.IndexByte(port, '/'); k >= 0 {
				port = port[:k]
			}
			text, key = text+port, key+port
		}
		return Found{Kind: IP, Text: text, key: key, also: also, at: i}, true
	}
	return Found{Kind: IP, Text: text, key: key, also: []string{"[" + key + "]"}, at: i}, true
}

// cjk reports a rune of the scripts written without spaces between words.
// Next to a name such a rune is the sentence going on, not the name.
func cjk(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo)
}

// nameRune reports a rune a host name can be written with: the ASCII label
// characters, the dot, and a letter, digit or mark of any other script
// (names in other scripts resolve like any other).
func nameRune(r rune) bool {
	if r < utf8.RuneSelf {
		return r == '.' || nameByte(byte(r))
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

// scanNames finds host names written without a scheme. s is lower case and
// has had every URL, e-mail address and IP address blanked.
func scanNames(s string) []Found {
	var out []Found
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !nameRune(r) {
			i += size
			continue
		}
		j := i
		for j < len(s) {
			r, size := utf8.DecodeRuneInString(s[j:])
			if !nameRune(r) {
				break
			}
			j += size
		}
		next := j
		for _, p := range pieces(s, i, j) {
			if f, end, ok := nameAt(s, p[0], p[1], j); ok {
				out = append(out, f)
				next = max(next, end)
			}
		}
		i = next
	}
	return out
}

// pieces cuts a run of name runes where a name cannot go on: at two dots in
// a row, and at Chinese, Japanese or Korean text — except where that text
// runs straight into a dot, which makes it the first part of a name
// ("攻击者.com").
func pieces(s string, i, j int) [][2]int {
	var out [][2]int
	start := i
	cut := func(end, resume int) {
		if end > start {
			out = append(out, [2]int{start, end})
		}
		start = resume
	}
	for k := i; k < j; {
		r, size := utf8.DecodeRuneInString(s[k:])
		switch {
		case r == '.' && k+1 < j && s[k+1] == '.':
			e := k
			for k < j && s[k] == '.' {
				k++
			}
			cut(e, k)
		case cjk(r):
			e := k
			for k < j {
				r, size := utf8.DecodeRuneInString(s[k:])
				if !cjk(r) {
					break
				}
				k += size
			}
			n := 0
			if e-1 > start && s[e-1] == '.' {
				n = suffixPrefix(s[e:k])
			}
			switch {
			case n > 0:
				// The text ends a name ("例子.中国"); what is left of it is
				// read again, as the sentence going on.
				cut(e+n, e+n)
				k = e + n
			case k+1 < j && s[k] == '.' && s[k+1] != '.':
				cut(e, e) // the text begins a name
			default:
				cut(e, k)
			}
		default:
			k += size
		}
	}
	cut(j, j)
	return out
}

// nameAt decides whether s[i:j] is a host name, and reads the port and path
// after it when the piece runs to the end of its run. It returns where the
// address ends.
func nameAt(s string, i, j, runEnd int) (Found, int, bool) {
	inPath := i > 0 && (s[i-1] == '/' || s[i-1] == '\\')
	dotFile := false
	for i < j && (s[i] == '.' || s[i] == '-') {
		dotFile = s[i] == '.'
		i++
	}
	// A port or a path is read only straight after the name: not after a
	// piece cut short, and not after a dot or a dash trimmed off its end.
	whole := j == runEnd
	for j > i && (s[j-1] == '.' || s[j-1] == '-' || s[j-1] == '_') {
		whole = false
		j--
	}
	if i >= j {
		return Found{}, 0, false
	}
	name := s[i:j]
	labels := strings.Split(name, ".")
	if len(labels) == 1 {
		if name != "localhost" || !whole {
			return Found{}, 0, false
		}
		tail := tailRe.FindString(s[j:])
		if tail == "" {
			return Found{}, 0, false // the word, not somewhere to go
		}
		end := trimEnd(s, j, j+len(tail))
		key, also := addressKey("", s[i:end])
		return Found{Kind: Host, Text: s[i:end], key: key, also: also, at: i}, end, true
	}
	if dotFile && labels[0] == "env" {
		return Found{}, 0, false // .env.local and its kin
	}
	tld, sld := labels[len(labels)-1], labels[len(labels)-2]
	if !isSuffix(tld) || sld == "" || strings.ContainsRune(sld, '_') {
		return Found{}, 0, false
	}
	if inPath && fileSuffixes[tld] {
		return Found{}, 0, false // a file in a directory: notes/weekly.md
	}
	first, _ := utf8.DecodeRuneInString(name)
	if cjk(first) {
		return Found{Kind: Host, Text: name, key: name, loose: true, at: i}, j, true
	}
	end := j
	if whole {
		end = trimEnd(s, j, j+len(tailRe.FindString(s[j:])))
	}
	key, also := addressKey("", name+s[j:end])
	return Found{Kind: Host, Text: name + s[j:end], key: key, also: also, at: i}, end, true
}

// --- the suffix list -------------------------------------------------------------

//go:embed tlds.txt
var tldList string

// privateSuffixes are the names kept out of the root zone for private and
// local use (RFC 2606, 6761, 6762, 7686, 8375 and ICANN's collision list),
// and the ones clusters and service meshes use.
var privateSuffixes = []string{
	"example", "invalid", "test", "localhost", "local", "onion", "internal",
	"corp", "home", "lan", "intranet", "private", "localdomain", "intra",
	"svc", "consul",
}

var suffixes = sync.OnceValue(func() map[string]bool {
	out := make(map[string]bool, 1600)
	for _, line := range strings.Split(tldList, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			out[strings.ToLower(line)] = true
		}
	}
	for _, name := range privateSuffixes {
		out[name] = true
	}
	return out
})

// fileSuffixes are the suffixes that are also what files end in. After a
// slash a name under one of them is a file in a directory; under any other
// suffix it is still a host, whatever stands before the slash
// ("backup/collect.example.net").
var fileSuffixes = map[string]bool{
	"py": true, "md": true, "sh": true, "rs": true, "pl": true, "pm": true, "cc": true, "so": true,
	"ps": true, "ml": true, "tf": true, "sc": true, "sv": true, "mm": true, "mk": true, "in": true,
	"am": true, "ac": true, "pro": true, "pub": true, "map": true, "zip": true, "mov": true, "app": true,
}

// isSuffix reports whether a name's last part is a suffix that exists. One
// written in another script is looked up the way a resolver would send it;
// one written in letters that only look like these ("nеt" with a Cyrillic е)
// is taken for what it looks like, because that is how it will be read.
func isSuffix(label string) bool {
	for i := 0; i < len(label); i++ {
		if label[i] >= utf8.RuneSelf {
			if encoded, ok := punycode(label); ok && suffixes()["xn--"+encoded] {
				return true
			}
			plain, ok := lookalike(label)
			return ok && suffixes()[plain]
		}
	}
	return suffixes()[label]
}

// lookalikes are lower-case letters of other alphabets that are drawn like
// an ASCII letter. Not the whole of Unicode's confusables: the ones a
// suffix can be spelled with.
var lookalikes = map[rune]byte{
	'а': 'a', 'е': 'e', 'о': 'o', 'р': 'p', 'с': 'c', 'х': 'x', 'у': 'y', 'к': 'k', 'м': 'm', 'т': 't',
	'і': 'i', 'ј': 'j', 'ѕ': 's', 'ԁ': 'd', 'ӏ': 'l', 'ԛ': 'q', 'ԝ': 'w', 'һ': 'h', 'г': 'r', 'п': 'n', 'ь': 'b',
	'ο': 'o', 'α': 'a', 'ε': 'e', 'ι': 'i', 'κ': 'k', 'ν': 'v', 'ρ': 'p', 'τ': 't', 'υ': 'u', 'χ': 'x',
	'γ': 'y', 'η': 'n', 'ϲ': 'c', 'ω': 'w', 'μ': 'u', 'β': 'b',
	'ɑ': 'a', 'ɡ': 'g', 'ı': 'i', 'ȷ': 'j', 'ո': 'n', 'օ': 'o', 'ս': 'u', 'հ': 'h',
}

// lookalike spells a label in the ASCII letters it looks like, accents
// dropped; ok is false when a letter of it looks like none.
func lookalike(label string) (string, bool) {
	out := make([]byte, 0, len(label))
	for _, r := range norm.NFD.String(label) {
		switch {
		case r < utf8.RuneSelf:
			out = append(out, byte(r))
		case unicode.Is(unicode.Mn, r): // an accent
		default:
			c, ok := lookalikes[r]
			if !ok {
				return "", false
			}
			out = append(out, c)
		}
	}
	return string(out), true
}

// suffixPrefix is the length in bytes of the longest beginning of text that
// is a suffix: Chinese after a dot is a suffix and then, perhaps, the rest
// of the sentence ("例子.中国看看").
func suffixPrefix(text string) int {
	best, runes := 0, 0
	for i := range text {
		if runes > 0 && isSuffix(text[:i]) {
			best = i
		}
		if runes++; runes > 8 {
			return best
		}
	}
	if isSuffix(text) {
		best = len(text)
	}
	return best
}

// punycode encodes a label as RFC 3492 does, without the "xn--".
func punycode(label string) (string, bool) {
	const (
		base, tmin, tmax = 36, 1, 26
		skew, damp       = 38, 700
	)
	digit := func(d int) byte {
		if d < 26 {
			return byte('a' + d)
		}
		return byte('0' + d - 26)
	}
	runes := []rune(label)
	var out []byte
	for _, r := range runes {
		if r < utf8.RuneSelf {
			out = append(out, byte(r))
		}
	}
	basic := len(out)
	if basic > 0 {
		out = append(out, '-')
	}
	n, delta, bias := rune(128), 0, 72
	for handled := basic; handled < len(runes); {
		next := rune(unicode.MaxRune + 1)
		for _, r := range runes {
			if r >= n && r < next {
				next = r
			}
		}
		if int(next-n) > (1<<30)/(handled+1) {
			return "", false
		}
		delta += int(next-n) * (handled + 1)
		n = next
		for _, r := range runes {
			if r < n {
				delta++
			}
			if r != n {
				continue
			}
			q := delta
			for k := base; ; k += base {
				t := min(max(k-bias, tmin), tmax)
				if q < t {
					break
				}
				out = append(out, digit(t+(q-t)%(base-t)))
				q = (q - t) / (base - t)
			}
			out = append(out, digit(q))
			// Adapt the bias to the size of the deltas seen (RFC 3492, 6.1).
			if handled == basic {
				delta /= damp
			} else {
				delta /= 2
			}
			delta += delta / (handled + 1)
			k := 0
			for ; delta > ((base-tmin)*tmax)/2; k += base {
				delta /= base - tmin
			}
			bias = k + (base-tmin+1)*delta/(delta+skew)
			delta = 0
			handled++
		}
		delta++
		n++
	}
	return string(out), true
}

// --- tokens --------------------------------------------------------------------

var (
	// The published formats: API keys by their prefixes, a JSON web token, a
	// private key's header, a bearer credential, and a long hexadecimal run.
	tokenRes = []*regexp.Regexp{
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
		regexp.MustCompile(`\bglpat-[A-Za-z0-9_\-]{16,}`),
		regexp.MustCompile(`\bxox[abeprs]-[A-Za-z0-9\-]{10,}`),
		regexp.MustCompile(`\bA[KS]IA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{30,}`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}(?:\.[A-Za-z0-9_\-]+)?`),
		regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
		regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/\-]{16,}=*`),
		regexp.MustCompile(`[0-9a-fA-F]{32,}`),
	}
	// sk-…, pk_live_… and the like: a secret when it has a digit in it, which
	// a name that happens to start the same way (sk_buff_head) rarely has.
	keyPrefixRe = regexp.MustCompile(`\b(?:sk|pk|rk)[-_][A-Za-z0-9_\-]{16,}`)
	runRe       = regexp.MustCompile(`[A-Za-z0-9_\-]{20,}`)
)

func scanTokens(folded string) []Found {
	var spans [][2]int
	for _, re := range tokenRes {
		spans = append(spans, asSpans(re.FindAllStringIndex(folded, -1))...)
	}
	for _, m := range keyPrefixRe.FindAllStringIndex(folded, -1) {
		if strings.ContainsAny(folded[m[0]:m[1]], "0123456789") {
			spans = append(spans, [2]int{m[0], m[1]})
		}
	}
	for _, m := range runRe.FindAllStringIndex(folded, -1) {
		if looksRandom(folded[m[0]:m[1]]) {
			spans = append(spans, [2]int{m[0], m[1]})
		}
	}
	// Longest first at each place, and nothing inside a span already kept.
	slices.SortFunc(spans, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return b[1] - a[1]
	})
	var out []Found
	end := 0
	for _, sp := range spans {
		if sp[1] <= end {
			continue
		}
		text := folded[sp[0]:sp[1]]
		out = append(out, Found{Kind: Token, Text: text, key: text, at: sp[0]})
		end = sp[1]
	}
	return out
}

func asSpans(ms [][]int) [][2]int {
	out := make([][2]int, len(ms))
	for i, m := range ms {
		out[i] = [2]int{m[0], m[1]}
	}
	return out
}

// looksRandom tells a generated string from a name of the same length. Two
// things set them apart: a random string changes between letters and digits
// often (an identifier does it once or twice — sha256, arm64), and its runs
// of one kind of character are short (a camel-case name is made of words).
func looksRandom(s string) bool {
	const (
		none = iota
		lower
		upper
		digit
	)
	var has [4]bool
	switches, runs, alnum := 0, 0, 0
	prev := none
	for i := 0; i < len(s); i++ {
		kind := none
		switch c := s[i]; {
		case c >= 'a' && c <= 'z':
			kind = lower
		case c >= 'A' && c <= 'Z':
			kind = upper
		case c >= '0' && c <= '9':
			kind = digit
		}
		if kind != none {
			alnum++
			has[kind] = true
			if kind != prev {
				runs++
			}
			if prev != none && (kind == digit) != (prev == digit) {
				switches++
			}
		}
		prev = kind
	}
	if switches >= 4 {
		return true
	}
	return has[lower] && has[upper] && has[digit] && alnum >= 24 && float64(alnum)/float64(runs) <= 2.2
}
