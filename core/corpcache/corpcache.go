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
	b, err := fetch(ctx)
	if err != nil {
		return err
	}
	recs, err := ParseZip(b)
	if err != nil {
		return err
	}
	c.fetchedAt = time.Now()
	c.records = recs
	c.index()
	out, err := json.Marshal(stored{FetchedAt: c.fetchedAt, Records: recs})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	tmp := c.path() + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path())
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

func (c *Cache) index() {
	c.byCode = make(map[string]int, len(c.records))
	c.byStock = map[string]int{}
	c.byName = map[string][]int{}
	for i, r := range c.records {
		c.byCode[r.CorpCode] = i
		if r.StockCode != "" {
			c.byStock[r.StockCode] = i
		}
		k := strings.ToLower(r.CorpName)
		c.byName[k] = append(c.byName[k], i)
	}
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
