// Package registry is the single source of truth for operations.
// CLI commands and MCP tools are both generated from it.
package registry

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

// Env carries the runtime dependencies every Invoke receives.
type Env struct {
	Client                    *transport.Client
	Cache                     *corpcache.Cache
	CorpCacheRefreshValidator corpcache.RefreshValidator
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
