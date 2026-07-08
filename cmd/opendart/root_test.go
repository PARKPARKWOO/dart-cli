package opendart

import (
	"bytes"
	"testing"
)

func TestVersionCommand(t *testing.T) {
	root := newRoot("0.9.9")
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetArgs([]string{"version"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "opendart 0.9.9\n" {
		t.Fatalf("got %q", got)
	}
}
