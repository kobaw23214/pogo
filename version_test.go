package main

import (
	"bytes"
	"testing"

	"github.com/yosukeno/pogo/internal/buildinfo"
)

func TestWriteVersion(t *testing.T) {
	version := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = version })
	buildinfo.Version = " v1.0.0-rc.64\n"

	var out bytes.Buffer
	writeVersion(&out)
	if got, want := out.String(), buildinfo.Current().Version+"\n"; got != want {
		t.Fatalf("writeVersion() = %q, want %q", got, want)
	}
}
