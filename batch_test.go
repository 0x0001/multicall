package multicall

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/0x0001/multicall/bindings"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
)

// errBoom is the generic chunk-level failure used across Execute tests.
var errBoom = errors.New("boom")

// fakeCaller is a Caller stub that answers each invocation from a
// user-supplied function keyed by 1-based call order.
type fakeCaller struct {
	mu      sync.Mutex
	respond func(n int) ([]byte, error)
	// started, when non-nil, receives one value per CallContract entry.
	started chan struct{}
	// hold, when non-nil, blocks each call on it (or on ctx.Done) before
	// respond is consulted.
	hold <-chan struct{}
	// datas and blocks record the calldata and block number of every
	// CallContract, for asserting what actually reached the RPC layer;
	// their length doubles as the call count.
	datas  [][]byte
	blocks []*big.Int
}

func (f *fakeCaller) CallContract(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) ([]byte, error) {
	f.mu.Lock()
	f.datas = append(f.datas, msg.Data)
	f.blocks = append(f.blocks, blockNumber)
	n := len(f.datas)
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
	return len(f.datas)
}

func (f *fakeCaller) lastData() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.datas) == 0 {
		return nil
	}
	return f.datas[len(f.datas)-1]
}

func (f *fakeCaller) lastBlock() *big.Int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.blocks) == 0 {
		return nil
	}
	return f.blocks[len(f.blocks)-1]
}

// parsedMulticall3 parses the Multicall3 ABI once; tests pack outputs and
// unpack inputs against the real method shapes.
var parsedMulticall3 = sync.OnceValue(func() *abi.ABI {
	parsed, err := bindings.Multicall3MetaData.ParseABI()
	if err != nil {
		panic("multicall: parsing Multicall3 ABI: " + err.Error())
	}
	return parsed
})

// blockAggregateOutputABI packs a block-reporting aggregate return
// (blockNumber, blockHash, (bool,bytes)[] results) that
// UnpackTryBlockAndAggregate accepts.
func blockAggregateOutputABI(t *testing.T, number *big.Int, hash [32]byte, results []bindings.Multicall3Result) []byte {
	t.Helper()
	return mustPackABI(t,
		parsedMulticall3().Methods["tryBlockAndAggregate"].Outputs,
		number, hash, results)
}

// aggregate3OutputABI packs an aggregate3-style ((bool,bytes)[]) return.
func aggregate3OutputABI(t *testing.T, results []bindings.Multicall3Result) []byte {
	t.Helper()
	return mustPackABI(t, parsedMulticall3().Methods["aggregate3"].Outputs, results)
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

	// The batch was consumed: a second Execute is rejected without
	// re-issuing RPCs — the failed calls are Retry's business now.
	if err := b.Execute(t.Context()); !errors.Is(err, ErrBatchExecuted) {
		t.Fatalf("second Execute = %v, want ErrBatchExecuted", err)
	}
	if got := caller.count(); got != 2 {
		t.Fatalf("RPC calls after second Execute = %d, want 2 (no re-execution)", got)
	}
	if b.Len() != 0 {
		t.Fatalf("Len() after Execute = %d, want 0", b.Len())
	}
}

// TestSingleChunkErrorJoined pins the error shape of the single-chunk
// fast path to the concurrent path's: one failing chunk is wrapped in
// errors.Join either way, so what callers can type-assert or compare does
// not depend on how BatchSize splits the calls.
func TestSingleChunkErrorJoined(t *testing.T) {
	caller := &fakeCaller{respond: func(int) ([]byte, error) { return nil, errBoom }}
	mc := New(caller) // default BatchSize: a single chunk
	b := mc.NewBatch()
	b.AddCall(common.Address{}, TryPackGetBlockNumber)

	err := b.Execute(t.Context())
	if !errors.Is(err, errBoom) {
		t.Fatalf("Execute = %v, want errBoom through the join", err)
	}
	var joiner interface{ Unwrap() []error }
	if !errors.As(err, &joiner) {
		t.Fatalf("Execute error %T is not an errors.Join wrapper", err)
	}
}

// TestCallbackPanicLeavesBatchUsable pins the fast path's behavior when a
// callback panics (the single chunk runs inline on Execute's stack); on a
// concurrent chunk a panic instead crashes the process. Here the panic
// propagates out of Execute, but the deferred settle still moves the
// batch off batchExecuting, so the batch keeps answering Execute with its
// normal lifecycle instead of a permanent ErrBatchInProgress.
func TestCallbackPanicLeavesBatchUsable(t *testing.T) {
	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		return okBlockChunk(t, 10, blockNumberData(t, int64(n))), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	b.AddWithCallback(common.Address{}, TryPackGetBlockNumber, UnpackGetBlockNumber,
		func(*big.Int, error) { panic("callback boom") })

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("Execute must propagate the callback panic")
			}
		}()
		_ = b.Execute(t.Context())
	}()

	// The state settled: an Execute without new calls is ErrBatchExecuted
	// (not a stuck ErrBatchInProgress), and new calls still run.
	if err := b.Execute(t.Context()); !errors.Is(err, ErrBatchExecuted) {
		t.Fatalf("Execute after the panic = %v, want ErrBatchExecuted", err)
	}
	r := b.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("Execute with new calls after the panic: %v", err)
	}
	if !r.Ok {
		t.Fatalf("new call after the panic: Ok=false, Err=%v", r.Err)
	}
}

