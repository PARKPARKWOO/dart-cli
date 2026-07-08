package registry

import (
	"context"
	"strings"
	"testing"
)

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
