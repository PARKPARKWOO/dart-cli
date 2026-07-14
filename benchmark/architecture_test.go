package benchmark_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAgentArmDependencySeparation(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Dir(filepath.Dir(file))
	tests := []struct {
		name      string
		target    string
		forbidden []string
	}{
		{name: "CLI has no MCP or host backend", target: "./cmd/opendart-bench-cli", forbidden: []string{"frontends/mcpserver", "mark3labs/mcp-go", "benchmark/mcplauncher", "benchmark/broker", "benchmark/fixture", "benchmark/gateway"}},
		{name: "MCP has no CLI or host backend", target: "./cmd/opendart-bench-mcp", forbidden: []string{"spf13/cobra", "benchmark/clilauncher", "benchmark/broker", "benchmark/fixture", "benchmark/gateway"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("go", "list", "-deps", tc.target)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GOCACHE="+t.TempDir())
			raw, err := cmd.Output()
			if err != nil {
				t.Fatalf("go list: %v", err)
			}
			deps := string(raw)
			for _, forbidden := range tc.forbidden {
				if strings.Contains(deps, forbidden) {
					t.Fatalf("%s dependency leaked into %s", forbidden, tc.target)
				}
			}
		})
	}
}
