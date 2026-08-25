// Package main demonstrates Pattern 1: Result-Based usage of multicall
// Add calls and get a Result reference. Read results after Execute() completes.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/0x0001/multicall"
	"github.com/0x0001/multicall/bindings"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
)

func main() {
	// Connect to Ethereum RPC
	rpcURL := os.Getenv("ETH_RPC_URL")
	if rpcURL == "" {
		rpcURL = "https://ethereum-rpc.publicnode.com"
	}

	client, err := ethclient.Dial(rpcURL)
	if err != nil {
		log.Fatal(err)
	}

	mc := multicall.New(client)
	batch := mc.NewBatch()

	// Define token addresses
	usdtAddr := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	usdcAddr := common.HexToAddress("0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48")
	wethAddr := common.HexToAddress("0xC02aaA39b223FE8D0A0e5C4F27eAD9083C756Cc2")

	// Create ERC20 codec (generated with abigen --v2)
	erc20 := bindings.NewErc20()

	// Add calls - returns Result pointers
	usdtName := batch.Add(usdtAddr,
		erc20.TryPackName,
		erc20.UnpackName,
	)

	usdtSymbol := batch.Add(usdtAddr,
		erc20.TryPackSymbol,
		erc20.UnpackSymbol,
	)

	usdcName := batch.Add(usdcAddr,
		erc20.TryPackName,
		erc20.UnpackName,
	)

	usdcSymbol := batch.Add(usdcAddr,
		erc20.TryPackSymbol,
		erc20.UnpackSymbol,
	)

	wethName := batch.Add(wethAddr,
		erc20.TryPackName,
		erc20.UnpackName,
	)

	wethDecimals := batch.Add(wethAddr,
		erc20.TryPackDecimals,
		erc20.UnpackDecimals,
	)

	// Execute all calls in a single multicall transaction
	if err := batch.Execute(context.Background()); err != nil {
		log.Fatal(err)
	}

	// Access results
	fmt.Printf("USDT: %s (%s)\n", usdtName.Value, usdtSymbol.Value)
	fmt.Printf("USDC: %s (%s)\n", usdcName.Value, usdcSymbol.Value)
	fmt.Printf("WETH: %s (decimals: %d)\n", wethName.Value, wethDecimals.Value)

	// Every result knows the block its chunk landed on
	fmt.Printf("Read at block: %s (hash 0x%s)\n",
		usdtName.Block.Number, common.Bytes2Hex(usdtName.Block.Hash[:]))

	// Check for individual call failures
	if !usdtName.Ok {
		log.Printf("USDT name failed: %v", usdtName.Err)
	}
}
