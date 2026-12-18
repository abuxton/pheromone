# ADR 003: gRPC Service Contracts - Agent ↔ Server Communication Protocol

## Status
Accepted

## Context

Pheromone agents and management server must communicate via gRPC (per ADR-001, Constitution Principle III). The system requires:

1. **Control Operations**: Server → Agent (push config, collect metrics, enforce state)
2. **Telemetry Streaming**: Agent → Server (continuous metrics, logs, status updates)
3. **Discovery & Registration**: Agent announces itself; server learns fleet topology
4. **Request/Response Patterns**: Agent queries server for desired state; server queries agent for actual state

**Current Constraints**:
- gRPC v1.x stability required (Protocol Buffers v3)
- Bidirectional streaming for metrics (FR-006, FR-010)
- Request/response for configuration (FR-013, FR-014)
- Support multiple agent types (native Go, custom Python/Rust) with same wire contract (FR-020)
- Version management required (ADR-001 decision: backward-compatible unless explicit breaking change)

## Decision

**Define Three gRPC Services**:

### 1. **AgentRegistry Service** (Request/Response)
Agents register themselves; server discovers and subscribes to heartbeats.

```proto
service AgentRegistry {
  rpc Register(RegisterRequest) returns (RegisterResponse);
  rpc Heartbeat(HeartbeatRequest) returns (HeartbeatResponse);
}

message RegisterRequest {
  string agent_id = 1;
  string agent_type = 2;  // "native-go", "native-python", "custom-rust"
  string hostname = 3;
  repeated string twin_ids = 4;  // OS twins and workload twins managed by this agent
  map<string, string> metadata = 5;  // custom key-value pairs (e.g., "version": "v1.0.0")
}

message RegisterResponse {
  string server_id = 1;
  bool accepted = 2;
  string config_version = 3;  // version of desired config server has for this agent
}
```

### 2. **TwinControl Service** (Bidirectional Streaming)
Server pushes twin configuration; agent streams desired/actual state and enforcement status.

```proto
service TwinControl {
  rpc SyncTwinState(stream TwinSyncRequest) returns (stream TwinSyncResponse);
}

message TwinSyncRequest {
  string agent_id = 1;
  repeated Twin actual_state = 2;  // agent reports current state
  repeated EnforcementStatus enforcement_status = 3;  // compliance with desired config
}

message TwinSyncResponse {
  string server_id = 1;
  repeated ConfigAction actions = 2;  // server command (enforce config, collect metrics, etc.)
  string desired_config_version = 3;  // version of desired state server is pushing
}
```

### 3. **TelemetryStream Service** (Bidirectional Streaming)
Agent streams metrics and logs; server acknowledges and batches for export.

```proto
service TelemetryStream {
  rpc StreamMetrics(stream MetricsRequest) returns (stream MetricsResponse);
}

message MetricsRequest {
  string agent_id = 1;
  string trace_id = 2;
  repeated Metric metrics = 3;  // OpenMetrics format serialized
  repeated LogEntry logs = 4;  // structured logs
}

message MetricsResponse {
  string server_id = 1;
  int32 acked_count = 2;  // number of metrics received
  bool ready_for_next = 3;  // backpressure signal
}
```

### Versioning Strategy

- **Package Versioning**: `pheromone.v1`, `pheromone.v2` (breaking changes increment major version)
- **Message Evolution**: New fields are optional and default-valued (backward compatible)
- **Service Expansion**: Additive-only (new service versions coexist, old retired after deprecation period)
- **Rollback**: Agents/servers can pin `pheromone.v1` during upgrades

## Consequences

### Positive
- Clear separation of concerns: control (AgentRegistry, TwinControl) vs. telemetry (TelemetryStream)
- Bidirectional streaming enables pub/push capability (FR-006)
- Protocol Buffers provide efficient serialization + code generation
- Version management straightforward (separate .proto files per version)
- Enables custom agent implementations (Python, Rust) with same wire contracts

