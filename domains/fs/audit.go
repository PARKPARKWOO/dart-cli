package fs

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
	"github.com/PARKPARKWOO/dart-cli/domains/doc"
)

type auditFiling struct {
	RceptNo  string `json:"rcept_no"`
	ReportNm string `json:"report_nm"`
	RceptDt  string `json:"rcept_dt"`
}

// findAuditReport locates the audit report filing for corpCode/year.
// fsDiv OFS → "감사보고서", CFS → "연결감사보고서". Latest rcept_dt wins
// (so 기재정정 supersedes the original). report_nm embeds the fiscal year
// as "(YYYY.MM)" which also covers non-December year ends.
func findAuditReport(ctx context.Context, env registry.Env, corpCode, year, fsDiv string) (auditFiling, error) {
	y, err := strconv.Atoi(year)
	if err != nil {
		return auditFiling{}, fmt.Errorf("invalid year %q", year)
	}
	q := url.Values{
		"corp_code": {corpCode},
		"bgn_de":    {fmt.Sprintf("%d0101", y)},
		"end_de":    {fmt.Sprintf("%d1231", y+1)},
		"page_no":   {"1"},
		"page_count": {"100"},
	}
	var resp struct {
		List []auditFiling `json:"list"`
	}
	if err := env.Client.Get(ctx, "/list.json", q, &resp); err != nil {
		if errors.Is(err, transport.ErrNoData) {
			return auditFiling{}, fmt.Errorf("no filings for %s in %d~%d", corpCode, y, y+1)
		}
		return auditFiling{}, err
	}
	yearTag := "(" + year + "."
	var matches []auditFiling
	for _, f := range resp.List {
		nm := strings.Join(strings.Fields(f.ReportNm), "")
		if !strings.Contains(nm, "감사보고서") || !strings.Contains(nm, yearTag) {
			continue
		}
		isConsolidated := strings.Contains(nm, "연결감사보고서")
		if (fsDiv == "CFS") != isConsolidated {
			continue
		}
		matches = append(matches, f)
	}
	if len(matches) == 0 {
		kind := "감사보고서"
		if fsDiv == "CFS" {
			kind = "연결감사보고서"
		}
		return auditFiling{}, fmt.Errorf("%s %s(%s) not found for %s (fs.full이 되는 상장·정기보고서 법인이면 fs.full 사용)", year, kind, fsDiv, corpCode)
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].RceptDt > matches[j].RceptDt })
	return matches[0], nil
}

func registerAudit() {
	registry.Register(registry.Operation{
		Name: "fs.audit", Summary: "감사보고서 원문에서 핵심 재무계정 추출 (비상장 외감법인용 — fs.full 공백 보완)",
		KeyRequired: true,
		Params: []registry.Param{
			{Name: "corpCode", In: "query", Type: "string", Required: true, Desc: "8자리 고유번호"},
			{Name: "year", In: "query", Type: "string", Required: true, Desc: "사업연도 YYYY (report_nm의 (YYYY.MM) 기준 — 3월 결산 등 비12월 결산 포함)"},
			{Name: "fsDiv", In: "query", Type: "string", Required: false, Desc: "OFS 별도=감사보고서(기본) / CFS 연결=연결감사보고서"},
			{Name: "rceptNo", In: "query", Type: "string", Required: false, Desc: "접수번호 직접 지정 (탐색 생략)"},
			{Name: "full", In: "query", Type: "bool", Required: false, Desc: "true면 파싱된 전체 라인 수 등 디버그 메타 포함"},
		},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			fsDiv := registry.Str(in, "fsDiv")
			if fsDiv == "" {
				fsDiv = "OFS"
			}
			if fsDiv != "OFS" && fsDiv != "CFS" {
				return nil, fmt.Errorf("invalid fsDiv %q (OFS|CFS)", fsDiv)
			}
			filing := auditFiling{RceptNo: registry.Str(in, "rceptNo")}
			if filing.RceptNo == "" {
				var err error
				filing, err = findAuditReport(ctx, env, registry.Str(in, "corpCode"), registry.Str(in, "year"), fsDiv)
				if err != nil {
					return nil, err
				}
			}
			files, err := doc.Fetch(ctx, env, filing.RceptNo)
			if err != nil {
				return nil, err
			}
			main := doc.Main(files, filing.RceptNo)
			lines := doc.Tokenize(main.Data)
			res := parseAudit(lines)

			out := map[string]any{
				"corp_code": registry.Str(in, "corpCode"),
				"year":      registry.Str(in, "year"),
				"fs_div":    fsDiv,
				"rcept_no":  filing.RceptNo,
				"report_nm": filing.ReportNm,
				"rcept_dt":  filing.RceptDt,
				"unit_note": res.UnitNote,
				"accounts":  res.Accounts,
				"count":     len(res.Accounts),
				"missing":   res.Missing,
				"viewer_url": "https://dart.fss.or.kr/dsaf001/main.do?rcpNo=" + filing.RceptNo,
				"caveat":    "원문 휴리스틱 파싱 — 금액은 viewer_url 원문과 대조 권장. 단위는 unit_note 기준으로 원 환산 완료.",
			}
			if registry.Str(in, "full") == "true" {
				out["parsed_lines"] = len(lines)
				out["main_file"] = main.Name
			}
			return out, nil
		},
	})
}
