//go:build smoke

// Package smoke runs against the REAL DART API. Gated by build tag
// `smoke` + OPENDART_SMOKE=1 + OPENDART_API_KEY. The Coupang scenario
// is the v1 acceptance test: 팩트시트 confidence '높음' 재생산.
package smoke

import (
	"context"
	"os"
	"testing"

	opendart "github.com/PARKPARKWOO/dart-cli/cmd/opendart"
	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/domains"
	"github.com/PARKPARKWOO/dart-cli/frontends/mcpserver"
)

func gate(t *testing.T) registry.Env {
	t.Helper()
	if os.Getenv("OPENDART_SMOKE") != "1" {
		t.Skip("set OPENDART_SMOKE=1")
	}
	if os.Getenv("OPENDART_API_KEY") == "" {
		t.Skip("set OPENDART_API_KEY")
	}
	domains.RegisterAll()
	env, err := opendart.BuildEnv("")
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func run(t *testing.T, env registry.Env, op string, in map[string]any) map[string]any {
	t.Helper()
	out, err := mcpserver.RunOp(context.Background(), env, op, in)
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return out.(map[string]any)
}

func TestSmokeCacheRefresh(t *testing.T) {
	env := gate(t)
	out := run(t, env, "cache.refresh", map[string]any{})
	if out["records"].(int) < 100000 {
		t.Fatalf("suspiciously few records: %v", out["records"])
	}
}

// 쿠팡 시나리오 — 비상장 국내법인 쿠팡(주) 커버리지 검증
func TestSmokeCoupangScenario(t *testing.T) {
	env := gate(t)
	find := run(t, env, "corp.find", map[string]any{"query": "쿠팡"})
	cands := find["candidates"].([]corpcache.Record)
	if len(cands) == 0 {
		t.Fatal("쿠팡 not found in corp cache (비상장 커버리지 실패)")
	}
	corpCode := cands[0].CorpCode
	t.Logf("쿠팡 corp_code=%s", corpCode)

	prof := run(t, env, "corp.profile", map[string]any{"corpCode": corpCode})
	if prof["found"] != true || prof["bizr_no"] == "" {
		t.Fatalf("profile incomplete: %+v", prof) // 사업자번호가 팩트시트 공백 해소 핵심
	}
	t.Logf("사업자번호=%v 대표=%v", prof["bizr_no"], prof["ceo_nm"])

	fsOut := run(t, env, "fs.full", map[string]any{"corpCode": corpCode, "year": "2025"})
	t.Logf("재무 계정 수=%v (0이면 OFS/연도 조정 필요 — 결과 관찰 후 기록)", fsOut["count"])

	hold := run(t, env, "holder.major", map[string]any{"corpCode": corpCode, "year": "2025"})
	t.Logf("최대주주 rows=%v", hold["count"])
}

func TestSmokeSamsungListedPath(t *testing.T) {
	env := gate(t)
	find := run(t, env, "corp.find", map[string]any{"query": "005930"})
	cands := find["candidates"].([]corpcache.Record)
	if len(cands) != 1 {
		t.Fatalf("stock-code exact must be single: %d", len(cands))
	}
	corpCode := cands[0].CorpCode
	fsOut := run(t, env, "fs.full", map[string]any{"corpCode": corpCode, "year": "2024"})
	if fsOut["count"].(int) < 50 {
		t.Fatalf("삼성전자 2024 사업보고서 전체 계정이 %v개 — 비정상", fsOut["count"])
	}
	div := run(t, env, "report.dividend", map[string]any{"corpCode": corpCode, "year": "2024"})
	if div["count"].(int) < 1 {
		t.Fatalf("삼성전자 2024 배당 데이터 없음 — DS002 report 경로 비정상: %v", div["count"])
	}
}
