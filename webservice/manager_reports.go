package webservice

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// TestSummary is what the report files of a service's test steps add up to.
// The runner hands the files back as they are; reading them is the host's
// part, so a build container never decides what the owner is told passed.
type TestSummary struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	// Seconds is the time the reports themselves give, which leaves out
	// compiling and starting the tool. A step's own times say how long it took.
	Seconds float64 `json:"seconds,omitempty"`
	// Failures lists the cases that did not pass, in the order they were
	// reported, up to a fixed number; FailuresOmitted counts the rest.
	Failures        []TestFailure `json:"failures,omitempty"`
	FailuresOmitted int           `json:"failures_omitted,omitempty"`
	// Reports is how many files were understood. Unreadable names the others:
	// their tests are in none of the counts.
	Reports    int      `json:"reports"`
	Unreadable []string `json:"unreadable,omitempty"`
	// Truncated is set when a report was read from output the runner had
	// shortened, so the counts may be short of what ran.
	Truncated bool `json:"truncated,omitempty"`
}

// TestFailure is one case that did not pass. Kind is "failure" for a failed
// assertion and "error" for anything else that stopped the case, including a
// package that did not compile or died outside any test.
type TestFailure struct {
	Step    int    `json:"step"`
	Suite   string `json:"suite,omitempty"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Message string `json:"message,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

const (
	testFailureLimit = 30
	testMessageLimit = 400
	testDetailLimit  = 2000
	// packageCase names what failed when it was a whole Go package.
	packageCase = "(package)"
)

// ParseTestReports reads the report files of a test run. Two formats are
// understood: JUnit XML, which is what Maven's surefire writes and what most
// other tools can, and the event stream of "go test -json". A file is told by
// its content, not its name.
func ParseTestReports(files []ReportFile) TestSummary {
	var summary TestSummary
	for _, file := range files {
		var part TestSummary
		data := bytes.TrimLeft(bytes.TrimPrefix(file.Data, []byte("\xef\xbb\xbf")), " \t\r\n")
		understood := false
		switch {
		case len(data) == 0:
		case data[0] == '<':
			understood = parseJUnit(data, file.Step, &part)
		default:
			// Events may stand between other lines: what a tool printed around
			// them, when the report is a step's output.
			understood = parseGoTest(data, file.Step, &part)
		}
		if !understood {
			summary.Unreadable = append(summary.Unreadable, file.Name)
			continue
		}
		summary.Reports++
		summary.Passed += part.Passed
		summary.Failed += part.Failed
		summary.Skipped += part.Skipped
		summary.Seconds += part.Seconds
		summary.FailuresOmitted += part.FailuresOmitted
		for _, failure := range part.Failures {
			summary.list(failure)
		}
	}
	return summary
}

// fail counts a failed case and lists it while there is room.
func (s *TestSummary) fail(failure TestFailure) {
	s.Failed++
	s.list(failure)
}

func (s *TestSummary) list(failure TestFailure) {
	if len(s.Failures) >= testFailureLimit {
		s.FailuresOmitted++
		return
	}
	failure.Message = clipText(strings.TrimSpace(failure.Message), testMessageLimit)
	failure.Detail = clipText(strings.TrimSpace(failure.Detail), testDetailLimit)
	s.Failures = append(s.Failures, failure)
}

// clipText cuts text to at most limit bytes, on a character, and marks the cut.
func clipText(text string, limit int) string {
	text = strings.ToValidUTF8(text, "�")
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// keepText appends to a buffer that only needs to outgrow a limit: reports can
// carry megabytes of output for a single case.
func keepText(buffer *strings.Builder, more string, limit int) {
	if room := limit + utf8.UTFMax - buffer.Len(); room > 0 {
		if len(more) > room {
			more = more[:room]
		}
		buffer.WriteString(more)
	}
}

// parseJUnit reads one JUnit XML document: a testsuite, or testsuites holding
// any depth of them. Each testcase is passed unless it holds a failure, an
// error or a skipped element; surefire's flakyFailure and flakyError mark a
// case that passed on a later try, and its rerun elements repeat a failure
// that is already there.
func parseJUnit(data []byte, step int, summary *TestSummary) bool {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		switch strings.ToLower(charset) {
		case "utf-8", "utf8", "us-ascii", "ascii":
			return input, nil
		}
		return nil, Fail("INVALID_ARGUMENT", "unsupported report encoding")
	}
	attribute := func(element xml.StartElement, name string) string {
		for _, a := range element.Attr {
			if a.Name.Local == name {
				return a.Value
			}
		}
		return ""
	}
	var (
		part    TestSummary
		depth   int
		rooted  bool
		inCase  bool
		current TestFailure
		outcome string // "", "failed" or "skipped" for the case being read
		detail  strings.Builder
		reading int // depth of the failure or error element whose text is kept
	)
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false
		}
		switch element := token.(type) {
		case xml.StartElement:
			depth++
			name := element.Name.Local
			if depth == 1 {
				if name != "testsuite" && name != "testsuites" {
					return false
				}
				rooted = true
			}
			switch {
			case name == "testcase" && !inCase:
				inCase, outcome = true, ""
				current = TestFailure{Step: step, Suite: attribute(element, "classname"), Name: attribute(element, "name")}
				detail.Reset()
				if seconds, err := strconv.ParseFloat(attribute(element, "time"), 64); err == nil && seconds > 0 {
					part.Seconds += seconds
				}
			case inCase && (name == "failure" || name == "error") && outcome != "failed":
				outcome, reading = "failed", depth
				current.Kind, current.Message = name, attribute(element, "message")
				if current.Message == "" {
					current.Message = attribute(element, "type")
				}
			case inCase && name == "skipped" && outcome == "":
				outcome = "skipped"
			}
		case xml.CharData:
			if reading != 0 && depth == reading {
				keepText(&detail, string(element), testDetailLimit)
			}
		case xml.EndElement:
			if reading == depth {
				reading = 0
			}
			if inCase && element.Name.Local == "testcase" && reading == 0 {
				inCase = false
				switch outcome {
				case "failed":
					current.Detail = detail.String()
					part.fail(current)
				case "skipped":
					part.Skipped++
				default:
					part.Passed++
				}
			}
			depth--
		}
	}
	if !rooted || depth != 0 {
		return false
	}
	*summary = part
	return true
}

