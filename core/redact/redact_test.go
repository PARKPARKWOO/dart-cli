package redact

import (
	"strings"
	"testing"
)

func TestApplyMasksRegisteredSecrets(t *testing.T) {
	t.Cleanup(reset)
	Register("super-secret-token")
	got := Apply("failed: super-secret-token was rejected")
	if strings.Contains(got, "super-secret-token") {
		t.Fatalf("secret leaked: %q", got)
	}
	if !strings.Contains(got, "***") {
		t.Fatalf("no mask marker: %q", got)
	}
}

func TestApplyMasksBearerPattern(t *testing.T) {
	t.Cleanup(reset)
	got := Apply("Authorization: Bearer abc.def-123 rest")
	if strings.Contains(got, "abc.def-123") {
		t.Fatalf("bearer token leaked: %q", got)
	}
}

func TestRegisterIgnoresShortValues(t *testing.T) {
	t.Cleanup(reset)
	Register("ab") // 우발적 광범위 치환 방지
	if got := Apply("lab table"); got != "lab table" {
		t.Fatalf("short secret must be ignored: %q", got)
	}
}