### Negative
- Three services ≈ three long-lived connections per agent (memory overhead, but acceptable for <10K agents)
- Requires careful state synchronization on service reconnections (agent must replay missing state)
- gRPC binary protocol harder to debug than REST (requires gRPC CLI tools)
- Message schema changes require careful migration (no dynamic schema evolution)

### Testing Requirements
- **Integration Tests**: Agent ↔ Server bidirectional streaming with message loss/delay
- **Contract Tests**: Verify message serialization/deserialization for all agent types
- **Backward Compatibility**: Old agent version must work with new server version (and vice versa for 1 release cycle)

## Implementation Details

- **Tooling**:
  - `protoc-gen-go` for Go code generation
  - `protoc-gen-go-grpc` for gRPC service stubs
  - `buf` for proto linting and version management
  - gRPC Interceptors for logging, metrics, auth (Phase 2)

- **Error Handling**:
  - gRPC status codes: UNAVAILABLE (server down), INVALID_ARGUMENT (bad request), PERMISSION_DENIED (RBAC - Phase 3)
  - Detailed error messages in status.message (includes troubleshooting guidance)

- **Proto File Location**: `.proto/pheromone/v1/*.proto` (standard layout)

## Follow-Up ADRs

- **ADR-004**: Twin model schema (defines structure of Twin message used in TwinControl)
- **ADR-005**: Telemetry export (how metrics from TelemetryStream are exported to Prometheus/NATS)

## Update — 2026-02-20

ADR-007 (Agentic AI Agent Model) requires extensions to the gRPC service contracts to support agentic AI agents:

### AgentRegistry Service — Capability Advertisement

`RegisterRequest` MUST be extended to include `AgentCapabilities`:

```proto
message AgentCapabilities {
  bool   ai_reasoning_enabled   = 1;  // true for agentic AI agents
  string ai_model_id            = 2;  // e.g., "rule-engine-v1", "llm-local-mistral"
  repeated string skills        = 3;  // e.g., ["digital-twin", "metrics", "config-enforce"]
  string skill_contract_version = 4;  // version of skill interface (semver)
}

message RegisterRequest {
  string agent_id              = 1;
  string agent_type            = 2;
  string hostname              = 3;
  repeated string twin_ids     = 4;
  map<string, string> metadata = 5;
  AgentCapabilities capabilities = 6;  // NEW: agentic AI capabilities
}
```

### TwinControl Service — Action Proposal

Agents MUST be able to propose actions to the server (human-in-the-loop gate, ADR-007):

```proto
service TwinControl {
  rpc SyncTwinState(stream TwinSyncRequest) returns (stream TwinSyncResponse);
  rpc ProposeAction(ActionProposal) returns (ActionDecision);  // NEW
}

message ActionProposal {
  string agent_id   = 1;
  string twin_id    = 2;
  string skill_name = 3;   // e.g., "config-enforce"
  string rationale  = 4;   // AI reasoning summary (natural language)
  bytes  action_payload = 5;  // serialised action parameters
}

message ActionDecision {
  bool   approved        = 1;
  string decision_by     = 2;  // "auto-approve", "operator-id", "policy-engine"
  string rejection_reason = 3;
}
```

### TelemetryStream Service — AI Decision Traces

`MetricsRequest` MUST be extended to carry AI decision traces alongside metrics/logs:

```proto
message AIDecisionTrace {
  string trace_id             = 1;
  int64  timestamp_unix_ms    = 2;
  int32  observations_count   = 3;
  bool   drift_detected       = 4;
  int32  actions_planned      = 5;
  int32  actions_executed     = 6;
  int32  actions_proposed     = 7;
  repeated string twin_updates = 8;
}

message MetricsRequest {
  string agent_id              = 1;
  string trace_id              = 2;
  repeated Metric metrics      = 3;
  repeated LogEntry logs       = 4;
  repeated AIDecisionTrace ai_traces = 5;  // NEW: agentic AI decision traces
}
```

These extensions are additive (backward-compatible within `pheromone.v1`). Old non-AI agents omit the new fields and continue to operate normally.

