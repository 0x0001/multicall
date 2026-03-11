package multicall

import (
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	// ErrResultMissing result count does not match call count
	ErrResultMissing = errors.New("multicall: result missing from response")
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

// decodeRevertReason attempts to decode revert reason from return data
// Supports both Error(string) and Panic(uint256) standard formats
func decodeRevertReason(data []byte) string {
	if len(data) < 4 {
		return ""
	}

	// Error(string) selector: 0x08c379a0
	errorSelector := []byte{0x08, 0xc3, 0x79, 0xa0}
	if len(data) >= 4 && equal4(data[:4], errorSelector) {
		// Try ABI decode string
		stringType, _ := abi.NewType("string", "", nil)
		args := abi.Arguments{{Type: stringType}}
		decoded, err := args.Unpack(data[4:])
		if err == nil && len(decoded) > 0 {
			if reason, ok := decoded[0].(string); ok {
				return reason
			}
		}
	}

	// Panic(uint256) selector: 0x4e487b71
	panicSelector := []byte{0x4e, 0x48, 0x7b, 0x71}
	if len(data) >= 36 && equal4(data[:4], panicSelector) {
		uint256Type, _ := abi.NewType("uint256", "", nil)
		args := abi.Arguments{{Type: uint256Type}}
		decoded, err := args.Unpack(data[4:])
		if err == nil && len(decoded) > 0 {
			return fmt.Sprintf("panic: %v", decoded[0])
		}
	}

	// Custom error, return hex summary
	if len(data) > 4 {
		return fmt.Sprintf("custom error: 0x%x", data[:4])
	}

	return ""
}

// IsCallFailed checks if error is an individual call failure
func IsCallFailed(err error) bool {
	var callErr *CallFailedError
	return errors.As(err, &callErr)
}

// RevertReason extracts revert reason from error, returns empty string if not CallFailedError
func RevertReason(err error) string {
	var callErr *CallFailedError
	if errors.As(err, &callErr) {
		return callErr.Reason
	}
	return ""
}

func equal4(a, b []byte) bool {
	return len(a) >= 4 && len(b) >= 4 &&
		a[0] == b[0] && a[1] == b[1] && a[2] == b[2] && a[3] == b[3]
}
