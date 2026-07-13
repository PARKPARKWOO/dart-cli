package sync

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
)

func writeStatusCorpCache(t *testing.T, fetchedAt time.Time, records []corpcache.Record) *corpcache.Cache {
	t.Helper()
	dir := t.TempDir()
	payload := struct {
		FetchedAt time.Time          `json:"fetched_at"`
		Records   []corpcache.Record `json:"records"`
	}{FetchedAt: fetchedAt, Records: records}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "corpcode.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return corpcache.Open(dir)
}

func statusCorps() []corpcache.Record {
	return []corpcache.Record{
		{CorpCode: "00126380", CorpName: "삼성전자", StockCode: "005930"},
		{CorpCode: "01234567", CorpName: "비상장", StockCode: ""},
	}
}

func TestComputeStatusMissingCorpCacheReturnsNullProgressWithoutWrites(t *testing.T) {
	store := newTestStore(t)
	cacheDir := t.TempDir()
	cache := corpcache.Open(cacheDir)
	now := testNow()
	beforeEntries, err := os.ReadDir(store.Root())
	if err != nil {
		t.Fatal(err)
	}

	got, err := ComputeStatus(store, cache, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Initialized || got.Cursor != nil {
		t.Fatalf("unexpected initialization: %+v", got)
	}
	if got.CorpCache.Status != CorpCacheMissing || got.CorpCache.Records != 0 {
		t.Fatalf("corp cache=%+v", got.CorpCache)
	}
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "cache.refresh") {
		t.Fatalf("warnings=%v", got.Warnings)
	}
	if got.ListedCorps != nil || got.Tier1.Total != nil || got.Backfill.Total != nil || got.Remaining != nil || got.EstimatedDays != nil {
		t.Fatalf("cache-dependent fields must be null: %+v", got)
	}
	if got.PendingRefreshes != 0 {
		t.Fatalf("pending=%d", got.PendingRefreshes)
	}
	if got.SyncQuota != (QuotaStatus{Date: "20260710", Budget: DefaultBudget}) {
		t.Fatalf("quota=%+v", got.SyncQuota)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"listed_corps":null`, `"total":null`, `"remaining":null`, `"estimated_days":null`} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("JSON %s missing %s", encoded, want)
		}
	}
	afterEntries, err := os.ReadDir(store.Root())
	if err != nil {
		t.Fatal(err)
	}
	if len(afterEntries) != len(beforeEntries) {
		t.Fatalf("read-only status created files: before=%v after=%v", beforeEntries, afterEntries)
	}
}

func TestComputeStatusWithoutStateStillCountsProgressAndPending(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	cache := writeStatusCorpCache(t, now.Add(-time.Hour), statusCorps())
	jobs := BackfillJobs(statusCorps(), 2025)
	var latest, history Job
	for _, job := range jobs {
		if latest.CorpCode == "" && job.Tier == TierLatest {
			latest = job
		}
		if history.CorpCode == "" && job.Tier == TierHistory {
			history = job
		}
	}
	if err := store.WriteResult(latest.CorpCode, latest.Op, latest.Year, []byte(`{"status":"000"}`), "000"); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteResult(history.CorpCode, history.Op, history.Year, []byte(`{"status":"013","message":"none"}`), "013"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Pending{
		{CorpCode: "00126380", Op: "holder.exec", Reason: "ownership_filing"},
		{CorpCode: "00126380", Op: "fs.full", Year: "2025", SourceDate: "20260709", Reason: "annual_filing"},
	} {
		if err := store.EnqueuePending(p); err != nil {
			t.Fatal(err)
		}
	}

	got, err := ComputeStatus(store, cache, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Initialized || got.Cursor != nil {
		t.Fatalf("missing state should remain uninitialized: %+v", got)
	}
	if got.CorpCache != (CorpCacheInfo{Status: CorpCacheReady, Records: 2}) {
		t.Fatalf("corp cache=%+v", got.CorpCache)
	}
	if statusInt(got.ListedCorps) != 1 || got.PendingRefreshes != 2 {
		t.Fatalf("listed=%v pending=%d", got.ListedCorps, got.PendingRefreshes)
	}
	if statusInt(got.Tier1.Complete) != 1 || statusInt(got.Tier1.Total) != 18 || statusFloat(got.Tier1.Percent) != 5.56 {
		t.Fatalf("tier1=%+v", got.Tier1)
	}
	if statusInt(got.Backfill.Complete) != 2 || statusInt(got.Backfill.Total) != 78 || statusFloat(got.Backfill.Percent) != 2.56 {
		t.Fatalf("backfill=%+v", got.Backfill)
	}
	if statusInt(got.Remaining) != 76 || statusInt(got.EstimatedDays) != 1 {
		t.Fatalf("remaining=%v eta=%v", got.Remaining, got.EstimatedDays)
	}
}

func TestComputeStatusQuotaBudgetAndStaleDateAreReadOnly(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	cache := writeStatusCorpCache(t, now, statusCorps()[:1])
	state := &State{
		Version: StateVersion,
		Cursor:  "20260709",
		Quota:   QuotaState{Date: "20260710", Used: 3, Budget: 10},
	}
	if err := store.SaveState(state, now); err != nil {
		t.Fatal(err)
	}
	got, err := ComputeStatus(store, cache, now)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Initialized || got.Cursor == nil || *got.Cursor != "20260709" {
		t.Fatalf("state fields=%+v", got)
	}
	if got.SyncQuota != (QuotaStatus{Date: "20260710", Used: 3, Budget: 10}) {
		t.Fatalf("quota=%+v", got.SyncQuota)
	}
	if statusInt(got.EstimatedDays) != 8 { // ceil(78 / 10)
		t.Fatalf("eta=%v", got.EstimatedDays)
	}

	state.Quota.Date = "20260709"
	state.Quota.Used = 9
	if err := store.SaveState(state, now); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store.statePath())
	if err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(store.statePath())
	if err != nil {
		t.Fatal(err)
	}
	got, err = ComputeStatus(store, cache, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.SyncQuota != (QuotaStatus{Date: "20260710", Used: 0, Budget: 10}) {
		t.Fatalf("stale quota display=%+v", got.SyncQuota)
	}
	after, err := os.ReadFile(store.statePath())
	if err != nil {
		t.Fatal(err)
	}
	afterInfo, err := os.Stat(store.statePath())
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatal("status modified state while resetting stale quota for display")
	}
}

func TestComputeStatusUsesInjectedNowForCorpCacheStaleness(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	cache := writeStatusCorpCache(t, now.Add(-corpcache.TTL-time.Second), statusCorps()[:1])
	got, err := ComputeStatus(store, cache, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.CorpCache.Status != CorpCacheStale {
		t.Fatalf("corp cache status=%q", got.CorpCache.Status)
	}
}

func statusInt(v *int) int {
	if v == nil {
		return -1
	}
	return *v
}

func statusFloat(v *float64) float64 {
	if v == nil {
		return -1
	}
	return *v
}
