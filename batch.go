package multicall

import (
	"context"
	"math/big"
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

// Execute executes all calls in the batch, automatically chunked and concurrent
// Errors are dispatched to each Result/callback via resolve; return value only reflects chunk-level RPC errors
func (b *Batch) Execute(ctx context.Context) error {
	b.mu.Lock()
	calls := b.calls
	b.mu.Unlock()

	if len(calls) == 0 {
		return nil
	}

	chunks := chunk(calls, b.mc.config.BatchSize)

	// Single batch: execute directly without concurrency overhead
	if len(chunks) == 1 {
		return b.executeChunk(ctx, chunks[0])
	}

	var wg sync.WaitGroup
	// Channel semaphore controls concurrency
	sem := make(chan struct{}, b.mc.config.Concurrency)

	// Collect chunk-level errors
	errs := make([]error, len(chunks))

	for i, ch := range chunks {
		wg.Add(1)
		sem <- struct{}{} // Acquire semaphore
		go func(idx int, calls []call) {
			defer wg.Done()
			defer func() { <-sem }() // Release semaphore
			errs[idx] = b.executeChunk(ctx, calls)
		}(i, ch)
	}

	wg.Wait()

	// Return first chunk-level error (if any)
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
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

// chunk splits calls into chunks of size
func chunk(calls []call, size int) [][]call {
	if size <= 0 {
		size = 30
	}
	var chunks [][]call
	for i := 0; i < len(calls); i += size {
		end := min(i+size, len(calls))
		chunks = append(chunks, calls[i:end])
	}
	return chunks
}
