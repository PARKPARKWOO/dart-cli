package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

type fakeOperationCaller struct {
	invokeCalls []string
	rawCalls    []string
	onInvoke    func(string, map[string]any) (any, error)
	onRaw       func(string, map[string]any) (transport.JSONResult, error)
}

func (f *fakeOperationCaller) Invoke(_ context.Context, op string, in map[string]any) (any, error) {
	f.invokeCalls = append(f.invokeCalls, op)
	if f.onInvoke != nil {
		return f.onInvoke(op, in)
	}
	return map[string]any{"ok": true}, nil
}

func (f *fakeOperationCaller) InvokeRaw(_ context.Context, op string, in map[string]any) (transport.JSONResult, error) {
	f.rawCalls = append(f.rawCalls, op)
	if f.onRaw != nil {
		return f.onRaw(op, in)
	}
	if op == "filing.list" {
		return transport.JSONResult{Raw: []byte(`{"status":"013"}`), Status: "013"}, nil
	}
	return transport.JSONResult{Raw: []byte(`{"status":"000","fresh":true}`), Status: "000"}, nil
}

func runnerEnv(t *testing.T, now time.Time) registry.Env {
	t.Helper()
	cache := writeStatusCorpCache(t, now, []corpcache.Record{
		{CorpCode: "00126380", CorpName: "삼성전자", StockCode: "005930"},
		{CorpCode: "01234567", CorpName: "비상장", StockCode: ""},
	})
	return registry.Env{
		Client: transport.New("http://unused.invalid", func() (string, error) { return "test-key", nil }),
		Cache:  cache,
	}
}

func runnerWithFake(t *testing.T, store *FileStore, env registry.Env, now time.Time, opts RunnerOptions, fake *fakeOperationCaller) *Runner {
	t.Helper()
	runner, err := NewRunner(store, env, opts, &fakeClock{now: now})
	if err != nil {
		t.Fatal(err)
	}
	runner.callerFactory = func(*Governor, registry.Env) OperationCaller { return fake }
	return runner
}

func TestRunnerInitializesBeforeAPIAndRunsIncrementalThenLimitedBackfill(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	env := runnerEnv(t, now)
	fake := &fakeOperationCaller{}
	fake.onInvoke = func(op string, _ map[string]any) (any, error) {
		if op != "cache.refresh" {
			t.Fatalf("unexpected invoke %q", op)
		}
		state, err := store.LoadState(now)
		if err != nil {
			t.Fatalf("state not persisted before first API: %v", err)
		}
		if state.Cursor != "20260708" || state.Quota.Budget != 10 {
			t.Fatalf("initial state=%+v", state)
		}
		return map[string]any{"ok": true}, nil
	}
	runner := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 10, MaxBackfillJobs: 3}, fake)

	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if summary.CursorBefore != "20260708" || summary.CursorAfter != "20260709" {
		t.Fatalf("summary cursor=%+v", summary)
	}
	if summary.ListedCorps != 1 || summary.Backfill.Attempted != 3 || summary.Backfill.Written != 3 || !summary.BackfillLimited {
		t.Fatalf("summary=%+v", summary)
	}
	filingCalls := 0
	for _, op := range fake.rawCalls {
		if op == "filing.list" {
			filingCalls++
		}
	}
	if filingCalls != 3 {
		t.Fatalf("filing calls=%d raw=%v", filingCalls, fake.rawCalls)
	}
	state, err := store.LoadState(now)
	if err != nil || state.Cursor != "20260709" {
		t.Fatalf("state=%+v err=%v", state, err)
	}
}

