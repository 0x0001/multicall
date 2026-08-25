package multicall

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// call is an internal type-erased call representation
type call struct {
	target       common.Address
	calldata     []byte
	allowFailure bool
	// resolve closure: captures Unpack + callback/Result.
	resolve func(outcome callOutcome)
	// failed records the outcome of the last execution: written by the
	// chunk that ran the call, read by the owning Execute/Retry once
	// every chunk resolved (direct return or wg.Wait), so the accesses
	// are ordered without a lock.
	failed bool
}

// callOutcome is what a chunk reports for one call: its return data, a
// chunk- or call-level error, and the block the chunk landed on (zero
// when the chunk itself failed). A struct keeps the resolve signature
// stable as new fields are added.
type callOutcome struct {
	data  []byte
	err   error
	block BlockInfo
}

// batchState tracks a Batch's position in its lifecycle, guarding Execute
// and Retry against misuse.
type batchState int

const (
	// batchIdle: never executed, nothing in flight.
	batchIdle batchState = iota
	// batchExecuting: an Execute or Retry took the calls and has not
	// returned yet.
	batchExecuting
	// batchExecuted: the last Execute or Retry resolved every call; the
	// failed ones wait in retryable.
	batchExecuted
)

// Batch represents a batch of pending calls
type Batch struct {
	mc    *Multicall
	calls []call
	// retryable holds the calls that failed the last execution, in
	// original order; Retry re-sends exactly these.
	retryable   []call
	blockNumber *big.Int
	state       batchState
	mu          sync.Mutex
}

// Len returns the number of calls in the current batch
func (b *Batch) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.calls)
}

// appendCall locks the batch and appends a packed call with its resolve closure
func (b *Batch) appendCall(addr common.Address, calldata []byte, resolve func(callOutcome)) {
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
// It consumes the batch: calling Execute again before adding new calls
// returns ErrBatchExecuted (ErrBatchInProgress while the first Execute is
// still running). Calls that failed — the whole chunk on an RPC error,
// individual reverts otherwise — stay eligible for Retry.
//
// The returned error joins chunk-level RPC errors — and ctx.Err() when
// cancelled — while individual call failures surface in each call's Result
// or callback instead.
func (b *Batch) Execute(ctx context.Context) error {
	calls, err := b.take(false)
	if err != nil {
		return err
	}
	return b.dispatch(ctx, calls)
}

// Retry re-executes the calls that failed the last execution — chunk-level
// RPC errors and individual call failures alike — writing the outcome back
// into the same Result/callback values; successful calls are not re-sent.
// The failed subset is re-chunked under the current BatchSize, and a block
// number pinned at batch creation keeps applying. With nothing to retry
// (never executed, or everything succeeded) Retry is a no-op returning nil.
//
// Retrying re-invokes the callbacks of the failed calls, so callbacks must
// be re-entrant. The retry policy — attempts, backoff, which errors are
// worth it — stays with the caller:
//
//	err := batch.Execute(ctx)
//	for attempt := 0; shouldRetry(err) && attempt < 3; attempt++ {
//		time.Sleep(backoff(attempt))
//		err = batch.Retry(ctx)
//	}
//
// Like Execute, Retry returns ErrBatchInProgress while another Execute or
// Retry is in flight, and joins chunk-level errors otherwise.
func (b *Batch) Retry(ctx context.Context) error {
	calls, err := b.take(true)
	if err != nil {
		return err
	}
	return b.dispatch(ctx, calls)
}

// dispatch runs one take of calls for Execute or Retry: execute, then — in
// one critical section — fold the failures into retryable and settle the
// state, so a waiting Retry observes both together. The settle is deferred
// so a callback panic propagating out of run still leaves the state
// machine consistent instead of stuck in batchExecuting. Empty takes are
// no-ops that leave the state untouched.
func (b *Batch) dispatch(ctx context.Context, calls []call) error {
	if len(calls) == 0 {
		return nil
	}
	defer b.settleDispatch(calls)
	return b.run(ctx, calls)
}

// settleDispatch folds one execution's failures into retryable and marks
// the batch executed. Calls left unsettled by a panic read as not failed
// and are not retried.
func (b *Batch) settleDispatch(calls []call) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range calls {
		if calls[i].failed {
			b.retryable = append(b.retryable, calls[i])
		}
	}
	b.state = batchExecuted
}

