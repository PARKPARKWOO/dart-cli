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

func TestRootRegistersSyncRunAndStatus(t *testing.T) {
	root := newRoot("test")
	syncCmd, _, err := root.Find([]string{"sync"})
	if err != nil || syncCmd.Name() != "sync" {
		t.Fatalf("sync command: cmd=%v err=%v", syncCmd, err)
	}
	if flag := syncCmd.PersistentFlags().Lookup("cache-dir"); flag == nil {
		t.Fatal("sync --cache-dir persistent flag missing")
	}
	run, _, err := root.Find([]string{"sync", "run"})
	if err != nil || run.Name() != "run" {
		t.Fatalf("sync run: cmd=%v err=%v", run, err)
	}
	if flag := run.Flags().Lookup("budget"); flag == nil || flag.DefValue != "18000" {
		t.Fatalf("sync run budget flag=%v", flag)
	}
	status, _, err := root.Find([]string{"sync", "status"})
	if err != nil || status.Name() != "status" {
		t.Fatalf("sync status: cmd=%v err=%v", status, err)
	}
}