func TestExecuteJoinsSingleChunkError(t *testing.T) {
	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		if n == 1 {
			return nil, errBoom // first chunk fails, second succeeds
		}
		return blockAggregateOutputABI(t, big.NewInt(0), [32]byte{}, nil), nil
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

// cancelDuringExecute runs a two-call, two-chunk batch against a
// permanently blocked RPC, cancels the context once the first chunk is
// inside its call, and returns the results and Execute's joined error.
// opts tune the client under test (e.g. WithLogger).
func cancelDuringExecute(t *testing.T, opts ...Option) ([]*Result[[]byte], error) {
	t.Helper()
	caller := &fakeCaller{
		respond: func(int) ([]byte, error) { return nil, errBoom },
		hold:    make(chan struct{}), // never closed: calls end via ctx only
		started: make(chan struct{}, 2),
	}
	mc := New(caller, append(slices.Clone(opts), WithBatchSize(1), WithConcurrency(1))...)
	b := mc.NewBatch()
	results := []*Result[[]byte]{
		b.AddCall(common.Address{}, TryPackGetBlockNumber),
		b.AddCall(common.Address{}, TryPackGetBlockNumber),
	}

	ctx, cancel := context.WithCancel(t.Context())
	errCh := make(chan error, 1)
	go func() { errCh <- b.Execute(ctx) }()
	<-caller.started // first chunk is now inside its (blocked) RPC
	cancel()
	return results, <-errCh
}

func TestExecuteCancelResolvesPendingChunks(t *testing.T) {
	results, err := cancelDuringExecute(t)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute error = %v, want context.Canceled", err)
	}
	// Cancellation must not swallow chunk errors that already landed.
	if _, joined := err.(interface{ Unwrap() []error }); !joined {
		t.Fatal("cancellation must join chunk errors instead of returning bare ctx.Err()")
	}
	// Both the in-flight chunk and the never-started one resolve with the
	// context error instead of being left dangling.
	for i, r := range results {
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

// aggregateOutputABI packs an aggregate-style return (blockNumber, bytes[])
// that UnpackAggregate accepts.
func aggregateOutputABI(t *testing.T, returnData [][]byte) []byte {
	t.Helper()
	return mustPackABI(t, parsedMulticall3().Methods["aggregate"].Outputs,
		big.NewInt(42), returnData)
}

// unpackedAllowFailure extracts the AllowFailure flag of every aggregate3
// parameter from calldata captured by fakeCaller. Inputs.Unpack returns a
// dynamically built anonymous struct slice (reflect.StructOf), which no
// statically declared type can assert on — hence the reflection.
func unpackedAllowFailure(t *testing.T, calldata []byte) []bool {
	t.Helper()
	values, err := parsedMulticall3().Methods["aggregate3"].Inputs.Unpack(calldata[4:])
	if err != nil {
		t.Fatalf("unpacking aggregate3 params: %v", err)
	}
	slice := reflect.ValueOf(values[0])
	flags := make([]bool, slice.Len())
	for i := range flags {
		flags[i] = slice.Index(i).FieldByName("AllowFailure").Bool()
	}
	return flags
}

// WithAggregate is now a deprecated shim over WithMethod(MethodAggregate):
// it must keep the old method selection exactly, and the default (no
// options) must be the block-info method.
func TestWithAggregateMapsToLegacyMethod(t *testing.T) {
	noop := func(int) ([]byte, error) { return aggregate3OutputABI(t, nil), nil }
	// Call the deprecated shims themselves, not their WithMethod targets:
	// this test is the only guard that the mapping underneath them holds.
	for _, opts := range [][]Option{
		{WithAggregate()},
		{WithAggregate(), WithAllowFailure(true)},
	} {
		mc := New(&fakeCaller{respond: noop}, opts...)
		if mc.config.Method != MethodAggregate {
			t.Errorf("Method = %v with %v, want MethodAggregate (zero behavior change)", mc.config.Method, opts)
		}
	}
	// AllowFailure keeps its value; whether it matters is decided by Method.
	mc := New(&fakeCaller{respond: noop}, WithAllowFailure(false))
	if mc.config.AllowFailure {
		t.Error("AllowFailure = true, want explicit false kept")
	}
	// The zero-value default is the block-info method.
	mc = New(&fakeCaller{respond: noop})
	if mc.config.Method != MethodTryBlockAndAggregate {
		t.Errorf("default Method = %v, want MethodTryBlockAndAggregate", mc.config.Method)
	}
}

func TestExecuteAggregate(t *testing.T) {
	want := [][]byte{{0x01, 0x02}}
	caller := &fakeCaller{respond: func(int) ([]byte, error) {
		return aggregateOutputABI(t, want), nil
	}}
	mc := New(caller, WithMethod(MethodAggregate))
	b := mc.NewBatch()
	r := b.AddCall(common.Address{}, TryPackGetBlockNumber)

	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("Execute = %v, want nil", err)
	}
	if !r.Ok || !slices.Equal(r.Value, want[0]) {
		t.Fatalf("result = (%x, %v), want (%x, ok)", r.Value, r.Ok, want[0])
	}
	// The RPC must target aggregate (0x252dba42): WithAggregate maps to
	// MethodAggregate.
	if got := binary.BigEndian.Uint32(caller.lastData()); got != 0x252dba42 {
		t.Fatalf("calldata selector = %#x, want aggregate (0x252dba42)", got)
	}
	// aggregate reports the block number (42 from the fake output), not its hash.
	if r.Block.Number == nil || r.Block.Number.Uint64() != 42 {
		t.Fatalf("Block.Number = %v, want 42", r.Block.Number)
	}
	// WithAggregate forces chunk-level revert semantics: the whole chunk
	// fails together when the RPC errors.
	caller2 := &fakeCaller{respond: func(int) ([]byte, error) { return nil, errBoom }}
	mc2 := New(caller2, WithMethod(MethodAggregate))
	b2 := mc2.NewBatch()
	r2 := b2.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b2.Execute(t.Context()); !errors.Is(err, errBoom) {
		t.Fatalf("Execute = %v, want it to wrap %v", err, errBoom)
	}
	if !errors.Is(r2.Err, errBoom) {
		t.Fatalf("result error = %v, want the chunk error propagated to the call", r2.Err)
	}
}

func TestExecutePacksAllowFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []Option
		want bool
	}{
		{name: "default true", opts: nil, want: true},
		{name: "explicit false", opts: []Option{WithAllowFailure(false)}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := &fakeCaller{respond: func(int) ([]byte, error) { return aggregate3OutputABI(t, nil), nil }}
			mc := New(caller, append(tc.opts, WithMethod(MethodAggregate3))...)
			b := mc.NewBatch()
			b.AddCall(common.Address{}, TryPackGetBlockNumber)
			if err := b.Execute(t.Context()); err != nil {
				t.Fatalf("Execute = %v, want nil", err)
			}
			flags := unpackedAllowFailure(t, caller.lastData())
			if len(flags) != 1 || flags[0] != tc.want {
				t.Fatalf("aggregate3 AllowFailure flags = %v, want [%v]", flags, tc.want)
			}
		})
	}
}

