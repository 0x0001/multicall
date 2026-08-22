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
//	r := batch.Add(pairAddr, pair.TryPackGetReserves, pair.UnpackGetReserves)
//	batch.Execute(ctx)
//	fmt.Println(r.Value.Reserve0)
func (b *Batch) Add[T any](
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

	b.appendCall(addr, calldata, func(data []byte, err error) {
		if err != nil {
			r.Err = err
			return
		}
		r.Value, r.Err = unpack(data)
		r.Ok = r.Err == nil
	})

	return r
}

// AddWithCallback adds a call to the batch, automatically dispatches results via callback on Execute
// Suitable for batch operations, no need to process results in an external loop
//
// Usage:
//
//	for _, p := range pairs {
//	    info := &PairInfo{Address: p.Address}
//	    batch.AddWithCallback(p.Address,
//	        pair.TryPackGetReserves,
//	        pair.UnpackGetReserves,
//	        func(r GetReservesOutput, err error) {
//	            if err != nil { return }
//	            info.Reserve0 = r.Reserve0
//	            info.Reserve1 = r.Reserve1
//	        },
//	    )
//	}
//	batch.Execute(ctx)
func (b *Batch) AddWithCallback[T any](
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

	b.appendCall(addr, calldata, func(data []byte, err error) {
		if err != nil {
			callback(*new(T), err)
			return
		}
		val, unpackErr := unpack(data)
		callback(val, unpackErr)
	})
}

// AddCall adds a raw call without decoding, only cares about success/failure
func (b *Batch) AddCall(
	addr common.Address,
	pack func() ([]byte, error),
) *Result[[]byte] {
	r := &Result[[]byte]{}

	calldata, err := pack()
	if err != nil {
		r.Err = err
		return r
	}

	b.appendCall(addr, calldata, func(data []byte, err error) {
		if err != nil {
			r.Err = err
			return
		}
		r.Value = data
		r.Ok = true
	})

	return r
}

// The package-level functions below are deprecated forwarding shims kept for
// compatibility. Each is marked //go:fix inline: plain `go fix` rewrites the
// non-generic AddCall automatically, and the generic ones too once the inline
// analyzer supports type-parameter inference. Until then, migrate all three
// with:
//
//	go run github.com/0x0001/multicall/cmd/multicallfix@latest -fix ./...

// Add adds a call to the batch, returns a Result reference.
//
// Deprecated: Use (*Batch).Add instead.
//
//go:fix inline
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
// Deprecated: Use (*Batch).AddWithCallback instead.
//
//go:fix inline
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
