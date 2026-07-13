package sync

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	stdsync "sync"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
	"github.com/PARKPARKWOO/dart-cli/domains"
)

type e2eClock struct{ now time.Time }

func (c *e2eClock) Now() time.Time { return c.now }

func (c *e2eClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.now = c.now.Add(d)
	return nil
}

func oneListedCorpZIP(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("CORPCODE.xml")
	if err != nil {
		t.Fatal(err)
	}
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<result><list><corp_code>00126380</corp_code><corp_name>삼성전자</corp_name><corp_eng_name>SAMSUNG ELECTRONICS</corp_eng_name><stock_code>005930</stock_code><modify_date>20260701</modify_date></list></result>`
	if _, err := f.Write([]byte(xml)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type e2eAPICounts struct {
	mu              stdsync.Mutex
	corpRefresh     int
	filing          int
	backfillByPath  map[string]int
	unexpectedPaths []string
}

func (c *e2eAPICounts) snapshot() (corpRefresh, filing, backfill int, byPath map[string]int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	byPath = make(map[string]int, len(c.backfillByPath))
	for path, count := range c.backfillByPath {
		byPath[path] = count
		backfill += count
	}
	return c.corpRefresh, c.filing, backfill, byPath
}

func TestDailySyncEndToEndRealRegistryTransportAndRunner(t *testing.T) {
	registry.Reset()
	t.Cleanup(registry.Reset)
	domains.RegisterAll()

	annualPaths := map[string]bool{
		"/fnlttSinglAcntAll.json":         true,
		"/hyslrSttus.json":                true,
		"/hyslrChgSttus.json":             true,
		"/alotMatter.json":                true,
		"/irdsSttus.json":                 true,
		"/tesstkAcqsDspsSttus.json":       true,
		"/mrhlSttus.json":                 true,
		"/exctvSttus.json":                true,
		"/empSttus.json":                  true,
		"/hmvAuditAllSttus.json":          true,
		"/hmvAuditIndvdlBySttus.json":     true,
		"/indvdlByPay.json":               true,
		"/otrCprInvstmntSttus.json":       true,
		"/stockTotqySttus.json":           true,
		"/accnutAdtorNmNdAdtOpinion.json": true,
	}
	currentPaths := map[string]bool{
		"/company.json":    true,
		"/elestock.json":   true,
		"/majorstock.json": true,
	}
	corpZIP := oneListedCorpZIP(t)
	counts := &e2eAPICounts{backfillByPath: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("crtfc_key"); got != "e2e-key" {
			t.Errorf("%s key=%q", r.URL.Path, got)
		}
		switch r.URL.Path {
		case "/corpCode.xml":
			counts.mu.Lock()
			counts.corpRefresh++
			counts.mu.Unlock()
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(corpZIP)
		case "/list.json":
			counts.mu.Lock()
			counts.filing++
			counts.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("pblntf_detail_ty") == "A001" {
				_, _ = w.Write([]byte(`{"status":"013","message":"no annual filings"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"000","message":"ok","total_page":1,"list":[{"corp_code":"00126380","report_nm":"임원ㆍ주요주주특정증권등소유상황보고서","rcept_no":"20260709000001","rcept_dt":"20260709"}]}`))
		default:
			if !annualPaths[r.URL.Path] && !currentPaths[r.URL.Path] {
				counts.mu.Lock()
				counts.unexpectedPaths = append(counts.unexpectedPaths, r.URL.Path)
				counts.mu.Unlock()
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Get("corp_code") != "00126380" {
				t.Errorf("%s corp_code=%q", r.URL.Path, r.URL.Query().Get("corp_code"))
			}
			counts.mu.Lock()
			counts.backfillByPath[r.URL.Path]++
			counts.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"status":"000","message":"ok","path":%q}`, r.URL.Path)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	corpCache := corpcache.Open(filepath.Join(root, "corp-state"))
	store, err := NewFileStore(filepath.Join(root, "sync-cache"))
	if err != nil {
		t.Fatal(err)
	}
	env := registry.Env{
		Client: transport.New(srv.URL, func() (string, error) { return "e2e-key", nil }),
		Cache:  corpCache,
	}
	clock := &e2eClock{now: time.Date(2026, 7, 10, 8, 0, 0, 0, KST)}
	newRunner := func() *Runner {
		runner, err := NewRunner(store, env, RunnerOptions{Budget: 500}, clock)
		if err != nil {
			t.Fatal(err)
		}
		// The miniature fixture intentionally contains one listed company; the
		// production runner's truncation guard is tested separately.
		runner.env.CorpCacheRefreshValidator = nil
		return runner
	}

	first, err := newRunner().Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first.ListedCorps != 1 || first.Pending.Attempted != 2 || first.Pending.Written != 2 || first.Backfill.Attempted != 76 || first.Backfill.Written != 76 || first.Backfill.Skipped != 2 {
		t.Fatalf("first summary=%+v", first)
	}
	if first.CursorBefore != "20260708" || first.CursorAfter != "20260709" {
		t.Fatalf("first cursor=%+v", first)
	}
	if first.SyncQuotaUsed != 82 { // corp refresh + 3 filing streams + 78 cache calls
		t.Fatalf("first quota used=%d want 82", first.SyncQuotaUsed)
	}
	saved, err := store.LoadState(clock.Now())
	if err != nil || saved.Cursor != "20260709" || saved.Quota.Used != 82 {
		t.Fatalf("persisted state=%+v err=%v", saved, err)
	}
	corpCalls, filingCalls, backfillCalls, byPath := counts.snapshot()
	if corpCalls != 1 || filingCalls != 3 || backfillCalls != 78 {
		t.Fatalf("first calls: corp=%d filing=%d backfill=%d paths=%v", corpCalls, filingCalls, backfillCalls, byPath)
	}
	for path := range annualPaths {
		if byPath[path] != 5 {
			t.Errorf("annual path %s calls=%d want 5", path, byPath[path])
		}
	}
	for path := range currentPaths {
		if byPath[path] != 1 {
			t.Errorf("current path %s calls=%d want 1", path, byPath[path])
		}
	}
	jobs := BackfillJobs(corpCache.Listed(), LatestYear(clock.Now()))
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
	if complete != 78 {
		t.Fatalf("complete files=%d want 78", complete)
	}
	pending, err := store.ListPending("20260709", false)
	if err != nil || len(pending) != 0 {
		t.Fatalf("event pending not completed: pending=%v err=%v", pending, err)
	}
	filingsPath, err := store.filingsPath("00126380")
	if err != nil {
		t.Fatal(err)
	}
	filings, err := os.ReadFile(filingsPath)
	if err != nil || !bytes.Contains(filings, []byte("20260709000001")) {
		t.Fatalf("filing timeline missing D event: body=%s err=%v", filings, err)
	}
	holderResult, err := store.ResultPath("00126380", "holder.exec", "")
	if err != nil {
		t.Fatal(err)
	}
	holderRaw, err := os.ReadFile(holderResult)
	if err != nil || !bytes.Contains(holderRaw, []byte(`"path":"/elestock.json"`)) {
		t.Fatalf("pending raw result missing: body=%s err=%v", holderRaw, err)
	}
	profile, err := store.ResultPath("00126380", "corp.profile", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(profile, clock.Now(), clock.Now()); err != nil {
		t.Fatal(err)
	}

	second, err := newRunner().Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.Backfill.Attempted != 0 || second.Backfill.Written != 0 || second.Backfill.Skipped != 78 {
		t.Fatalf("second summary=%+v", second)
	}
	if second.SyncQuotaUsed != 83 { // only the mandatory corp refresh repeats
		t.Fatalf("second quota used=%d want 83", second.SyncQuotaUsed)
	}
	corpCalls2, filingCalls2, backfillCalls2, _ := counts.snapshot()
	if corpCalls2 != 2 || filingCalls2 != filingCalls || backfillCalls2 != backfillCalls {
		t.Fatalf("second calls: corp=%d filing=%d backfill=%d; before filing=%d backfill=%d", corpCalls2, filingCalls2, backfillCalls2, filingCalls, backfillCalls)
	}
}
