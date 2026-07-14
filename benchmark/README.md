# OpenDART benchmark transport

This directory contains benchmark-only code for the MCP-vs-CLI token study. It
is deliberately absent from the production `opendart` dependency graph:

- `opendart-fixture-broker` is host-only. It reads exact fixture bytes and runs
  the normal operation registry.
- `opendart-bench-gateway` is a root-owned Linux privilege boundary. It is the
  only process that can read the backend capability.
- `opendart-bench-cli` and `opendart-bench-mcp` are distinct fixture-free agent
  binaries. The first has no MCP dependency; the second has no CLI parser.
- production `opendart` keeps using `BuildEnv` and the HTTPS transport. No
  benchmark environment variable or command can enable fixtures in it.

## Build

```bash
go build -o /host-only/opendart-fixture-broker ./cmd/opendart-fixture-broker
go build -o /host-only/opendart-bench-gateway ./cmd/opendart-bench-gateway
go build -o /runner/opendart ./cmd/opendart-bench-cli
go build -o /runner/opendart-mcp ./cmd/opendart-bench-mcp
```

An arm contains exactly one agent binary: CLI gets `opendart-bench-cli`, MCP
gets `opendart-bench-mcp`. Do not mount the gateway, broker, fixture directory,
expected answers, source tree, or another arm's binary into that runner.

## Fixture directory

The broker accepts `--fixture-dir DIR`. The directory has this contract:

```text
DIR/
├── routes.json
├── corpcode.json
└── responses/
    ├── company-00126380.json
    └── fs-00126380-2024-cfs.json
```

`corpcode.json` is the production cache snapshot format and supplies D1's local
`corp.find` data:

```json
{
  "fetched_at": "2026-07-13T00:00:00Z",
  "records": [
    {
      "corp_code": "00126380",
      "corp_name": "삼성전자",
      "corp_eng_name": "SAMSUNG ELECTRONICS",
      "stock_code": "005930",
      "modify_date": "20260701"
    }
  ]
}
```

`routes.json` is strict: unknown fields, duplicate routes, missing checksums,
path escapes, invalid JSON envelopes, and unsupported schema versions fail
broker startup. `body_file` stores the exact original response bytes; `sha256`
is the lowercase SHA-256 of those bytes.

```json
{
  "schema_version": 1,
  "routes": [
    {
      "path": "/company.json",
      "query": {"corp_code": ["00126380"]},
      "content_type": "application/json",
      "body_file": "responses/company-00126380.json",
      "sha256": "<64 lowercase hex characters>"
    },
    {
      "path": "/fnlttSinglAcntAll.json",
      "query": {
        "bsns_year": ["2024"],
        "corp_code": ["00126380"],
        "fs_div": ["CFS"],
        "reprt_code": ["11011"]
      },
      "content_type": "application/json; charset=utf-8",
      "body_file": "responses/fs-00126380-2024-cfs.json",
      "sha256": "<64 lowercase hex characters>"
    }
  ]
}
```

Matching is exact `path + url.Values.Encode(query)`. The manifest must not
contain `crtfc_key`; the fixture backend has no key and has no network fallback.
A case's normal operation parameters select its route, so a hidden
`fixture_key` is never sent through the frontend or exposed to the agent.

## Broker

Generate a fresh capability for every run and keep both it and the socket in a
supervisor-only directory. The capability file must be a regular non-symlink
file with mode `0600` and contain 32–1024 bytes on one line. The broker socket
must have the same trusted deployment uid/gid and mode `0600`; the gateway is
given that exact identity explicitly.

```bash
umask 077
mkdir -p "$RUN_PRIVATE"
openssl rand -hex 32 > "$RUN_PRIVATE/capability"

/host-only/opendart-fixture-broker \
  --fixture-dir "$FIXTURE_DIR" \
  --socket "$RUN_PRIVATE/opendart.sock" \
  --capability-file "$RUN_PRIVATE/capability" \
  --allowed-ops corp.find,corp.profile,fs.full,filing.list \
  --request-timeout 30s \
  --idle-timeout 15m
```

Readiness is the ability to connect to the created socket. The broker writes no
fixture, capability, or path data to stdout. The socket is mode `0600`; the
capability is compared as a SHA-256 digest in constant time. `cache.refresh` is
always rejected because a benchmark snapshot is immutable. SIGINT/SIGTERM
closes active connections, waits for handlers, and removes the socket.

The socket carries one or more strict JSONL exchanges:

```text
request  = {"id":"1","capability":"...","op":"corp.profile","args":{"corpCode":"00126380"}}
response = {"id":"1","ok":true,"result":{...}}
response = {"id":"1","ok":false,"error":"operation not allowed"}
```

Defaults are a 1 MiB request, 32 MiB result, a 30 second operation deadline,
and a 15 minute idle deadline for the gateway's one pinned connection.

## Root gateway

