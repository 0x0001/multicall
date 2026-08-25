package rewrite

import "github.com/0x0001/multicall" // want `multicall import is no longer used`

// onlyDeprecated: every multicall reference in this file is a rewritten
// deprecated call, so the fix removes the import line with them.
func onlyDeprecated() {
	multicall.Add(batch, 1, pack, unpackString) // want `multicall\.Add is deprecated; use batch\.Add instead`
	multicall.AddCall(batch, 2, pack)           // want `multicall\.AddCall is deprecated; use batch\.AddCall instead`
}
