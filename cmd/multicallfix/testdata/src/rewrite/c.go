package rewrite

import (
	"fmt"
	"github.com/0x0001/multicall" // want `multicall import is no longer used`
)

// blockImport: the rewritten call is the file's only multicall reference,
// so the fix drops the import line from the block and keeps fmt.
func blockImport() {
	multicall.AddCall(batch, 3, pack) // want `multicall\.AddCall is deprecated; use batch\.AddCall instead`
	fmt.Println()
}
