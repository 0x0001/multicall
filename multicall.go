package multicall

import (
	"context"
	"fmt"
	"math/big"

	"github.com/0x0001/multicall/bindings"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
)

// DefaultMulticall3Address is the standard deployment address for Multicall3 contract (universal across all EVM chains)
const DefaultMulticall3Address = "0xcA11bde05977b3631167028862bE2a173976CA11"

// Default configuration values used by New.
const (
	defaultBatchSize   = 30 // max calls per batch
	defaultConcurrency = 3  // concurrent batch count
)

var codec = bindings.NewMulticall3()

// Multicall3 built-in pack/unpack functions for convenient access.
// These can be used directly with batch.Add without creating a codec instance.

var (
	// TryPack functions - encode method calls into calldata (return error on failure)
	TryPackGetBasefee                = codec.TryPackGetBasefee
	TryPackGetBlockHash              = codec.TryPackGetBlockHash
	TryPackGetBlockNumber            = codec.TryPackGetBlockNumber
	TryPackGetChainId                = codec.TryPackGetChainId
	TryPackGetCurrentBlockCoinbase   = codec.TryPackGetCurrentBlockCoinbase
	TryPackGetCurrentBlockDifficulty = codec.TryPackGetCurrentBlockDifficulty
	TryPackGetCurrentBlockGasLimit   = codec.TryPackGetCurrentBlockGasLimit
	TryPackGetCurrentBlockTimestamp  = codec.TryPackGetCurrentBlockTimestamp
	TryPackGetEthBalance             = codec.TryPackGetEthBalance
	TryPackGetLastBlockHash          = codec.TryPackGetLastBlockHash

	// Unpack functions - decode result data into Go types
	UnpackGetBasefee                = codec.UnpackGetBasefee
	UnpackGetBlockHash              = codec.UnpackGetBlockHash
	UnpackGetBlockNumber            = codec.UnpackGetBlockNumber
	UnpackGetChainId                = codec.UnpackGetChainId
	UnpackGetCurrentBlockCoinbase   = codec.UnpackGetCurrentBlockCoinbase
	UnpackGetCurrentBlockDifficulty = codec.UnpackGetCurrentBlockDifficulty
	UnpackGetCurrentBlockGasLimit   = codec.UnpackGetCurrentBlockGasLimit
	UnpackGetCurrentBlockTimestamp  = codec.UnpackGetCurrentBlockTimestamp
	UnpackGetEthBalance             = codec.UnpackGetEthBalance
	UnpackGetLastBlockHash          = codec.UnpackGetLastBlockHash
)

// Caller is the underlying RPC call interface, implemented by *ethclient.Client
type Caller interface {
	CallContract(ctx context.Context, call ethereum.CallMsg, blockNumber *big.Int) ([]byte, error)
}

// Logger is the minimal logging interface the library writes diagnostics
// to; wire it to any logging backend via WithLogger. Events are logged
// sparingly: successful chunks at debug level, failures, cancellations and
// malformed responses at warn level. Errors are always returned as values
// too, so logging is purely a diagnostic aid.
type Logger interface {
	Debugf(format string, args ...any)
	Warnf(format string, args ...any)
}

// nopLogger keeps call sites free of nil checks when no logger is set.
type nopLogger struct{}

func (nopLogger) Debugf(string, ...any) {}
func (nopLogger) Warnf(string, ...any)  {}

// Method selects the Multicall contract method used under the hood.
type Method int

const (
	// MethodTryBlockAndAggregate is the default. Failure tolerance is
	// configurable via AllowFailure, and every Result reports the block
	// its chunk landed on. Supported by Multicall2 and later.
	MethodTryBlockAndAggregate Method = iota
	// MethodBlockAndAggregate reverts the whole chunk if any call fails,
	// and reports the block in every Result. Supported by Multicall2 and
	// later.
	MethodBlockAndAggregate
	// MethodAggregate3 is Multicall3's per-call allowFailure method,
	// without block reporting; AllowFailure sets the per-call flag.
	MethodAggregate3
	// MethodAggregate is the greatest common denominator across
	// Multicall1/2/3: any failing call reverts the whole chunk. It
	// reports the block number, not its hash. Use it when the configured
	// address predates Multicall2.
	MethodAggregate
)

// String returns the contract method name.
func (m Method) String() string {
	switch m {
	case MethodTryBlockAndAggregate:
		return "tryBlockAndAggregate"
	case MethodBlockAndAggregate:
		return "blockAndAggregate"
	case MethodAggregate3:
		return "aggregate3"
	case MethodAggregate:
		return "aggregate"
	default:
		return fmt.Sprintf("Method(%d)", int(m))
	}
}