func TestExecutePassesBlockNumber(t *testing.T) {
	caller := &fakeCaller{respond: func(int) ([]byte, error) {
		return blockAggregateOutputABI(t, big.NewInt(0), [32]byte{}, nil), nil
	}}
	mc := New(caller)

	want := big.NewInt(18000000)
	b := mc.NewBatchWithOpts(want)
	b.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("Execute = %v, want nil", err)
	}
	if got := caller.lastBlock(); got == nil || got.Cmp(want) != 0 {
		t.Fatalf("block number = %v, want %v", got, want)
	}

	// nil pins nothing: the RPC must be sent at latest.
	b2 := mc.NewBatchWithOpts(nil)
	b2.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b2.Execute(t.Context()); err != nil {
		t.Fatalf("Execute = %v, want nil", err)
	}
	if got := caller.lastBlock(); got != nil {
		t.Fatalf("block number = %v, want nil (latest)", got)
	}
}

func TestExecuteResultMissing(t *testing.T) {
	// One call but an empty results array: the call must resolve with
	// ErrResultMissing instead of being silently skipped. The chunk did
	// land on a block, so the block info is still reported.
	caller := &fakeCaller{respond: func(int) ([]byte, error) {
		return blockAggregateOutputABI(t, big.NewInt(7), [32]byte{}, nil), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	r := b.AddCall(common.Address{}, TryPackGetBlockNumber)

	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("Execute = %v, want nil (missing results are per-call, not chunk-level)", err)
	}
	if !errors.Is(r.Err, ErrResultMissing) {
		t.Fatalf("result error = %v, want ErrResultMissing", r.Err)
	}
	if r.Ok {
		t.Fatal("Ok = true, want false")
	}
	if r.Block.Number == nil || r.Block.Number.Int64() != 7 {
		t.Fatalf("Block.Number = %v, want 7 even when the result is missing", r.Block.Number)
	}
}

func TestAddPackFailureSkipsRPC(t *testing.T) {
	caller := &fakeCaller{respond: func(int) ([]byte, error) { return aggregate3OutputABI(t, nil), nil }}
	mc := New(caller)
	b := mc.NewBatch()
	noopUnpack := func([]byte) (int, error) { return 0, nil }

	// Add: the Result carries the pack error immediately.
	r := b.Add(common.Address{}, func() ([]byte, error) { return nil, errBoom }, noopUnpack)
	if r.Ok || !errors.Is(r.Err, errBoom) {
		t.Fatalf("result = (%v, %v), want immediate pack error", r.Value, r.Err)
	}

	// AddWithCallback: the callback runs before AddWithCallback returns.
	var cbErr error
	b.AddWithCallback(common.Address{}, func() ([]byte, error) { return nil, errBoom }, noopUnpack,
		func(_ int, err error) { cbErr = err })
	if !errors.Is(cbErr, errBoom) {
		t.Fatalf("callback error = %v, want the pack error delivered synchronously", cbErr)
	}

	// Neither failed pack issues an RPC.
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("Execute = %v, want nil", err)
	}
	if got := caller.count(); got != 0 {
		t.Fatalf("RPC calls = %d, want 0 (failed packs must not reach the wire)", got)
	}
}