func TestSyncCorpSnapshotRejectsInitialAndRelativeTruncation(t *testing.T) {
	records := func(total, listed int) []corpcache.Record {
		out := make([]corpcache.Record, total)
		for i := range out {
			out[i].CorpCode = fmt.Sprintf("%08d", i+1)
			if i < listed {
				out[i].StockCode = fmt.Sprintf("%06d", i+1)
			}
		}
		return out
	}
	if err := validateSyncCorpSnapshot(nil, records(1000, 1000)); err == nil {
		t.Fatal("tiny initial snapshot was accepted")
	}
	current := records(60_000, 1200)
	if err := validateSyncCorpSnapshot(current, records(53_000, 1100)); err == nil {
		t.Fatal("large total-record truncation was accepted")
	}
	if err := validateSyncCorpSnapshot(current, records(60_000, 1000)); err == nil {
		t.Fatal("large listed-corp truncation was accepted")
	}
	safe := records(55_000, 1100)
	safe[0].StockCode = "0068Y0" // KRX short codes can be alphanumeric.
	if err := validateSyncCorpSnapshot(current, safe); err != nil {
		t.Fatalf("boundary-safe snapshot rejected: %v", err)
	}
	duplicate := records(minCorpRecords, minListedCorps)
	duplicate[len(duplicate)-1].CorpCode = duplicate[0].CorpCode
	if err := validateSyncCorpSnapshot(nil, duplicate); err == nil {
		t.Fatal("duplicate corp_code was accepted")
	}
}

func TestRunnerFirstCursorSurvivesNextDayAfterEarlyStop(t *testing.T) {
	store := newTestStore(t)
	now := testNow()
	env := runnerEnv(t, now)
	stopper := &fakeOperationCaller{onInvoke: func(string, map[string]any) (any, error) {
		return nil, &StopError{Reason: StopBudget}
	}}
	runner := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 1}, stopper)
	first, err := runner.Run(context.Background())
	if err != nil || first.StopReason != string(StopBudget) {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	if first.CursorBefore != "20260708" {
		t.Fatalf("first cursor=%q", first.CursorBefore)
	}

	nextDay := now.AddDate(0, 0, 1)
	runner = runnerWithFake(t, store, env, nextDay, RunnerOptions{Budget: 1}, stopper)
	second, err := runner.Run(context.Background())
	if err != nil || second.CursorBefore != "20260708" {
		t.Fatalf("second=%+v err=%v", second, err)
	}
}

func TestRunnerPendingOverwritesExistingAndTransientIsAttemptedOnce(t *testing.T) {
	now := testNow()
	for _, tc := range []struct {
		name      string
		transient bool
	}{
		{name: "success"},
		{name: "transient", transient: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			env := runnerEnv(t, now)
			state := &State{Version: StateVersion, Cursor: "20260709", Quota: QuotaState{Date: "20260710", Budget: 100}}
			if err := store.SaveState(state, now); err != nil {
				t.Fatal(err)
			}
			if err := store.WriteResult("00126380", "holder.exec", "", []byte(`{"status":"000","old":true}`), "000"); err != nil {
				t.Fatal(err)
			}
			pending := Pending{CorpCode: "00126380", Op: "holder.exec", SourceDate: "20260709", Reason: "ownership_filing"}
			if err := store.EnqueuePending(pending); err != nil {
				t.Fatal(err)
			}
			fake := &fakeOperationCaller{}
			fake.onRaw = func(op string, _ map[string]any) (transport.JSONResult, error) {
				if op == "holder.exec" && tc.transient {
					return transport.JSONResult{}, &transport.APIError{Status: "900", Message: "temporary"}
				}
				return transport.JSONResult{Raw: []byte(`{"status":"000","fresh":true}`), Status: "000"}, nil
			}
			runner := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 100, MaxBackfillJobs: 1}, fake)
			summary, err := runner.Run(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if summary.Pending.Attempted != 1 {
				t.Fatalf("pending attempted=%d summary=%+v", summary.Pending.Attempted, summary)
			}
			left, err := store.ListPending("20260709", false)
			if err != nil {
				t.Fatal(err)
			}
			path, _ := store.ResultPath("00126380", "holder.exec", "")
			body, _ := os.ReadFile(path)
			if tc.transient {
				if len(left) != 1 || summary.Pending.Failed != 1 || !stringsContains(string(body), `"old":true`) {
					t.Fatalf("left=%v body=%s summary=%+v", left, body, summary)
				}
			} else {
				if len(left) != 0 || summary.Pending.Written != 1 || !stringsContains(string(body), `"fresh":true`) {
					t.Fatalf("left=%v body=%s summary=%+v", left, body, summary)
				}
			}
		})
	}
}

