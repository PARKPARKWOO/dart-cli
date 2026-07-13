// Package corpcache maintains the local corp_code index. DART has no
// name→code search API — the corpCode.xml ZIP (100k+ records) must be
// downloaded wholesale and matched locally. TTL 7 days with stale
// fallback; the download itself costs 1 quota unit.
package corpcache

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

var ErrEmpty = errors.New("corp cache empty — run `opendart call cache.refresh` first")

const TTL = 7 * 24 * time.Hour

type Record struct {
	CorpCode    string `json:"corp_code"`
	CorpName    string `json:"corp_name"`
	CorpEngName string `json:"corp_eng_name,omitempty"`
	StockCode   string `json:"stock_code,omitempty"`
	ModifyDate  string `json:"modify_date,omitempty"`
}

// Cache is NOT safe for concurrent use: callers must not run Refresh concurrently with Find/ByCode.
type Cache struct {
	dir       string
	fetchedAt time.Time
	records   []Record
	byCode    map[string]int
	byStock   map[string]int
	byName    map[string][]int // fold-case exact
	persist   func(path string, data []byte) error
}

func Open(dir string) *Cache {
	if dir == "" {
		if d := os.Getenv("OPENDART_STATE_DIR"); d != "" {
			dir = d
		} else if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".local", "state", "opendart")
		} else {
			dir = "."
		}
	}
	return &Cache{dir: dir}
}

func (c *Cache) path() string { return filepath.Join(c.dir, "corpcode.json") }

type stored struct {
	FetchedAt time.Time `json:"fetched_at"`
	Records   []Record  `json:"records"`
}

// RefreshValidator can reject a parsed snapshot before either disk or memory
// is changed. The slices passed to it are defensive copies.
type RefreshValidator func(current, candidate []Record) error

func (c *Cache) Load() error {
	b, err := os.ReadFile(c.path())
	if errors.Is(err, fs.ErrNotExist) {
		return ErrEmpty
	}
	if err != nil {
		return err
	}
	var s stored
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("corrupt corp cache (%s) — refresh: %w", c.path(), err)
	}
	c.fetchedAt = s.FetchedAt
	c.records = s.Records
	c.index()
	return nil
}

func (c *Cache) Refresh(ctx context.Context, fetch func(ctx context.Context) ([]byte, error)) error {
	return c.RefreshValidated(ctx, fetch, nil)
}

// RefreshValidated performs the same transactional refresh as Refresh, with
// an optional domain-specific sanity check before the commit point.
func (c *Cache) RefreshValidated(ctx context.Context, fetch func(ctx context.Context) ([]byte, error), validate RefreshValidator) error {
	b, err := fetch(ctx)
	if err != nil {
		return err
	}
	recs, err := ParseZip(b)
	if err != nil {
		return err
	}
	if validate != nil {
		current := append([]Record(nil), c.records...)
		candidate := append([]Record(nil), recs...)
		if err := validate(current, candidate); err != nil {
			return fmt.Errorf("reject corp cache snapshot: %w", err)
		}
	}
	fetchedAt := time.Now()
	byCode, byStock, byName := buildIndexes(recs)
	out, err := json.Marshal(stored{FetchedAt: fetchedAt, Records: recs})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	persist := c.persist
	if persist == nil {
		persist = persistCacheFile
	}
	if err := persist(c.path(), out); err != nil {
		return err
	}

	// Disk is the commit point. Publish the matching in-memory snapshot only
	// after the fully synced file has been atomically installed.
	c.fetchedAt = fetchedAt
	c.records = recs
	c.byCode = byCode
	c.byStock = byStock
	c.byName = byName
	return nil
}

func persistCacheFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".corpcode.json.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (c *Cache) Status() (int, time.Time, bool) {
	return len(c.records), c.fetchedAt, !c.fetchedAt.IsZero() && time.Since(c.fetchedAt) > TTL
}

func (c *Cache) ByCode(corpCode string) (Record, bool) {
	i, ok := c.byCode[corpCode]
	if !ok {
		return Record{}, false
	}
	return c.records[i], true
}

// Listed returns a stable snapshot of listed corporations. The returned
// slice does not alias Cache storage and is ordered by corp_code so callers
// can build deterministic work queues.
func (c *Cache) Listed() []Record {
	out := make([]Record, 0, len(c.records))
	for _, r := range c.records {
		if r.StockCode != "" {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CorpCode < out[j].CorpCode })
	return out
}

func (c *Cache) index() {
	c.byCode, c.byStock, c.byName = buildIndexes(c.records)
}

func buildIndexes(records []Record) (map[string]int, map[string]int, map[string][]int) {
	byCode := make(map[string]int, len(records))
	byStock := map[string]int{}
	byName := map[string][]int{}
	for i, r := range records {
		byCode[r.CorpCode] = i
		if r.StockCode != "" {
			byStock[r.StockCode] = i
		}
		k := strings.ToLower(r.CorpName)
		byName[k] = append(byName[k], i)
	}
	return byCode, byStock, byName
}

// ParseZip extracts CORPCODE.xml from the DART ZIP and parses records,
// trimming whitespace-padded fields (stock_code is " " when unlisted).
func ParseZip(b []byte) ([]Record, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, fmt.Errorf("corpCode zip: %w", err)
	}
	var xf io.ReadCloser
	for _, f := range zr.File {
		if strings.EqualFold(f.Name, "CORPCODE.xml") {
			xf, err = f.Open()
			if err != nil {
				return nil, err
			}
			break
		}
	}
	if xf == nil {
		return nil, errors.New("CORPCODE.xml not found in zip")
	}
	defer xf.Close()
	var doc struct {
		List []struct {
			CorpCode    string `xml:"corp_code"`
			CorpName    string `xml:"corp_name"`
			CorpEngName string `xml:"corp_eng_name"`
			StockCode   string `xml:"stock_code"`
			ModifyDate  string `xml:"modify_date"`
		} `xml:"list"`
	}
	if err := xml.NewDecoder(xf).Decode(&doc); err != nil {
		return nil, fmt.Errorf("corpCode xml: %w", err)
	}
	recs := make([]Record, 0, len(doc.List))
	for _, l := range doc.List {
		recs = append(recs, Record{
			CorpCode:    strings.TrimSpace(l.CorpCode),
			CorpName:    strings.TrimSpace(l.CorpName),
			CorpEngName: strings.TrimSpace(l.CorpEngName),
			StockCode:   strings.TrimSpace(l.StockCode),
			ModifyDate:  strings.TrimSpace(l.ModifyDate),
		})
	}
	return recs, nil
}