func TestExecuteMethodSelectors(t *testing.T) {
	tests := []struct {
		name     string
		opts     []Option
		selector uint32
	}{
		{"default", nil, 0x399542e9},
		{"tryBlockAndAggregate", []Option{WithMethod(MethodTryBlockAndAggregate)}, 0x399542e9},
		{"blockAndAggregate", []Option{WithMethod(MethodBlockAndAggregate)}, 0xc3077fa9},
		{"aggregate3", []Option{WithMethod(MethodAggregate3)}, 0x82ad56cb},
		{"aggregate", []Option{WithMethod(MethodAggregate)}, 0x252dba42},
		{"deprecated WithAggregate", []Option{WithAggregate()}, 0x252dba42},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caller := &fakeCaller{respond: func(int) ([]byte, error) { return nil, errBoom }}
			mc := New(caller, tt.opts...)
			b := mc.NewBatch()
			b.AddCall(common.Address{}, TryPackGetBlockNumber)
			if err := b.Execute(t.Context()); err == nil {
				t.Fatal("want chunk error, got nil")
			}
			if got := binary.BigEndian.Uint32(caller.lastData()); got != tt.selector {
				t.Fatalf("calldata selector = %#x, want %#x", got, tt.selector)
			}
		})
	}
}

// unpackedRequireSuccess decodes the leading requireSuccess flag of a
// tryBlockAndAggregate calldata captured by fakeCaller.
func unpackedRequireSuccess(t *testing.T, calldata []byte) bool {
	t.Helper()
	values, err := parsedMulticall3().Methods["tryBlockAndAggregate"].Inputs.Unpack(calldata[4:])
	if err != nil {
		t.Fatalf("unpacking tryBlockAndAggregate params: %v", err)
	}
	requireSuccess, ok := values[0].(bool)
	if !ok {
		t.Fatalf("requireSuccess param has unexpected type %T", values[0])
	}
	return requireSuccess
}

func TestExecutePacksRequireSuccess(t *testing.T) {
	for _, tc := range []struct {
		name           string
		opts           []Option
		requireSuccess bool
	}{
		{name: "default tolerates failures", opts: nil, requireSuccess: false},
		{name: "strict", opts: []Option{WithAllowFailure(false)}, requireSuccess: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := &fakeCaller{respond: func(int) ([]byte, error) { return nil, errBoom }}
			mc := New(caller, tc.opts...)
			b := mc.NewBatch()
			b.AddCall(common.Address{}, TryPackGetBlockNumber)
			if err := b.Execute(t.Context()); err == nil {
				t.Fatal("want chunk error, got nil")
			}
			if got := unpackedRequireSuccess(t, caller.lastData()); got != tc.requireSuccess {
				t.Fatalf("requireSuccess = %v, want %v", got, tc.requireSuccess)
			}
		})
	}
}

// TestExecuteBlockInfo covers how each Method and failure mode maps to
// Result.Block: the chunk's block flows to every call in it, is per chunk
// (not per batch), stays nil for chunks and methods that report none, and
// survives individual call failures.
func TestExecuteBlockInfo(t *testing.T) {
	tests := []struct {
		name string
		opts []Option
		// calls is the number of calls added to the batch.
		calls    int
		respond  func(t *testing.T, n int) ([]byte, error)
		wantExec error // chunk-level error expected from Execute, if any
		// wantNumber is the expected Block.Number per result; a nil entry
		// expects nil.
		wantNumber []*big.Int
		wantHash   [32]byte
		// verify, when non-nil, runs extra per-result assertions.
		verify func(t *testing.T, r *Result[[]byte])
	}{
		{
			name:  "flows to every result in the chunk",
			calls: 2,
			respond: func(t *testing.T, n int) ([]byte, error) {
				return blockAggregateOutputABI(t, big.NewInt(42), [32]byte{0xaa},
					[]bindings.Multicall3Result{{Success: true, ReturnData: []byte{0x01}}}), nil
			},
			wantNumber: []*big.Int{big.NewInt(42), big.NewInt(42)},
			wantHash:   [32]byte{0xaa},
		},
		{
			name:  "is per chunk, not per batch",
			opts:  []Option{WithBatchSize(1), WithConcurrency(1)}, // chunks run in order
			calls: 2,
			respond: func(t *testing.T, n int) ([]byte, error) {
				block := int64(42)
				if n == 2 {
					block = 43
				}
				return blockAggregateOutputABI(t, big.NewInt(block), [32]byte{}, nil), nil
			},
			wantNumber: []*big.Int{big.NewInt(42), big.NewInt(43)},
		},
		{
			name:       "is zero for a chunk that never landed",
			calls:      1,
			respond:    func(t *testing.T, n int) ([]byte, error) { return nil, errBoom },
			wantExec:   errBoom,
			wantNumber: []*big.Int{nil},
		},
		{
			name:  "survives a failed call in tolerant mode",
			calls: 1,
			respond: func(t *testing.T, n int) ([]byte, error) {
				return blockAggregateOutputABI(t, big.NewInt(42), [32]byte{},
					[]bindings.Multicall3Result{{Success: false}}), nil
			},
			wantNumber: []*big.Int{big.NewInt(42)},
			verify: func(t *testing.T, r *Result[[]byte]) {
				if !IsCallFailed(r.Err) {
					t.Errorf("result error = %v, want CallFailedError", r.Err)
				}
			},
		},
		{
			name:  "is zero when the method reports none",
			opts:  []Option{WithMethod(MethodAggregate3)},
			calls: 1,
			respond: func(t *testing.T, n int) ([]byte, error) {
				return aggregate3OutputABI(t, []bindings.Multicall3Result{{Success: true, ReturnData: []byte{0x01}}}), nil
			},
			wantNumber: []*big.Int{nil},
			verify: func(t *testing.T, r *Result[[]byte]) {
				if !r.Ok {
					t.Errorf("result error = %v, want success", r.Err)
				}
			},
		},
		{
			name:  "blockAndAggregate reports it",
			opts:  []Option{WithMethod(MethodBlockAndAggregate)},
			calls: 1,
			respond: func(t *testing.T, n int) ([]byte, error) {
				return blockAggregateOutputABI(t, big.NewInt(99), [32]byte{0xbb},
					[]bindings.Multicall3Result{{Success: true, ReturnData: []byte{0x03}}}), nil
			},
			wantNumber: []*big.Int{big.NewInt(99)},
			wantHash:   [32]byte{0xbb},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caller := &fakeCaller{respond: func(n int) ([]byte, error) { return tt.respond(t, n) }}
			mc := New(caller, tt.opts...)
			b := mc.NewBatch()
			results := make([]*Result[[]byte], tt.calls)
			for i := range results {
				results[i] = b.AddCall(common.Address{}, TryPackGetBlockNumber)
			}

			if err := b.Execute(t.Context()); !errors.Is(err, tt.wantExec) {
				t.Fatalf("Execute = %v, want %v", err, tt.wantExec)
			}
			for i, r := range results {
				want := tt.wantNumber[i]
				if got := r.Block.Number; (want == nil) != (got == nil) || (want != nil && want.Cmp(got) != 0) {
					t.Errorf("result %d Block.Number = %v, want %v", i, got, want)
				}
				if r.Block.Hash != tt.wantHash {
					t.Errorf("result %d Block.Hash = %#x, want %#x", i, r.Block.Hash, tt.wantHash)
				}
				if tt.verify != nil {
					tt.verify(t, r)
				}
			}
		})
	}
}

