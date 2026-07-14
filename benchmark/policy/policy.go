// Package policy freezes the benchmark operation surfaces. An L1 process has
// exactly one read-only operation. L2 has the complete production read surface;
// cache.refresh remains visible in CLI metadata but is policy-denied.
package policy

import (
	"errors"
	"sort"
	"strings"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
)

type Mode string

const (
	L1 Mode = "l1"
	L2 Mode = "l2"

	DeniedOperation = "cache.refresh"
)

type Surface struct {
	Mode    Mode
	Allowed map[string]struct{}
}

func ParseCSV(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.Split(value, ",")
}

func Validate(names []string) (Surface, error) {
	if len(names) == 0 {
		return Surface{}, errors.New("empty benchmark allowlist")
	}
	allowed := make(map[string]struct{}, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || name == DeniedOperation {
			return Surface{}, errors.New("invalid benchmark allowlist")
		}
		if _, ok := registry.Get(name); !ok {
			return Surface{}, errors.New("unknown benchmark operation")
		}
		if _, duplicate := allowed[name]; duplicate {
			return Surface{}, errors.New("duplicate benchmark operation")
		}
		allowed[name] = struct{}{}
	}
	if len(allowed) == 1 {
		return Surface{Mode: L1, Allowed: allowed}, nil
	}
	read := ReadOperationNames()
	if len(read) != len(allowed) {
		return Surface{}, errors.New("partial L2 benchmark surface")
	}
	for _, name := range read {
		if _, ok := allowed[name]; !ok {
			return Surface{}, errors.New("partial L2 benchmark surface")
		}
	}
	return Surface{Mode: L2, Allowed: allowed}, nil
}

func ReadOperationNames() []string {
	names := make([]string, 0, len(registry.All()))
	for _, op := range registry.All() {
		if op.Name != DeniedOperation {
			names = append(names, op.Name)
		}
	}
	sort.Strings(names)
	return names
}

// Catalog returns exactly one operation for L1 and the production catalog,
// including the explicitly denied cache.refresh entry, for L2.
func Catalog(surface Surface) []registry.Operation {
	all := registry.All()
	if surface.Mode == L2 {
		return all
	}
	out := make([]registry.Operation, 0, 1)
	for _, op := range all {
		if _, ok := surface.Allowed[op.Name]; ok {
			out = append(out, op)
		}
	}
	return out
}

func (s Surface) Allows(name string) bool {
	if name == DeniedOperation {
		return false
	}
	_, ok := s.Allowed[name]
	return ok
}
