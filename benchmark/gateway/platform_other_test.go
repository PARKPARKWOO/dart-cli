//go:build !linux

package gateway

import "testing"

func TestGatewayFailsClosedOffLinux(t *testing.T) {
	if _, err := loadExpectedExecutable("/bin/anything", "00", 2000); err == nil {
		t.Fatal("non-Linux gateway did not fail closed")
	}
}