func TestAddWithResult(t *testing.T) {
	hash := [32]byte{0xcc}
	caller := &fakeCaller{respond: func(int) ([]byte, error) {
		return blockAggregateOutputABI(t, big.NewInt(7), hash,
			[]bindings.Multicall3Result{{Success: true, ReturnData: []byte{0x01}}}), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()

	var got Result[[]byte]
	b.AddWithResult(common.Address{}, TryPackGetBlockNumber,
		func(data []byte) ([]byte, error) { return data, nil },
		func(r Result[[]byte]) { got = r },
	)
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("Execute = %v, want nil", err)
	}
	if !got.Ok || got.Value == nil {
		t.Fatalf("callback result = (%v, %v), want success", got.Value, got.Err)
	}
	if got.Block.Number == nil || got.Block.Number.Int64() != 7 || got.Block.Hash != hash {
		t.Fatalf("callback result Block = %+v, want block 7 with the hash", got.Block)
	}

	// pack failure: callback runs synchronously, no RPC, zero Block.
	b2 := mc.NewBatch()
	var packErr Result[int]
	b2.AddWithResult(common.Address{},
		func() ([]byte, error) { return nil, errBoom },
		func([]byte) (int, error) { return 0, nil },
		func(r Result[int]) { packErr = r },
	)
	if packErr.Ok || !errors.Is(packErr.Err, errBoom) {
		t.Fatalf("callback result = (%v, %v), want immediate pack error", packErr.Value, packErr.Err)
	}
	if packErr.Block.Number != nil {
		t.Fatalf("Block.Number = %v, want nil (call never went on chain)", packErr.Block.Number)
	}
	if err := b2.Execute(t.Context()); err != nil {
		t.Fatalf("Execute = %v, want nil", err)
	}
	if got := caller.count(); got != 1 { // only the first batch's chunk
		t.Fatalf("RPC calls = %d, want 1 (failed pack must not reach the wire)", got)
	}
}

// recordingLogger is a Logger stub that collects formatted lines for
// assertions.
type recordingLogger struct {
	mu    sync.Mutex
	lines []string
}

func (l *recordingLogger) Debugf(format string, args ...any) { l.record("debug", format, args...) }
func (l *recordingLogger) Infof(format string, args ...any)  { l.record("info", format, args...) }
func (l *recordingLogger) Warnf(format string, args ...any)  { l.record("warn", format, args...) }

func (l *recordingLogger) record(level, format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, level+": "+fmt.Sprintf(format, args...))
}

