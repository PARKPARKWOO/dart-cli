package mcplauncher

import (
	"context"
	"testing"
)

func TestMCPFrontendAcceptsOnlyExactServeArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"serve"}, {"mcp"}, {"mcp", "serve", "extra"}, {"ops"}, {"call", "corp.find"}} {
		if err := Serve(context.Background(), Config{}, args); err == nil {
			t.Fatalf("accepted args=%v", args)
		}
	}
}
