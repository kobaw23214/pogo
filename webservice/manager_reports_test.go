package webservice

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const surefireReport = `<?xml version="1.0" encoding="UTF-8"?>
<testsuite xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:noNamespaceSchemaLocation="https://maven.apache.org/surefire/maven-surefire-plugin/xsd/surefire-test-report-3.0.xsd" version="3.0" name="com.example.ExpandServiceTest" time="1.254" tests="5" errors="1" skipped="1" failures="1">
  <properties>
    <property name="java.specification.version" value="17"/>
  </properties>
  <testcase name="expandsOneLine" classname="com.example.ExpandServiceTest" time="0.031"/>
  <testcase name="keepsTheOrder" classname="com.example.ExpandServiceTest" time="0.2">
    <failure message="expected: &lt;3&gt; but was: &lt;2&gt;" type="org.opentest4j.AssertionFailedError"><![CDATA[org.opentest4j.AssertionFailedError: expected: <3> but was: <2>
	at com.example.ExpandServiceTest.keepsTheOrder(ExpandServiceTest.java:41)
]]></failure>
    <system-out><![CDATA[2026-11-25 INFO starting
]]></system-out>
  </testcase>
  <testcase name="readsTheWorld" classname="com.example.ExpandServiceTest" time="0.5">
    <error message="world.json" type="java.io.FileNotFoundException">java.io.FileNotFoundException: world.json
	at com.example.World.load(World.java:12)</error>
  </testcase>
  <testcase name="needsANetwork" classname="com.example.ExpandServiceTest" time="0">
    <skipped message="no network in a build"/>
  </testcase>
  <testcase name="passedOnTheSecondTry" classname="com.example.ExpandServiceTest" time="0.4">
    <flakyFailure message="first try" type="java.lang.AssertionError">first try</flakyFailure>
  </testcase>
</testsuite>
`

const wrappedReport = `<?xml version="1.0" encoding="utf-8"?>
<testsuites name="pytest tests">
  <testsuite name="pytest" errors="0" failures="1" skipped="0" tests="2" time="0.05">
    <testcase classname="tests.test_api" name="test_health" time="0.01"/>
    <testcase classname="tests.test_api" name="test_expand" time="0.04">
      <failure message="assert 500 == 200">def test_expand():
&gt;       assert client.get("/expand").status_code == 200
E       assert 500 == 200</failure>
    </testcase>
  </testsuite>
  <testsuite name="nested">
    <testsuite name="inner">
      <testcase name="deep" classname="inner.Case"/>
    </testsuite>
  </testsuite>
</testsuites>
`

const goTestReport = `{"Time":"2026-11-25T10:00:00Z","Action":"start","Package":"example.com/svc"}
{"Time":"2026-11-25T10:00:00Z","Action":"run","Package":"example.com/svc","Test":"TestHealth"}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Test":"TestHealth","Output":"=== RUN   TestHealth\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Test":"TestHealth","Output":"--- PASS: TestHealth (0.00s)\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"pass","Package":"example.com/svc","Test":"TestHealth","Elapsed":0}
{"Time":"2026-11-25T10:00:00Z","Action":"run","Package":"example.com/svc","Test":"TestExpand"}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Test":"TestExpand","Output":"=== RUN   TestExpand\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"run","Package":"example.com/svc","Test":"TestExpand/empty"}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Test":"TestExpand/empty","Output":"=== RUN   TestExpand/empty\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Test":"TestExpand/empty","Output":"    expand_test.go:17: got 2 lines, want 3\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Test":"TestExpand/empty","Output":"--- FAIL: TestExpand/empty (0.01s)\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"fail","Package":"example.com/svc","Test":"TestExpand/empty","Elapsed":0.01}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Test":"TestExpand","Output":"--- FAIL: TestExpand (0.02s)\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"fail","Package":"example.com/svc","Test":"TestExpand","Elapsed":0.02}
{"Time":"2026-11-25T10:00:00Z","Action":"run","Package":"example.com/svc","Test":"TestNetwork"}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Test":"TestNetwork","Output":"    net_test.go:9: no network in a build\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"skip","Package":"example.com/svc","Test":"TestNetwork","Elapsed":0}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Output":"FAIL\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"output","Package":"example.com/svc","Output":"FAIL\texample.com/svc\t0.512s\n"}
{"Time":"2026-11-25T10:00:00Z","Action":"fail","Package":"example.com/svc","Elapsed":0.512}
{"Time":"2026-11-25T10:00:01Z","Action":"start","Package":"example.com/svc/store"}
{"Time":"2026-11-25T10:00:01Z","Action":"output","Package":"example.com/svc/store","Output":"panic: test timed out after 10m0s\n"}
{"Time":"2026-11-25T10:00:01Z","Action":"output","Package":"example.com/svc/store","Output":"FAIL\texample.com/svc/store\t600.1s\n"}
{"Time":"2026-11-25T10:00:01Z","Action":"fail","Package":"example.com/svc/store","Elapsed":600.1}
{"Time":"2026-11-25T10:00:01Z","Action":"skip","Package":"example.com/svc/docs","Elapsed":0}
{"ImportPath":"example.com/svc/broken [example.com/svc/broken.test]","Action":"build-output","Output":"# example.com/svc/broken\n"}
{"ImportPath":"example.com/svc/broken [example.com/svc/broken.test]","Action":"build-output","Output":"broken/x_test.go:5:2: undefined: nope\n"}
{"ImportPath":"example.com/svc/broken [example.com/svc/broken.test]","Action":"build-fail"}
{"Time":"2026-11-25T10:00:02Z","Action":"start","Package":"example.com/svc/broken"}
{"Time":"2026-11-25T10:00:02Z","Action":"output","Package":"example.com/svc/broken","Output":"FAIL\texample.com/svc/broken [build failed]\n"}
{"Time":"2026-11-25T10:00:02Z","Action":"fail","Package":"example.com/svc/broken","Elapsed":0,"FailedBuild":"example.com/svc/broken [example.com/svc/broken.test]"}
`

