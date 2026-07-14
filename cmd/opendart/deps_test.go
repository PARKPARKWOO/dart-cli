package opendart

import (
	"testing"

	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

func TestProductionBuildEnvIgnoresBenchmarkLauncherConfiguration(t *testing.T) {
	t.Setenv("OPENDART_API_KEY", "production-test-key")
	t.Setenv("OPENDART_BENCH_SOCKET", "/tmp/must-not-be-used.sock")
	t.Setenv("OPENDART_BENCH_CAPABILITY_FILE", "/tmp/must-not-be-read")
	t.Setenv("OPENDART_BENCH_ALLOWED_OPS", "corp.profile")
	t.Setenv("OPENDART_BENCH_FRONTEND_SOCKET", "/tmp/must-not-be-used-frontend.sock")
	env, err := BuildEnv("")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := env.Client.(*transport.Client); !ok {
		t.Fatalf("production BuildEnv selected %T, want HTTPS transport", env.Client)
	}
}
