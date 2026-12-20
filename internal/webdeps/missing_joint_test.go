package webdeps

import (
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
	"github.com/yosukeno/pogo/webservice"
)

// The list of misses of one build, as the app writes it for its page and for
// the Agent (webservice.MissingList), is read by a fill as it is: what it was
// for, the machine it ran on, and a line of each thing it missed.
func TestFillReadsTheMissingListOfOneBuild(t *testing.T) {
	run := webservice.BuildRun{ID: "bld_1234567890ab", Missing: []webservice.MissingDependency{
		{Kind: "maven", Name: "org.apache.commons:commons-lang3", Version: "3.17.0", Path: "/maven/org/apache/commons/commons-lang3/3.17.0/commons-lang3-3.17.0.pom", Reason: webservice.MissingAbsent},
		{Kind: "pypi", Name: "fastapi", Version: "0.115.0", Reason: webservice.MissingAbsent},
		{Kind: "npm", Name: "left-pad", Version: "^1.0.0", Reason: webservice.MissingNoMatch},
	}}
	for _, target := range []api.Target{{OS: "linux", Arch: "arm64", Python: "3.11"}, {OS: "linux", Arch: "amd64"}} {
		list := webservice.MissingList(run, "订单服务第 1 版", target, time.Date(2026, 11, 27, 21, 0, 0, 0, time.UTC))
		things, _, sources := readFillFiles([]api.FillFile{{Name: "pogo-web-deps-missing-1234567890ab.tsv", Content: list}}, linuxAMD64)
		if len(sources) != 1 || sources[0].Form != api.FormMissing {
			t.Fatalf("%+v\n%s", sources, list)
		}
		if got := sources[0].Target; got == nil || *got != target {
			t.Fatalf("the machine: %+v\n%s", got, list)
		}
		// The pom brings its jar; the requirement is PyPI's; a range names no file and stays a comment.
		kinds := map[api.Kind]int{}
		for _, thing := range things {
			kinds[thing.kind]++
		}
		if kinds[api.Maven] == 0 || kinds[api.PyPI] == 0 || kinds[api.NPM] != 0 {
			t.Fatalf("%v %v\n%s", kinds, paths(things), list)
		}
	}
}
