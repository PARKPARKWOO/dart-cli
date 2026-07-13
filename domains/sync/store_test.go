package sync

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testNow() time.Time {
	return time.Date(2026, 7, 10, 8, 0, 0, 0, KST)
}

func newTestStore(t *testing.T) *FileStore {
	t.Helper()
	s, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestResultPathsAndCheckpoints(t *testing.T) {
	s := newTestStore(t)
	annual, err := s.ResultPath("00126380", "fs.full", "2025")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(annual, filepath.Join("corp", "00126380", "fs.full", "2025.json")) {
		t.Fatalf("annual path=%s", annual)
	}
	current, err := s.ResultPath("00126380", "holder.exec", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(current, filepath.Join("corp", "00126380", "holder.exec.json")) {
		t.Fatalf("current path=%s", current)
	}
	if _, err := s.ResultPath("../bad", "fs.full", "2025"); err == nil {
		t.Fatal("unsafe corp code accepted")
	}
	if _, err := s.ResultPath("00126380", "../../bad", "2025"); err == nil {
		t.Fatal("unsafe op accepted")
	}

	if err := os.MkdirAll(filepath.Dir(annual), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(annual, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.HasResult("00126380", "fs.full", "2025"); err != nil || ok {
		t.Fatalf("zero file should be incomplete: ok=%v err=%v", ok, err)
	}
	if err := s.WriteResult("00126380", "fs.full", "2025", []byte(`{"status":"000","list":[]}`), "000"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.HasResult("00126380", "fs.full", "2025"); err != nil || !ok {
		t.Fatalf("written result missing: ok=%v err=%v", ok, err)
	}
	b, err := os.ReadFile(annual)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"status":"000","list":[]}` {
		t.Fatalf("raw bytes changed: %q", b)
	}
}

func TestWriteResultCanonical013AndModes(t *testing.T) {
	s := newTestStore(t)
	if err := s.WriteResult("00126380", "report.dividend", "2025", []byte(`{"status":"013","message":"none"}`), "013"); err != nil {
		t.Fatal(err)
	}
	p, _ := s.ResultPath("00126380", "report.dividend", "2025")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"status":"013"}` {
		t.Fatalf("got %s", b)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%o", st.Mode().Perm())
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(p), ".tmp-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("tmp files=%v err=%v", matches, err)
	}
	if err := s.WriteResult("00126380", "fs.full", "2025", []byte(`not json`), "000"); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}

func TestStateRoundTripAndValidation(t *testing.T) {
	s := newTestStore(t)
	now := testNow()
	if _, err := s.LoadState(now); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("missing err=%v", err)
	}
	state := &State{
		Version: StateVersion,
		Cursor:  "20260709",
		Quota:   QuotaState{Date: "20260710", Used: 7, Budget: 18000},
	}
	if err := s.SaveState(state, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadState(now)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *state {
		t.Fatalf("got=%+v want=%+v", got, state)
	}

	cases := []State{
		{Version: 2, Cursor: "20260709", Quota: QuotaState{Date: "20260710", Budget: 18000}},
		{Version: 1, Cursor: "20260230", Quota: QuotaState{Date: "20260710", Budget: 18000}},
		{Version: 1, Cursor: "20260710", Quota: QuotaState{Date: "20260710", Budget: 18000}},
		{Version: 1, Cursor: "20260709", Quota: QuotaState{Date: "20260711", Budget: 18000}},
		{Version: 1, Cursor: "20260709", Quota: QuotaState{Date: "20260710", Used: -1, Budget: 18000}},
		{Version: 1, Cursor: "20260709", Quota: QuotaState{Date: "20260710", Budget: 20001}},
	}
	for _, tc := range cases {
		if err := s.SaveState(&tc, now); err == nil {
			t.Fatalf("invalid state accepted: %+v", tc)
		}
	}
	if err := os.WriteFile(s.statePath(), []byte(`{"version":1,"cursor":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadState(now); err == nil || !strings.Contains(err.Error(), "corrupt sync state") {
		t.Fatalf("corrupt err=%v", err)
	}
}

func TestPendingReadyOrderingAndEarliestSource(t *testing.T) {
	s := newTestStore(t)
	later := Pending{CorpCode: "00126380", Op: "fs.full", Year: "2025", SourceDate: "20260709", Reason: "annual_filing", SourceRceptNo: "2"}
	earlier := later
	earlier.SourceDate = "20260708"
	earlier.SourceRceptNo = "1"
	current := Pending{CorpCode: "00000001", Op: "corp.profile", Reason: "profile_ttl"}
	if err := s.EnqueuePending(later); err != nil {
		t.Fatal(err)
	}
	if err := s.EnqueuePending(earlier); err != nil {
		t.Fatal(err)
	}
	if err := s.EnqueuePending(current); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListPending("20260708", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].CorpCode != "00000001" || all[1].SourceDate != "20260708" {
		t.Fatalf("all=%+v", all)
	}
	ready, err := s.ListPending("20260707", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(ready) != 1 || ready[0].Op != "corp.profile" {
		t.Fatalf("ready before filing commit=%+v", ready)
	}
	ready, err = s.ListPending("20260708", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(ready) != 2 {
		t.Fatalf("ready=%+v", ready)
	}
	if err := s.DeletePending(earlier); err != nil {
		t.Fatal(err)
	}
	left, err := s.ListPending("20260709", false)
	if err != nil || len(left) != 1 {
		t.Fatalf("left=%+v err=%v", left, err)
	}
}

func TestNewFilingResetsDelayedEmptyRetryWithoutDelayingReadiness(t *testing.T) {
	s := newTestStore(t)
	old := Pending{
		CorpCode: "00126380", Op: "holder.exec", SourceDate: "20260709",
		Reason: "ownership_filing", SourceRceptNo: "old",
	}
	if err := s.EnqueuePending(old); err != nil {
		t.Fatal(err)
	}
	if err := s.RescheduleEmptyPending(old, "20260710"); err != nil {
		t.Fatal(err)
	}
	fresh := old
	fresh.SourceDate = "20260710"
	fresh.SourceRceptNo = "new-correction"
	if err := s.EnqueuePending(fresh); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListPending("20260710", false)
	if err != nil || len(got) != 1 {
		t.Fatalf("pending=%+v err=%v", got, err)
	}
	if got[0].SourceDate != "20260710" || got[0].SourceRceptNo != "new-correction" || got[0].EmptyRetries != 0 {
		t.Fatalf("new invalidation did not reset retry identity: %+v", got[0])
	}
}

func TestPendingRejectsCorruptionAndPathMismatch(t *testing.T) {
	s := newTestStore(t)
	p := Pending{Version: PendingVersion, CorpCode: "00126380", Op: "fs.full", Year: "2025", SourceDate: "20260709", Reason: "annual_filing"}
	path, err := s.PendingPath(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	bad := p
	bad.CorpCode = "00000001"
	b, _ := json.Marshal(bad)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListPending("20260709", false); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("mismatch err=%v", err)
	}
}

func TestPendingRejectsTargetsOutsideSyncCatalog(t *testing.T) {
	s := newTestStore(t)
	for _, pending := range []Pending{
		{CorpCode: "00126380", Op: "filing.list", Reason: "bad_local_marker"},
		{CorpCode: "00126380", Op: "holder.exec", Year: "2025", Reason: "bad_shape"},
		{CorpCode: "00126380", Op: "fs.full", Reason: "missing_year"},
	} {
		if err := s.EnqueuePending(pending); err == nil {
			t.Fatalf("invalid pending accepted: %+v", pending)
		}
	}
}

func TestPendingIgnoresAndCleansAtomicTemps(t *testing.T) {
	s := newTestStore(t)
	p := Pending{CorpCode: "00126380", Op: "fs.full", Year: "2025", SourceDate: "20260709", Reason: "annual_filing"}
	if err := s.EnqueuePending(p); err != nil {
		t.Fatal(err)
	}
	path, err := s.PendingPath(p)
	if err != nil {
		t.Fatal(err)
	}
	temp := filepath.Join(filepath.Dir(path), ".tmp-orphan")
	if err := os.WriteFile(temp, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListPending("20260709", false)
	if err != nil || len(got) != 1 {
		t.Fatalf("temp must be invisible to pending scans: got=%v err=%v", got, err)
	}
	if err := s.CleanupPendingTemps(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan temp still exists: %v", err)
	}
	got, err = s.ListPending("20260709", false)
	if err != nil || len(got) != 1 {
		t.Fatalf("cleanup damaged pending data: got=%v err=%v", got, err)
	}
}

// TestDeletePendingPrunesEmptyCorpAndOpDirs guards against a stale pending
// dir surviving its last marker: the deployed HTTP stale-check treats any
// existing pending/<corp>/<op> dir - even an empty one - as "stale", which
// would permanently poison the cache-first adapter for that company.
func TestDeletePendingPrunesEmptyCorpAndOpDirs(t *testing.T) {
	s := newTestStore(t)
	p := Pending{CorpCode: "00126380", Op: "fs.full", Year: "2025", SourceDate: "20260709", Reason: "annual_filing"}
	if err := s.EnqueuePending(p); err != nil {
		t.Fatal(err)
	}
	path, err := s.PendingPath(p)
	if err != nil {
		t.Fatal(err)
	}
	opDir := filepath.Dir(path)
	corpDir := filepath.Dir(opDir)

	if err := s.DeletePending(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(opDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("op dir must be pruned once its last marker is gone: err=%v", err)
	}
	if _, err := os.Stat(corpDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corp dir must be pruned once empty: err=%v", err)
	}
}

// TestDeletePendingKeepsDirWithSiblingMarker ensures pruning only removes
// directories that actually emptied out - a sibling marker under the same
// op dir (e.g. a different year) must keep both the marker and the dir.
func TestDeletePendingKeepsDirWithSiblingMarker(t *testing.T) {
	s := newTestStore(t)
	a := Pending{CorpCode: "00126380", Op: "fs.full", Year: "2025", SourceDate: "20260709", Reason: "annual_filing"}
	b := a
	b.Year = "2024"
	if err := s.EnqueuePending(a); err != nil {
		t.Fatal(err)
	}
	if err := s.EnqueuePending(b); err != nil {
		t.Fatal(err)
	}
	pathA, err := s.PendingPath(a)
	if err != nil {
		t.Fatal(err)
	}
	pathB, err := s.PendingPath(b)
	if err != nil {
		t.Fatal(err)
	}
	opDir := filepath.Dir(pathA)

	if err := s.DeletePending(a); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(opDir); err != nil {
		t.Fatalf("op dir must survive while a sibling marker remains: %v", err)
	}
	if _, err := os.Stat(pathB); err != nil {
		t.Fatalf("sibling marker must be untouched: %v", err)
	}
}

// TestCleanupPendingTempsPrunesOrphanedEmptyDirs covers the CleanupPendingTemps
// side of the same leak: removing the last file in a dir (here an orphaned
// atomic-write temp, not a committed marker) must prune the now-empty
// op and corp dirs too.
func TestCleanupPendingTempsPrunesOrphanedEmptyDirs(t *testing.T) {
	s := newTestStore(t)
	p := Pending{CorpCode: "00126380", Op: "fs.full", Year: "2025", SourceDate: "20260709", Reason: "annual_filing"}
	path, err := s.PendingPath(p)
	if err != nil {
		t.Fatal(err)
	}
	opDir := filepath.Dir(path)
	corpDir := filepath.Dir(opDir)
	if err := os.MkdirAll(opDir, 0o700); err != nil {
		t.Fatal(err)
	}
	temp := filepath.Join(opDir, ".tmp-orphan")
	if err := os.WriteFile(temp, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := s.CleanupPendingTemps(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(opDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("op dir must be pruned once its only temp file is gone: err=%v", err)
	}
	if _, err := os.Stat(corpDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corp dir must be pruned once empty: err=%v", err)
	}
}

func TestMergeFilingsNewWinsAndSorts(t *testing.T) {
	s := newTestStore(t)
	first := []map[string]any{
		{"rcept_no": "2", "rcept_dt": "20260709", "report_nm": "old"},
		{"rcept_no": "1", "rcept_dt": "20260708", "report_nm": "first"},
	}
	if err := s.MergeFilings("00126380", first); err != nil {
		t.Fatal(err)
	}
	second := []map[string]any{
		{"rcept_no": "2", "rcept_dt": "20260709", "report_nm": "new"},
		{"rcept_no": "3", "rcept_dt": "20260709", "report_nm": "third"},
	}
	if err := s.MergeFilings("00126380", second); err != nil {
		t.Fatal(err)
	}
	p, _ := s.filingsPath("00126380")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines=%q", lines)
	}
	var rows []map[string]any
	for _, line := range lines {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	if rows[0]["rcept_no"] != "1" || rows[1]["rcept_no"] != "2" || rows[1]["report_nm"] != "new" || rows[2]["rcept_no"] != "3" {
		t.Fatalf("rows=%+v", rows)
	}
	// Replay converges byte-for-byte.
	before := string(b)
	if err := s.MergeFilings("00126380", second); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(p)
	if string(after) != before {
		t.Fatalf("replay changed output\nbefore=%s\nafter=%s", before, after)
	}
}

func TestRunLockContentionAndRelease(t *testing.T) {
	s := newTestStore(t)
	l1, err := s.AcquireRunLock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcquireRunLock(); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second lock err=%v", err)
	}
	if err := l1.Close(); err != nil {
		t.Fatal(err)
	}
	l2, err := s.AcquireRunLock()
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	if err := l2.Close(); err != nil {
		t.Fatal(err)
	}
}
