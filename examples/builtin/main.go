// Package main demonstrates using Multicall3 built-in methods
// These methods are available as package-level functions for convenience.
package main

import (
	"context"
	"fmt"
	"log"
	"math/big"
	"os"

	"github.com/0x0001/multicall"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
)

func main() {
	// Connect to Ethereum RPC
	rpcURL := os.Getenv("ETH_RPC_URL")
	if rpcURL == "" {
		rpcURL = "https://eth.llamarpc.com"
	}

	client, err := ethclient.Dial(rpcURL)
	if err != nil {
		log.Fatal(err)
	}

	mc := multicall.New(client)
	batch := mc.NewBatch()

	// Multicall3 contract address (for built-in methods)
	multicallAddr := common.HexToAddress(multicall.DefaultMulticall3Address)

	// Addresses to query
	vitalik := common.HexToAddress("0xd8dA6BF26964aF9D7eEd9e03E53415D37aA96045")
	uniswap := common.HexToAddress("0x1f9840a85d5aF5bf1D1762F925BDADdC4201F984")

	// Use built-in TryPack/Unpack functions directly
	// These are package-level functions for convenience

	blockNumber := multicall.Add(batch, multicallAddr,
		multicall.TryPackGetBlockNumber,
		multicall.UnpackGetBlockNumber,
	)

	chainId := multicall.Add(batch, multicallAddr,
		multicall.TryPackGetChainId,
		multicall.UnpackGetChainId,
	)

	basefee := multicall.Add(batch, multicallAddr,
		multicall.TryPackGetBasefee,
		multicall.UnpackGetBasefee,
	)

	timestamp := multicall.Add(batch, multicallAddr,
		multicall.TryPackGetCurrentBlockTimestamp,
		multicall.UnpackGetCurrentBlockTimestamp,
	)

	// Query ETH balances using built-in functions
	vitalikBalance := multicall.Add(batch, multicallAddr,
		func() ([]byte, error) { return multicall.TryPackGetEthBalance(vitalik) },
		multicall.UnpackGetEthBalance,
	)

	uniswapBalance := multicall.Add(batch, multicallAddr,
		func() ([]byte, error) { return multicall.TryPackGetEthBalance(uniswap) },
		multicall.UnpackGetEthBalance,
	)

	// Get last block hash
	lastBlockHash := multicall.Add(batch, multicallAddr,
		multicall.TryPackGetLastBlockHash,
		multicall.UnpackGetLastBlockHash,
	)

	// Execute all calls
	if err := batch.Execute(context.Background()); err != nil {
		log.Fatal(err)
	}

	// Print results
	fmt.Println("=== Blockchain State ===")
	fmt.Printf("Block Number: %s\n", blockNumber.Value)
	fmt.Printf("Chain ID:     %s\n", chainId.Value)
	fmt.Printf("Base Fee:     %s wei\n", basefee.Value)
	fmt.Printf("Timestamp:    %s\n", timestamp.Value)
	fmt.Printf("Last Hash:    0x%s\n", common.Bytes2Hex(lastBlockHash.Value[:]))

	fmt.Println("\n=== ETH Balances ===")
	fmt.Printf("Vitalik:  %s ETH\n", formatEther(vitalikBalance.Value))
	fmt.Printf("Uniswap:  %s ETH\n", formatEther(uniswapBalance.Value))
}

// formatEther converts wei to ETH string
func formatEther(wei *big.Int) string {
	if wei == nil {
		return "0"
	}
	// Simple division for display (18 decimals)
	eth := new(big.Float).Quo(
		new(big.Float).SetInt(wei),
		big.NewFloat(1e18),
	)
	return eth.Text('f', 6)
}
