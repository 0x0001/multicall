package multicall

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

// selector prefixes revert data with the given 4-byte selector.
func selector(sig uint32) []byte {
	data := make([]byte, 4)
	binary.BigEndian.PutUint32(data, sig)
	return data
}

// mustPackABI packs values with the given prebuilt arguments, for
// constructing revert bodies in tests.
func mustPackABI(t *testing.T, args abi.Arguments, values ...any) []byte {
	t.Helper()
	packed, err := args.Pack(values...)
	if err != nil {
		t.Fatalf("packing %v: %v", values, err)
	}
	return packed
}

func TestDecodeRevertReason(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{
			name: "error string",
			data: append(selector(errorSelector), mustPackABI(t, stringArgs, "UNAUTHORIZED")...),
			want: "UNAUTHORIZED",
		},
		{
			name: "panic known code",
			data: append(selector(panicSelector), mustPackABI(t, uintArgs, big.NewInt(0x11))...),
			want: "panic(0x11): arithmetic overflow/underflow",
		},
		{
			name: "panic unknown code",
			data: append(selector(panicSelector), mustPackABI(t, uintArgs, big.NewInt(0x99))...),
			want: "panic(0x99)",
		},
		{
			name: "panic bare selector",
			data: selector(panicSelector),
			want: "panic: unknown",
		},
		{
			name: "custom error bare selector",
			data: selector(0xdeadbeef),
			want: "custom error: 0xdeadbeef",
		},
		{
			name: "custom error with payload",
			data: append(selector(0xdeadbeef), 0x11, 0x22),
			want: "custom error: 0xdeadbeef (data: 0x1122)",
		},
		{
			name: "custom error payload truncated to 32 bytes",
			data: append(selector(0xdeadbeef), make([]byte, 64)...),
			want: fmt.Sprintf("custom error: 0x%08x (data: 0x%s)", 0xdeadbeef, strings.Repeat("00", 32)),
		},
		{name: "short data", data: []byte{0x01, 0x02, 0x03}, want: ""},
		{name: "empty data", data: nil, want: ""},
		{
			name: "error string with corrupt body",
			data: append(selector(errorSelector), 0xff),
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := decodeRevertReason(tt.data); got != tt.want {
				t.Fatalf("decodeRevertReason(%x) = %q, want %q", tt.data, got, tt.want)
			}
		})
	}
}

func TestCallFailedError(t *testing.T) {
	// Without a decodable reason.
	bare := newCallFailedError([]byte{0xde, 0xad})
	if bare.Reason != "" {
		t.Errorf("Reason = %q, want empty", bare.Reason)
	}
	if got, want := bare.Error(), "multicall: call failed"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}

	// With an Error(string) reason.
	withReason := newCallFailedError(append(selector(errorSelector), mustPackABI(t, stringArgs, "NOT_ENOUGH")...))
	if withReason.Reason != "NOT_ENOUGH" {
		t.Errorf("Reason = %q, want NOT_ENOUGH", withReason.Reason)
	}
	if got, want := withReason.Error(), "multicall: call failed: NOT_ENOUGH"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if !IsCallFailed(withReason) {
		t.Error("IsCallFailed(CallFailedError) = false, want true")
	}
	if got := RevertReason(withReason); got != "NOT_ENOUGH" {
		t.Errorf("RevertReason = %q, want NOT_ENOUGH", got)
	}

	// Wrapped: helpers must see through fmt.Errorf("%w").
	wrapped := fmt.Errorf("chunk: %w", withReason)
	if !IsCallFailed(wrapped) {
		t.Error("IsCallFailed(wrapped) = false, want true")
	}
	if got := RevertReason(wrapped); got != "NOT_ENOUGH" {
		t.Errorf("RevertReason(wrapped) = %q, want NOT_ENOUGH", got)
	}

	// Unrelated errors.
	if IsCallFailed(errBoom) {
		t.Error("IsCallFailed(errBoom) = true, want false")
	}
	if got := RevertReason(errBoom); got != "" {
		t.Errorf("RevertReason(errBoom) = %q, want empty", got)
	}
	if IsCallFailed(nil) || RevertReason(nil) != "" {
		t.Error("helpers must tolerate nil")
	}
	if !errors.Is(withReason, withReason) {
		t.Error("CallFailedError must be comparable via errors.Is")
	}
}
