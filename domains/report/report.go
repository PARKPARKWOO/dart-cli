// Package report registers DS002 periodic-report info ops from a
// declarative table — corpCode/year/reprtCode is the uniform signature.
package report

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

var validReprt = map[string]bool{"11011": true, "11012": true, "11013": true, "11014": true}

func periodicQuery(in map[string]any) (url.Values, error) {
	reprt := registry.Str(in, "reprtCode")
	if reprt == "" {
		reprt = "11011"
	}
	if !validReprt[reprt] {
		return nil, fmt.Errorf("invalid reprtCode %q (11011|11012|11013|11014)", reprt)
	}
	return url.Values{
		"corp_code":  {registry.Str(in, "corpCode")},
		"bsns_year":  {registry.Str(in, "year")},
		"reprt_code": {reprt},
	}, nil
}

// Periodic builds the standard DS002 op: corp_code + bsns_year + reprt_code
// → {list, count}. Exported so domains/holder reuses it for hyslr*.
func Periodic(name, summary, path string) registry.Operation {
	return registry.Operation{
		Name: name, Summary: summary, KeyRequired: true,
		Params: []registry.Param{
			{Name: "corpCode", In: "query", Type: "string", Required: true, Desc: "8자리 고유번호"},
			{Name: "year", In: "query", Type: "string", Required: true, Desc: "사업연도 YYYY"},
			{Name: "reprtCode", In: "query", Type: "string", Required: false, Desc: "11011 사업(기본)/11012/11013/11014"},
		},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			q, err := periodicQuery(in)
			if err != nil {
				return nil, err
			}
			var resp struct {
				List []map[string]any `json:"list"`
			}
			err = env.Client.Get(ctx, path, q, &resp)
			if errors.Is(err, transport.ErrNoData) {
				return map[string]any{"list": []map[string]any{}, "count": 0}, nil
			}
			if err != nil {
				return nil, err
			}
			return map[string]any{"list": resp.List, "count": len(resp.List)}, nil
		},
		InvokeRaw: func(ctx context.Context, env registry.Env, in map[string]any) (transport.JSONResult, error) {
			q, err := periodicQuery(in)
			if err != nil {
				return transport.JSONResult{}, err
			}
			return env.Client.GetJSON(ctx, path, q)
		},
	}
}

// table: DS002 검증된 12종. 추가 시 공식 가이드(apiGrpCd=DS002)와 대조 후
// 이 테이블에만 행을 추가한다.
var table = []struct{ name, summary, path string }{
	{"report.dividend", "배당에 관한 사항", "/alotMatter.json"},
	{"report.capIncrease", "증자(감자) 현황", "/irdsSttus.json"},
	{"report.treasury", "자기주식 취득·처분 현황", "/tesstkAcqsDspsSttus.json"},
	{"report.minorityHolders", "소액주주 현황", "/mrhlSttus.json"},
	{"report.execs", "임원 현황", "/exctvSttus.json"},
	{"report.employees", "직원 현황", "/empSttus.json"},
	{"report.execPayAll", "이사·감사 전체 보수현황", "/hmvAuditAllSttus.json"},
	{"report.execPayIndividual", "이사·감사 개인별 보수현황", "/hmvAuditIndvdlBySttus.json"},
	{"report.payTop5", "개인별 보수지급 금액 (5억 이상)", "/indvdlByPay.json"},
	{"report.otherInvestments", "타법인 출자현황", "/otrCprInvstmntSttus.json"},
	{"report.stockTotal", "주식의 총수 현황", "/stockTotqySttus.json"},
	{"report.auditOpinion", "회계감사인 명칭 및 감사의견", "/accnutAdtorNmNdAdtOpinion.json"},
}

func Register() {
	for _, row := range table {
		registry.Register(Periodic(row.name, row.summary, row.path))
	}
}
