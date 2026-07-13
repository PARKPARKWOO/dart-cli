// Package corp registers corp_code resolution and company profile ops.
package corp

import (
	"context"
	"errors"
	"net/url"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

const profilePath = "/company.json"

func profileQuery(in map[string]any) url.Values {
	return url.Values{"corp_code": {registry.Str(in, "corpCode")}}
}

func Register() {
	registry.Register(registry.Operation{
		Name: "corp.find", Summary: "회사명/종목코드/고유번호로 corp_code 검색 (로컬 캐시, 키 불필요)",
		KeyRequired: false,
		Params: []registry.Param{
			{Name: "query", In: "query", Type: "string", Required: true, Desc: "회사명·6자리 종목코드·8자리 고유번호"},
			{Name: "limit", In: "query", Type: "int", Required: false, Desc: "최대 후보 수 (기본 10)"},
			{Name: "listedFirst", In: "query", Type: "bool", Required: false, Desc: "상장사 우선 정렬"},
		},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			if n, _, _ := env.Cache.Status(); n == 0 {
				if err := env.Cache.Load(); err != nil {
					return nil, err // ErrEmpty carries the refresh hint
				}
			}
			limit := registry.Int(in, "limit")
			cands := env.Cache.Find(registry.Str(in, "query"), limit, registry.Bool(in, "listedFirst"))
			return map[string]any{"candidates": cands, "count": len(cands)}, nil
		},
	})
	registry.Register(registry.Operation{
		Name: "corp.profile", Summary: "기업개황 (사업자·법인등록번호, 대표자, 업종, 결산월)",
		KeyRequired: true,
		Params: []registry.Param{
			{Name: "corpCode", In: "query", Type: "string", Required: true, Desc: "8자리 고유번호 (corp.find로 조회)"},
		},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			out := map[string]any{}
			err := env.Client.Get(ctx, profilePath, profileQuery(in), &out)
			if errors.Is(err, transport.ErrNoData) {
				return map[string]any{"found": false}, nil
			}
			if err != nil {
				return nil, err
			}
			out["found"] = true
			return out, nil
		},
		InvokeRaw: func(ctx context.Context, env registry.Env, in map[string]any) (transport.JSONResult, error) {
			return env.Client.GetJSON(ctx, profilePath, profileQuery(in))
		},
	})
	registry.Register(registry.Operation{
		Name: "cache.status", Summary: "corp_code 캐시 상태 (건수·수집시각·stale)",
		KeyRequired: false,
		Params:      []registry.Param{},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			if n, _, _ := env.Cache.Status(); n == 0 {
				env.Cache.Load() // 비어있어도 status는 성공해야 함
			}
			n, at, stale := env.Cache.Status()
			return map[string]any{"records": n, "fetchedAt": at, "stale": stale}, nil
		},
	})
	registry.Register(registry.Operation{
		Name: "cache.refresh", Summary: "corpCode.xml 재다운로드 (쿼터 1건 소모)",
		KeyRequired: true,
		Params:      []registry.Param{},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			err := env.Cache.RefreshValidated(ctx, func(ctx context.Context) ([]byte, error) {
				return env.Client.GetRaw(ctx, "/corpCode.xml", nil)
			}, env.CorpCacheRefreshValidator)
			if err != nil {
				return nil, err
			}
			n, at, stale := env.Cache.Status()
			return map[string]any{"records": n, "fetchedAt": at, "stale": stale}, nil
		},
	})
}