func TestRunnerPending013GetsOneNextClosedDayRetry(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	env := runnerEnv(t, now)
	state := &State{Version: StateVersion, Cursor: "20260709", Quota: QuotaState{Date: "20260710", Budget: 100}}
	if err := store.SaveState(state, now); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueuePending(Pending{
		CorpCode: "00126380", Op: "holder.exec", SourceDate: "20260709", Reason: "ownership_filing",
	}); err != nil {
		t.Fatal(err)
	}
	emptyCaller := func() *fakeOperationCaller {
		return &fakeOperationCaller{onRaw: func(string, map[string]any) (transport.JSONResult, error) {
			return noFilings(), nil
		}}
	}
	first := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 100, MaxBackfillJobs: 1}, emptyCaller())
	firstSummary, err := first.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.ListPending("20260709", false)
	if err != nil || len(pending) != 1 || pending[0].SourceDate != "20260710" || pending[0].EmptyRetries != 1 {
		t.Fatalf("empty marker was not delayed once: pending=%+v err=%v summary=%+v", pending, err, firstSummary)
	}
	if firstSummary.Pending.Attempted != 1 || firstSummary.Pending.Empty != 1 || firstSummary.PendingRemaining != 1 {
		t.Fatalf("first summary=%+v", firstSummary)
	}

	nextDay := now.AddDate(0, 0, 1)
	second := runnerWithFake(t, store, env, nextDay, RunnerOptions{Budget: 100, MaxBackfillJobs: 1}, emptyCaller())
	secondSummary, err := second.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pending, err = store.ListPending("20260710", false)
	if err != nil || len(pending) != 0 {
		t.Fatalf("empty marker remained after its one retry: pending=%+v err=%v", pending, err)
	}
	if secondSummary.CursorAfter != "20260710" || secondSummary.Pending.Attempted != 1 || secondSummary.Pending.Empty != 1 {
		t.Fatalf("second summary=%+v", secondSummary)
	}
}

func TestRunnerProcessesNewSameTargetPendingFromIncremental(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	env := runnerEnv(t, now)
	state := &State{Version: StateVersion, Cursor: "20260708", Quota: QuotaState{Date: "20260710", Budget: 100}}
	if err := store.SaveState(state, now); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueuePending(Pending{
		CorpCode: "00126380", Op: "holder.exec", SourceDate: "20260708",
		Reason: "ownership_filing", SourceRceptNo: "old",
	}); err != nil {
		t.Fatal(err)
	}
	holderExecCalls := 0
	fake := &fakeOperationCaller{onRaw: func(op string, in map[string]any) (transport.JSONResult, error) {
		if op == "holder.exec" {
			holderExecCalls++
			return transport.JSONResult{Raw: []byte(`{"status":"000"}`), Status: "000"}, nil
		}
		if op == "filing.list" {
			if in["pblntfTy"] == "D" {
				return filingPage(t, 1, map[string]any{
					"corp_code": "00126380", "report_nm": "지분공시",
					"rcept_no": "new", "rcept_dt": "20260709",
				}), nil
			}
			return noFilings(), nil
		}
		return transport.JSONResult{Raw: []byte(`{"status":"000"}`), Status: "000"}, nil
	}}
	runner := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 100, MaxBackfillJobs: 1}, fake)
	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if holderExecCalls != 2 {
		t.Fatalf("old and newly committed marker should each run once, calls=%d summary=%+v", holderExecCalls, summary)
	}
	if summary.Pending.Attempted != 3 { // old exec + new exec + new mass
		t.Fatalf("pending summary=%+v", summary.Pending)
	}
	left, err := store.ListPending("20260709", false)
	if err != nil || len(left) != 0 {
		t.Fatalf("pending left=%v err=%v", left, err)
	}
}

