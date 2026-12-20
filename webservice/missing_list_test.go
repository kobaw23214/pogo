package webservice

import (
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webdeps"
)

func TestMissingListOfABuild(t *testing.T) {
	run := BuildRun{ID: "bld_8aa8e4cd9147aa", Missing: []MissingDependency{
		{Kind: "maven", Name: "org.apache.commons:commons-lang3", Version: "3.17.0", Path: "/maven/org/apache/commons/commons-lang3/3.17.0/commons-lang3-3.17.0.jar", Reason: MissingAbsent},
		{Kind: "pypi", Name: "fastapi", Version: "0.115.0", Reason: MissingNoMatch},
		{Kind: "npm", Name: "@scope/left-pad", Version: "1.3.0", Reason: MissingNoMatch},
		{Kind: "npm", Name: "left-pad", Version: "^1.3.0", Reason: MissingNoMatch},
		{Kind: "go", Name: "golang.org/x/sync", Version: "v0.12.0", Path: "/go/golang.org/x/sync/@v/v0.12.0.zip", Reason: "timeout"},
	}}
	at := time.Date(2026, 11, 27, 9, 15, 0, 0, time.UTC)
	got := MissingList(run, "version 8 of 扩线\t原料\n", webdeps.Target{OS: "linux", Arch: "amd64", Python: "3.11"}, at)
	want := "# pogo-web-deps missing list: what build bld_8aa8e4cd9147aa (version 8 of 扩线 原料) did not get\n" +
		"# platform: linux/amd64\n" +
		"# python: 3.11\n" +
		"# created 2026-11-27T09:15:00Z, 4 lines\n" +
		"# kind\tpath that was asked for, or a requirement\treason\n" +
		"maven\t/maven/org/apache/commons/commons-lang3/3.17.0/commons-lang3-3.17.0.jar\tabsent\n" +
		"pypi\tfastapi==0.115.0\tno-match\n" +
		"npm\t/npm/@scope/left-pad/1.3.0\tno-match\n" +
		"# npm left-pad ^1.3.0: no version here fits what was asked for; name one to fill it\n" +
		"go\t/go/golang.org/x/sync/@v/v0.12.0.zip\ttimeout\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if !strings.HasPrefix(got, MissingListHead) {
		t.Error("a list of misses that the fill would not know")
	}

	// Where nothing says which Python, the line is left out: the fill then takes the files of every version.
	plain := MissingList(BuildRun{ID: "bld_1"}, "", webdeps.Target{OS: "linux", Arch: "arm64"}, at)
	if strings.Contains(plain, "# python:") || !strings.Contains(plain, "# platform: linux/arm64\n") || !strings.Contains(plain, ", 0 lines\n") || strings.Contains(plain, "()") {
		t.Errorf("%s", plain)
	}
	// A field that would break the line it is in.
	odd := MissingList(BuildRun{ID: "bld_2", Missing: []MissingDependency{{Kind: "maven", Name: "x", Path: "/maven/a\tb\nc.jar", Reason: "absent\nx"}}}, "", webdeps.Target{}, at)
	if !strings.Contains(odd, "maven\t/maven/a b c.jar\tabsent x\n") || strings.Contains(odd, "# platform") {
		t.Errorf("%q", odd)
	}
}
