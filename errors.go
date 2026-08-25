package multicall

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

// Standard error selectors as hex constants for readability
const (
	// Error(string) selector
	errorSelector = 0x08c379a0
	// Panic(uint256) selector
	panicSelector = 0x4e487b71
)

// Pre-built ABI arguments: abi.NewType parses the type string, so build once.
var (
	stringArgs = mustArgs("string")
	uintArgs   = mustArgs("uint256")
)

func mustArgs(typeName string) abi.Arguments {
	t, err := abi.NewType(typeName, typeName, nil)
	if err != nil {
		panic("multicall: invalid built-in ABI type " + typeName + ": " + err.Error())
	}
	return abi.Arguments{{Type: t}}
}

// panicCodes maps Solidity's reserved Panic(uint256) codes to descriptions.
// https://docs.soliditylang.org/en/latest/control-structures.html#panic-via-assert-and-error-via-require
var panicCodes = map[uint64]string{
	0x00: "generic compiler-inserted panic",
	0x01: "assertion failed",
	0x11: "arithmetic overflow/underflow",
	0x12: "division or modulo by zero",
	0x21: "invalid enum value conversion",
	0x22: "corrupted byte array encoding",
	0x31: "call to uninitialized internal function pointer",
	0x32: "call to zero-initialized variable of internal function type",
	0x41: "memory allocation too large",
	0x51: "array index out of bounds or pop on empty array",
}

var (
	// ErrResultMissing result count does not match call count
	ErrResultMissing = errors.New("multicall: result missing from response")
	// ErrBatchInProgress is returned by Execute and Retry when another
	// Execute or Retry on the same batch has not returned yet.
	ErrBatchInProgress = errors.New("multicall: batch execution already in progress")
	// ErrBatchExecuted is returned by Execute on a batch that already ran
	// and received no new calls since: the calls are consumed. Retry
	// re-sends the failed ones instead.
	ErrBatchExecuted = errors.New("multicall: batch already executed")
)

// CallFailedError error for individual call failure, includes revert reason (if any)
type CallFailedError struct {
	Reason string // Decoded revert reason
	Data   []byte // Raw return data
}

func (e *CallFailedError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("multicall: call failed: %s", e.Reason)
	}
	return "multicall: call failed"
}

// newCallFailedError creates CallFailedError, attempts to decode revert reason
func newCallFailedError(data []byte) *CallFailedError {
	reason := decodeRevertReason(data)
	return &CallFailedError{
		Reason: reason,
		Data:   data,
	}
}

// decodeRevertReason decodes Error(string) / Panic(uint256) revert data;
// anything else renders as a custom error selector plus truncated payload.
func decodeRevertReason(data []byte) string {
	if len(data) < 4 {
		return ""
	}

	selector := binary.BigEndian.Uint32(data[:4])

	switch selector {
	case errorSelector:
		return decodeErrorString(data[4:])
	case panicSelector:
		return decodePanicCode(data[4:])
	default:
		if len(data) == 4 {
			return fmt.Sprintf("custom error: 0x%08x", selector)
		}
		// Show at most 32 bytes of payload to keep the reason readable
		payload := data[4:min(len(data), 36)]
		return fmt.Sprintf("custom error: 0x%08x (data: 0x%x)", selector, payload)
	}
}

// decodeErrorString decodes Error(string) revert data
func decodeErrorString(data []byte) string {
	decoded, err := stringArgs.Unpack(data)
	if err != nil || len(decoded) == 0 {
		return ""
	}
	reason, _ := decoded[0].(string)
	return reason
}

// decodePanicCode decodes Panic(uint256) revert data
func decodePanicCode(data []byte) string {
	decoded, err := uintArgs.Unpack(data)
	if err != nil || len(decoded) == 0 {
		return "panic: unknown"
	}
	code, ok := decoded[0].(*big.Int)
	if !ok {
		return "panic: unknown"
	}
	if code.IsUint64() {
		u := code.Uint64()
		if desc, known := panicCodes[u]; known {
			return fmt.Sprintf("panic(0x%02x): %s", u, desc)
		}
	}
	// Keep unknown codes in the same hex form as the known ones above.
	return fmt.Sprintf("panic(0x%x)", code)
}

// IsCallFailed checks if error is an individual call failure
func IsCallFailed(err error) bool {
	_, ok := errors.AsType[*CallFailedError](err)
	return ok
}

// RevertReason extracts revert reason from error, returns empty string if not CallFailedError
func RevertReason(err error) string {
	if callErr, ok := errors.AsType[*CallFailedError](err); ok {
		return callErr.Reason
	}
	return ""
}
