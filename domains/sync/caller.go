package sync

import (
	"context"
	"errors"
	"fmt"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

// GovernedCaller is the only registry execution path used by sync. Operation
// lookup and validation happen before quota is consumed.
type GovernedCaller struct {
	governor *Governor
	env      registry.Env
}

func NewGovernedCaller(governor *Governor, env registry.Env) *GovernedCaller {
	return &GovernedCaller{governor: governor, env: env}
}

// Do governs an arbitrary one-call closure, such as corpCode ZIP refresh.
func (c *GovernedCaller) Do(ctx context.Context, call func(context.Context) error) error {
	if c == nil || c.governor == nil {
		return errors.New("uninitialized governed caller")
	}
	return c.governor.Do(ctx, call)
}

func (c *GovernedCaller) Invoke(ctx context.Context, name string, in map[string]any) (any, error) {
	op, err := resolveOperation(name, in)
	if err != nil {
		return nil, err
	}
	if op.Invoke == nil {
		return nil, fmt.Errorf("operation %q does not support invocation", name)
	}
	var out any
	err = c.Do(ctx, func(ctx context.Context) error {
		var callErr error
		out, callErr = op.Invoke(ctx, c.env, in)
		return callErr
	})
	return out, err
}

func (c *GovernedCaller) InvokeRaw(ctx context.Context, name string, in map[string]any) (transport.JSONResult, error) {
	op, err := resolveOperation(name, in)
	if err != nil {
		return transport.JSONResult{}, err
	}
	if op.InvokeRaw == nil {
		return transport.JSONResult{}, fmt.Errorf("operation %q does not support raw invocation", name)
	}
	var out transport.JSONResult
	err = c.Do(ctx, func(ctx context.Context) error {
		var callErr error
		out, callErr = op.InvokeRaw(ctx, c.env, in)
		return callErr
	})
	return out, err
}

func resolveOperation(name string, in map[string]any) (registry.Operation, error) {
	op, ok := registry.Get(name)
	if !ok {
		return registry.Operation{}, fmt.Errorf("unknown operation %q", name)
	}
	if err := registry.ValidateParams(op, in); err != nil {
		return registry.Operation{}, err
	}
	return op, nil
}
