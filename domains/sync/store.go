package sync

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	StateVersion   = 1
	PendingVersion = 1
	DefaultBudget  = 18_000
)

var (
	KST               = time.FixedZone("KST", 9*60*60)
	ErrStateMissing   = errors.New("sync state does not exist")
	ErrAlreadyRunning = errors.New("sync already running")
)

type QuotaState struct {
	Date   string `json:"date"`
	Used   int    `json:"used"`
	Budget int    `json:"budget"`
}

type State struct {
	Version int        `json:"version"`
	Cursor  string     `json:"cursor"`
	Quota   QuotaState `json:"quota"`
}

type Pending struct {
	Version       int    `json:"version"`
	CorpCode      string `json:"corp_code"`
	Op            string `json:"op"`
	Year          string `json:"year,omitempty"`
	SourceDate    string `json:"source_date,omitempty"`
	Reason        string `json:"reason"`
	SourceRceptNo string `json:"source_rcept_no,omitempty"`
	EmptyRetries  int    `json:"empty_retries,omitempty"`
}

func (p Pending) keyPart() string {
	if p.Year == "" {
		return "current"
	}
	return p.Year
}

func (p Pending) sortKey() string {
	return p.CorpCode + "\x00" + p.Op + "\x00" + p.keyPart()
}

type FileStore struct {
	root string
}

func CacheRoot(root string) (string, error) {
	if root != "" {
		return filepath.Clean(root), nil
	}
	if d := os.Getenv("OPENDART_CACHE_DIR"); d != "" {
		return filepath.Clean(d), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home for sync cache: %w", err)
	}
	return filepath.Join(home, ".local", "share", "opendart-cache"), nil
}

func NewFileStore(root string) (*FileStore, error) {
	resolved, err := CacheRoot(root)
	if err != nil {
		return nil, err
	}
	return &FileStore{root: resolved}, nil
}

func (s *FileStore) Root() string { return s.root }

func validateCorpCode(v string) error {
	if len(v) != 8 {
		return fmt.Errorf("invalid corp_code %q", v)
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return fmt.Errorf("invalid corp_code %q", v)
		}
	}
	return nil
}

func validateOp(v string) error {
	if v == "" || v[0] < 'a' || v[0] > 'z' {
		return fmt.Errorf("invalid operation %q", v)
	}
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' {
			continue
		}
		return fmt.Errorf("invalid operation %q", v)
	}
	return nil
}

func validateYear(v string) error {
	if v == "" {
		return nil
	}
	if len(v) != 4 {
		return fmt.Errorf("invalid year %q", v)
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return fmt.Errorf("invalid year %q", v)
		}
	}
	return nil
}

func parseDate(v string) (time.Time, error) {
	if len(v) != 8 {
		return time.Time{}, fmt.Errorf("invalid YYYYMMDD date %q", v)
	}
	t, err := time.ParseInLocation("20060102", v, KST)
	if err != nil || t.Format("20060102") != v {
		return time.Time{}, fmt.Errorf("invalid YYYYMMDD date %q", v)
	}
	return t, nil
}

func formatDate(t time.Time) string { return t.In(KST).Format("20060102") }

func (s *FileStore) ResultPath(corpCode, op, year string) (string, error) {
	if err := validateCorpCode(corpCode); err != nil {
		return "", err
	}
	if err := validateOp(op); err != nil {
		return "", err
	}
	if err := validateYear(year); err != nil {
		return "", err
	}
	if year == "" {
		return filepath.Join(s.root, "corp", corpCode, op+".json"), nil
	}
	return filepath.Join(s.root, "corp", corpCode, op, year+".json"), nil
}

func (s *FileStore) HasResult(corpCode, op, year string) (bool, error) {
	p, err := s.ResultPath(corpCode, op, year)
	if err != nil {
		return false, err
	}
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return st.Mode().IsRegular() && st.Size() > 0, nil
}

