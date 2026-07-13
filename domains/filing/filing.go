// Package filing registers disclosure search (list.json).
package filing

import (
	"context"
	"errors"
	"net/url"
	"strconv"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

const listPath = "/list.json"

func listQuery(in map[string]any) url.Values {
	q := url.Values{}
	set := func(param, key string) {
		if v := registry.Str(in, key); v != "" {
			q.Set(param, v)
		}
	}
	set("corp_code", "corpCode")
	set("bgn_de", "bgnDe")
	set("end_de", "endDe")
	set("pblntf_ty", "pblntfTy")
	set("pblntf_detail_ty", "pblntfDetailTy")
	pageNo := registry.Int(in, "pageNo")
	if pageNo <= 0 {
		pageNo = 1
	}
	pageCount := registry.Int(in, "pageCount")
	if pageCount <= 0 || pageCount > 100 {
		pageCount = 100
	}
	q.Set("page_no", strconv.Itoa(pageNo))
	q.Set("page_count", strconv.Itoa(pageCount))
	return q
}

func Register() {
	registry.Register(registry.Operation{
		Name: "filing.list", Summary: "공시검색 (기간·유형 필터, 페이지네이션 메타 포함)",
		KeyRequired: true,
		Params: []registry.Param{
			{Name: "corpCode", In: "query", Type: "string", Required: false, Desc: "8자리 고유번호 (없으면 전체 공시)"},
			{Name: "bgnDe", In: "query", Type: "string", Required: false, Desc: "시작일 YYYYMMDD"},
			{Name: "endDe", In: "query", Type: "string", Required: false, Desc: "종료일 YYYYMMDD"},
			{Name: "pblntfTy", In: "query", Type: "string", Required: false, Desc: "공시유형 A정기 B주요사항 C발행 D지분 E기타 ..."},
			{Name: "pblntfDetailTy", In: "query", Type: "string", Required: false, Desc: "공시상세유형"},
			{Name: "pageNo", In: "query", Type: "int", Required: false, Desc: "페이지 (기본 1)"},
			{Name: "pageCount", In: "query", Type: "int", Required: false, Desc: "페이지당 건수 (기본·최대 100)"},
		},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			out := map[string]any{}
			err := env.Client.Get(ctx, listPath, listQuery(in), &out)
			if errors.Is(err, transport.ErrNoData) {
				return map[string]any{"list": []any{}, "total_count": 0}, nil
			}
			if err != nil {
				return nil, err
			}
			return out, nil
		},
		InvokeRaw: func(ctx context.Context, env registry.Env, in map[string]any) (transport.JSONResult, error) {
			return env.Client.GetJSON(ctx, listPath, listQuery(in))
		},
	})
}
