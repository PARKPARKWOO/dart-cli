package corpcache

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	stdsync "sync"
	"testing"
	"time"
)

func fixtureZip(t *testing.T) []byte {
	t.Helper()
	return fixtureXMLZip(t, `<?xml version="1.0" encoding="UTF-8"?>
<result>
  <list><corp_code>00126380</corp_code><corp_name>삼성전자</corp_name><corp_eng_name>SAMSUNG ELECTRONICS CO,.LTD</corp_eng_name><stock_code>005930</stock_code><modify_date>20260101</modify_date></list>
  <list><corp_code>01234567</corp_code><corp_name>쿠팡</corp_name><corp_eng_name>Coupang Corp.</corp_eng_name><stock_code> </stock_code><modify_date>20260101</modify_date></list>
  <list><corp_code>02345678</corp_code><corp_name>삼성물산</corp_name><corp_eng_name></corp_eng_name><stock_code>028260</stock_code><modify_date>20260101</modify_date></list>
  <list><corp_code>03456789</corp_code><corp_name>주식회사 삼성정밀화학공업</corp_name><corp_eng_name></corp_eng_name><stock_code> </stock_code><modify_date>20260101</modify_date></list>
</result>`)
}

func fixtureXMLZip(t *testing.T, xml string) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)
	f, err := zw.Create("CORPCODE.xml")
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte(xml))
	zw.Close()
	return buf.Bytes()
}