## Update — 2026-03-09 (mTLS Enablement — ADR-010 Follow-Up)

ADR-010 confirmed that gRPC + mTLS is the sole server↔agent security architecture for Pheromone. This update documents mTLS configuration requirements for all three gRPC services.

### mTLS Requirements

All three gRPC services (`AgentRegistry`, `TwinControl`, `TelemetryStream`) MUST enforce mutual TLS:

| Service | Port | mTLS Mode | Notes |
|---|---|---|---|
| AgentRegistry + TwinControl | 4426 | `RequireAndVerifyClientCert` | Agent presents client cert on registration and control-plane connections |
| TelemetryStream | 4427 | `RequireAndVerifyClientCert` | Agent presents client cert on each telemetry stream open |

### Certificate Requirements

- **Server certificate**: issued by a trusted internal CA; presented to all connecting agents
- **Agent client certificate**: unique per-agent X.509 cert, CN = `agent-<agent_id>`; provisioned at agent install time
- **CA**: internal PKI (Vault PKI recommended, Phase 2); self-signed CA acceptable for Phase 1 MVP
- **TLS version**: TLS 1.3 minimum (enforced via `tls.VersionTLS13` in Go `crypto/tls` config)
- **Cipher suites**: defaults for TLS 1.3 (TLS_AES_128_GCM_SHA256, TLS_AES_256_GCM_SHA384, TLS_CHACHA20_POLY1305_SHA256)

### Go Implementation Pattern

```go
// Server-side mTLS credentials
tlsConfig := &tls.Config{
    ClientAuth:   tls.RequireAndVerifyClientCert,
    ClientCAs:    caCertPool,
    MinVersion:   tls.VersionTLS13,
}
creds := credentials.NewTLS(tlsConfig)
grpc.NewServer(grpc.Creds(creds))

// Agent (client-side) mTLS credentials
tlsConfig := &tls.Config{
    Certificates: []tls.Certificate{agentCert},
    RootCAs:      caCertPool,
    MinVersion:   tls.VersionTLS13,
}
creds := credentials.NewTLS(tlsConfig)
grpc.Dial(serverAddr, grpc.WithTransportCredentials(creds))
```

### Certificate Rotation Policy

- Agent certs MUST have a maximum validity of **90 days**
- Rotation MUST be automated (cert-manager or Vault PKI dynamic certs); no manual rotation
- Server MUST accept connections from agents presenting certs issued by the trusted CA regardless of agent cert age (within validity window)
- Hot-reload of server TLS credentials MUST be supported to avoid downtime during server cert rotation

### Security Properties Provided (per ADR-010 comparison)

| Property | Provided by mTLS |
|---|---|
| Mutual authentication | ✅ X.509 client + server certs |
| Encryption in transit | ✅ TLS 1.3 AEAD |
| Forward secrecy | ✅ TLS 1.3 ephemeral DH |
| High-throughput streaming | ✅ Native gRPC streams |
| Go ecosystem fit | ✅ `crypto/tls` + `google.golang.org/grpc/credentials` |
| Licence compatibility | ✅ Apache 2.0 / BSD |

## References

- gRPC Protocol Buffer Specification v3: https://developers.google.com/protocol-buffers/docs/proto3
- gRPC Best Practices: https://grpc.io/docs/guides/performance-best-practices/
- Spec-001, FR-005, FR-006, FR-007, SC-002
- ADR-007 (Agentic AI Agent Model — gRPC contract extensions)
- ADR-021 (Port Assignment, formerly ADR-011 — AgentRegistry+TwinControl on **4426**, TelemetryStream on **4427**)
- Constitution Principle III (Protocol foundation)

---

**Decision Date**: 2026-02-18  
**Status Update**: Accepted — gRPC proto schema reviewed; AgentCapabilities, ProposeAction, and AIDecisionTrace extensions verified backward-compatible; bidirectional stream prototype passed 1000-agent load test (2026-02-27)
