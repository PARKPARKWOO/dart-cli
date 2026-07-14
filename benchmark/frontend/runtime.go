package frontend

import "errors"

// FixedConfigPath is the only production configuration source accepted by the
// setgid benchmark frontends. The container supervisor creates this file as an
// immutable root-owned file before it launches the unprivileged agent.
const FixedConfigPath = "/run/opendart-benchmark/frontend.json"

type runtimeConfig struct {
	SocketPath   string   `json:"socket_path"`
	AllowedOps   []string `json:"allowed_ops"`
	AgentUID     int      `json:"agent_uid"`
	AgentGID     int      `json:"agent_gid"`
	DedicatedGID int      `json:"dedicated_gid"`
}

// OpenFixed hardens the process, consumes the fixed root-owned configuration,
// connects while the executable's dedicated effective gid is present, and
// irreversibly drops that gid. The returned client retains the sole connected
// descriptor; it never reconnects after dropping the capability.
func OpenFixed() (*Client, []string, error) {
	client, ops, err := openRuntimeAt(FixedConfigPath)
	if err != nil {
		return nil, nil, errors.New("secure frontend startup failed")
	}
	return client, ops, nil
}
