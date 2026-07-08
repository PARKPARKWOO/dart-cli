// Package mcpserver exposes curated MCP tools over the operation registry.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"

	"github.com/PARKPARKWOO/dart-cli/core/redact"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
)

// RunOp is the single execution path for every tool.
func RunOp(ctx context.Context, env registry.Env, opName string, in map[string]any) (any, error) {
	op, ok := registry.Get(opName)
	if !ok {
		return nil, fmt.Errorf("unknown operation %q", opName)
	}
	if err := registry.ValidateParams(op, in); err != nil {
		return nil, err
	}
	out, err := op.Invoke(ctx, env, in)
	if err != nil {
		return nil, errors.New(redact.Apply(err.Error()))
	}
	return out, nil
}

type toolSpec struct {
	name, desc, opName string
	rename             map[string]string
	opts               []mcplib.ToolOption
	transform          func(in map[string]any) // e.g. get_ownership kind 스위치
}

var ownershipKind = map[string]string{
	"major": "holder.major", "majorChg": "holder.majorChg", "exec": "holder.exec", "mass": "holder.mass",
}

var specs = []toolSpec{
	{name: "resolve_corp", desc: "회사명/종목코드로 DART corp_code 검색. 다중 후보는 candidates 배열로 반환", opName: "corp.find",
		rename: map[string]string{"query": "query", "limit": "limit", "listed_first": "listedFirst"},
		opts: []mcplib.ToolOption{
			mcplib.WithString("query", mcplib.Required(), mcplib.Description("회사명·6자리 종목코드·8자리 고유번호")),
			mcplib.WithNumber("limit", mcplib.Description("최대 후보 수(기본 10)")),
			mcplib.WithBoolean("listed_first", mcplib.Description("상장사 우선 정렬")),
		}},
	{name: "get_company", desc: "기업개황(사업자·법인등록번호, 대표자, 업종, 결산월)", opName: "corp.profile",
		rename: map[string]string{"corp_code": "corpCode"},
		opts:   []mcplib.ToolOption{mcplib.WithString("corp_code", mcplib.Required(), mcplib.Description("8자리 고유번호"))}},
	{name: "get_financials", desc: "전체 재무제표(매출·영업이익·순이익·자산·부채·자본 등 전 계정)", opName: "fs.full",
		rename: map[string]string{"corp_code": "corpCode", "year": "year", "reprt_code": "reprtCode", "fs_div": "fsDiv"},
		opts: []mcplib.ToolOption{
			mcplib.WithString("corp_code", mcplib.Required(), mcplib.Description("8자리 고유번호")),
			mcplib.WithString("year", mcplib.Required(), mcplib.Description("사업연도 YYYY(2015+)")),
			mcplib.WithString("reprt_code", mcplib.Description("11011 사업(기본)/11012 반기/11013 1Q/11014 3Q")),
			mcplib.WithString("fs_div", mcplib.Description("CFS 연결(기본)/OFS 별도")),
		}},
	{name: "list_filings", desc: "공시검색(기간·유형 필터)", opName: "filing.list",
		rename: map[string]string{"corp_code": "corpCode", "bgn_de": "bgnDe", "end_de": "endDe", "pblntf_ty": "pblntfTy", "page_no": "pageNo"},
		opts: []mcplib.ToolOption{
			mcplib.WithString("corp_code", mcplib.Description("8자리 고유번호(없으면 전체)")),
			mcplib.WithString("bgn_de", mcplib.Description("시작일 YYYYMMDD")),
			mcplib.WithString("end_de", mcplib.Description("종료일 YYYYMMDD")),
			mcplib.WithString("pblntf_ty", mcplib.Description("A정기 B주요사항 C발행 D지분 E기타")),
			mcplib.WithNumber("page_no", mcplib.Description("페이지(기본 1)")),
		}},
	{name: "get_ownership", desc: "지배구조: kind=major 최대주주(기본)/majorChg 변동/exec 임원·주요주주/mass 대량보유", opName: "holder.major",
		rename: map[string]string{"corp_code": "corpCode", "year": "year"},
		opts: []mcplib.ToolOption{
			mcplib.WithString("corp_code", mcplib.Required(), mcplib.Description("8자리 고유번호")),
			mcplib.WithString("kind", mcplib.Description("major(기본)|majorChg|exec|mass")),
			mcplib.WithString("year", mcplib.Description("major/majorChg일 때 사업연도")),
		},
		transform: func(in map[string]any) {
			if k, _ := in["kind"].(string); k != "" {
				delete(in, "kind")
				if op, ok := ownershipKind[k]; ok {
					in["__op"] = op
				} else {
					in["__op"] = "invalid ownership kind " + k
				}
			}
		}},
}

func toolNames() []string {
	names := make([]string, 0, len(specs)+2)
	for _, s := range specs {
		names = append(names, s.name)
	}
	return append(names, "opendart_ops", "opendart_call")
}

func resultJSON(v any) (string, bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// Serve runs the MCP server on stdio. NOTE: mcp-go's ServeStdio manages
// its own signals; ctx is not honored for cancellation.
func Serve(ctx context.Context, env registry.Env, version string) error {
	s := mcpsrv.NewMCPServer("opendart", version)
	for _, sp := range specs {
		sp := sp
		s.AddTool(mcplib.NewTool(sp.name, append([]mcplib.ToolOption{mcplib.WithDescription(sp.desc)}, sp.opts...)...),
			func(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
				args := req.GetArguments()
				mapped := map[string]any{}
				for k, v := range args {
					if nk, ok := sp.rename[k]; ok {
						mapped[nk] = v
					} else {
						mapped[k] = v
					}
				}
				opName := sp.opName
				if sp.transform != nil {
					sp.transform(mapped)
					if o, ok := mapped["__op"].(string); ok {
						opName = o
						delete(mapped, "__op")
					}
				}
				out, err := RunOp(ctx, env, opName, mapped)
				if err != nil {
					return mcplib.NewToolResultError(err.Error()), nil
				}
				txt, ok := resultJSON(out)
				if !ok {
					return mcplib.NewToolResultError("result serialization failed"), nil
				}
				return mcplib.NewToolResultText(txt), nil
			})
	}
	s.AddTool(mcplib.NewTool("opendart_ops", mcplib.WithDescription("전체 오퍼레이션 목록 (opendart_call용)")),
		func(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
			type opInfo struct {
				Name, Summary string
				KeyRequired   bool
			}
			var out []opInfo
			for _, op := range registry.All() {
				out = append(out, opInfo{op.Name, op.Summary, op.KeyRequired})
			}
			txt, _ := resultJSON(out)
			return mcplib.NewToolResultText(txt), nil
		})
	s.AddTool(mcplib.NewTool("opendart_call",
		mcplib.WithDescription("레지스트리 오퍼레이션 직접 호출 (escape hatch — DS002 보고서 항목 등)"),
		mcplib.WithString("op", mcplib.Required(), mcplib.Description("operation name from opendart_ops")),
		mcplib.WithObject("args", mcplib.Description("operation params"))),
		func(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
			args := req.GetArguments()
			opName, _ := args["op"].(string)
			opArgs, _ := args["args"].(map[string]any)
			if opArgs == nil {
				opArgs = map[string]any{}
			}
			out, err := RunOp(ctx, env, opName, opArgs)
			if err != nil {
				return mcplib.NewToolResultError(err.Error()), nil
			}
			txt, _ := resultJSON(out)
			return mcplib.NewToolResultText(txt), nil
		})
	return mcpsrv.ServeStdio(s)
}