// Config client configuration
type Config struct {
	Address     common.Address // Multicall3 contract address
	BatchSize   int            // Max calls per batch
	Concurrency int            // Concurrent batch count
	// Method selects the underlying contract method; the zero value is
	// MethodTryBlockAndAggregate.
	Method Method
	// AllowFailure (default true) sets the failure tolerance of the
	// configured method: it maps to requireSuccess with
	// MethodTryBlockAndAggregate and to the per-call flag with
	// MethodAggregate3. When true, a failed call surfaces as
	// CallFailedError in its own Result while the rest succeeds. When
	// false, one failing call reverts its whole chunk and every Result in
	// it carries that error. Ignored by MethodBlockAndAggregate and
	// MethodAggregate, which are strict by nature.
	AllowFailure bool
	// Logger receives diagnostics; nil logs nothing (see Logger).
	Logger Logger
}

// Multicall client
type Multicall struct {
	caller Caller
	config Config
}

// Option configuration option
type Option func(*Config)

// WithAddress sets custom Multicall3 contract address
func WithAddress(addr common.Address) Option {
	return func(c *Config) { c.Address = addr }
}

// WithBatchSize sets max calls per batch
func WithBatchSize(size int) Option {
	return func(c *Config) { c.BatchSize = size }
}

// WithConcurrency sets concurrent batch count
func WithConcurrency(n int) Option {
	return func(c *Config) { c.Concurrency = n }
}

// WithAllowFailure sets the default per-call failure tolerance; see
// Config.AllowFailure for what it means per Method.
func WithAllowFailure(allow bool) Option {
	return func(c *Config) { c.AllowFailure = allow }
}

// WithLogger sets the logger the library writes diagnostics to; see
// Logger. nil (the default) logs nothing.
func WithLogger(l Logger) Option {
	return func(c *Config) { c.Logger = l }
}

// WithMethod selects the underlying Multicall contract method; see Method.
func WithMethod(m Method) Option {
	return func(c *Config) { c.Method = m }
}

// WithAggregate uses aggregate instead of the default tryBlockAndAggregate.
//
// Deprecated: WithMethod(MethodAggregate) is the exact equivalent; consider
// WithMethod(MethodBlockAndAggregate) to additionally get block info in
// every Result.
//
//go:fix inline
func WithAggregate() Option {
	return WithMethod(MethodAggregate)
}

// New creates a Multicall client. Non-positive BatchSize or Concurrency
// falls back to the defaults.
func New(caller Caller, opts ...Option) *Multicall {
	config := Config{
		Address:      common.HexToAddress(DefaultMulticall3Address),
		AllowFailure: true,
	}
	for _, opt := range opts {
		opt(&config)
	}

	if config.BatchSize <= 0 {
		config.BatchSize = defaultBatchSize
	}
	if config.Concurrency <= 0 {
		config.Concurrency = defaultConcurrency
	}
	// config.Logger is never nil afterwards: nopLogger when unset, so call
	// sites need no nil checks.
	if config.Logger == nil {
		config.Logger = nopLogger{}
	}
	return &Multicall{
		caller: caller,
		config: config,
	}
}

// NewBatch creates a new batch
func (mc *Multicall) NewBatch() *Batch {
	return mc.NewBatchWithOpts(nil)
}

// NewBatchWithOpts creates a batch whose calls all execute at the given
// block number, so concurrent chunks observe consistent state; nil means
// latest.
func (mc *Multicall) NewBatchWithOpts(blockNumber *big.Int) *Batch {
	return &Batch{
		mc:          mc,
		calls:       make([]call, 0, 16),
		blockNumber: blockNumber,
	}
}

// chunkOutput is the normalized result of one chunk across every Method:
// per-call results plus the block the chunk landed on (zero for methods
// that do not report it).
type chunkOutput struct {
	block   BlockInfo
	results []bindings.Multicall3Result
}

// fetchChunk sends one chunk over the wire via the configured Method.
func (mc *Multicall) fetchChunk(ctx context.Context, calls []call, blockNumber *big.Int) (chunkOutput, error) {
	switch mc.config.Method {
	case MethodAggregate:
		return mc.fetchAggregate(ctx, calls, blockNumber)
	case MethodBlockAndAggregate:
		return mc.fetchBlockAndAggregate(ctx, calls, blockNumber)
	case MethodAggregate3:
		return mc.fetchAggregate3(ctx, calls, blockNumber)
	default: // MethodTryBlockAndAggregate
		return mc.fetchTryBlockAndAggregate(ctx, calls, blockNumber)
	}
}

