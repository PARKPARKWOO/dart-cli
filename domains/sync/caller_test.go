package sync

import (
	"context"
	"strings"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

func newCallerTestGovernor(t *testing.T) (*Governor, *fakeClock, *State) {
	t.Helper()
	clock := &fakeClock{now: testNow()}
	state := governorState("20260710", 0, 100)
	g, _ := newTestGovernor(t, state, 100, clock)
	return g, clock, state
}

func TestGovernedCallerInvokeAndInvokeRawUseOneGovernedPath(t *testing.T) {
	t.Cleanup(registry.Reset)
	invokeCalls, rawCalls := 0, 0
	registry.Register(registry.Operation{
		Name: "test.remote",
		Params: []registry.Param{
			{Name: "corpCode", Required: true},
		},
		Invoke: func(context.Context, registry.Env, map[string]any) (any, error) {
			invokeCalls++
			return map[string]any{"ok": true}, nil
		},
		InvokeRaw: func(context.Context, registry.Env, map[string]any) (transport.JSONResult, error) {
			rawCalls++
			return transport.JSONResult{Raw: []byte(`{"status":"000"}`), Status: "000"}, nil
		},
	})
	g, clock, state := newCallerTestGovernor(t)
	caller := NewGovernedCaller(g, registry.Env{})

	out, err := caller.Invoke(context.Background(), "test.remote", map[string]any{"corpCode": "00126380"})
	if err != nil || out.(map[string]any)["ok"] != true {
		t.Fatalf("out=%v err=%v", out, err)
	}
	raw, err := caller.InvokeRaw(context.Background(), "test.remote", map[string]any{"corpCode": "00126380"})
	if err != nil || raw.Status != "000" || string(raw.Raw) != `{"status":"000"}` {
		t.Fatalf("raw=%+v err=%v", raw, err)
	}
	if invokeCalls != 1 || rawCalls != 1 || state.Quota.Used != 2 {
		t.Fatalf("invoke=%d raw=%d state=%+v", invokeCalls, rawCalls, state)
	}
	if len(clock.sleeps) != 1 || clock.sleeps[0] != MinCallInterval {
		t.Fatalf("sleeps=%v", clock.sleeps)
	}
}

func TestGovernedCallerValidatesBeforeConsumingQuota(t *testing.T) {
	t.Cleanup(registry.Reset)
	registry.Register(registry.Operation{
		Name:   "test.required",
		Params: []registry.Param{{Name: "year", Required: true}},
		Invoke: func(context.Context, registry.Env, map[string]any) (any, error) {
			t.Fatal("invalid call reached operation")
			return nil, nil
		},
	})
	g, _, state := newCallerTestGovernor(t)
	caller := NewGovernedCaller(g, registry.Env{})

	if _, err := caller.Invoke(context.Background(), "missing", nil); err == nil || !strings.Contains(err.Error(), "unknown operation") {
		t.Fatalf("unknown err=%v", err)
	}
	if _, err := caller.Invoke(context.Background(), "test.required", nil); err == nil || !strings.Contains(err.Error(), "missing required param") {
		t.Fatalf("validation err=%v", err)
	}
	if _, err := caller.InvokeRaw(context.Background(), "test.required", map[string]any{"year": "2025"}); err == nil || !strings.Contains(err.Error(), "raw invocation") {
		t.Fatalf("raw support err=%v", err)
	}
	if state.Quota.Used != 0 {
		t.Fatalf("invalid calls consumed quota: %+v", state)
	}
}

func TestGovernedCallerDoWrapsArbitraryClosure(t *testing.T) {
	g, _, state := newCallerTestGovernor(t)
	caller := NewGovernedCaller(g, registry.Env{})
	calls := 0
	err := caller.Do(context.Background(), func(context.Context) error {
		calls++
		return nil
	})
	if err != nil || calls != 1 || state.Quota.Used != 1 {
		t.Fatalf("calls=%d state=%+v err=%v", calls, state, err)
	}
}