func (s *FileStore) ResultModTime(corpCode, op, year string) (time.Time, bool, error) {
	p, err := s.ResultPath(corpCode, op, year)
	if err != nil {
		return time.Time{}, false, err
	}
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return time.Time{}, false, nil
	}
	return st.ModTime(), true, nil
}

func (s *FileStore) WriteResult(corpCode, op, year string, raw []byte, status string) error {
	p, err := s.ResultPath(corpCode, op, year)
	if err != nil {
		return err
	}
	if status == "013" {
		raw = []byte(`{"status":"013"}`)
	} else if status != "000" {
		return fmt.Errorf("operation %s returned non-cacheable status %q", op, status)
	}
	if len(raw) == 0 || !json.Valid(raw) {
		return fmt.Errorf("operation %s returned invalid JSON", op)
	}
	return atomicWrite(p, raw, 0o600)
}

func (s *FileStore) statePath() string { return filepath.Join(s.root, "state.json") }

func validateState(st State, now time.Time) error {
	if st.Version != StateVersion {
		return fmt.Errorf("unsupported sync state version %d", st.Version)
	}
	cursor, err := parseDate(st.Cursor)
	if err != nil {
		return fmt.Errorf("state cursor: %w", err)
	}
	today := dayStart(now)
	cutoff := today.AddDate(0, 0, -1)
	if cursor.After(cutoff) {
		return fmt.Errorf("state cursor %s is after closed-day cutoff %s", st.Cursor, formatDate(cutoff))
	}
	quotaDate, err := parseDate(st.Quota.Date)
	if err != nil {
		return fmt.Errorf("state quota date: %w", err)
	}
	if quotaDate.After(today) {
		return fmt.Errorf("state quota date %s is in the future", st.Quota.Date)
	}
	if st.Quota.Used < 0 {
		return fmt.Errorf("state quota used must be non-negative")
	}
	if st.Quota.Budget < 1 || st.Quota.Budget > 20_000 {
		return fmt.Errorf("state quota budget must be 1..20000")
	}
	return nil
}

func dayStart(t time.Time) time.Time {
	k := t.In(KST)
	return time.Date(k.Year(), k.Month(), k.Day(), 0, 0, 0, 0, KST)
}