func TestRunnerScopedCorpsSkipIncrementalAndUnselectedPending(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	cache := writeStatusCorpCache(t, now, []corpcache.Record{
		{CorpCode: "00126380", CorpName: "선택", StockCode: "005930"},
		{CorpCode: "00222222", CorpName: "비선택", StockCode: "222222"},
	})
	env := registry.Env{
		Client: transport.New("http://unused.invalid", func() (string, error) { return "test-key", nil }),
		Cache:  cache,
	}
	state := &State{Version: StateVersion, Cursor: "20260708", Quota: QuotaState{Date: "20260710", Budget: 100}}
	if err := store.SaveState(state, now); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"00126380", "00222222"} {
		if err := store.EnqueuePending(Pending{
			CorpCode: code, Op: "holder.exec", SourceDate: "20260708", Reason: "ownership_filing",
		}); err != nil {
			t.Fatal(err)
		}
	}
	var rawCorps []string
	fake := &fakeOperationCaller{onRaw: func(op string, in map[string]any) (transport.JSONResult, error) {
		if op == "filing.list" {
			t.Fatal("scoped run must not advance the global incremental cursor")
		}
		if corp, _ := in["corpCode"].(string); corp != "" {
			rawCorps = append(rawCorps, corp)
		}
		return transport.JSONResult{Raw: []byte(`{"status":"000"}`), Status: "000"}, nil
	}}
	runner := runnerWithFake(t, store, env, now, RunnerOptions{
		Budget: 100, CorpCodes: []string{"00126380"}, MaxBackfillJobs: 1,
	}, fake)
	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if summary.CursorAfter != "20260708" || summary.PendingInitial != 1 || summary.PendingRemaining != 0 {
		t.Fatalf("summary=%+v", summary)
	}
	for _, code := range rawCorps {
		if code != "00126380" {
			t.Fatalf("unselected corp was called: %v", rawCorps)
		}
	}
	left, err := store.ListPending("20260709", false)
	if err != nil || len(left) != 1 || left[0].CorpCode != "00222222" {
		t.Fatalf("unselected pending should remain: %v err=%v", left, err)
	}
}

func TestRunnerFullRunProcessesCommittedPendingForDelistedCorp(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	env := runnerEnv(t, now) // only 00126380 is currently listed
	state := &State{Version: StateVersion, Cursor: "20260709", Quota: QuotaState{Date: "20260710", Budget: 100}}
	if err := store.SaveState(state, now); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueuePending(Pending{
		CorpCode: "00999999", Op: "holder.exec", SourceDate: "20260709",
		Reason: "ownership_filing", SourceRceptNo: "before-delisting",
	}); err != nil {
		t.Fatal(err)
	}
	called := false
	fake := &fakeOperationCaller{onRaw: func(op string, in map[string]any) (transport.JSONResult, error) {
		if op == "holder.exec" && in["corpCode"] == "00999999" {
			called = true
		}
		return transport.JSONResult{Raw: []byte(`{"status":"000"}`), Status: "000"}, nil
	}}
	runner := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 100, MaxBackfillJobs: 1}, fake)
	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !called || summary.PendingInitial != 1 || summary.Pending.Attempted != 1 || summary.PendingRemaining != 0 {
		t.Fatalf("durable delisted pending was not completed: called=%v summary=%+v", called, summary)
	}
	left, err := store.ListPending("20260709", false)
	if err != nil || len(left) != 0 {
		t.Fatalf("pending left=%v err=%v", left, err)
	}
}

func TestRunnerStaleCorpFallbackDoesNotAdvanceIncrementalCursor(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	env := runnerEnv(t, now.Add(-corpcache.TTL-time.Hour))
	state := &State{Version: StateVersion, Cursor: "20260708", Quota: QuotaState{Date: "20260710", Budget: 100}}
	if err := store.SaveState(state, now); err != nil {
		t.Fatal(err)
	}
	fake := &fakeOperationCaller{
		onInvoke: func(string, map[string]any) (any, error) {
			return nil, &transport.APIError{Status: "900", Message: "temporary"}
		},
		onRaw: func(op string, _ map[string]any) (transport.JSONResult, error) {
			if op == "filing.list" {
				t.Fatal("stale fallback must not commit incremental dates")
			}
			return transport.JSONResult{Raw: []byte(`{"status":"000"}`), Status: "000"}, nil
		},
	}
	runner := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 100, MaxBackfillJobs: 1}, fake)
	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !summary.CorpCacheStale || summary.CursorAfter != "20260708" {
		t.Fatalf("summary=%+v", summary)
	}
}

