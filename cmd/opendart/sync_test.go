package opendart

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	dartsync "github.com/PARKPARKWOO/dart-cli/domains/sync"
)

type syncCommandClock struct{ now time.Time }

func (c syncCommandClock) Now() time.Time { return c.now }
func (syncCommandClock) Sleep(context.Context, time.Duration) error {
	return nil
}

type stubSyncRunner struct {
	summary dartsync.RunSummary
	err     error
}

func (r stubSyncRunner) Run(context.Context) (dartsync.RunSummary, error) {
	return r.summary, r.err
}

func TestSyncRunForwardsFlagsAndEmitsNormalStop(t *testing.T) {
	cacheRoot := t.TempDir()
	clock := syncCommandClock{now: time.Date(2026, 7, 10, 8, 0, 0, 0, dartsync.KST)}
	var gotProfile, gotRoot string
	var gotOptions dartsync.RunnerOptions
	var gotClock dartsync.Clock
	deps := syncCommandDeps{
		buildEnv: func(profile string) (registry.Env, error) {
			gotProfile = profile
			return registry.Env{}, nil
		},
		newFileStore: dartsync.NewFileStore,
		newRunner: func(store *dartsync.FileStore, _ registry.Env, options dartsync.RunnerOptions, runnerClock dartsync.Clock) (syncRunner, error) {
			gotRoot = store.Root()
			gotOptions = options
			gotClock = runnerClock
			return stubSyncRunner{summary: dartsync.RunSummary{
				StartedAt: "2026-07-10T08:00:00+09:00", StopReason: string(dartsync.StopBudget), SyncBudget: options.Budget,
			}}, nil
		},
		computeStatus: dartsync.ComputeStatus,
		clock:         clock,
	}
	root := newRootWithSyncDeps("test", deps)
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetArgs([]string{"sync", "run", "--budget", "123", "--cache-dir", cacheRoot, "--profile", "research", "--pretty"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if gotProfile != "research" || gotRoot != cacheRoot || gotOptions.Budget != 123 || gotClock != clock {
		t.Fatalf("profile=%q root=%q options=%+v clock=%T", gotProfile, gotRoot, gotOptions, gotClock)
	}
	if !bytes.Contains(buf.Bytes(), []byte("\n  \"stop_reason\"")) {
		t.Fatalf("--pretty not preserved:\n%s", buf.Bytes())
	}
	var summary dartsync.RunSummary
	if err := json.Unmarshal(buf.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.StopReason != string(dartsync.StopBudget) || summary.SyncBudget != 123 {
		t.Fatalf("summary=%+v", summary)
	}
}

func TestSyncRunDefaultsAndValidatesBudgetBeforeDependencies(t *testing.T) {
	var defaultBudget int
	deps := syncCommandDeps{
		buildEnv:     func(string) (registry.Env, error) { return registry.Env{}, nil },
		newFileStore: dartsync.NewFileStore,
		newRunner: func(_ *dartsync.FileStore, _ registry.Env, options dartsync.RunnerOptions, _ dartsync.Clock) (syncRunner, error) {
			defaultBudget = options.Budget
			return stubSyncRunner{}, nil
		},
		computeStatus: dartsync.ComputeStatus,
		clock:         syncCommandClock{now: time.Now()},
	}
	root := newRootWithSyncDeps("test", deps)
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"sync", "run", "--cache-dir", t.TempDir()})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if defaultBudget != dartsync.DefaultBudget {
		t.Fatalf("default budget=%d", defaultBudget)
	}

	for _, budget := range []string{"0", "20001", "not-a-number"} {
		t.Run(budget, func(t *testing.T) {
			dependencyCalls := 0
			badDeps := deps
			badDeps.buildEnv = func(string) (registry.Env, error) {
				dependencyCalls++
				return registry.Env{}, nil
			}
			badRoot := newRootWithSyncDeps("test", badDeps)
			badRoot.SetArgs([]string{"sync", "run", "--budget", budget})
			err := badRoot.Execute()
			var usage *usageError
			if err == nil || !errors.As(err, &usage) {
				t.Fatalf("budget %s error=%v", budget, err)
			}
			if dependencyCalls != 0 || exitCode(err) != 3 {
				t.Fatalf("dependency calls=%d exit=%d", dependencyCalls, exitCode(err))
			}
		})
	}
}

func TestSyncStatusUsesReadOnlyComputePathWithoutRunnerOrKey(t *testing.T) {
	cacheRoot := t.TempDir()
	corpState := t.TempDir()
	before, err := os.ReadDir(cacheRoot)
	if err != nil {
		t.Fatal(err)
	}
	clock := syncCommandClock{now: time.Date(2026, 7, 10, 8, 0, 0, 0, dartsync.KST)}
	var gotProfile string
	deps := syncCommandDeps{
		buildEnv: func(profile string) (registry.Env, error) {
			gotProfile = profile
			return registry.Env{Cache: corpcache.Open(corpState)}, nil
		},
		newFileStore: dartsync.NewFileStore,
		newRunner: func(*dartsync.FileStore, registry.Env, dartsync.RunnerOptions, dartsync.Clock) (syncRunner, error) {
			t.Fatal("status must not construct a runner")
			return nil, nil
		},
		computeStatus: dartsync.ComputeStatus,
		clock:         clock,
	}
	root := newRootWithSyncDeps("test", deps)
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetArgs([]string{"sync", "status", "--cache-dir", cacheRoot, "--profile", "readonly"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if gotProfile != "readonly" {
		t.Fatalf("profile=%q", gotProfile)
	}
	var status dartsync.Status
	if err := json.Unmarshal(buf.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Initialized || status.CorpCache.Status != dartsync.CorpCacheMissing || status.Tier1.Total != nil {
		t.Fatalf("status=%+v", status)
	}
	after, err := os.ReadDir(cacheRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("status modified cache dir: before=%v after=%v", before, after)
	}
}

func TestSyncExtraArgsAreUsageErrors(t *testing.T) {
	deps := syncCommandDeps{
		buildEnv: func(string) (registry.Env, error) {
			t.Fatal("usage validation must run before dependencies")
			return registry.Env{}, nil
		},
		newFileStore:  dartsync.NewFileStore,
		computeStatus: dartsync.ComputeStatus,
		clock:         syncCommandClock{now: time.Now()},
	}
	for _, args := range [][]string{{"sync", "run", "extra"}, {"sync", "status", "extra"}, {"sync", "status", "--unknown"}} {
		root := newRootWithSyncDeps("test", deps)
		root.SetArgs(args)
		err := root.Execute()
		var usage *usageError
		if err == nil || !errors.As(err, &usage) || exitCode(err) != 3 {
			t.Fatalf("args=%v err=%v exit=%d", args, err, exitCode(err))
		}
	}
}