func (s *FileStore) LoadState(now time.Time) (*State, error) {
	b, err := os.ReadFile(s.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrStateMissing
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := decodeOne(b, &st); err != nil {
		return nil, fmt.Errorf("corrupt sync state %s: %w", s.statePath(), err)
	}
	if err := validateState(st, now); err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *FileStore) SaveState(st *State, now time.Time) error {
	if st == nil {
		return errors.New("nil sync state")
	}
	if err := validateState(*st, now); err != nil {
		return err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return atomicWrite(s.statePath(), b, 0o600)
}

func (s *FileStore) PendingPath(p Pending) (string, error) {
	if p.Version == 0 {
		p.Version = PendingVersion
	}
	if err := validatePending(p); err != nil {
		return "", err
	}
	return filepath.Join(s.root, "pending", p.CorpCode, p.Op, p.keyPart()+".json"), nil
}

func validatePending(p Pending) error {
	if p.Version != PendingVersion {
		return fmt.Errorf("unsupported pending version %d", p.Version)
	}
	if err := validateCorpCode(p.CorpCode); err != nil {
		return err
	}
	if err := validateOp(p.Op); err != nil {
		return err
	}
	if err := validateYear(p.Year); err != nil {
		return err
	}
	if !isCatalogTarget(p.Op, p.Year) {
		return fmt.Errorf("pending target %s/%s is not in the sync catalog", p.Op, p.keyPart())
	}
	if p.SourceDate != "" {
		if _, err := parseDate(p.SourceDate); err != nil {
			return fmt.Errorf("pending source_date: %w", err)
		}
	}
	if strings.TrimSpace(p.Reason) == "" {
		return errors.New("pending reason is required")
	}
	if p.EmptyRetries < 0 || p.EmptyRetries > 1 {
		return fmt.Errorf("pending empty_retries must be 0 or 1")
	}
	return nil
}

func (s *FileStore) EnqueuePending(p Pending) error {
	if p.Version == 0 {
		p.Version = PendingVersion
	}
	path, err := s.PendingPath(p)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if err == nil {
		var old Pending
		if err := decodeOne(b, &old); err != nil {
			return fmt.Errorf("corrupt pending %s: %w", path, err)
		}
		if err := validatePending(old); err != nil {
			return fmt.Errorf("corrupt pending %s: %w", path, err)
		}
		if old.sortKey() != p.sortKey() {
			return fmt.Errorf("pending path/payload mismatch at %s", path)
		}
		freshInvalidation := old.EmptyRetries > 0 && ((p.SourceRceptNo != "" && p.SourceRceptNo != old.SourceRceptNo) ||
			(p.SourceDate != "" && p.SourceDate != old.SourceDate) ||
			p.Reason != old.Reason)
		if freshInvalidation {
			// Keep the earliest readiness boundary, but give a genuinely new
			// filing/correction its own delayed-empty retry and identity.
			if old.SourceDate == "" || (p.SourceDate != "" && old.SourceDate < p.SourceDate) {
				p.SourceDate = old.SourceDate
			}
			p.EmptyRetries = 0
		} else {
			// Empty means immediately ready and is earlier than any dated source.
			if old.SourceDate == "" || (p.SourceDate != "" && old.SourceDate <= p.SourceDate) {
				p = old
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return atomicWrite(path, out, 0o600)
}

// RescheduleEmptyPending keeps one event-driven refresh marker for a single
// next-closed-day retry. Structured DART endpoints can lag the filing index;
// one delayed retry avoids turning that short lag into a permanent 013 while
// still allowing genuine empty fields to become a completed checkpoint.
func (s *FileStore) RescheduleEmptyPending(p Pending, sourceDate string) error {
	if p.Version == 0 {
		p.Version = PendingVersion
	}
	if p.EmptyRetries != 0 {
		return errors.New("pending empty retry already consumed")
	}
	if _, err := parseDate(sourceDate); err != nil {
		return err
	}
	p.SourceDate = sourceDate
	p.EmptyRetries = 1
	path, err := s.PendingPath(p)
	if err != nil {
		return err
	}
	out, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return atomicWrite(path, out, 0o600)
}

func (s *FileStore) ListPending(cursor string, readyOnly bool) ([]Pending, error) {
	if cursor != "" {
		if _, err := parseDate(cursor); err != nil {
			return nil, err
		}
	}
	root := filepath.Join(s.root, "pending")
	var out []Pending
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		// atomicWrite uses this reserved prefix in the destination directory.
		// A concurrent read may observe a live temp and a killed process may
		// leave one behind; neither is a pending payload or corruption.
		if strings.HasPrefix(d.Name(), ".tmp-") {
			return nil
		}
		if filepath.Ext(path) != ".json" {
			return fmt.Errorf("unexpected file in pending queue: %s", path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // runner completed it while a read-only status scan was walking
			}
			return err
		}
		var p Pending
		if err := decodeOne(b, &p); err != nil {
			return fmt.Errorf("corrupt pending %s: %w", path, err)
		}
		if err := validatePending(p); err != nil {
			return fmt.Errorf("corrupt pending %s: %w", path, err)
		}
		expected, err := s.PendingPath(p)
		if err != nil {
			return err
		}
		if filepath.Clean(expected) != filepath.Clean(path) {
			return fmt.Errorf("pending path/payload mismatch at %s", path)
		}
		if readyOnly && p.SourceDate != "" && (cursor == "" || p.SourceDate > cursor) {
			return nil
		}
		out = append(out, p)
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return []Pending{}, nil
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].sortKey() < out[j].sortKey() })
	return out, nil
}

// CleanupPendingTemps removes orphaned atomic-write files while the runner
// holds the process-wide run lock. ListPending still ignores the prefix so a
// concurrent read-only status command never mistakes a live temp for data.
func (s *FileStore) CleanupPendingTemps() error {
	root := filepath.Join(s.root, "pending")
	dirtyDirs := map[string]struct{}{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() || !strings.HasPrefix(d.Name(), ".tmp-") {
			return nil
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		dirtyDirs[filepath.Dir(path)] = struct{}{}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	dirs := make([]string, 0, len(dirtyDirs))
	for dir := range dirtyDirs {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		if err := syncParent(dir); err != nil {
			return err
		}
		if err := prunePendingDirs(dir); err != nil {
			return err
		}
	}
	return nil
}

func (s *FileStore) DeletePending(p Pending) error {
	path, err := s.PendingPath(p)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	opDir := filepath.Dir(path)
	if err := syncParent(opDir); err != nil {
		return err
	}
	return prunePendingDirs(opDir)
}

// prunePendingDirs removes the now-possibly-empty pending/<corp>/<op> dir and,
// if that empties pending/<corp> too, that dir as well. The deployed HTTP
// stale-check treats any existing pending/<corp>/<op> dir - even an empty one
// left behind by the last marker's removal - as "stale", so a directory that
// outlives its last file permanently poisons the cache-first adapter for that
// company. os.Remove on a non-empty directory is expected whenever a sibling
// marker or temp file remains, so ENOTEMPTY (and a dir that's already gone)
// are not errors; anything else propagates.
func prunePendingDirs(opDir string) error {
	if err := os.Remove(opDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTEMPTY) {
			return nil
		}
		return err
	}
	corpDir := filepath.Dir(opDir)
	if err := os.Remove(corpDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTEMPTY) {
			return nil
		}
		return err
	}
	return nil
}

func (s *FileStore) filingsPath(corpCode string) (string, error) {
	if err := validateCorpCode(corpCode); err != nil {
		return "", err
	}
	return filepath.Join(s.root, "corp", corpCode, "filings.jsonl"), nil
}

func (s *FileStore) MergeFilings(corpCode string, rows []map[string]any) error {
	path, err := s.filingsPath(corpCode)
	if err != nil {
		return err
	}
	byReceipt := map[string]map[string]any{}
	if f, err := os.Open(path); err == nil {
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			var row map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
				f.Close()
				return fmt.Errorf("corrupt filings %s: %w", path, err)
			}
			rno, _ := row["rcept_no"].(string)
			if rno == "" {
				f.Close()
				return fmt.Errorf("corrupt filings %s: missing rcept_no", path)
			}
			byReceipt[rno] = row
		}
		err = scanner.Err()
		f.Close()
		if err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, row := range rows {
		rno, _ := row["rcept_no"].(string)
		if rno == "" {
			return errors.New("filing row missing rcept_no")
		}
		byReceipt[rno] = row // new row wins
	}
	if len(byReceipt) == 0 {
		return nil
	}
	merged := make([]map[string]any, 0, len(byReceipt))
	for _, row := range byReceipt {
		merged = append(merged, row)
	}
	sort.Slice(merged, func(i, j int) bool {
		di, _ := merged[i]["rcept_dt"].(string)
		dj, _ := merged[j]["rcept_dt"].(string)
		if di != dj {
			return di < dj
		}
		ri, _ := merged[i]["rcept_no"].(string)
		rj, _ := merged[j]["rcept_no"].(string)
		return ri < rj
	})
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, row := range merged {
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	return atomicWrite(path, buf.Bytes(), 0o600)
}

func decodeOne(b []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func atomicWrite(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	clean := func() {
		f.Close()
		os.Remove(tmp)
	}
	defer clean()
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncParent(dir)
}

func syncParent(dir string) error {
	// Windows does not support syncing directory handles through os.File.
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

type RunLock struct {
	f *os.File
}

func (s *FileStore) AcquireRunLock() (*RunLock, error) {
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.root, "run.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	ok, err := tryFileLock(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if !ok {
		f.Close()
		return nil, ErrAlreadyRunning
	}
	return &RunLock{f: f}, nil
}

func (l *RunLock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	err1 := unlockFile(l.f)
	err2 := l.f.Close()
	l.f = nil
	if err1 != nil {
		return err1
	}
	return err2
}
