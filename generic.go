package multicall

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// BlockInfo describes the block a chunk of calls landed in, as reported
// by the Multicall contract.
type BlockInfo struct {
	// Number is the block number; nil when unavailable — the chunk's RPC
	// failed, the call never went on chain (pack error), or the
	// configured Method does not report blocks.
	Number *big.Int
	// Hash is the block hash; zero when the Method reports only the number.
	Hash [32]byte
}

// Result generic result container, read after Execute.
type Result[T any] struct {
	Value T
	Err   error
	Ok    bool // whether the call succeeded (exactly Err == nil)
	// Block is the block its chunk landed in; see BlockInfo for when it
	// is zero. A failed call still reports its block.
	Block BlockInfo
}

// Add adds a call to the batch and returns a Result reference, readable
// after Execute. pack is an abigen v2 TryPack* method, unpack its Unpack*.
// If pack itself fails, the returned Result already carries the error —
// no RPC is issued for it and Execute skips it.
func (b *Batch) Add[T any](
	addr common.Address,
	pack func() ([]byte, error),
	unpack func([]byte) (T, error),
) *Result[T] {
	r := &Result[T]{}
	b.AddWithResult(addr, pack, unpack, func(res Result[T]) {
		*r = res
	})
	return r
}

// AddWithResult adds a call whose callback receives the full Result —
// including Block, the block the chunk landed on — when the batch
// executes.
//
// Callbacks run on their chunk's goroutine, so callbacks of different
// calls may fire concurrently: guard any state they share. A callback
// must not panic: on a single-chunk batch the panic propagates out of
// Execute (or Retry) — the batch stays usable, its unsettled calls are
// not retried — while on a concurrent chunk it crashes the process.
//
// If pack itself fails, callback runs synchronously before AddWithResult
// returns with the error already set, and no RPC is issued for the call.
func (b *Batch) AddWithResult[T any](
	addr common.Address,
	pack func() ([]byte, error),
	unpack func([]byte) (T, error),
	callback func(Result[T]),
) {
	calldata, err := pack()
	if err != nil {
		callback(Result[T]{Err: err})
		return
	}

	b.appendCall(addr, calldata, func(o callOutcome) {
		if o.err != nil {
			callback(Result[T]{Err: o.err, Block: o.block})
			return
		}
		val, unpackErr := unpack(o.data)
		callback(Result[T]{Value: val, Err: unpackErr, Ok: unpackErr == nil, Block: o.block})
	})
}

// AddWithCallback adds a call whose callback receives the unpacked result
// (or error) when the batch executes. Callbacks may fire concurrently and
// must not panic; see AddWithResult for the contract. If pack itself
// fails, callback runs synchronously before AddWithCallback returns
// instead of waiting for Execute, and no RPC is issued for the call.
func (b *Batch) AddWithCallback[T any](
	addr common.Address,
	pack func() ([]byte, error),
	unpack func([]byte) (T, error),
	callback func(T, error),
) {
	b.AddWithResult(addr, pack, unpack, func(r Result[T]) {
		callback(r.Value, r.Err)
	})
}

// AddCall adds a raw call without decoding, only cares about success/failure
func (b *Batch) AddCall(
	addr common.Address,
	pack func() ([]byte, error),
) *Result[[]byte] {
	return b.Add(addr, pack, passthroughUnpack)
}

// passthroughUnpack is AddCall's identity unpack: the raw return data is
// the result.
func passthroughUnpack(data []byte) ([]byte, error) { return data, nil }

// Deprecated package-level shims for the pre-method API. Only the
// non-generic AddCall carries //go:fix inline: on a generic shim that
// directive makes `go fix` drop the type argument (multicall.Add[T](...)
// becomes batch.Add(...) with T uninferrable from a nil unpack), emitting
// code that no longer compiles. Migrate the generic call sites with:
//
//	go run github.com/0x0001/multicall/cmd/multicallfix@latest -fix ./...

// Add adds a call to the batch, returns a Result reference.
//
// Deprecated: Use (*Batch).Add instead; migrate with cmd/multicallfix
// (see the shim note above).
func Add[T any](
	b *Batch,
	addr common.Address,
	pack func() ([]byte, error),
	unpack func([]byte) (T, error),
) *Result[T] {
	return b.Add(addr, pack, unpack)
}

// AddWithCallback adds a call to the batch, automatically dispatches results via callback on Execute.
//
// Deprecated: Use (*Batch).AddWithCallback instead; migrate with
// cmd/multicallfix (see the shim note above).
func AddWithCallback[T any](
	b *Batch,
	addr common.Address,
	pack func() ([]byte, error),
	unpack func([]byte) (T, error),
	callback func(T, error),
) {
	b.AddWithCallback(addr, pack, unpack, callback)
}

// AddCall adds a raw call without decoding, only cares about success/failure.
//
// Deprecated: Use (*Batch).AddCall instead.
//
//go:fix inline
func AddCall(
	b *Batch,
	addr common.Address,
	pack func() ([]byte, error),
) *Result[[]byte] {
	return b.AddCall(addr, pack)
}
