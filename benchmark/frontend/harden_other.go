//go:build !linux

package frontend

// HardenProcess is a no-op on non-Linux development hosts. The privileged
// gateway itself fails closed off Linux, so this cannot form a benchmark path.
func HardenProcess() error { return nil }
