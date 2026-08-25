package rewrite

import "github.com/0x0001/multicall"

var batch *multicall.Batch

func pack() ([]byte, error) { return nil, nil }

func unpackString([]byte) (string, error) { return "", nil }

func plain() {
	multicall.Add(batch, 1, pack, unpackString) // want `multicall\.Add is deprecated; use batch\.Add instead`
	multicall.AddCall(batch, 2, pack)           // want `multicall\.AddCall is deprecated; use batch\.AddCall instead`
}

// instantiated: the type argument must survive the rewrite — with a nil
// unpack there is nothing left to infer T from, so dropping it would leave
// the rewritten call uncompilable.
func instantiated() {
	r := multicall.Add[[]byte](batch, 1, pack, nil) // want `multicall\.Add is deprecated; use batch\.Add instead`
	_ = r
	c := multicall.Add[[]byte](batch, 1, pack, unpackBytes) // want `multicall\.Add is deprecated; use batch\.Add instead`
	_ = c
	multicall.AddWithCallback[string](batch, 2, pack, nil, func(s string, err error) {}) // want `multicall\.AddWithCallback is deprecated; use batch\.AddWithCallback instead`
}

func unpackBytes([]byte) ([]byte, error) { return nil, nil }

// receiverShapes: receivers that bind looser than the selector get
// parenthesized in the rewrite.
func receiverShapes(bp **multicall.Batch, fn func() *multicall.Batch) {
	multicall.Add(*bp, 1, pack, unpackString)       // want `multicall\.Add is deprecated; use \(\*bp\)\.Add instead`
	r := multicall.Add(fn(), 2, pack, unpackString) // want `multicall\.Add is deprecated; use fn\(\)\.Add instead`
	_ = r
}
