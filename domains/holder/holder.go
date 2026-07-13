// Package holder registers ownership ops: DS002 최대주주(연도형) +
// DS004 임원·주요주주/대량보유(비연도형 — corpCode만).
package holder

import (
	"context"
	"errors"
	"net/url"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
	"github.com/PARKPARKWOO/dart-cli/domains/report"
)

func simpleQuery(in map[string]any) url.Values {
	return url.Values{"corp_code": {registry.Str(in, "corpCode")}}
}

func simple(name, summary, path string) registry.Operation {
	return registry.Operation{
		Name: name, Summary: summary, KeyRequired: true,
		Params: []registry.Param{
			{Name: "corpCode", In: "query", Type: "string", Required: true, Desc: "8자리 고유번호"},
		},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			var resp struct {
				List []map[string]any `json:"list"`
			}
			err := env.Client.Get(ctx, path, simpleQuery(in), &resp)
			if errors.Is(err, transport.ErrNoData) {
				return map[string]any{"list": []map[string]any{}, "count": 0}, nil
			}
			if err != nil {
				return nil, err
			}
			return map[string]any{"list": resp.List, "count": len(resp.List)}, nil
		},
		InvokeRaw: func(ctx context.Context, env registry.Env, in map[string]any) (transport.JSONResult, error) {
			return env.Client.GetJSON(ctx, path, simpleQuery(in))
		},
	}
}

func Register() {
	registry.Register(report.Periodic("holder.major", "최대주주 현황", "/hyslrSttus.json"))
	registry.Register(report.Periodic("holder.majorChg", "최대주주 변동현황", "/hyslrChgSttus.json"))
	registry.Register(simple("holder.exec", "임원·주요주주 소유보고", "/elestock.json"))
	registry.Register(simple("holder.mass", "대량보유 상황보고", "/majorstock.json"))
}