func TestRunnerBackfillIsIdempotentAndProfileTTLRefreshes(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	env := runnerEnv(t, now)
	firstFake := &fakeOperationCaller{}
	first := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 20_000}, firstFake)
	firstSummary, err := first.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if firstSummary.Backfill.Attempted != 78 || firstSummary.Backfill.Written != 78 {
		t.Fatalf("first summary=%+v", firstSummary)
	}

	secondFake := &fakeOperationCaller{}
	second := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 20_000}, secondFake)
	secondSummary, err := second.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if secondSummary.Backfill.Attempted != 0 || secondSummary.Backfill.Skipped != 78 || len(secondFake.rawCalls) != 0 {
		t.Fatalf("second summary=%+v raw=%v", secondSummary, secondFake.rawCalls)
	}

	profile, _ := store.ResultPath("00126380", "corp.profile", "")
	stale := now.Add(-profileTTL - time.Second)
	if err := os.Chtimes(profile, stale, stale); err != nil {
		t.Fatal(err)
	}
	ttlFake := &fakeOperationCaller{}
	ttl := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 20_000}, ttlFake)
	ttlSummary, err := ttl.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ttlSummary.Pending.Attempted != 1 || ttlSummary.Pending.Written != 1 || len(ttlFake.rawCalls) != 1 || ttlFake.rawCalls[0] != "corp.profile" {
		t.Fatalf("ttl summary=%+v raw=%v", ttlSummary, ttlFake.rawCalls)
	}
}

func TestRunnerNormalStopFromIncrementalPreservesCursor(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	env := runnerEnv(t, now)
	fake := &fakeOperationCaller{onRaw: func(op string, _ map[string]any) (transport.JSONResult, error) {
		if op == "filing.list" {
			return transport.JSONResult{}, &StopError{Reason: StopQuota, Err: &transport.APIError{Status: "020", Message: "quota"}}
		}
		return transport.JSONResult{}, errors.New("unexpected raw call")
	}}
	runner := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 10}, fake)
	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if summary.StopReason != string(StopQuota) || summary.CursorBefore != "20260708" || summary.CursorAfter != "20260708" {
		t.Fatalf("summary=%+v", summary)
	}
}

// TestRunnerBackfillsAfterUnparseableAnnualTitleFailsIncremental guards the
// blast radius of one bad A001 title: incremental must still fail loud (fail
// closed on the cursor), but the day's remaining budget must not be wasted —
// backfill has to run, and a second run must be just as loud and just as
// productive rather than getting stuck retrying the same failure forever.
func TestRunnerBackfillsAfterUnparseableAnnualTitleFailsIncremental(t *testing.T) {
	now := testNow()
	badTitleCaller := func() *fakeOperationCaller {
		return &fakeOperationCaller{onRaw: func(op string, in map[string]any) (transport.JSONResult, error) {
			if op == "filing.list" {
				if in["pblntfDetailTy"] == "A001" {
					return filingPage(t, 1, map[string]any{
						"corp_code": "00126380", "report_nm": "사업보고서", // missing "(YYYY.MM)": unparseable
						"rcept_no": "bad001", "rcept_dt": "20260709",
					}), nil
				}
				return noFilings(), nil
			}
			return transport.JSONResult{Raw: []byte(`{"status":"000"}`), Status: "000"}, nil
		}}
	}

	store := newTestStore(t)
	env := runnerEnv(t, now)
	first := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 20_000}, badTitleCaller())
	firstSummary, err := first.Run(context.Background())
	if err == nil || !stringsContains(err.Error(), "invalid A001 report name") {
		t.Fatalf("expected parse failure to surface, got err=%v summary=%+v", err, firstSummary)
	}
	if firstSummary.CursorBefore != "20260708" || firstSummary.CursorAfter != "20260708" {
		t.Fatalf("cursor must not advance past the failed date: %+v", firstSummary)
	}
	if firstSummary.Backfill.Attempted == 0 || firstSummary.Backfill.Written == 0 {
		t.Fatalf("backfill must still spend the day's budget: %+v", firstSummary)
	}
	complete, err := store.HasResult("00126380", "corp.profile", "")
	if err != nil || !complete {
		t.Fatalf("backfill cache write missing: complete=%v err=%v", complete, err)
	}

	second := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 20_000}, badTitleCaller())
	secondSummary, err := second.Run(context.Background())
	if err == nil || !stringsContains(err.Error(), "invalid A001 report name") {
		t.Fatalf("second run must stay loud, got err=%v summary=%+v", err, secondSummary)
	}
	if secondSummary.CursorAfter != "20260708" {
		t.Fatalf("second run cursor=%+v", secondSummary)
	}
}