// fetchAggregate3 sends one aggregate3 chunk: per-call allowFailure from
// the client config, no block reporting.
func (mc *Multicall) fetchAggregate3(ctx context.Context, calls []call, blockNumber *big.Int) (chunkOutput, error) {
	results, err := mc.runAggregate(ctx, calls, blockNumber, MethodAggregate3,
		codec.TryPackAggregate3,
		func(c call) bindings.Multicall3Call3 {
			return bindings.Multicall3Call3{
				Target:       c.target,
				AllowFailure: c.allowFailure,
				CallData:     c.calldata,
			}
		},
		codec.UnpackAggregate3,
	)
	if err != nil {
		return chunkOutput{}, err
	}
	return chunkOutput{results: results}, nil
}

// fetchTryBlockAndAggregate sends one tryBlockAndAggregate chunk: like
// aggregate3 with a chunk-level requireSuccess instead of per-call flags,
// and it also reports the block the chunk landed on.
func (mc *Multicall) fetchTryBlockAndAggregate(ctx context.Context, calls []call, blockNumber *big.Int) (chunkOutput, error) {
	out, err := mc.runAggregate(ctx, calls, blockNumber, MethodTryBlockAndAggregate,
		func(calls []bindings.Multicall3Call) ([]byte, error) {
			return codec.TryPackTryBlockAndAggregate(!mc.config.AllowFailure, calls)
		},
		toMulticall3Call,
		codec.UnpackTryBlockAndAggregate,
	)
	if err != nil {
		return chunkOutput{}, err
	}
	return chunkOutput{
		block:   BlockInfo{Number: out.BlockNumber, Hash: out.BlockHash},
		results: out.ReturnData,
	}, nil
}

// fetchBlockAndAggregate sends one blockAndAggregate chunk: aggregate
// semantics (any failing call reverts the chunk) plus the block info.
func (mc *Multicall) fetchBlockAndAggregate(ctx context.Context, calls []call, blockNumber *big.Int) (chunkOutput, error) {
	out, err := mc.runAggregate(ctx, calls, blockNumber, MethodBlockAndAggregate,
		codec.TryPackBlockAndAggregate,
		toMulticall3Call,
		codec.UnpackBlockAndAggregate,
	)
	if err != nil {
		return chunkOutput{}, err
	}
	return chunkOutput{
		block:   BlockInfo{Number: out.BlockNumber, Hash: out.BlockHash},
		results: out.ReturnData,
	}, nil
}

// fetchAggregate sends one aggregate chunk. Unlike aggregate3, aggregate
// reverts if any call fails and returns blockNumber.
func (mc *Multicall) fetchAggregate(ctx context.Context, calls []call, blockNumber *big.Int) (chunkOutput, error) {
	out, err := mc.runAggregate(ctx, calls, blockNumber, MethodAggregate,
		codec.TryPackAggregate,
		toMulticall3Call,
		codec.UnpackAggregate,
	)
	if err != nil {
		return chunkOutput{}, err
	}
	// aggregate implies success (it reverts the chunk otherwise); it
	// reports the block number, not its hash.
	results := make([]bindings.Multicall3Result, len(out.ReturnData))
	for i, data := range out.ReturnData {
		results[i] = bindings.Multicall3Result{Success: true, ReturnData: data}
	}
	return chunkOutput{block: BlockInfo{Number: out.BlockNumber}, results: results}, nil
}

// toMulticall3Call maps an internal call to the (target, calldata) shape
// shared by the aggregate variants that take plain calls.
func toMulticall3Call(c call) bindings.Multicall3Call {
	return bindings.Multicall3Call{Target: c.target, CallData: c.calldata}
}

// runAggregate packs calls for one Multicall3 aggregate method, sends a
// single eth_call and unpacks the response. The aggregate-method variants
// share this skeleton; they differ only in the parameter shape and the
// pack/unpack entry points. Callers must hand it a non-empty calls slice,
// and method names come from Method.String() so the wire name and the
// error messages never drift apart.
func (mc *Multicall) runAggregate[P any, O any](
	ctx context.Context,
	calls []call,
	blockNumber *big.Int,
	method Method,
	pack func([]P) ([]byte, error),
	toParam func(call) P,
	unpack func([]byte) (O, error),
) (O, error) {
	params := make([]P, len(calls))
	for i, c := range calls {
		params[i] = toParam(c)
	}

	packed, err := pack(params)
	if err != nil {
		var zero O
		return zero, fmt.Errorf("multicall: pack %s: %w", method, err)
	}

	addr := mc.config.Address
	output, err := mc.caller.CallContract(ctx, ethereum.CallMsg{
		To:   &addr,
		Data: packed,
	}, blockNumber)
	if err != nil {
		var zero O
		return zero, fmt.Errorf("multicall: call %s: %w", method, err)
	}

	return unpack(output)
}