func (l *recordingLogger) joined() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func TestLoggerChunkEvents(t *testing.T) {
	okResult := []bindings.Multicall3Result{{Success: true, ReturnData: []byte{0x01}}}

	t.Run("done logs method calls and block at debug", func(t *testing.T) {
		caller := &fakeCaller{respond: func(int) ([]byte, error) {
			return blockAggregateOutputABI(t, big.NewInt(42), [32]byte{}, okResult), nil
		}}
		log := &recordingLogger{}
		mc := New(caller, WithLogger(log))
		b := mc.NewBatch()
		b.AddCall(common.Address{}, TryPackGetBlockNumber)
		if err := b.Execute(t.Context()); err != nil {
			t.Fatalf("Execute = %v, want nil", err)
		}
		got := log.joined()
		if !strings.Contains(got, "debug: multicall: chunk 0 done (tryBlockAndAggregate): 1 calls in ") {
			t.Errorf("log = %q, want a chunk-done debug line with method and calls", got)
		}
		if !strings.Contains(got, "block 42") {
			t.Errorf("log = %q, want the block number in the done line", got)
		}
	})

	t.Run("each chunk logs its index", func(t *testing.T) {
		caller := &fakeCaller{respond: func(int) ([]byte, error) {
			return blockAggregateOutputABI(t, big.NewInt(42), [32]byte{}, okResult), nil
		}}
		log := &recordingLogger{}
		mc := New(caller, WithLogger(log), WithBatchSize(1), WithConcurrency(1))
		b := mc.NewBatch()
		b.AddCall(common.Address{}, TryPackGetBlockNumber)
		b.AddCall(common.Address{}, TryPackGetBlockNumber)
		if err := b.Execute(t.Context()); err != nil {
			t.Fatalf("Execute = %v, want nil", err)
		}
		got := log.joined()
		if !strings.Contains(got, "chunk 0 done") || !strings.Contains(got, "chunk 1 done") {
			t.Errorf("log = %q, want indexed done lines for both chunks", got)
		}
	})

	t.Run("failed chunk logs warn with error", func(t *testing.T) {
		caller := &fakeCaller{respond: func(int) ([]byte, error) { return nil, errBoom }}
		log := &recordingLogger{}
		mc := New(caller, WithLogger(log))
		b := mc.NewBatch()
		b.AddCall(common.Address{}, TryPackGetBlockNumber)
		if err := b.Execute(t.Context()); !errors.Is(err, errBoom) {
			t.Fatalf("Execute = %v, want it to wrap %v", err, errBoom)
		}
		got := log.joined()
		if !strings.Contains(got, "warn: multicall: chunk 0 failed (tryBlockAndAggregate): 1 calls in ") || !strings.Contains(got, "boom") {
			t.Errorf("log = %q, want a warn line carrying the error", got)
		}
	})

	t.Run("short results log warn", func(t *testing.T) {
		caller := &fakeCaller{respond: func(int) ([]byte, error) {
			return blockAggregateOutputABI(t, big.NewInt(42), [32]byte{}, nil), nil
		}}
		log := &recordingLogger{}
		mc := New(caller, WithLogger(log))
		b := mc.NewBatch()
		b.AddCall(common.Address{}, TryPackGetBlockNumber)
		if err := b.Execute(t.Context()); err != nil {
			t.Fatalf("Execute = %v, want nil", err)
		}
		got := log.joined()
		if !strings.Contains(got, "warn: multicall: chunk 0 (tryBlockAndAggregate) returned 0 results for 1 calls") {
			t.Errorf("log = %q, want a short-results warn line", got)
		}
	})

	t.Run("cancellation logs warn", func(t *testing.T) {
		log := &recordingLogger{}
		if _, err := cancelDuringExecute(t, WithLogger(log)); !errors.Is(err, context.Canceled) {
			t.Fatalf("Execute = %v, want context.Canceled", err)
		}
		if got := log.joined(); !strings.Contains(got, "warn: multicall: execute cancelled: context canceled") {
			t.Errorf("log = %q, want a cancellation warn line", got)
		}
	})

	t.Run("aggregate logs its block too", func(t *testing.T) {
		caller := &fakeCaller{respond: func(int) ([]byte, error) {
			return aggregateOutputABI(t, [][]byte{{0x01}}), nil
		}}
		log := &recordingLogger{}
		mc := New(caller, WithLogger(log), WithMethod(MethodAggregate))
		b := mc.NewBatch()
		b.AddCall(common.Address{}, TryPackGetBlockNumber)
		if err := b.Execute(t.Context()); err != nil {
			t.Fatalf("Execute = %v, want nil", err)
		}
		got := log.joined()
		if !strings.Contains(got, "chunk 0 done (aggregate): 1 calls in ") || !strings.Contains(got, "block 42") {
			t.Errorf("log = %q, want an aggregate done line with its block number", got)
		}
	})
}

func TestLoggerDefaultsToSilent(t *testing.T) {
	mc := New(nil)
	if _, ok := mc.config.Logger.(nopLogger); !ok {
		t.Errorf("default logger = %T, want nopLogger", mc.config.Logger)
	}
}

func TestMethodString(t *testing.T) {
	for _, tc := range []struct {
		m    Method
		want string
	}{
		{MethodTryBlockAndAggregate, "tryBlockAndAggregate"},
		{MethodBlockAndAggregate, "blockAndAggregate"},
		{MethodAggregate3, "aggregate3"},
		{MethodAggregate, "aggregate"},
		{Method(99), "Method(99)"},
	} {
		if got := tc.m.String(); got != tc.want {
			t.Errorf("Method(%d).String() = %q, want %q", int(tc.m), got, tc.want)
		}
	}
}

// blockNumberData packs a uint256 the way getBlockNumber returns it, for
// use as per-call ReturnData in fake chunk outputs.
func blockNumberData(t *testing.T, n int64) []byte {
	t.Helper()
	return mustPackABI(t, parsedMulticall3().Methods["getBlockNumber"].Outputs, big.NewInt(n))
}

// okBlockChunk packs a successful tryBlockAndAggregate output whose single
// call returned data and landed on the given block.
func okBlockChunk(t *testing.T, block int64, data []byte) []byte {
	t.Helper()
	return blockAggregateOutputABI(t, big.NewInt(block), [32]byte{},
		[]bindings.Multicall3Result{{Success: true, ReturnData: data}})
}

