// Package protocol defines the private Unix-socket JSONL contract between the
// host-only fixture broker and fixture-free benchmark launchers.
package protocol

import "encoding/json"

const Version = 1

type Request struct {
	ID         string         `json:"id"`
	Capability string         `json:"capability"`
	Op         string         `json:"op"`
	Args       map[string]any `json:"args"`
}

// FrontendRequest is intentionally unauthenticated at the JSON layer. The
// root gateway authenticates the Unix peer by agent uid and the effective gid
// granted only while the pinned setgid frontend establishes the connection.
// before it reads this message; the backend capability never crosses into the
// agent namespace.
type FrontendRequest struct {
	ID   string         `json:"id"`
	Op   string         `json:"op"`
	Args map[string]any `json:"args"`
}

type Response struct {
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}
