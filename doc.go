// Package multicall batches Ethereum contract calls through the Multicall3
// contract, collapsing many eth_call round trips into a few.
//
// Create a client over any RPC backend, add typed calls to a Batch using
// abigen v2 pack/unpack functions, then Execute:
//
//	mc := multicall.New(client)
//	batch := mc.NewBatch()
//	name := batch.Add(tokenAddr, erc20.TryPackName, erc20.UnpackName)
//	if err := batch.Execute(ctx); err != nil {
//		return err
//	}
//	fmt.Println(name.Value)
//
// Calls are chunked by BatchSize and sent concurrently (Concurrency).
// Individual call failures surface in each call's Result or callback;
// Execute's error only joins chunk-level RPC failures and ctx.Err() when
// cancelled. Concurrent chunks may observe different blocks: every Result
// reports the block its chunk landed on (Result.Block), and pinning a
// block with NewBatchWithOpts forces the whole batch onto one block.
//
// Execute consumes the batch — a second call returns ErrBatchExecuted
// (ErrBatchInProgress while one is in flight). Retry re-sends the calls
// that failed, writing the outcome back into the same Results.
package multicall