// take atomically checks the batch state and takes the calls to execute:
// the pending calls for Execute, the retryable ones for Retry. An empty
// take leaves the state alone.
func (b *Batch) take(retry bool) ([]call, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == batchExecuting {
		return nil, ErrBatchInProgress
	}
	pending := &b.calls
	if retry {
		pending = &b.retryable
	} else if b.state == batchExecuted && len(b.calls) == 0 {
		return nil, ErrBatchExecuted
	}
	calls := *pending
	*pending = nil
	if len(calls) > 0 {
		b.state = batchExecuting
		if !retry {
			// A fresh execution starts a new retry generation: Retry
			// re-sends the failures of the last execution only, not the
			// ones accumulated before it.
			b.retryable = nil
		}
	}
	return calls, nil
}

// run executes the calls, one chunk directly when they fit, otherwise
// chunked and concurrent; see Execute for the error shape.
func (b *Batch) run(ctx context.Context, calls []call) error {
	// Single batch: execute directly without concurrency overhead. Join
	// keeps the error shape identical to the concurrent path below, where
	// even a single failing chunk comes back wrapped.
	if len(calls) <= b.mc.config.BatchSize {
		return errors.Join(b.executeChunk(ctx, calls, 0))
	}

	size := b.mc.config.BatchSize
	// The chunk count is known up front; preallocate instead of growing
	// through slices.Collect's appends.
	chunks := make([][]call, 0, (len(calls)+size-1)/size)
	for ch := range slices.Chunk(calls, size) {
		chunks = append(chunks, ch)
	}

	var wg sync.WaitGroup
	// Channel semaphore controls concurrency
	sem := make(chan struct{}, b.mc.config.Concurrency)
	// Each goroutine writes its own slot, no lock needed; one spare slot
	// lets the cancellation append land in place.
	errs := make([]error, len(chunks), len(chunks)+1)

	var cancelErr error
loop:
	for i, ch := range chunks {
		// Acquire the semaphore, or stop on cancellation and resolve
		// the never-started chunks with ctx.Err().
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			cancelErr = ctx.Err()
			b.mc.config.Logger.Warnf("multicall: execute cancelled: %v", cancelErr)
			for _, rest := range chunks[i:] {
				resolveError(rest, cancelErr)
			}
			break loop
		}
		wg.Go(func() {
			defer func() { <-sem }() // Release semaphore
			errs[i] = b.executeChunk(ctx, ch, i)
		})
	}

	wg.Wait() // let in-flight chunks resolve before returning

	// errors.Join skips nils and returns nil when every chunk succeeded;
	// a cancellation joins with whatever chunk errors already landed.
	if cancelErr != nil {
		return errors.Join(append(errs, cancelErr)...)
	}
	return errors.Join(errs...)
}

// executeChunk executes a single chunk with the configured Method and
// resolves every call with its data and the chunk's block info. chunk is
// the chunk's index within the batch, used for logging.
func (b *Batch) executeChunk(ctx context.Context, calls []call, chunk int) error {
	start := time.Now()
	output, err := b.mc.fetchChunk(ctx, calls, b.blockNumber)
	if err != nil {
		b.mc.config.Logger.Warnf("multicall: chunk %d failed (%s): %d calls in %v: %v",
			chunk, b.mc.config.Method, len(calls), time.Since(start), err)
		resolveError(calls, err)
		return err
	}

	if len(output.results) != len(calls) {
		b.mc.config.Logger.Warnf("multicall: chunk %d (%s) returned %d results for %d calls",
			chunk, b.mc.config.Method, len(output.results), len(calls))
	}

	// The format is picked instead of a preformatted suffix so a silent
	// logger never pays for the block number's formatting.
	format := "multicall: chunk %d done (%s): %d calls in %v"
	args := []any{chunk, b.mc.config.Method, len(calls), time.Since(start)}
	if output.block.Number != nil {
		format += ", block %v"
		args = append(args, output.block.Number)
	}
	b.mc.config.Logger.Debugf(format, args...)

	for i := range calls {
		if i >= len(output.results) {
			calls[i].settle(callOutcome{err: ErrResultMissing, block: output.block})
			continue
		}
		r := output.results[i]
		if !r.Success {
			calls[i].settle(callOutcome{err: newCallFailedError(r.ReturnData), block: output.block})
		} else {
			calls[i].settle(callOutcome{data: r.ReturnData, block: output.block})
		}
	}
	return nil
}

// settle records the outcome on the call — the failed flag tracks
// err != nil so Retry can pick the call up again, and a retry that
// succeeds clears it here — and delivers the outcome to the resolve
// closure. Every resolution path goes through it, keeping failed in
// lockstep with the outcome by construction.
func (c *call) settle(o callOutcome) {
	c.failed = o.err != nil
	c.resolve(o)
}

// resolveError propagates a chunk-level error to all calls; no block info
// exists for a chunk that failed.
func resolveError(calls []call, err error) {
	for i := range calls {
		calls[i].settle(callOutcome{err: err})
	}
}