func failureNamed(t *testing.T, summary TestSummary, name string) TestFailure {
	t.Helper()
	for _, failure := range summary.Failures {
		if failure.Name == name {
			return failure
		}
	}
	t.Fatalf("no failure named %q in %+v", name, summary.Failures)
	return TestFailure{}
}

func TestSurefireReportsAreCounted(t *testing.T) {
	summary := ParseTestReports([]ReportFile{{Step: 0, Name: "target/surefire-reports/TEST-com.example.ExpandServiceTest.xml", Data: []byte(surefireReport)}})
	if summary.Passed != 2 || summary.Failed != 2 || summary.Skipped != 1 || summary.Reports != 1 || len(summary.Unreadable) != 0 {
		t.Fatalf("counts: %+v", summary)
	}
	if summary.Seconds < 1.13 || summary.Seconds > 1.14 {
		t.Fatalf("seconds: %v", summary.Seconds)
	}
	failed := failureNamed(t, summary, "keepsTheOrder")
	if failed.Suite != "com.example.ExpandServiceTest" || failed.Kind != "failure" || failed.Message != "expected: <3> but was: <2>" || !strings.Contains(failed.Detail, "ExpandServiceTest.java:41") {
		t.Fatalf("failure: %+v", failed)
	}
	broken := failureNamed(t, summary, "readsTheWorld")
	if broken.Kind != "error" || broken.Message != "world.json" || !strings.Contains(broken.Detail, "World.java:12") {
		t.Fatalf("error: %+v", broken)
	}
	if strings.Contains(fmt.Sprint(summary), "INFO starting") {
		t.Fatal("a test's ordinary output was kept as its failure")
	}
}

func TestWrappedAndNestedSuitesAreCounted(t *testing.T) {
	summary := ParseTestReports([]ReportFile{{Step: 1, Name: "report.xml", Data: []byte(wrappedReport)}})
	if summary.Passed != 2 || summary.Failed != 1 || summary.Skipped != 0 {
		t.Fatalf("counts: %+v", summary)
	}
	failed := failureNamed(t, summary, "test_expand")
	if failed.Step != 1 || failed.Suite != "tests.test_api" || failed.Message != "assert 500 == 200" || !strings.Contains(failed.Detail, `client.get("/expand")`) {
		t.Fatalf("failure: %+v", failed)
	}
}

func TestGoTestEventsAreCounted(t *testing.T) {
	summary := ParseTestReports([]ReportFile{{Step: 0, Name: "go-test.json", Data: []byte(goTestReport)}})
	// TestHealth passes; TestExpand and its subtest fail; TestNetwork is skipped;
	// one package died outside any test and one did not compile.
	if summary.Passed != 1 || summary.Failed != 4 || summary.Skipped != 1 || summary.Reports != 1 {
		t.Fatalf("counts: %+v", summary)
	}
	sub := failureNamed(t, summary, "TestExpand/empty")
	if sub.Suite != "example.com/svc" || sub.Kind != "failure" || sub.Message != "expand_test.go:17: got 2 lines, want 3" || !strings.Contains(sub.Detail, "--- FAIL: TestExpand/empty") {
		t.Fatalf("subtest: %+v", sub)
	}
	failureNamed(t, summary, "TestExpand")
	names := []string{}
	for _, failure := range summary.Failures {
		names = append(names, failure.Suite+" "+failure.Name)
	}
	want := []string{"example.com/svc TestExpand/empty", "example.com/svc TestExpand", "example.com/svc/store (package)", "example.com/svc/broken (package)"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("failures:\n got %v\nwant %v", names, want)
	}
	for _, failure := range summary.Failures {
		switch failure.Suite {
		case "example.com/svc/store":
			if failure.Kind != "error" || !strings.Contains(failure.Detail, "test timed out") {
				t.Errorf("package failure: %+v", failure)
			}
		case "example.com/svc/broken":
			if failure.Kind != "error" || !strings.Contains(failure.Detail, "undefined: nope") {
				t.Errorf("build failure: %+v", failure)
			}
		}
	}
	if summary.Seconds < 600.6 || summary.Seconds > 600.7 {
		t.Fatalf("seconds: %v", summary.Seconds)
	}
}

