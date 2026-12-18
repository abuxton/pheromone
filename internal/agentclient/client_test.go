package agentclient_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/abuxton/pheromone/internal/agentclient"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// fakeRegistry is a scripted AgentRegistryClient.
type fakeRegistry struct {
	mu             sync.Mutex
	failRegister   int  // Register returns Unavailable this many times first
	rejectRegister bool // Register answers accepted=false
	unknownOnce    bool // the first Heartbeat answers acknowledged=false
	registers      int
	heartbeats     int
	registered     chan struct{}
}

func (f *fakeRegistry) Register(_ context.Context, _ *pbv1.RegisterRequest, _ ...grpc.CallOption) (*pbv1.RegisterResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registers++
	if f.failRegister > 0 {
		f.failRegister--
		return nil, status.Error(codes.Unavailable, "server down")
	}
	if f.registered != nil {
		select {
		case f.registered <- struct{}{}:
		default:
		}
	}
	return &pbv1.RegisterResponse{ServerId: "fake", Accepted: !f.rejectRegister}, nil
}

func (f *fakeRegistry) Heartbeat(_ context.Context, _ *pbv1.HeartbeatRequest, _ ...grpc.CallOption) (*pbv1.HeartbeatResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heartbeats++
	if f.unknownOnce {
		f.unknownOnce = false
		return &pbv1.HeartbeatResponse{ServerId: "fake", Acknowledged: false}, nil
	}
	return &pbv1.HeartbeatResponse{ServerId: "fake", Acknowledged: true}, nil
}

func (f *fakeRegistry) counts() (registers, heartbeats int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.registers, f.heartbeats
}

func opts(f *fakeRegistry) agentclient.Options {
	return agentclient.Options{
		Client: f, AgentID: "agent-01",
		HeartbeatInterval: 5 * time.Millisecond,
		InitialBackoff:    time.Millisecond, MaxBackoff: 4 * time.Millisecond,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func runUntil(t *testing.T, o agentclient.Options, cond func() bool) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- agentclient.Run(ctx, o) }()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("timed out")
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	return <-done
}

func TestRunRetriesRegistrationUntilServerIsUp(t *testing.T) {
	f := &fakeRegistry{failRegister: 3}
	err := runUntil(t, opts(f), func() bool { _, hb := f.counts(); return hb > 0 })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if reg, _ := f.counts(); reg != 4 {
		t.Fatalf("Register called %d times, want 4 (3 failures + 1 success)", reg)
	}
}

func TestRunRegistersAgainWhenServerForgetsAgent(t *testing.T) {
	f := &fakeRegistry{unknownOnce: true}
	err := runUntil(t, opts(f), func() bool { reg, hb := f.counts(); return reg >= 2 && hb >= 2 })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRunReturnsErrorWhenRegistrationRejected(t *testing.T) {
	f := &fakeRegistry{rejectRegister: true}
	err := agentclient.Run(context.Background(), opts(f))
	if err == nil {
		t.Fatal("expected an error for a rejected registration")
	}
}

func TestRunStopsWhileServerIsDown(t *testing.T) {
	f := &fakeRegistry{failRegister: 1 << 30}
	err := runUntil(t, opts(f), func() bool { reg, _ := f.counts(); return reg >= 2 })
	if err != nil {
		t.Fatalf("Run returned %v on cancel, want nil", err)
	}
}

func TestRunValidatesOptions(t *testing.T) {
	if err := agentclient.Run(context.Background(), agentclient.Options{AgentID: "a"}); err == nil {
		t.Error("expected error without Client")
	}
	if err := agentclient.Run(context.Background(), agentclient.Options{Client: &fakeRegistry{}}); err == nil {
		t.Error("expected error without AgentID")
	}
}

func TestDialRejectsUnreadableCA(t *testing.T) {
	if _, err := agentclient.Dial("localhost:4426", agentclient.TLSFiles{CAFile: "/nonexistent/ca.pem"}); err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("expected a CA read error, got %v", err)
	}
}
