package sync

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

type incrementalRawCall struct {
	Op string
	In map[string]any
}

type fakeIncrementalCaller struct {
	calls      []incrementalRawCall
	handler    func(incrementalRawCall) (transport.JSONResult, error)
	beforeCall func() error
}

type mutableIncrementalClock struct{ now time.Time }

func (c *mutableIncrementalClock) Now() time.Time { return c.now }
func (*mutableIncrementalClock) Sleep(context.Context, time.Duration) error {
	return nil
}

func (f *fakeIncrementalCaller) Invoke(context.Context, string, map[string]any) (any, error) {
	return nil, errors.New("incremental must use InvokeRaw")
}

func (f *fakeIncrementalCaller) InvokeRaw(_ context.Context, op string, in map[string]any) (transport.JSONResult, error) {
	copyIn := make(map[string]any, len(in))
	for k, v := range in {
		copyIn[k] = v
	}
	call := incrementalRawCall{Op: op, In: copyIn}
	f.calls = append(f.calls, call)
	if f.beforeCall != nil {
		if err := f.beforeCall(); err != nil {
			return transport.JSONResult{}, err
		}
	}
	return f.handler(call)
}

func filingPage(t *testing.T, totalPage any, rows ...map[string]any) transport.JSONResult {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"status": "000", "message": "정상", "total_page": totalPage, "list": rows,
	})
	if err != nil {
		t.Fatal(err)
	}
	return transport.JSONResult{Raw: raw, Status: "000", Message: "정상"}
}

func noFilings() transport.JSONResult {
	return transport.JSONResult{Raw: json.RawMessage(`{"status":"013","message":"조회된 데이타가 없습니다."}`), Status: "013"}
}

func testState(cursor string) *State {
	return &State{
		Version: StateVersion,
		Cursor:  cursor,
		Quota: QuotaState{
			Date: "20260710", Used: 4, Budget: DefaultBudget,
		},
	}
}

func listedRecords() []corpcache.Record {
	return []corpcache.Record{
		{CorpCode: "00126380", StockCode: "005930"},
		{CorpCode: "00222222", StockCode: "222222"},
	}
}

func streamOf(in map[string]any) string {
	if in["pblntfDetailTy"] == "A001" {
		return "annual"
	}
	if in["pblntfTy"] == "D" {
		return "ownership"
	}
	return "all"
}