func openLoaded(t *testing.T) *Cache {
	t.Helper()
	c := Open(t.TempDir())
	if err := c.Refresh(context.Background(), func(ctx context.Context) ([]byte, error) {
		return fixtureZip(t), nil
	}); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRefreshParsesAndPersists(t *testing.T) {
	dir := t.TempDir()
	c := Open(dir)
	if err := c.Refresh(context.Background(), func(ctx context.Context) ([]byte, error) {
		return fixtureZip(t), nil
	}); err != nil {
		t.Fatal(err)
	}
	n, at, stale := c.Status()
	if n != 4 || stale || time.Since(at) > time.Minute {
		t.Fatalf("n=%d stale=%v at=%v", n, stale, at)
	}
	// 재오픈 후 Load로 복원
	c2 := Open(dir)
	if err := c2.Load(); err != nil {
		t.Fatal(err)
	}
	if n2, _, _ := c2.Status(); n2 != 4 {
		t.Fatalf("reload n=%d", n2)
	}
	// stock_code 공백은 trim되어 빈 문자열
	rec, ok := c2.ByCode("01234567")
	if !ok || rec.StockCode != "" || rec.CorpName != "쿠팡" {
		t.Fatalf("rec=%+v ok=%v", rec, ok)
	}
}

func TestFindCascade(t *testing.T) {
	c := openLoaded(t)
	// 1) 종목코드 정확
	if r := c.Find("005930", 10, false); len(r) != 1 || r[0].CorpName != "삼성전자" {
		t.Fatalf("stock exact: %+v", r)
	}
	// 2) corp_code 정확
	if r := c.Find("01234567", 10, false); len(r) != 1 || r[0].CorpName != "쿠팡" {
		t.Fatalf("code exact: %+v", r)
	}
	// 3) 이름 정확
	if r := c.Find("쿠팡", 10, false); len(r) != 1 || r[0].CorpCode != "01234567" {
		t.Fatalf("name exact: %+v", r)
	}
	// 4) 부분문자열 — "삼성"은 3건 매치
	if r := c.Find("삼성", 10, false); len(r) != 3 {
		t.Fatalf("substring: want 3, got %d", len(r))
	}
	// 5) 접미사 제거+유사도 — "삼성정밀화학"은 "주식회사 삼성정밀화학공업"에 매치
	if r := c.Find("삼성정밀화학", 10, false); len(r) == 0 || r[0].CorpCode != "03456789" {
		t.Fatalf("fuzzy: %+v", r)
	}
	// 미매치는 빈 배열 (에러 아님)
	if r := c.Find("존재하지않는회사명즈", 10, false); len(r) != 0 {
		t.Fatalf("nomatch: %+v", r)
	}
}

func TestFindListedFirst(t *testing.T) {
	c := openLoaded(t)
	r := c.Find("삼성", 10, true)
	if len(r) != 3 || r[0].StockCode == "" || r[len(r)-1].StockCode != "" {
		t.Fatalf("listedFirst ordering: %+v", r)
	}
}

func TestLoadEmptyIsErrEmpty(t *testing.T) {
	c := Open(t.TempDir())
	if err := c.Load(); err != ErrEmpty {
		t.Fatalf("want ErrEmpty, got %v", err)
	}
}

func TestListedFiltersSortsAndReturnsDefensiveCopy(t *testing.T) {
	c := openLoaded(t)

	got := c.Listed()
	if len(got) != 2 {
		t.Fatalf("want 2 listed records, got %d: %+v", len(got), got)
	}
	if got[0].CorpCode != "00126380" || got[1].CorpCode != "02345678" {
		t.Fatalf("not sorted by corp_code: %+v", got)
	}

	got[0].CorpName = "mutated"
	again := c.Listed()
	if again[0].CorpName != "삼성전자" {
		t.Fatalf("Listed exposed cache storage: %+v", again[0])
	}
}

func TestRefreshPersistenceFailurePreservesMemoryAndFile(t *testing.T) {
	dir := t.TempDir()
	c := Open(dir)
	if err := c.Refresh(context.Background(), func(context.Context) ([]byte, error) {
		return fixtureZip(t), nil
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(c.path())
	if err != nil {
		t.Fatal(err)
	}
	c.persist = func(string, []byte) error { return errors.New("disk full") }
	newZip := fixtureXMLZip(t, `<result><list><corp_code>99999999</corp_code><corp_name>새회사</corp_name><stock_code>999999</stock_code></list></result>`)

	err = c.Refresh(context.Background(), func(context.Context) ([]byte, error) { return newZip, nil })
	if err == nil || err.Error() != "disk full" {
		t.Fatalf("want disk full, got %v", err)
	}
	if _, ok := c.ByCode("00126380"); !ok {
		t.Fatal("old in-memory index was replaced after persistence failure")
	}
	if _, ok := c.ByCode("99999999"); ok {
		t.Fatal("new in-memory record became visible after persistence failure")
	}
	after, err := os.ReadFile(c.path())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("cache file changed after persistence failure")
	}
}

func TestRefreshUsesUniqueTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	legacyTmp := filepath.Join(dir, "corpcode.json.tmp")
	if err := os.WriteFile(legacyTmp, []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Open(dir)
	if err := c.Refresh(context.Background(), func(context.Context) ([]byte, error) {
		return fixtureZip(t), nil
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(legacyTmp)
	if err != nil || string(b) != "occupied" {
		t.Fatalf("legacy temp collision: body=%q err=%v", b, err)
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".corpcode.json.tmp-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary files leaked: %v", matches)
	}
}

func TestRefreshUniqueTemporaryFilesDoNotCollide(t *testing.T) {
	dir := t.TempDir()
	caches := []*Cache{Open(dir), Open(dir)}
	fixtures := [][]byte{
		fixtureXMLZip(t, `<result><list><corp_code>00000001</corp_code><corp_name>첫회사</corp_name><stock_code>000001</stock_code></list></result>`),
		fixtureXMLZip(t, `<result><list><corp_code>00000002</corp_code><corp_name>둘회사</corp_name><stock_code>000002</stock_code></list></result>`),
	}
	start := make(chan struct{})
	errs := make(chan error, len(caches))
	var ready stdsync.WaitGroup
	ready.Add(len(caches))
	for i := range caches {
		go func(i int) {
			ready.Done()
			<-start
			errs <- caches[i].Refresh(context.Background(), func(context.Context) ([]byte, error) {
				return fixtures[i], nil
			})
		}(i)
	}
	ready.Wait()
	close(start)
	for range caches {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent refresh failed: %v", err)
		}
	}

	reloaded := Open(dir)
	if err := reloaded.Load(); err != nil {
		t.Fatalf("winning cache file is invalid: %v", err)
	}
	if n, _, _ := reloaded.Status(); n != 1 {
		t.Fatalf("winning cache has %d records, want 1", n)
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".corpcode.json.tmp-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary files leaked: %v", matches)
	}
}
