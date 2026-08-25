// Package multicall is a minimal stand-in for the real library, just enough
// to type-check the rewriter's test inputs: the deprecated package-level
// functions and the Batch type they migrate onto.
package multicall

type Batch struct{}

type Result[T any] struct{ Value T }

func Add[T any](b *Batch, addr int, pack func() ([]byte, error), unpack func([]byte) (T, error)) *Result[T] {
	return &Result[T]{}
}

func AddWithCallback[T any](b *Batch, addr int, pack func() ([]byte, error), unpack func([]byte) (T, error), callback func(T, error)) {
}

func AddCall(b *Batch, addr int, pack func() ([]byte, error)) *Result[[]byte] {
	return &Result[[]byte]{}
}
