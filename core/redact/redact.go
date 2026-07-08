// Package redact masks registered secrets and bearer tokens in strings.
// Every error/log message that could carry credentials MUST pass Apply.
package redact

import (
	"regexp"
	"strings"
	"sync"
)

var (
	mu      sync.RWMutex
	secrets []string
	bearer  = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]+`)
)

// Register adds a secret value to the global mask list. Values shorter
// than 6 chars are ignored to avoid masking ordinary words.
func Register(secret string) {
	if len(secret) < 6 {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	// Skip if the secret is already registered (dedupe).
	for _, s := range secrets {
		if s == secret {
			return
		}
	}
	secrets = append(secrets, secret)
}

// reset clears registered secrets — test helper.
func reset() {
	mu.Lock()
	defer mu.Unlock()
	secrets = nil
}

// Apply masks all registered secrets and "Bearer <token>" patterns.
func Apply(s string) string {
	s = bearer.ReplaceAllString(s, "Bearer ***")
	mu.RLock()
	defer mu.RUnlock()
	for _, sec := range secrets {
		s = strings.ReplaceAll(s, sec, "***")
	}
	return s
}
