// Package fs registers financial statement ops (fnlttSinglAcntAll —
// the full-account endpoint; 2015+ years only; amounts are strings in KRW).
package fs

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

var validReprt = map[string]bool{"11011": true, "11012": true, "11013": true, "11014": true}

const fullPath = "/fnlttSinglAcntAll.json"

func fullQuery(in map[string]any) (url.Values, error) {
	reprt := registry.Str(in, "reprtCode")
	if reprt == "" {
		reprt = "11011"
	}
	if !validReprt[reprt] {
		return nil, fmt.Errorf("invalid reprtCode %q (11011|11012|11013|11014)", reprt)
	}
	fsDiv := registry.Str(in, "fsDiv")
	if fsDiv == "" {
		fsDiv = "CFS"
	}
	return url.Values{
		"corp_code":  {registry.Str(in, "corpCode")},
		"bsns_year":  {registry.Str(in, "year")},
		"reprt_code": {reprt},
		"fs_div":     {fsDiv},
	}, nil
}

func Register() {
	registerAudit()
	registry.Register(registry.Operation{
		Name: "fs.full", Summary: "단일회사 전체 재무제표 (사업/반기/분기, CFS/OFS)",
		KeyRequired: true,
		Params: []registry.Param{
			{Name: "corpCode", In: "query", Type: "string", Required: true, Desc: "8자리 고유번호"},
			{Name: "year", In: "query", Type: "string", Required: true, Desc: "사업연도 YYYY (2015 이후)"},
			{Name: "reprtCode", In: "query", Type: "string", Required: false, Desc: "11011 사업(기본)/11012 반기/11013 1분기/11014 3분기"},
			{Name: "fsDiv", In: "query", Type: "string", Required: false, Desc: "CFS 연결(기본)/OFS 별도"},
		},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			q, err := fullQuery(in)
			if err != nil {
				return nil, err
			}
			var resp struct {
				List []map[string]any `json:"list"`
			}
			err = env.Client.Get(ctx, fullPath, q, &resp)
			if errors.Is(err, transport.ErrNoData) {
				return map[string]any{"list": []map[string]any{}, "count": 0}, nil
			}
			if err != nil {
				return nil, err
			}
			return map[string]any{"list": resp.List, "count": len(resp.List)}, nil
		},
		InvokeRaw: func(ctx context.Context, env registry.Env, in map[string]any) (transport.JSONResult, error) {
			q, err := fullQuery(in)
			if err != nil {
				return transport.JSONResult{}, err
			}
			return env.Client.GetJSON(ctx, fullPath, q)
		},
	})
}