func TestIncrementalPaginatesFiltersAndCommitsLast(t *testing.T) {
	store, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := testState("20260708")
	if err := store.SaveState(state, testNow()); err != nil {
		t.Fatal(err)
	}

	caller := &fakeIncrementalCaller{}
	caller.beforeCall = func() error {
		state.Quota.Used++ // simulate Governor persisting the shared State
		return store.SaveState(state, testNow())
	}
	caller.handler = func(call incrementalRawCall) (transport.JSONResult, error) {
		page := call.In["pageNo"].(int)
		switch streamOf(call.In) {
		case "all":
			if page == 1 {
				return filingPage(t, "2",
					map[string]any{"corp_code": "00126380", "report_nm": "공시1", "rcept_no": "r1", "rcept_dt": "20260709"},
					map[string]any{"corp_code": "00999999", "report_nm": "비상장", "rcept_no": "u1", "rcept_dt": "20260709"},
				), nil
			}
			return filingPage(t, 2,
				map[string]any{"corp_code": "00222222", "report_nm": "공시2", "rcept_no": "r2", "rcept_dt": "20260709"},
			), nil
		case "annual":
			if page == 1 {
				return filingPage(t, 2,
					map[string]any{"corp_code": "00126380", "report_nm": "[기재정정]사업보고서 (2025.03)", "rcept_no": "a2", "rcept_dt": "20260709"},
					// A malformed nonlisted row must be discarded before title parsing.
					map[string]any{"corp_code": "00999999", "report_nm": "broken", "rcept_no": "u2", "rcept_dt": "20260709"},
				), nil
			}
			return filingPage(t, 2,
				map[string]any{"corp_code": "00126380", "report_nm": "[첨부정정][첨부추가]사업보고서 (2025.03)", "rcept_no": "a1", "rcept_dt": "20260709"},
				// A valid report outside the rolling five years stays timeline-only.
				map[string]any{"corp_code": "00222222", "report_nm": "사업보고서 (2020.12)", "rcept_no": "a0", "rcept_dt": "20260709"},
			), nil
		case "ownership":
			if page == 1 {
				return filingPage(t, 2,
					map[string]any{"corp_code": "00126380", "report_nm": "임원ㆍ주요주주특정증권등소유상황보고서", "rcept_no": "d2", "rcept_dt": "20260709"},
				), nil
			}
			return filingPage(t, 2,
				map[string]any{"corp_code": "00126380", "report_nm": "주식등의대량보유상황보고서", "rcept_no": "d1", "rcept_dt": "20260709"},
				map[string]any{"corp_code": "00999999", "report_nm": "비상장 지분", "rcept_no": "u3", "rcept_dt": "20260709"},
			), nil
		default:
			return transport.JSONResult{}, fmt.Errorf("unexpected stream")
		}
	}

	inc, err := NewIncremental(IncrementalConfig{
		Store: store, Caller: caller, ListedRecords: listedRecords(), LatestYear: 2025,
		// Deliberately pass today; the constructor must clamp it to yesterday.
		Cutoff: testNow(), Now: testNow(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := inc.Run(context.Background(), state); err != nil {
		t.Fatal(err)
	}

	if state.Cursor != "20260709" {
		t.Fatalf("cursor=%s, want 20260709", state.Cursor)
	}
	if len(caller.calls) != 6 {
		t.Fatalf("want six paginated calls, got %d", len(caller.calls))
	}
	wantStreams := []string{"all", "all", "annual", "annual", "ownership", "ownership"}
	for i, call := range caller.calls {
		if call.Op != "filing.list" || call.In["bgnDe"] != "20260709" || call.In["endDe"] != "20260709" {
			t.Errorf("call %d date/op mismatch: %+v", i, call)
		}
		if call.In["pageCount"] != 100 || call.In["pageNo"] != i%2+1 {
			t.Errorf("call %d pagination mismatch: %+v", i, call.In)
		}
		if got := streamOf(call.In); got != wantStreams[i] {
			t.Errorf("call %d stream=%s, want %s", i, got, wantStreams[i])
		}
		switch wantStreams[i] {
		case "all":
			if _, ok := call.In["pblntfDetailTy"]; ok {
				t.Errorf("unfiltered call has detail filter: %+v", call.In)
			}
			if _, ok := call.In["pblntfTy"]; ok {
				t.Errorf("unfiltered call has type filter: %+v", call.In)
			}
		case "annual":
			if call.In["pblntfDetailTy"] != "A001" {
				t.Errorf("annual detail filter: %+v", call.In)
			}
			if _, ok := call.In["pblntfTy"]; ok {
				t.Errorf("annual call unexpectedly has broad type filter: %+v", call.In)
			}
		case "ownership":
			if call.In["pblntfTy"] != "D" {
				t.Errorf("ownership type filter: %+v", call.In)
			}
			if _, ok := call.In["pblntfDetailTy"]; ok {
				t.Errorf("ownership call unexpectedly has detail filter: %+v", call.In)
			}
		}
	}

	pending, err := store.ListPending(state.Cursor, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 17 {
		t.Fatalf("want 15 annual + 2 ownership pending, got %d", len(pending))
	}
	for _, p := range pending {
		if p.CorpCode != "00126380" || p.SourceDate != "20260709" {
			t.Errorf("unexpected pending: %+v", p)
		}
	}

	assertFilingReceipts(t, store, "00126380", []string{"r1"})
	assertFilingReceipts(t, store, "00222222", []string{"r2"})
	unlistedPath, err := store.filingsPath("00999999")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unlistedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unlisted timeline exists or stat failed: %v", err)
	}

	saved, err := store.LoadState(testNow())
	if err != nil {
		t.Fatal(err)
	}
	if saved.Cursor != "20260709" || saved.Quota.Used != 10 {
		t.Fatalf("saved shared state lost cursor/quota: %+v", saved)
	}
}

func TestIncrementalWalksCursorByClosedKSTDayAndTreats013AsEmpty(t *testing.T) {
	store, _ := NewFileStore(t.TempDir())
	state := testState("20260706")
	caller := &fakeIncrementalCaller{handler: func(incrementalRawCall) (transport.JSONResult, error) {
		return noFilings(), nil
	}}
	inc, err := NewIncremental(IncrementalConfig{
		Store: store, Caller: caller,
		ListedCorpCodes: map[string]struct{}{
			"00126380": {}, "00222222": {},
		},
		LatestYear: 2025,
		Cutoff:     time.Date(2026, time.July, 9, 23, 59, 0, 0, KST), Now: testNow(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := inc.Run(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	if state.Cursor != "20260709" {
		t.Fatalf("cursor=%s", state.Cursor)
	}
	if len(caller.calls) != 9 {
		t.Fatalf("want 3 streams x 3 dates, got %d", len(caller.calls))
	}
	wantDates := []string{
		"20260707", "20260707", "20260707",
		"20260708", "20260708", "20260708",
		"20260709", "20260709", "20260709",
	}
	for i, call := range caller.calls {
		if call.In["bgnDe"] != wantDates[i] || call.In["endDe"] != wantDates[i] {
			t.Errorf("call %d date=%v/%v, want %s", i, call.In["bgnDe"], call.In["endDe"], wantDates[i])
		}
		if call.In["pageNo"] != 1 {
			t.Errorf("013 stream paginated beyond first page: %+v", call)
		}
	}
}

func TestIncrementalRejects013AfterFirstPage(t *testing.T) {
	store, _ := NewFileStore(t.TempDir())
	state := testState("20260708")
	caller := &fakeIncrementalCaller{handler: func(call incrementalRawCall) (transport.JSONResult, error) {
		if streamOf(call.In) == "all" && call.In["pageNo"] == 1 {
			return filingPage(t, 2, map[string]any{
				"corp_code": "00126380", "rcept_no": "first", "rcept_dt": "20260709",
			}), nil
		}
		return noFilings(), nil
	}}
	inc, err := NewIncremental(IncrementalConfig{
		Store: store, Caller: caller, ListedRecords: listedRecords(), LatestYear: 2025,
		Cutoff: testNow().AddDate(0, 0, -1), Now: testNow(),
	})
	if err != nil {
		t.Fatal(err)
	}
	err = inc.Run(context.Background(), state)
	if err == nil || !strings.Contains(err.Error(), "page 2 returned 013") {
		t.Fatalf("want inconsistent pagination error, got %v", err)
	}
	if state.Cursor != "20260708" {
		t.Fatalf("cursor advanced after partial pagination: %s", state.Cursor)
	}
	path, _ := store.filingsPath("00126380")
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial page reached timeline: %v", statErr)
	}
}

// TestFilingPageCountMissingTotalPage covers filingPageCount directly: a
// full page with no total_page must be refused rather than silently treated
// as the last page, while a partial page with no total_page is legitimately
// the last (and only) page.
func TestFilingPageCountMissingTotalPage(t *testing.T) {
	if _, err := filingPageCount(nil, filingListPageSize, filingListPageSize); err == nil {
		t.Fatal("want error when total_page is missing on a full page")
	}
	pages, err := filingPageCount(nil, filingListPageSize-1, filingListPageSize)
	if err != nil || pages != 1 {
		t.Fatalf("partial page without total_page should default to 1 page: pages=%d err=%v", pages, err)
	}
}

// TestIncrementalMissingTotalPageOnFullPageFailsLoudAndDoesNotAdvanceCursor
// guards against silent truncation: DART returning a full page of results
// with total_page absent could mean more pages exist. Defaulting to "1 page"
// would commit the day and advance the cursor past dropped filings with no
// way to notice or recover. The day must fail instead.
func TestIncrementalMissingTotalPageOnFullPageFailsLoudAndDoesNotAdvanceCursor(t *testing.T) {
	store, _ := NewFileStore(t.TempDir())
	state := testState("20260708")
	if err := store.SaveState(state, testNow()); err != nil {
		t.Fatal(err)
	}
	fullPage := make([]map[string]any, filingListPageSize)
	for i := range fullPage {
		fullPage[i] = map[string]any{
			"corp_code": "00126380", "report_nm": fmt.Sprintf("공시%d", i),
			"rcept_no": fmt.Sprintf("full-%03d", i), "rcept_dt": "20260709",
		}
	}
	caller := &fakeIncrementalCaller{handler: func(call incrementalRawCall) (transport.JSONResult, error) {
		if streamOf(call.In) == "all" && call.In["pageNo"] == 1 {
			return filingPage(t, nil, fullPage...), nil
		}
		return noFilings(), nil
	}}
	inc, err := NewIncremental(IncrementalConfig{
		Store: store, Caller: caller, ListedRecords: listedRecords(), LatestYear: 2025,
		Cutoff: testNow().AddDate(0, 0, -1), Now: testNow(),
	})
	if err != nil {
		t.Fatal(err)
	}
	err = inc.Run(context.Background(), state)
	if err == nil || !strings.Contains(err.Error(), "total_page missing") {
		t.Fatalf("want total_page-missing error on a full page, got %v", err)
	}
	if state.Cursor != "20260708" {
		t.Fatalf("cursor advanced despite a suspected-truncated page: %s", state.Cursor)
	}
	path, _ := store.filingsPath("00126380")
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("suspected-truncated page reached the timeline: %v", statErr)
	}
}

// TestIncrementalMissingTotalPageOnPartialPageStaysValid is the control case:
// a short page with no total_page is a normal, complete response and must
// not be rejected.
func TestIncrementalMissingTotalPageOnPartialPageStaysValid(t *testing.T) {
	store, _ := NewFileStore(t.TempDir())
	state := testState("20260708")
	caller := &fakeIncrementalCaller{handler: func(call incrementalRawCall) (transport.JSONResult, error) {
		if streamOf(call.In) == "all" && call.In["pageNo"] == 1 {
			return filingPage(t, nil, map[string]any{
				"corp_code": "00126380", "report_nm": "공시1", "rcept_no": "r1", "rcept_dt": "20260709",
			}), nil
		}
		return noFilings(), nil
	}}
	inc, err := NewIncremental(IncrementalConfig{
		Store: store, Caller: caller, ListedRecords: listedRecords(), LatestYear: 2025,
		Cutoff: testNow().AddDate(0, 0, -1), Now: testNow(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := inc.Run(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	if state.Cursor != "20260709" {
		t.Fatalf("cursor=%s, want 20260709", state.Cursor)
	}
	assertFilingReceipts(t, store, "00126380", []string{"r1"})
}

func TestIncrementalNeverCommitsToday(t *testing.T) {
	store, _ := NewFileStore(t.TempDir())
	state := testState("20260709")
	caller := &fakeIncrementalCaller{handler: func(incrementalRawCall) (transport.JSONResult, error) {
		return filingPage(t, 1, map[string]any{"corp_code": "00126380", "rcept_no": "today", "rcept_dt": "20260710"}), nil
	}}
	inc, err := NewIncremental(IncrementalConfig{
		Store: store, Caller: caller, ListedRecords: listedRecords(), LatestYear: 2025,
		Cutoff: testNow().AddDate(0, 0, 1), Now: testNow(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := inc.Run(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	if len(caller.calls) != 0 || state.Cursor != "20260709" {
		t.Fatalf("today was processed: calls=%d cursor=%s", len(caller.calls), state.Cursor)
	}
}

func TestIncrementalPreservesQuotaDateAfterMidnightWithoutMovingCutoff(t *testing.T) {
	store, _ := NewFileStore(t.TempDir())
	state := testState("20260708")
	if err := store.SaveState(state, testNow()); err != nil {
		t.Fatal(err)
	}
	caller := &fakeIncrementalCaller{handler: func(incrementalRawCall) (transport.JSONResult, error) {
		return noFilings(), nil
	}}
	nextDay := testNow().AddDate(0, 0, 1)
	clock := &mutableIncrementalClock{now: testNow()}
	caller.beforeCall = func() error {
		clock.now = nextDay
		state.Quota.Date = "20260711"
		state.Quota.Used++
		return store.SaveState(state, nextDay)
	}
	inc, err := NewIncremental(IncrementalConfig{
		Store: store, Caller: caller, ListedRecords: listedRecords(), LatestYear: 2025,
		Cutoff: testNow().AddDate(0, 0, -1), Now: testNow(), Clock: clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := inc.Run(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	if state.Cursor != "20260709" || state.Quota.Date != "20260711" {
		t.Fatalf("shared state=%+v", state)
	}
	saved, err := store.LoadState(nextDay)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Cursor != state.Cursor || saved.Quota != state.Quota {
		t.Fatalf("quota/cursor diverged: memory=%+v disk=%+v", state, saved)
	}
	for _, call := range caller.calls {
		if call.In["bgnDe"] == "20260710" {
			t.Fatal("midnight quota rollover changed the frozen filing cutoff")
		}
	}
}

func TestIncrementalInvalidListedA001TitleDoesNotCommitDay(t *testing.T) {
	store, _ := NewFileStore(t.TempDir())
	state := testState("20260708")
	if err := store.SaveState(state, testNow()); err != nil {
		t.Fatal(err)
	}
	caller := &fakeIncrementalCaller{handler: func(call incrementalRawCall) (transport.JSONResult, error) {
		if streamOf(call.In) == "annual" {
			return filingPage(t, 1, map[string]any{
				"corp_code": "00126380", "report_nm": "반기보고서 (2025.06)",
				"rcept_no": "bad", "rcept_dt": "20260709",
			}), nil
		}
		return noFilings(), nil
	}}
	inc, err := NewIncremental(IncrementalConfig{
		Store: store, Caller: caller, ListedRecords: listedRecords(), LatestYear: 2025,
		Cutoff: testNow().AddDate(0, 0, -1), Now: testNow(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := inc.Run(context.Background(), state); err == nil {
		t.Fatal("want invalid A001 title error")
	}
	if state.Cursor != "20260708" {
		t.Fatalf("cursor advanced after invalid title: %s", state.Cursor)
	}
	pending, err := store.ListPending(state.Cursor, false)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending created before title validation: %v err=%v", pending, err)
	}
}

type failOnceStore struct {
	base          *FileStore
	failEnqueueAt int
	failMergeAt   int
	failSaveDate  string
	enqueues      int
	merges        int
	failedSave    bool
}

func (s *failOnceStore) EnqueuePending(p Pending) error {
	s.enqueues++
	if s.failEnqueueAt > 0 && s.enqueues == s.failEnqueueAt {
		s.failEnqueueAt = 0
		return errors.New("injected pending failure")
	}
	return s.base.EnqueuePending(p)
}

func (s *failOnceStore) MergeFilings(corpCode string, rows []map[string]any) error {
	s.merges++
	if s.failMergeAt > 0 && s.merges == s.failMergeAt {
		s.failMergeAt = 0
		return errors.New("injected filings failure")
	}
	return s.base.MergeFilings(corpCode, rows)
}

func (s *failOnceStore) SaveState(state *State, now time.Time) error {
	if !s.failedSave && s.failSaveDate != "" && state.Cursor == s.failSaveDate {
		s.failedSave = true
		return errors.New("injected state failure")
	}
	return s.base.SaveState(state, now)
}

func TestIncrementalFailureReplayConvergesWithoutCursorOrDataLoss(t *testing.T) {
	for _, stage := range []string{"page", "pending", "filings", "state"} {
		t.Run(stage, func(t *testing.T) {
			base, _ := NewFileStore(t.TempDir())
			state := testState("20260708")
			if err := base.SaveState(state, testNow()); err != nil {
				t.Fatal(err)
			}
			store := &failOnceStore{base: base}
			switch stage {
			case "pending":
				store.failEnqueueAt = 2
			case "filings":
				store.failMergeAt = 2
			case "state":
				store.failSaveDate = "20260709"
			}
			failPage := stage == "page"
			caller := &fakeIncrementalCaller{}
			caller.beforeCall = func() error {
				state.Quota.Used++
				return base.SaveState(state, testNow())
			}
			caller.handler = func(call incrementalRawCall) (transport.JSONResult, error) {
				if failPage && streamOf(call.In) == "annual" {
					failPage = false
					return transport.JSONResult{}, errors.New("injected page failure")
				}
				switch streamOf(call.In) {
				case "all":
					return filingPage(t, 1,
						map[string]any{"corp_code": "00126380", "report_nm": "공시1", "rcept_no": "r1", "rcept_dt": "20260709"},
						map[string]any{"corp_code": "00222222", "report_nm": "공시2", "rcept_no": "r2", "rcept_dt": "20260709"},
					), nil
				case "annual":
					return filingPage(t, 1, map[string]any{
						"corp_code": "00126380", "report_nm": "사업보고서 (2025.12)",
						"rcept_no": "a1", "rcept_dt": "20260709",
					}), nil
				case "ownership":
					return filingPage(t, 1, map[string]any{
						"corp_code": "00126380", "report_nm": "지분공시",
						"rcept_no": "d1", "rcept_dt": "20260709",
					}), nil
				}
				return transport.JSONResult{}, errors.New("unexpected stream")
			}
			inc, err := NewIncremental(IncrementalConfig{
				Store: store, Caller: caller, ListedRecords: listedRecords(), LatestYear: 2025,
				Cutoff: testNow().AddDate(0, 0, -1), Now: testNow(),
			})
			if err != nil {
				t.Fatal(err)
			}

			if err := inc.Run(context.Background(), state); err == nil {
				t.Fatalf("want injected %s failure", stage)
			}
			if state.Cursor != "20260708" {
				t.Fatalf("memory cursor advanced after %s failure: %s", stage, state.Cursor)
			}
			saved, err := base.LoadState(testNow())
			if err != nil {
				t.Fatal(err)
			}
			if saved.Cursor != "20260708" {
				t.Fatalf("disk cursor advanced after %s failure: %+v", stage, saved)
			}

			if err := inc.Run(context.Background(), state); err != nil {
				t.Fatalf("replay after %s failure: %v", stage, err)
			}
			if state.Cursor != "20260709" {
				t.Fatalf("replay cursor=%s", state.Cursor)
			}
			pending, err := base.ListPending(state.Cursor, false)
			if err != nil || len(pending) != 17 {
				t.Fatalf("replay pending=%d err=%v", len(pending), err)
			}
			assertFilingReceipts(t, base, "00126380", []string{"r1"})
			assertFilingReceipts(t, base, "00222222", []string{"r2"})
			saved, err = base.LoadState(testNow())
			if err != nil {
				t.Fatal(err)
			}
			if saved.Cursor != "20260709" || saved.Quota.Used != state.Quota.Used {
				t.Fatalf("replay lost shared quota/cursor: memory=%+v disk=%+v", state, saved)
			}
		})
	}
}

func assertFilingReceipts(t *testing.T, store *FileStore, corpCode string, want []string) {
	t.Helper()
	path, err := store.filingsPath(corpCode)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var got []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var row map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		got = append(got, row["rcept_no"].(string))
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filing receipts for %s: got %v want %v", corpCode, got, want)
	}
}
