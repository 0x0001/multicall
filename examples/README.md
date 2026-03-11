# Examples

This directory contains example programs demonstrating how to use the multicall library.

## Running Examples

Each example can be run from its directory. You can optionally set the `ETH_RPC_URL` environment variable to use a custom RPC endpoint.

```bash
cd builtin
go run main.go

# Or with custom RPC
ETH_RPC_URL=https://your-rpc-url.com go run main.go
```

## Examples

### builtin

Demonstrates using **Multicall3 built-in methods** directly with package-level pack/unpack functions.

- Query blockchain state (block number, chain ID, base fee)
- Query ETH balances for multiple addresses
- Uses convenience functions like `TryPackGetBlockNumber`, `UnpackGetBlockNumber`

```bash
cd builtin
go run main.go
```

### result-based

Demonstrates the **Result-Based** pattern: Add calls and get a `Result` reference, then read results after `Execute()` completes.

```bash
cd result-based
go run main.go
```

### callback-based

Demonstrates the **Callback-Based** pattern: Add calls with callback functions that automatically receive results during `Execute()`.

```bash
cd callback-based
go run main.go
```

## Expected Output

### builtin

```
=== Blockchain State ===
Block Number: 12345678
Chain ID:     1
Base Fee:     30000000000 wei
Timestamp:    1234567890
Last Hash:    0xabcd...

=== ETH Balances ===
Vitalik:  123.456789 ETH
Uniswap:  987.654321 ETH
```

### result-based / callback-based

```
USDT: Tether USD (USDT)
USDC: USD Coin (USDC)
WETH: Wrapped Ether (WETH) - 18 decimals
```