Run one gateway per agent arm. The official frontend executable must be a
single-link static ELF, have no file capabilities, and be exactly
`root:<frontend-gid>:02755`. The SHA-256 flag is lowercase hex. The frontend
socket directory must be exactly `root:<frontend-gid>:0710`; the gateway
creates the socket as `root:<frontend-gid>:0660`.

```bash
chown root:"$FRONTEND_GID" "$FRONTEND_SOCKET_DIR"
chmod 0710 "$FRONTEND_SOCKET_DIR"

/host-only/opendart-bench-gateway \
  --backend-socket "$RUN_PRIVATE/opendart.sock" \
  --backend-capability-file "$RUN_PRIVATE/capability" \
  --backend-uid "$BACKEND_UID" \
  --backend-gid "$BACKEND_GID" \
  --backend-socket-dev "$BACKEND_SOCKET_DEV" \
  --backend-socket-ino "$BACKEND_SOCKET_INO" \
  --backend-capability-dev "$BACKEND_CAPABILITY_DEV" \
  --backend-capability-ino "$BACKEND_CAPABILITY_INO" \
  --frontend-socket "$FRONTEND_SOCKET_DIR/gateway.sock" \
  --allowed-ops "$ALLOWED_OPS" \
  --frontend-executable "$FRONTEND_EXECUTABLE" \
  --frontend-sha256 "$FRONTEND_SHA256" \
  --frontend-uid "$FRONTEND_UID" \
  --frontend-gid "$FRONTEND_GID" \
  --gateway-uid "$GATEWAY_UID" \
  --gateway-gid "$GATEWAY_GID"
```

The bind-mounted backend parent directory must be `root:root:0700`; the socket
and capability are mode `0600` and must match their configured owner,
device, and inode. Before any capability is written, the gateway authenticates
the broker with `SO_PEERCRED` plus the socket identity and pins one connection.
It also pins and hashes the capability file and official frontend executable.

After creating the frontend listener, the gateway drops to the dedicated
non-root gateway uid/gid, clears supplementary groups and all capability sets
including the bounding/ambient sets, disables dumpability, and sets
`NO_NEW_PRIVS` on every Go runtime thread. It then admits only connections whose
Linux `SO_PEERCRED` is the configured agent uid plus the dedicated effective
frontend gid. There is no pid lookup or `/proc/<pid>/exe` race. Only the pinned
setgid executable can acquire that gid; the runtime image scan must reject any
other setuid/setgid bit or file capability.

Readiness requires the socket `root:<frontend-gid>:0660` and every gateway task
to show the configured non-root uid/gid, no supplementary groups, zero
`CapInh/CapPrm/CapEff/CapBnd/CapAmb`, and `NoNewPrivs: 1`. The root supervisor
removes the socket after exit. A raw agent process cannot traverse the `0710`
directory, let alone connect.

## Fixture-free agent frontends

There are no agent-controlled benchmark environment variables. The root
supervisor writes exactly `/run/opendart-benchmark/frontend.json` as a
single-link `root:root:0444` file below an all-root-owned, non-writable directory
chain:

```json
{
  "socket_path": "/run/opendart-gateway/frontend.sock",
  "allowed_ops": ["corp.find"],
  "agent_uid": 65532,
  "agent_gid": 65532,
  "dedicated_gid": 65531
}
```

Launch the agent with the configured real uid/gid and without the dedicated gid
in its supplementary groups, then invoke the official binary normally:

```bash
/runner/opendart call corp.find -p query=삼성전자
/runner/opendart-mcp mcp serve
```

An allowlist containing exactly one read operation is L1; `ops` then exposes
exactly that operation and compact results have no trailing newline. L2 must be
the exact production read-operation set (every registry operation except
`cache.refresh`). Partial multi-operation lists fail startup. In L2,
`cache.refresh` remains visible in the CLI catalog but every invocation is
explicitly policy-denied by CLI, gateway, and backend broker.

The CLI binary supports only `version`, `ops`, and `call`. The MCP binary
accepts exactly `mcp serve` and exposes the full production MCP tool definitions;
unsupported operation calls are denied by the gateway. Both set Linux
`PR_SET_DUMPABLE=0` and all-thread `PR_SET_NO_NEW_PRIVS=1`, verify
`getresgid=(agent,dedicated,dedicated)`, connect with a close-on-exec descriptor,
then irreversibly set all three gids back to the agent gid while retaining that
one connection. Neither binary contains fixture loading, production HTTP/key
assembly, or the backend capability client.

The parent shell must have `NoNewPrivs: 0` when it executes the setgid binary;
otherwise Linux correctly suppresses the gid transition and the frontend fails
closed. In Codex runs, use `danger-full-access` *inside* the already read-only,
capability-dropped, network-filtered container. Do not apply Docker
`no-new-privileges` or Codex's inner read-only sandbox before this exec.
