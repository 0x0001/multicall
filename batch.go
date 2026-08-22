package multicall

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"sync"

	"github.com/ethereum/go-ethereum/common"
)

// call is an internal type-erased call representation
type call struct {
	target       common.Address
	calldata     []byte
	allowFailure bool
	resolve      func(data []byte, err error) // closure: captures Unpack + callback/Result
}

// Batch represents a batch of pending calls
type Batch struct {
	mc          *Multicall
	calls       []call
	blockNumber *big.Int
	mu          sync.Mutex
}

// Len returns the number of calls in the current batch
func (b *Batch) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.calls)
}

// appendCall locks the batch and appends a packed call with its resolve closure
func (b *Batch) appendCall(addr common.Address, calldata []byte, resolve func(data []byte, err error)) {
	b.mu.Lock()
	b.calls = append(b.calls, call{
		target:       addr,
		calldata:     calldata,
		allowFailure: b.mc.config.AllowFailure,
		resolve:      resolve,
	})
	b.mu.Unlock()
}

// Execute executes all calls in the batch, chunked and concurrent.
// It consumes the batch: a second Execute is a no-op unless more calls
// were added in between.
//
// The returned error joins chunk-level RPC errors — and ctx.Err() when
// cancelled — while individual call failures surface in each call's Result
// or callback instead.
func (b *Batch) Execute(ctx context.Context) error {
	b.mu.Lock()
	calls := b.calls
	b.calls = nil
	b.mu.Unlock()

	if len(calls) == 0 {
		return nil
	}

	// Single batch: execute directly without concurrency overhead
	if len(calls) <= b.mc.config.BatchSize {
		return b.executeChunk(ctx, calls)
	}

	size := b.mc.config.BatchSize
	chunks := slices.Collect(slices.Chunk(calls, size))

	var wg sync.WaitGroup
	// Channel semaphore controls concurrency
	sem := make(chan struct{}, b.mc.config.Concurrency)
	errs := make([]error, len(chunks)) // each goroutine writes its own slot, no lock needed

	for i, ch := range chunks {
		// Acquire the semaphore, or stop on cancellation and resolve
		// the never-started calls with ctx.Err().
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			err := ctx.Err()
			resolveError(calls[i*size:], err)
			wg.Wait()                                // let in-flight chunks resolve before returning
			return errors.Join(append(errs, err)...) // keep already-failed chunk errors
		}
		wg.Go(func() {
			defer func() { <-sem }() // Release semaphore
			errs[i] = b.executeChunk(ctx, ch)
		})
	}

	wg.Wait()

	// errors.Join skips nils and returns nil when every chunk succeeded.
	return errors.Join(errs...)
}

// executeChunk executes a single chunk using the configured aggregate method
func (b *Batch) executeChunk(ctx context.Context, calls []call) error {
	if b.mc.config.Aggregate {
		return b.executeAggregate(ctx, calls)
	}
	return b.executeAggregate3(ctx, calls)
}

// resolveError propagates a chunk-level error to all calls
func resolveError(calls []call, err error) {
	for _, c := range calls {
		c.resolve(nil, err)
	}
}

func (b *Batch) executeAggregate3(ctx context.Context, calls []call) error {
	results, err := b.mc.aggregate3(ctx, calls, b.blockNumber)
	if err != nil {
		resolveError(calls, err)
		return err
	}

	for i, c := range calls {
		if i >= len(results) {
			c.resolve(nil, ErrResultMissing)
			continue
		}
		r := results[i]
		if !r.Success {
			c.resolve(nil, newCallFailedError(r.ReturnData))
		} else {
			c.resolve(r.ReturnData, nil)
		}
	}
	return nil
}

func (b *Batch) executeAggregate(ctx context.Context, calls []call) error {
	output, err := b.mc.aggregate(ctx, calls, b.blockNumber)
	if err != nil {
		resolveError(calls, err)
		return err
	}

	for i, c := range calls {
		if i >= len(output.ReturnData) {
			c.resolve(nil, ErrResultMissing)
			continue
		}
		c.resolve(output.ReturnData[i], nil)
	}
	return nil
}