// goTestEvent is one line of "go test -json". ImportPath and FailedBuild are
// how newer toolchains report a package that did not compile.
type goTestEvent struct {
	Action      string
	Package     string
	Test        string
	Elapsed     float64
	Output      string
	ImportPath  string
	FailedBuild string
}

// parseGoTest reads the event stream of "go test -json". Every test and
// subtest that ended is one case. A package that failed without a failed test
// of its own is one more: it did not compile, its TestMain failed, or it died
// outside any test.
func parseGoTest(data []byte, step int, summary *TestSummary) bool {
	var part TestSummary
	type key struct{ pkg, test string }
	output := map[key]*strings.Builder{}
	builds := map[string]*strings.Builder{}
	failedIn := map[string]bool{}
	keep := func(buffers map[key]*strings.Builder, k key, text string) {
		if buffers[k] == nil {
			buffers[k] = &strings.Builder{}
		}
		keepText(buffers[k], text, testDetailLimit)
	}
	events := 0
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue // a tool's own line between events
		}
		var event goTestEvent
		if json.Unmarshal(line, &event) != nil || event.Action == "" {
			continue
		}
		events++
		k := key{event.Package, event.Test}
		switch event.Action {
		case "output":
			keep(output, k, event.Output)
		case "build-output":
			if builds[event.ImportPath] == nil {
				builds[event.ImportPath] = &strings.Builder{}
			}
			keepText(builds[event.ImportPath], event.Output, testDetailLimit)
		case "pass", "skip", "fail":
			text := ""
			if buffer := output[k]; buffer != nil {
				text = buffer.String()
			}
			delete(output, k)
			if event.Test == "" {
				// The package itself. Only pass and fail took time worth adding.
				if event.Action != "skip" {
					part.Seconds += event.Elapsed
				}
				if event.Action == "fail" && !failedIn[event.Package] {
					if build := builds[event.FailedBuild]; event.FailedBuild != "" && build != nil {
						text = build.String()
					}
					part.fail(TestFailure{Step: step, Suite: event.Package, Name: packageCase, Kind: "error", Message: firstTestLine(text), Detail: text})
				}
				continue
			}
			switch event.Action {
			case "pass":
				part.Passed++
			case "skip":
				part.Skipped++
			case "fail":
				failedIn[event.Package] = true
				part.fail(TestFailure{Step: step, Suite: event.Package, Name: event.Test, Kind: "failure", Message: firstTestLine(text), Detail: text})
			}
		}
	}
	if scanner.Err() != nil || events == 0 {
		return false
	}
	*summary = part
	return true
}

// firstTestLine picks the first line of a Go test's output that says something:
// not the framing go test prints around every test.
func firstTestLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "FAIL" || strings.HasPrefix(line, "=== ") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "# ") {
			continue
		}
		return line
	}
	return ""
}
