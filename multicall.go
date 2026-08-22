package multicall

import (
	"context"
	"fmt"
	"log"
	"math/big"

	"github.com/0x0001/multicall/bindings"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
)

// DefaultMulticall3Address is the standard deployment address for Multicall3 contract (universal across all EVM chains)
const DefaultMulticall3Address = "0xcA11bde05977b3631167028862bE2a173976CA11"

// Default configuration values used by New.
const (
	DefaultBatchSize   = 30 // max calls per batch
	DefaultConcurrency = 3  // concurrent batch count
)

var codec = bindings.NewMulticall3()

// Multicall3 built-in pack/unpack functions for convenient access.
// These can be used directly with multicall.Add without creating a codec instance.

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

// Config client configuration
type Config struct {
	Address      common.Address // Multicall3 contract address
	BatchSize    int            // Max calls per batch
	Concurrency  int            // Concurrent batch count
	AllowFailure bool           // Whether to allow individual call failures by default
	Aggregate    bool           // Use aggregate instead of aggregate3 (reverts on any failure)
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

// WithAllowFailure sets whether to allow individual call failures by default
func WithAllowFailure(allow bool) Option {
	return func(c *Config) { c.AllowFailure = allow }
}

// WithAggregate uses the aggregate method instead of aggregate3.
// Aggregate reverts the entire batch if any single call fails.
func WithAggregate() Option {
	return func(c *Config) { c.Aggregate = true }
}

// New creates a Multicall client.
// Non-positive BatchSize or Concurrency values (including zero) fall back to
// the defaults instead of deadlocking or panicking at Execute time.
func New(caller Caller, opts ...Option) *Multicall {
	config := Config{
		Address:      common.HexToAddress(DefaultMulticall3Address),
		AllowFailure: true,
	}
	for _, opt := range opts {
		opt(&config)
	}

	if config.BatchSize <= 0 {
		config.BatchSize = DefaultBatchSize
	}
	if config.Concurrency <= 0 {
		config.Concurrency = DefaultConcurrency
	}
	if config.Aggregate && config.AllowFailure {
		log.Println("multicall: warning: AllowFailure has no effect when Aggregate is enabled")
	}

	return &Multicall{
		caller: caller,
		config: config,
	}
}

// NewBatch creates a new batch
func (mc *Multicall) NewBatch() *Batch {
	return &Batch{
		mc:    mc,
		calls: make([]call, 0, 16),
	}
}

// NewBatchWithOpts creates a new batch, allowing block number specification
func (mc *Multicall) NewBatchWithOpts(blockNumber *big.Int) *Batch {
	return &Batch{
		mc:          mc,
		calls:       make([]call, 0, 16),
		blockNumber: blockNumber,
	}
}

// aggregate3 makes a single aggregate3 call to the Multicall3 contract
func (mc *Multicall) aggregate3(ctx context.Context, calls []call, blockNumber *big.Int) ([]bindings.Multicall3Result, error) {
	if len(calls) == 0 {
		return nil, nil
	}

	params := make([]bindings.Multicall3Call3, len(calls))
	for i, c := range calls {
		params[i] = bindings.Multicall3Call3{
			Target:       c.target,
			AllowFailure: c.allowFailure,
			CallData:     c.calldata,
		}
	}

	packed, err := codec.TryPackAggregate3(params)
	if err != nil {
		return nil, fmt.Errorf("multicall: pack aggregate3: %w", err)
	}

	addr := mc.config.Address
	output, err := mc.caller.CallContract(ctx, ethereum.CallMsg{
		To:   &addr,
		Data: packed,
	}, blockNumber)
	if err != nil {
		return nil, fmt.Errorf("multicall: call aggregate3: %w", err)
	}

	return codec.UnpackAggregate3(output)
}

// aggregate makes a single aggregate call to the Multicall3 contract.
// Unlike aggregate3, aggregate reverts if any call fails and returns blockNumber.
func (mc *Multicall) aggregate(ctx context.Context, calls []call, blockNumber *big.Int) (bindings.AggregateOutput, error) {
	if len(calls) == 0 {
		return bindings.AggregateOutput{}, nil
	}

	params := make([]bindings.Multicall3Call, len(calls))
	for i, c := range calls {
		params[i] = bindings.Multicall3Call{
			Target:   c.target,
			CallData: c.calldata,
		}
	}

	packed, err := codec.TryPackAggregate(params)
	if err != nil {
		return bindings.AggregateOutput{}, fmt.Errorf("multicall: pack aggregate: %w", err)
	}

	addr := mc.config.Address
	output, err := mc.caller.CallContract(ctx, ethereum.CallMsg{
		To:   &addr,
		Data: packed,
	}, blockNumber)
	if err != nil {
		return bindings.AggregateOutput{}, fmt.Errorf("multicall: call aggregate: %w", err)
	}

	return codec.UnpackAggregate(output)
}
