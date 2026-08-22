package multicall

import (
	"context"
	"errors"
	"math/big"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
)

// errBoom is the generic chunk-level failure used across Execute tests.
var errBoom = errors.New("boom")

// fakeCaller is a Caller stub that answers each invocation from a
// user-supplied function keyed by 1-based call order.
type fakeCaller struct {
	mu      sync.Mutex
	calls   int
	respond func(n int) ([]byte, error)
	// started, when non-nil, receives one value per CallContract entry.
	started chan struct{}
	// hold, when non-nil, blocks each call on it (or on ctx.Done) before
	// respond is consulted.
	hold <-chan struct{}
}

func (f *fakeCaller) CallContract(ctx context.Context, _ ethereum.CallMsg, _ *big.Int) ([]byte, error) {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.mu.Unlock()
	if f.started != nil {
		f.started <- struct{}{}
	}
	if f.hold != nil {
		select {
		case <-f.hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.respond(n)
}

func (f *fakeCaller) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestExecuteConsumesBatch(t *testing.T) {
	caller := &fakeCaller{respond: func(int) ([]byte, error) { return nil, errBoom }}
	mc := New(caller, WithBatchSize(1))
	b := mc.NewBatch()
	r1 := b.AddCall(common.Address{}, TryPackGetBlockNumber)
	r2 := b.AddCall(common.Address{}, TryPackGetBlockNumber)

	if err := b.Execute(t.Context()); err == nil {
		t.Fatal("first Execute: want error, got nil")
	}
	if got := caller.count(); got != 2 {
		t.Fatalf("RPC calls after first Execute = %d, want 2", got)
	}
	if r1.Err == nil || r2.Err == nil {
		t.Fatal("results must carry the first Execute's errors")
	}

	// The batch was consumed: a second Execute must not re-issue RPCs.
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("second Execute = %v, want nil", err)
	}
	if got := caller.count(); got != 2 {
		t.Fatalf("RPC calls after second Execute = %d, want 2 (no re-execution)", got)
	}
	if b.Len() != 0 {
		t.Fatalf("Len() after Execute = %d, want 0", b.Len())
	}
}

func TestExecuteJoinsSingleChunkError(t *testing.T) {
	// ABI encoding of an empty aggregate3 result array: offset (0x20) + length 0.
	emptyResults := make([]byte, 64)
	emptyResults[31] = 0x20

	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		if n == 1 {
			return nil, errBoom // first chunk fails, second succeeds
		}
		return emptyResults, nil
	}}
	mc := New(caller, WithBatchSize(2), WithConcurrency(1))
	b := mc.NewBatch()
	for range 3 {
		b.AddCall(common.Address{}, TryPackGetBlockNumber)
	}

	// Even a lone failed chunk is joined: Execute never promises a bare
	// error, so callers must rely on errors.Is / errors.As.
	err := b.Execute(t.Context())
	if !errors.Is(err, errBoom) {
		t.Fatalf("Execute error = %v, want it to wrap %v", err, errBoom)
	}
	if _, joined := err.(interface{ Unwrap() []error }); !joined {
		t.Fatal("chunk errors must be joined by errors.Join")
	}
}

func TestExecuteJoinsMultipleChunkErrors(t *testing.T) {
	first, second := errors.New("first chunk"), errors.New("second chunk")
	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		if n == 1 {
			return nil, first
		}
		return nil, second
	}}
	mc := New(caller, WithBatchSize(1), WithConcurrency(1))
	b := mc.NewBatch()
	b.AddCall(common.Address{}, TryPackGetBlockNumber)
	b.AddCall(common.Address{}, TryPackGetBlockNumber)

	err := b.Execute(t.Context())
	if !errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("Execute error = %v, want both chunk errors joined", err)
	}
	if _, joined := err.(interface{ Unwrap() []error }); !joined {
		t.Fatal("multiple chunk failures must be joined by errors.Join")
	}
}

func TestExecuteCancelResolvesPendingChunks(t *testing.T) {
	caller := &fakeCaller{
		respond: func(int) ([]byte, error) { return nil, errBoom },
		hold:    make(chan struct{}), // never closed: calls end via ctx only
		started: make(chan struct{}, 2),
	}
	mc := New(caller, WithBatchSize(1), WithConcurrency(1))
	b := mc.NewBatch()
	r1 := b.AddCall(common.Address{}, TryPackGetBlockNumber)
	r2 := b.AddCall(common.Address{}, TryPackGetBlockNumber)

	ctx, cancel := context.WithCancel(t.Context())
	errCh := make(chan error, 1)
	go func() { errCh <- b.Execute(ctx) }()

	<-caller.started // first chunk is now inside its (blocked) RPC
	cancel()

	err := <-errCh
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute error = %v, want context.Canceled", err)
	}
	// Cancellation must not swallow chunk errors that already landed.
	if _, joined := err.(interface{ Unwrap() []error }); !joined {
		t.Fatal("cancellation must join chunk errors instead of returning bare ctx.Err()")
	}
	// Both the in-flight chunk and the never-started one resolve with the
	// context error instead of being left dangling.
	for i, r := range []*Result[[]byte]{r1, r2} {
		if !errors.Is(r.Err, context.Canceled) {
			t.Errorf("result %d error = %v, want context.Canceled", i, r.Err)
		}
	}
}

func TestNewNormalizesConfig(t *testing.T) {
	mc := New(nil, WithBatchSize(0), WithConcurrency(-1))
	if mc.config.BatchSize != defaultBatchSize {
		t.Errorf("BatchSize = %d, want %d", mc.config.BatchSize, defaultBatchSize)
	}
	if mc.config.Concurrency != defaultConcurrency {
		t.Errorf("Concurrency = %d, want %d", mc.config.Concurrency, defaultConcurrency)
	}
}