// TestRunnerJoinsIncrementalAndBackfillNonStopFailures covers the case where
// both halves of the run fail non-stop: an unparseable A001 title fails
// incremental, and the very first backfill target then fails with a
// non-retryable, non-stop error of its own. Neither failure may be dropped —
// the returned error must surface both so an operator sees the full picture.
func TestRunnerJoinsIncrementalAndBackfillNonStopFailures(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	env := runnerEnv(t, now)
	fake := &fakeOperationCaller{onRaw: func(op string, in map[string]any) (transport.JSONResult, error) {
		if op == "filing.list" {
			if in["pblntfDetailTy"] == "A001" {
				return filingPage(t, 1, map[string]any{
					"corp_code": "00126380", "report_nm": "사업보고서", // missing "(YYYY.MM)": unparseable
					"rcept_no": "bad001", "rcept_dt": "20260709",
				}), nil
			}
			return noFilings(), nil
		}
		if op == "corp.profile" {
			return transport.JSONResult{}, &transport.APIError{Status: "999", Message: "backfill boom"}
		}
		return transport.JSONResult{Raw: []byte(`{"status":"000"}`), Status: "000"}, nil
	}}
	runner := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 20_000}, fake)
	summary, err := runner.Run(context.Background())
	if err == nil {
		t.Fatalf("expected a joined error, got summary=%+v", summary)
	}
	if !stringsContains(err.Error(), "invalid A001 report name") {
		t.Fatalf("joined error missing incremental failure: %v", err)
	}
	if !stringsContains(err.Error(), "backfill boom") {
		t.Fatalf("joined error missing backfill failure: %v", err)
	}
}

// TestRunnerBackfillStopDoesNotSwallowIncrementalFailure covers the case
// where incremental already failed non-stop (unparseable A001 title) and
// backfill then hits a graceful StopError (e.g. quota exhausted mid-backfill).
// The graceful stop must not erase the earlier loud failure: Run has to keep
// returning the incremental error, with the summary still reflecting the stop.
func TestRunnerBackfillStopDoesNotSwallowIncrementalFailure(t *testing.T) {
	now := testNow()
	store := newTestStore(t)
	env := runnerEnv(t, now)
	fake := &fakeOperationCaller{onRaw: func(op string, in map[string]any) (transport.JSONResult, error) {
		if op == "filing.list" {
			if in["pblntfDetailTy"] == "A001" {
				return filingPage(t, 1, map[string]any{
					"corp_code": "00126380", "report_nm": "사업보고서", // missing "(YYYY.MM)": unparseable
					"rcept_no": "bad001", "rcept_dt": "20260709",
				}), nil
			}
			return noFilings(), nil
		}
		return transport.JSONResult{}, &StopError{Reason: StopQuota, Err: &transport.APIError{Status: "020", Message: "quota"}}
	}}
	runner := runnerWithFake(t, store, env, now, RunnerOptions{Budget: 20_000}, fake)
	summary, err := runner.Run(context.Background())
	if err == nil {
		t.Fatalf("incremental failure must survive a graceful backfill stop, got summary=%+v", summary)
	}
	if !stringsContains(err.Error(), "invalid A001 report name") {
		t.Fatalf("error lost the incremental failure: %v", err)
	}
	if summary.StopReason != string(StopQuota) {
		t.Fatalf("summary must still reflect the backfill stop: %+v", summary)
	}
}

func stringsContains(s, sub string) bool { return len(sub) == 0 || strings.Index(s, sub) >= 0 }
