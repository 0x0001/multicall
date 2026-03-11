package multicall

import "github.com/ethereum/go-ethereum/common"

// Result generic result container, read after Execute
type Result[T any] struct {
	Value T
	Err   error
	Ok    bool // Whether the call succeeded
}

// Add adds a call to the batch, returns a Result reference
// pack: abigen v2 TryPack* method (or wrapper closure)
// unpack: abigen v2 Unpack* method
//
// Usage:
//
//	r := multicall.Add(batch, pairAddr, pair.TryPackGetReserves, pair.UnpackGetReserves)
//	batch.Execute(ctx)
//	fmt.Println(r.Value.Reserve0)
func Add[T any](
	b *Batch,
	addr common.Address,
	pack func() ([]byte, error),
	unpack func([]byte) (T, error),
) *Result[T] {
	r := &Result[T]{}

	calldata, err := pack()
	if err != nil {
		r.Err = err
		return r
	}

	b.mu.Lock()
	b.calls = append(b.calls, call{
		target:       addr,
		calldata:     calldata,
		allowFailure: b.mc.config.AllowFailure,
		resolve: func(data []byte, err error) {
			if err != nil {
				r.Err = err
				return
			}
			r.Value, r.Err = unpack(data)
			r.Ok = r.Err == nil
		},
	})
	b.mu.Unlock()

	return r
}

// AddWithCallback adds a call to the batch, automatically dispatches results via callback on Execute
// Suitable for batch operations, no need to process results in an external loop
//
// Usage:
//
//	for _, p := range pairs {
//	    p := p
//	    multicall.AddWithCallback(batch, p.Address,
//	        pair.TryPackGetReserves,
//	        pair.UnpackGetReserves,
//	        func(r GetReservesOutput, err error) {
//	            if err != nil { return }
//	            p.Reserve0 = r.Reserve0
//	            p.Reserve1 = r.Reserve1
//	        },
//	    )
//	}
//	batch.Execute(ctx)
func AddWithCallback[T any](
	b *Batch,
	addr common.Address,
	pack func() ([]byte, error),
	unpack func([]byte) (T, error),
	callback func(T, error),
) {
	calldata, err := pack()
	if err != nil {
		callback(*new(T), err)
		return
	}

	b.mu.Lock()
	b.calls = append(b.calls, call{
		target:       addr,
		calldata:     calldata,
		allowFailure: b.mc.config.AllowFailure,
		resolve: func(data []byte, err error) {
			if err != nil {
				callback(*new(T), err)
				return
			}
			val, unpackErr := unpack(data)
			callback(val, unpackErr)
		},
	})
	b.mu.Unlock()
}

// AddCall adds a raw call without decoding, only cares about success/failure
func AddCall(
	b *Batch,
	addr common.Address,
	pack func() ([]byte, error),
) *Result[[]byte] {
	r := &Result[[]byte]{}

	calldata, err := pack()
	if err != nil {
		r.Err = err
		return r
	}

	b.mu.Lock()
	b.calls = append(b.calls, call{
		target:       addr,
		calldata:     calldata,
		allowFailure: b.mc.config.AllowFailure,
		resolve: func(data []byte, err error) {
			if err != nil {
				r.Err = err
				return
			}
			r.Value = data
			r.Ok = true
		},
	})
	b.mu.Unlock()

	return r
}
