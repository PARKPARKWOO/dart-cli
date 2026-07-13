//go:build smoke

package smoke

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
	"github.com/PARKPARKWOO/dart-cli/domains"
	dartsync "github.com/PARKPARKWOO/dart-cli/domains/sync"
)

func TestSmokeDailySyncIsolated(t *testing.T) {
	if os.Getenv("OPENDART_SMOKE") != "1" {
		t.Skip("set OPENDART_SMOKE=1")
	}
	key := os.Getenv("OPENDART_API_KEY")
	if key == "" {
		t.Skip("set OPENDART_API_KEY")
	}

	domains.RegisterAll()
	root := t.TempDir()
	corpStateDir := filepath.Join(root, "corp-state")
	syncCacheDir := filepath.Join(root, "sync-cache")
	corpCache := corpcache.Open(corpStateDir)
	store, err := dartsync.NewFileStore(syncCacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if corpStateDir == "" || syncCacheDir == "" || store.Root() != syncCacheDir {
		t.Fatal("smoke paths were not isolated")
	}
	client := transport.New(os.Getenv("OPENDART_API_BASE"), func() (string, error) { return key, nil })
	env := registry.Env{Client: client, Cache: corpCache}

	corpCodes := []string{
		"00126380", // 삼성전자
		"00164779", // SK하이닉스
	}
	now := dartsync.SystemClock{}.Now()
	selected := []corpcache.Record{{CorpCode: corpCodes[0]}, {CorpCode: corpCodes[1]}}
	jobs := dartsync.BackfillJobs(selected, dartsync.LatestYear(now))
	missingPerCorp := map[string]int{}
	liveTargets := 0
	for _, job := range jobs {
		// Leave three deterministic Tier-1 targets per company for the real API;
		// seed all other checkpoints in the isolated temp root to keep smoke quota
		// bounded while still proving second-run idempotence.
		if job.Tier == dartsync.TierLatest && missingPerCorp[job.CorpCode] < 3 {
			missingPerCorp[job.CorpCode]++
			liveTargets++
			continue
		}
		if err := store.WriteResult(job.CorpCode, job.Op, job.Year, []byte(`{"status":"013"}`), "013"); err != nil {
			t.Fatal(err)
		}
	}
	if liveTargets != 6 {
		t.Fatalf("live targets=%d want 6", liveTargets)
	}
	runner, err := dartsync.NewRunner(store, env, dartsync.RunnerOptions{
		Budget: 50, CorpCodes: corpCodes, MaxBackfillJobs: 6,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if summary.ListedCorps != len(corpCodes) {
		t.Fatalf("listed corps=%d want %d: %+v", summary.ListedCorps, len(corpCodes), summary)
	}
	if summary.Backfill.Attempted != 6 || summary.Backfill.Written != 6 || summary.Backfill.Skipped != 150 {
		t.Fatalf("first backfill summary=%+v", summary)
	}
	if summary.SyncQuotaUsed != 7 { // corpCode refresh + six bounded targets
		t.Fatalf("first quota=%d want 7", summary.SyncQuotaUsed)
	}
	listed := corpCache.Listed()
	selected = make([]corpcache.Record, 0, len(corpCodes))
	wanted := map[string]bool{corpCodes[0]: true, corpCodes[1]: true}
	for _, corp := range listed {
		if wanted[corp.CorpCode] {
			selected = append(selected, corp)
		}
	}
	jobs = dartsync.BackfillJobs(selected, dartsync.LatestYear(now))
	complete := 0
	for _, job := range jobs {
		ok, err := store.HasResult(job.CorpCode, job.Op, job.Year)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			complete++
		}
	}
	if complete != 156 {
		t.Fatalf("complete cache files=%d want 156", complete)
	}
	secondRunner, err := dartsync.NewRunner(store, env, dartsync.RunnerOptions{
		Budget: 50, CorpCodes: corpCodes, MaxBackfillJobs: 6,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := secondRunner.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.Backfill.Attempted != 0 || second.Backfill.Written != 0 || second.Backfill.Skipped != 156 {
		t.Fatalf("second run was not idempotent: %+v", second)
	}
	if second.SyncQuotaUsed != 8 { // only the mandatory corpCode refresh repeats
		t.Fatalf("second quota=%d want 8", second.SyncQuotaUsed)
	}
	t.Logf("isolated sync summary: %+v", summary)
}