func TestReportsOfSeveralKindsAddUpAndBadOnesAreNamed(t *testing.T) {
	truncated := surefireReport[:strings.Index(surefireReport, "<testcase name=\"readsTheWorld\"")]
	summary := ParseTestReports([]ReportFile{
		{Step: 0, Name: "a.xml", Data: []byte(surefireReport)},
		{Step: 1, Name: "b.json", Data: []byte(goTestReport)},
		{Step: 0, Name: "cut.xml", Data: []byte(truncated)},
		{Step: 0, Name: "notes.txt", Data: []byte("Tests run: 3, Failures: 0")},
		{Step: 0, Name: "empty.xml"},
		{Step: 0, Name: "other.json", Data: []byte(`{"not":"a test event"}` + "\n")},
		{Step: 0, Name: "page.html", Data: []byte("<html><body>report</body></html>")},
	})
	if summary.Passed != 3 || summary.Failed != 6 || summary.Skipped != 2 || summary.Reports != 2 {
		t.Fatalf("counts: %+v", summary)
	}
	if !reflect.DeepEqual(summary.Unreadable, []string{"cut.xml", "notes.txt", "empty.xml", "other.json", "page.html"}) {
		t.Fatalf("unreadable: %v", summary.Unreadable)
	}
	if nothing := ParseTestReports(nil); nothing.Reports != 0 || nothing.Passed+nothing.Failed+nothing.Skipped != 0 || nothing.Failures != nil {
		t.Fatalf("no reports: %+v", nothing)
	}
}

func TestLongReportsAreHeldToASize(t *testing.T) {
	var report strings.Builder
	report.WriteString(`<testsuite name="many">`)
	for i := 0; i < testFailureLimit+12; i++ {
		fmt.Fprintf(&report, `<testcase name="case%03d" classname="Many"><failure message="%s">%s</failure></testcase>`, i, strings.Repeat("m", 3*testMessageLimit), strings.Repeat("界", testDetailLimit))
	}
	report.WriteString(`</testsuite>`)
	summary := ParseTestReports([]ReportFile{{Name: "many.xml", Data: []byte(report.String())}})
	if summary.Failed != testFailureLimit+12 || len(summary.Failures) != testFailureLimit || summary.FailuresOmitted != 12 {
		t.Fatalf("counts: failed %d listed %d omitted %d", summary.Failed, len(summary.Failures), summary.FailuresOmitted)
	}
	for _, failure := range summary.Failures {
		if len(failure.Message) > testMessageLimit+4 || len(failure.Detail) > testDetailLimit+4 {
			t.Fatalf("a failure was kept at %d + %d bytes", len(failure.Message), len(failure.Detail))
		}
		if !strings.HasSuffix(failure.Detail, "…") || strings.ContainsRune(failure.Detail, '�') {
			t.Fatalf("a clipped detail is not marked or was cut inside a character: %q", failure.Detail[len(failure.Detail)-8:])
		}
	}
	if summary.Failures[0].Name != "case000" {
		t.Fatalf("the first failures are the ones kept: %s", summary.Failures[0].Name)
	}
}

// A report that is a step's output has other lines around the events: what the
// tool, the compiler or the runner printed. They are passed over.
func TestGoTestEventsAreFoundBetweenOtherLines(t *testing.T) {
	printed := "pogo: step 1 of 1\ngo: downloading example.com/x v1.2.3\n" + goTestReport + "exit status 1\n"
	summary := ParseTestReports([]ReportFile{{Step: 2, Name: "output of test step 3", Data: []byte(printed)}})
	if summary.Passed != 1 || summary.Failed != 4 || summary.Skipped != 1 || summary.Reports != 1 || len(summary.Unreadable) != 0 {
		t.Fatalf("counts: %+v", summary)
	}
	if summary.Failures[0].Step != 2 {
		t.Fatalf("step: %+v", summary.Failures[0])
	}
	// Output with no event in it is not a report.
	plain := ParseTestReports([]ReportFile{{Name: "output", Data: []byte("ok  \texample.com/svc\t0.5s\n{\"unrelated\": true}\n")}})
	if plain.Reports != 0 || !reflect.DeepEqual(plain.Unreadable, []string{"output"}) {
		t.Fatalf("plain output: %+v", plain)
	}
}
