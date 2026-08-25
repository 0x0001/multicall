package multicall

import "github.com/ethereum/go-ethereum/common"

// Result generic result container, read after Execute
type Result[T any] struct {
	Value T
	Err   error
	Ok    bool // Whether the call succeeded
}

// Add adds a call to the batch and returns a Result reference, readable
// after Execute. pack is an abigen v2 TryPack* method, unpack its Unpack*.
func (b *Batch) Add[T any](
	addr common.Address,
	pack func() ([]byte, error),
	unpack func([]byte) (T, error),
) *Result[T] {
	r := &Result[T]{}
	b.AddWithCallback(addr, pack, unpack, func(v T, err error) {
		r.Value, r.Err = v, err
		r.Ok = err == nil
	})
	return r
}

// AddWithCallback adds a call whose callback receives the unpacked result
// (or error) when the batch executes.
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
	return b.Add(addr, pack, func(data []byte) ([]byte, error) { return data, nil })
}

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
