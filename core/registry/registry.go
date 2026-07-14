// Package registry is the single source of truth for operations.
// CLI commands and MCP tools are both generated from it.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"sync"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

// Env carries the runtime dependencies every Invoke receives.
type Env struct {
	Client                    transport.Backend
	Cache                     *corpcache.Cache
	CorpCacheRefreshValidator corpcache.RefreshValidator
}

// Invoker is the operation-level boundary shared by CLI/MCP frontends. The
// production implementation invokes the local registry with an Env; benchmark
// launchers may use an authenticated host-only broker implementation.
type Invoker interface {
	Invoke(context.Context, string, map[string]any) (any, error)
}

type EnvInvoker struct{ Env Env }

func (i EnvInvoker) Invoke(ctx context.Context, name string, in map[string]any) (any, error) {
	op, ok := Get(name)
	if !ok {
		return nil, fmt.Errorf("unknown operation %q", name)
	}
	if err := ValidateParams(op, in); err != nil {
		return nil, err
	}
	if err := CoerceParams(op, in); err != nil {
		return nil, err
	}
	return op.Invoke(ctx, i.Env, in)
}

type Param struct {
	Name     string
	In       string // "path" | "query" | "body"
	Type     string // "string" | "int" | "bool"
	Desc     string
	Required bool
}

type Operation struct {
	Name        string // "corp.find", "fs.full" ...
	Summary     string
	KeyRequired bool // false = API key 없이 동작 (corp.find, cache.*)
	Params      []Param
	Invoke      func(ctx context.Context, env Env, in map[string]any) (any, error)
	// InvokeRaw is optional. API-backed operations expose the validated DART
	// response bytes here for consumers (such as sync) that must preserve the
	// upstream JSON envelope. Local-only operations leave it nil.
	InvokeRaw func(ctx context.Context, env Env, in map[string]any) (transport.JSONResult, error)
}

var (
	mu  sync.RWMutex
	ops = map[string]Operation{}
)

// Register adds or replaces (by Name) an operation. Idempotent per name.
func Register(op Operation) {
	mu.Lock()
	defer mu.Unlock()
	ops[op.Name] = op
}

// Reset clears the registry — test helper.
func Reset() {
	mu.Lock()
	defer mu.Unlock()
	ops = map[string]Operation{}
}

func Get(name string) (Operation, bool) {
	mu.RLock()
	defer mu.RUnlock()
	op, ok := ops[name]
	return op, ok
}

func All() []Operation {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Operation, 0, len(ops))
	for _, op := range ops {
		out = append(out, op)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func ValidateParams(op Operation, in map[string]any) error {
	for _, p := range op.Params {
		if !p.Required {
			continue
		}
		if v, ok := in[p.Name]; !ok || v == "" || v == nil {
			desc := ""
			if p.Desc != "" {
				desc = p.Desc + ", "
			}
			return fmt.Errorf("operation %s: missing required param %q (%sin %s)", op.Name, p.Name, desc, p.In)
		}
	}
	return nil
}

// CoerceParams applies the registry's declared scalar types to CLI-originated
// values. MCP already decodes typed JSON arguments; using this before CLI
// invocation keeps both frontends semantically equivalent.
func CoerceParams(op Operation, in map[string]any) error {
	for _, p := range op.Params {
		value, ok := in[p.Name]
		if !ok || value == nil {
			continue
		}
		switch p.Type {
		case "string":
			if _, ok := value.(string); !ok {
				return fmt.Errorf("operation %s: param %q must be string", op.Name, p.Name)
			}
		case "int":
			converted, err := coerceInt(value)
			if err != nil {
				return fmt.Errorf("operation %s: param %q must be int", op.Name, p.Name)
			}
			in[p.Name] = converted
		case "bool":
			converted, err := coerceBool(value)
			if err != nil {
				return fmt.Errorf("operation %s: param %q must be bool", op.Name, p.Name)
			}
			in[p.Name] = converted
		}
	}
	return nil
}

func coerceInt(value any) (int, error) {
	switch v := value.(type) {
	case int:
		return v, nil
	case string:
		return strconv.Atoi(v)
	case json.Number:
		i, err := strconv.ParseInt(string(v), 10, strconv.IntSize)
		return int(i), err
	case float64:
		// Comparing with float64(maxInt()) is subtly unsafe on 64-bit systems:
		// maxInt rounds up to 2^63, which would admit an overflowing value. Use
		// the exactly representable, exclusive upper bound instead.
		limit := math.Ldexp(1, strconv.IntSize-1)
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v >= limit || v < -limit {
			return 0, errors.New("not an integer")
		}
		return int(v), nil
	default:
		return 0, errors.New("not an integer")
	}
}

func coerceBool(value any) (bool, error) {
	switch v := value.(type) {
	case bool:
		return v, nil
	case string:
		return strconv.ParseBool(v)
	default:
		return false, errors.New("not a boolean")
	}
}

// Param extraction helpers for Invoke implementations.
// JSON decoding yields float64 for numbers — Int handles both.

func Str(in map[string]any, key string) string {
	v, _ := in[key].(string)
	return v
}

func Bool(in map[string]any, key string) bool {
	v, _ := in[key].(bool)
	return v
}

func Int(in map[string]any, key string) int {
	switch v := in[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}
