package registry

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

func TestEnvInvokerUsesRegistryValidationAndEnv(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	Register(Operation{
		Name:   "test.invoke",
		Params: []Param{{Name: "value", Required: true}},
		Invoke: func(_ context.Context, env Env, in map[string]any) (any, error) {
			return map[string]any{"value": in["value"], "has_cache": env.Cache != nil}, nil
		},
	})
	invoker := EnvInvoker{Env: Env{}}
	if _, err := invoker.Invoke(context.Background(), "test.invoke", nil); err == nil {
		t.Fatal("missing required parameter accepted")
	}
	out, err := invoker.Invoke(context.Background(), "test.invoke", map[string]any{"value": "x"})
	if err != nil || out.(map[string]any)["value"] != "x" {
		t.Fatalf("out=%v err=%v", out, err)
	}
	if _, err := invoker.Invoke(context.Background(), "test.missing", nil); err == nil {
		t.Fatal("unknown operation accepted")
	}
}

func TestCoerceParamsProvidesCLIAndMCPTypeParity(t *testing.T) {
	op := Operation{Name: "typed", Params: []Param{
		{Name: "name", Type: "string"}, {Name: "limit", Type: "int"}, {Name: "listed", Type: "bool"},
	}}
	in := map[string]any{"name": "삼성전자", "limit": "5", "listed": "true", "unknown": "kept"}
	if err := CoerceParams(op, in); err != nil {
		t.Fatal(err)
	}
	if in["limit"] != 5 || in["listed"] != true || in["name"] != "삼성전자" || in["unknown"] != "kept" {
		t.Fatalf("coerced=%+v", in)
	}
	for _, tc := range []map[string]any{
		{"limit": "1.5"}, {"limit": 1.5}, {"listed": "not-bool"}, {"listed": 1}, {"name": 7},
	} {
		if err := CoerceParams(op, tc); err == nil {
			t.Fatalf("invalid value accepted: %+v", tc)
		}
	}
}

func TestEnvInvokerRejectsFractionalTypedJSONNumbers(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	Register(Operation{
		Name: "test.typed", Params: []Param{{Name: "limit", Type: "int", Required: true}},
		Invoke: func(_ context.Context, _ Env, in map[string]any) (any, error) {
			return in["limit"], nil
		},
	})
	invoker := EnvInvoker{Env: Env{}}
	out, err := invoker.Invoke(context.Background(), "test.typed", map[string]any{"limit": float64(2)})
	if err != nil || out != 2 {
		t.Fatalf("out=%v err=%v", out, err)
	}
	if _, err := invoker.Invoke(context.Background(), "test.typed", map[string]any{"limit": 1.5}); err == nil {
		t.Fatal("fractional JSON number accepted as int")
	}
}

func TestCoerceIntRejectsMachineIntOverflow(t *testing.T) {
	limit := math.Ldexp(1, strconv.IntSize-1)
	unsignedLimit := uint64(1) << (strconv.IntSize - 1)

	for _, value := range []any{
		limit,
		math.Nextafter(-limit, math.Inf(-1)),
		json.Number(strconv.FormatUint(unsignedLimit, 10)),
		json.Number("-" + strconv.FormatUint(unsignedLimit+1, 10)),
	} {
		if _, err := coerceInt(value); err == nil {
			t.Fatalf("overflowing value accepted: %v (%T)", value, value)
		}
	}

	for _, value := range []any{
		-limit,
		math.Nextafter(limit, 0),
		json.Number("-" + strconv.FormatUint(unsignedLimit, 10)),
	} {
		if _, err := coerceInt(value); err != nil {
			t.Fatalf("in-range value rejected: %v (%T): %v", value, value, err)
		}
	}
}

func op() Operation {
	return Operation{
		Name: "corp.find", Summary: "find corporation", KeyRequired: true,
		Params: []Param{{Name: "query", In: "query", Type: "string", Required: true}},
		Invoke: func(ctx context.Context, env Env, in map[string]any) (any, error) {
			return "ok", nil
		},
	}
}

func TestRegisterAndGet(t *testing.T) {
	t.Cleanup(Reset)
	Register(op())
	got, ok := Get("corp.find")
	if !ok || got.Summary != "find corporation" {
		t.Fatalf("ok=%v %+v", ok, got)
	}
}

func TestInvokeRawIsOptionalAndPreserved(t *testing.T) {
	t.Cleanup(Reset)
	withoutRaw := op()
	Register(withoutRaw)
	got, _ := Get(withoutRaw.Name)
	if got.InvokeRaw != nil {
		t.Fatal("local operation must be allowed to omit InvokeRaw")
	}

	withRaw := op()
	withRaw.Name = "corp.profile"
	withRaw.InvokeRaw = func(context.Context, Env, map[string]any) (transport.JSONResult, error) {
		return transport.JSONResult{Status: "000"}, nil
	}
	Register(withRaw)
	got, _ = Get(withRaw.Name)
	if got.InvokeRaw == nil {
		t.Fatal("registry dropped InvokeRaw")
	}
	res, err := got.InvokeRaw(context.Background(), Env{}, nil)
	if err != nil || res.Status != "000" {
		t.Fatalf("raw result=%+v err=%v", res, err)
	}
}

func TestValidateParamsRequired(t *testing.T) {
	err := ValidateParams(op(), map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "query") {
		t.Fatalf("want missing-param error, got %v", err)
	}
	if err := ValidateParams(op(), map[string]any{"query": "samsung"}); err != nil {
		t.Fatal(err)
	}
}

func TestAllSortedByName(t *testing.T) {
	t.Cleanup(Reset)
	Register(Operation{Name: "z.op"})
	Register(Operation{Name: "a.op"})
	all := All()
	if len(all) < 2 || all[0].Name > all[len(all)-1].Name {
		t.Fatalf("not sorted: %+v", all)
	}
}

func TestParamHelpers(t *testing.T) {
	in := map[string]any{"s": "v", "b": true, "f": float64(7), "i": 3}
	if Str(in, "s") != "v" || Str(in, "none") != "" {
		t.Fatal("Str")
	}
	if !Bool(in, "b") || Bool(in, "none") {
		t.Fatal("Bool")
	}
	if Int(in, "f") != 7 || Int(in, "i") != 3 || Int(in, "none") != 0 {
		t.Fatal("Int")
	}
}
