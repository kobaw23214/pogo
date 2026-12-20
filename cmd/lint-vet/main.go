// Command lint-vet is a vet tool (go vet -vettool) with the analyzers that go
// vet itself does not run. lint-changed builds it and keeps only what it
// reports on changed lines.
package main

import (
	"golang.org/x/tools/go/analysis/passes/deepequalerrors"
	"golang.org/x/tools/go/analysis/passes/nilness"
	"golang.org/x/tools/go/analysis/passes/reflectvaluecompare"
	"golang.org/x/tools/go/analysis/passes/sortslice"
	"golang.org/x/tools/go/analysis/passes/unusedwrite"
	"golang.org/x/tools/go/analysis/unitchecker"
)

func main() {
	unitchecker.Main(nilness.Analyzer, unusedwrite.Analyzer, deepequalerrors.Analyzer, reflectvaluecompare.Analyzer, sortslice.Analyzer)
}
