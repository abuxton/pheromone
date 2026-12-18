# Benchmarks and tech spikes

Load tests and benchmarks from the architecture spikes. They are not part of the
regular test run (`make test` and CI leave this package out).

| File | Spike | What it measures |
|------|-------|------------------|
| `grpc_spike_test.go` | [ADR-003](../docs/adr/adr-003-grpc-contracts.md) | Registration round trip, config push latency, telemetry throughput, 1000 concurrent agents (in-process gRPC) |
| `nats_jetstream_spike_test.go` | [ADR-005](../docs/adr/adr-005-message-queue.md) | JetStream throughput, consumer latency, overhead against core NATS, memory (needs a NATS server) |

```bash
make test-grpc-spike   # gRPC spike tests
make bench-grpc        # gRPC benchmarks
make bench             # all benchmarks
```

The ADR-002 etcd and hybrid-store benchmarks were removed with etcd in FEAT-2
([ADR-016](../docs/adr/adr-016-stateless-server-dataplane.md)); their results stay in
[`docs/adr/adr-002-performance-validation.md`](../docs/adr/adr-002-performance-validation.md).
Server state now lives in PostgreSQL; its tests are in `internal/storage/postgres`.