// holdExecution launches fn (an Execute or a Retry) and parks it inside
// its first RPC via caller's hold channel; closing the returned release
// channel lets it finish, done yields its error. Probing the batch while
// the call is parked is the point: it must report ErrBatchInProgress.
func holdExecution(t *testing.T, caller *fakeCaller, fn func() error) (release chan struct{}, done chan error) {
	t.Helper()
	release = make(chan struct{})
	caller.started = make(chan struct{}, 1)
	caller.hold = release
	done = make(chan error, 1)
	go func() { done <- fn() }()
	<-caller.started
	return release, done
}

func TestExecuteInProgress(t *testing.T) {
	caller := &fakeCaller{respond: func(int) ([]byte, error) {
		return okBlockChunk(t, 1, blockNumberData(t, 1)), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	b.AddCall(common.Address{}, TryPackGetBlockNumber)

	release, done := holdExecution(t, caller, func() error { return b.Execute(t.Context()) })

	// While the first Execute is in flight a second one is rejected: the
	// calls are out the door but not resolved yet.
	if err := b.Execute(t.Context()); !errors.Is(err, ErrBatchInProgress) {
		t.Fatalf("Execute during flight = %v, want ErrBatchInProgress", err)
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first Execute: %v", err)
	}
	if err := b.Execute(t.Context()); !errors.Is(err, ErrBatchExecuted) {
		t.Fatalf("Execute after completion = %v, want ErrBatchExecuted", err)
	}
}

func TestExecuteIncremental(t *testing.T) {
	caller := &fakeCaller{respond: func(int) ([]byte, error) {
		return okBlockChunk(t, 1, blockNumberData(t, 1)), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	b.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("first Execute: %v", err)
	}
	if got := caller.count(); got != 1 {
		t.Fatalf("RPC calls = %d, want 1", got)
	}
	if err := b.Execute(t.Context()); !errors.Is(err, ErrBatchExecuted) {
		t.Fatalf("Execute without new calls = %v, want ErrBatchExecuted", err)
	}

	// New calls revive the batch, and only they are executed.
	r2 := b.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("incremental Execute: %v", err)
	}
	if got := caller.count(); got != 2 {
		t.Fatalf("RPC calls after incremental Execute = %d, want 2", got)
	}
	if !r2.Ok {
		t.Fatalf("incremental result: Ok=false, Err=%v", r2.Err)
	}
}

func TestExecuteEmptyBatchStaysIdle(t *testing.T) {
	caller := &fakeCaller{respond: func(int) ([]byte, error) {
		return okBlockChunk(t, 1, blockNumberData(t, 1)), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	// Empty batches are harmless no-ops that record no state, so nothing
	// later reports ErrBatchExecuted.
	for range 2 {
		if err := b.Execute(t.Context()); err != nil {
			t.Fatalf("Execute on empty batch = %v, want nil", err)
		}
	}
	r := b.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("Execute after adds = %v", err)
	}
	if !r.Ok {
		t.Fatalf("result: Ok=false, Err=%v", r.Err)
	}
}

func TestRetrySucceedsAfterChunkFailure(t *testing.T) {
	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		if n == 1 {
			return nil, errBoom
		}
		return okBlockChunk(t, 43, blockNumberData(t, 7)), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	r := b.AddCall(common.Address{}, TryPackGetBlockNumber)

	if err := b.Execute(t.Context()); err == nil {
		t.Fatal("first Execute: want error, got nil")
	}
	if r.Ok || r.Err == nil {
		t.Fatal("result must carry the first Execute's error")
	}

	// Retry re-sends the failed call and writes the outcome back into
	// the very same Result, now reporting the retry's block.
	if err := b.Retry(t.Context()); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if !r.Ok || r.Err != nil {
		t.Fatalf("result after Retry: Ok=%v Err=%v", r.Ok, r.Err)
	}
	if r.Block.Number.Int64() != 43 {
		t.Fatalf("result Block after Retry = %v, want 43", r.Block.Number)
	}
	if got := caller.count(); got != 2 {
		t.Fatalf("RPC calls = %d, want 2 (original + retry)", got)
	}
}

func TestRetryOnlyFailedCalls(t *testing.T) {
	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		if n == 1 {
			return blockAggregateOutputABI(t, big.NewInt(10), [32]byte{}, []bindings.Multicall3Result{
				{Success: true, ReturnData: blockNumberData(t, 1)},
				{Success: false},
				{Success: true, ReturnData: blockNumberData(t, 3)},
			}), nil
		}
		return okBlockChunk(t, 11, blockNumberData(t, 2)), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	r1 := b.AddCall(common.Address{}, TryPackGetBlockNumber)
	r2 := b.AddCall(common.Address{}, TryPackGetBlockNumber)
	r3 := b.AddCall(common.Address{}, TryPackGetBlockNumber)

	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !r1.Ok || r2.Ok || !r3.Ok {
		t.Fatalf("after Execute: Ok = [%v %v %v], want [true false true]", r1.Ok, r2.Ok, r3.Ok)
	}

	// Only the reverted call is re-sent: one more RPC, r1/r3 untouched.
	if err := b.Retry(t.Context()); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if got := caller.count(); got != 2 {
		t.Fatalf("RPC calls = %d, want 2 (only the failed call re-sent)", got)
	}
	if !r2.Ok {
		t.Fatalf("retried result: Ok=false, Err=%v", r2.Err)
	}
	if !r1.Ok || !r3.Ok {
		t.Fatal("successful results must survive a retry untouched")
	}
}

func TestRetryNothingToDo(t *testing.T) {
	caller := &fakeCaller{respond: func(int) ([]byte, error) {
		return okBlockChunk(t, 1, blockNumberData(t, 1)), nil
	}}
	mc := New(caller)

	// Never executed: no failures known yet, Retry is a no-op.
	if err := mc.NewBatch().Retry(t.Context()); err != nil {
		t.Fatalf("Retry before any Execute = %v, want nil", err)
	}

	// Everything succeeded: nothing to re-send either.
	b := mc.NewBatch()
	b.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if err := b.Retry(t.Context()); err != nil {
		t.Fatalf("Retry after full success = %v, want nil", err)
	}
	if got := caller.count(); got != 1 {
		t.Fatalf("RPC calls = %d, want 1 (no retry traffic)", got)
	}
}

// TestRetryCoversLastExecutionOnly pins Retry's scope to the failures of
// the last execution: calls added after a failed execution start a new
// retry generation, and their clean Execute retires the older failures.
func TestRetryCoversLastExecutionOnly(t *testing.T) {
	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		if n == 1 {
			return blockAggregateOutputABI(t, big.NewInt(10), [32]byte{}, []bindings.Multicall3Result{
				{Success: true, ReturnData: blockNumberData(t, 1)},
				{Success: false},
			}), nil
		}
		return okBlockChunk(t, 11, blockNumberData(t, 2)), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	b.AddCall(common.Address{}, TryPackGetBlockNumber)
	failed := b.AddCall(common.Address{}, TryPackGetBlockNumber)

	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("first Execute: %v", err)
	}
	if failed.Ok || failed.Err == nil {
		t.Fatal("the second call must fail the first Execute")
	}

	// New calls start a new retry generation; their Execute succeeds, so a
	// follow-up Retry must be a no-op — not a re-send of the older failure.
	b.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b.Execute(t.Context()); err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	if err := b.Retry(t.Context()); err != nil {
		t.Fatalf("Retry after a clean Execute = %v, want nil", err)
	}
	if got := caller.count(); got != 2 {
		t.Fatalf("RPC calls = %d, want 2 (the retired failure is not re-sent)", got)
	}
	if failed.Ok || failed.Err == nil {
		t.Fatal("the first execution's failed result must stay untouched")
	}
}

func TestRetryInProgress(t *testing.T) {
	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		if n == 1 {
			return nil, errBoom
		}
		return okBlockChunk(t, 1, blockNumberData(t, 1)), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	b.AddCall(common.Address{}, TryPackGetBlockNumber)
	if err := b.Execute(t.Context()); err == nil {
		t.Fatal("Execute: want error, got nil")
	}

	// Hold the retry's RPC in flight, then prove a concurrent Retry is
	// rejected while the first one runs.
	release, done := holdExecution(t, caller, func() error { return b.Retry(t.Context()) })
	if err := b.Retry(t.Context()); !errors.Is(err, ErrBatchInProgress) {
		t.Fatalf("Retry during flight = %v, want ErrBatchInProgress", err)
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first Retry: %v", err)
	}
}

func TestRetryConverges(t *testing.T) {
	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		if n <= 2 {
			return nil, errBoom // Execute and first Retry fail
		}
		return okBlockChunk(t, 7, blockNumberData(t, 5)), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()
	r := b.AddCall(common.Address{}, TryPackGetBlockNumber)

	if err := b.Execute(t.Context()); err == nil {
		t.Fatal("Execute: want error, got nil")
	}
	if err := b.Retry(t.Context()); err == nil {
		t.Fatal("first Retry: want error, got nil")
	}
	if r.Ok {
		t.Fatal("result must stay failed until a retry succeeds")
	}
	if err := b.Retry(t.Context()); err != nil {
		t.Fatalf("second Retry: %v", err)
	}
	if !r.Ok || r.Block.Number.Int64() != 7 {
		t.Fatalf("result after final Retry: Ok=%v Block=%v, want Ok block 7", r.Ok, r.Block.Number)
	}
	if got := caller.count(); got != 3 {
		t.Fatalf("RPC calls = %d, want 3", got)
	}
}

func TestRetryCallbackReentry(t *testing.T) {
	caller := &fakeCaller{respond: func(n int) ([]byte, error) {
		if n == 1 {
			return nil, errBoom
		}
		return okBlockChunk(t, 50, blockNumberData(t, 99)), nil
	}}
	mc := New(caller)
	b := mc.NewBatch()

	var mu sync.Mutex
	var invocations []string
	b.AddWithCallback(common.Address{}, TryPackGetBlockNumber, UnpackGetBlockNumber,
		func(v *big.Int, err error) {
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				invocations = append(invocations, "err")
			} else {
				invocations = append(invocations, v.String())
			}
		})

	if err := b.Execute(t.Context()); err == nil {
		t.Fatal("Execute: want error, got nil")
	}
	if err := b.Retry(t.Context()); err != nil {
		t.Fatalf("Retry: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if want := []string{"err", "99"}; !slices.Equal(invocations, want) {
		t.Fatalf("callback invocations = %v, want %v (re-invoked on retry)", invocations, want)
	}
}
