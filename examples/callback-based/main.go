// Package main demonstrates Pattern 2: Callback-Based usage of multicall
// Add calls with a callback function that automatically receives results during Execute().
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"

	"github.com/0x0001/multicall"
	"github.com/0x0001/multicall/bindings"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
)

type TokenInfo struct {
	Address  common.Address
	Name     string
	Symbol   string
	Decimals uint8
	mu       sync.Mutex
}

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

	// Create ERC20 codec
	erc20 := bindings.NewErc20()

	// Token addresses to query
	tokens := []struct {
		Name    string
		Address common.Address
	}{
		{"USDT", common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")},
		{"USDC", common.HexToAddress("0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48")},
		{"WETH", common.HexToAddress("0xC02aaA39b223FE8D0A0e5C4F27eAD9083C756Cc2")},
	}

	// Storage for results
	results := make(map[string]*TokenInfo)

	// Add calls with callbacks
	for _, token := range tokens {
		t := token
		info := &TokenInfo{Address: t.Address}
		results[t.Name] = info

		multicall.AddWithCallback(batch, t.Address,
			erc20.TryPackName,
			erc20.UnpackName,
			func(name string, err error) {
				if err != nil {
					log.Printf("Failed to get name for %s: %v", t.Name, err)
					return
				}
				info.mu.Lock()
				info.Name = name
				info.mu.Unlock()
			},
		)

		multicall.AddWithCallback(batch, t.Address,
			erc20.TryPackSymbol,
			erc20.UnpackSymbol,
			func(symbol string, err error) {
				if err != nil {
					log.Printf("Failed to get symbol for %s: %v", t.Name, err)
					return
				}
				info.mu.Lock()
				info.Symbol = symbol
				info.mu.Unlock()
			},
		)

		multicall.AddWithCallback(batch, t.Address,
			erc20.TryPackDecimals,
			erc20.UnpackDecimals,
			func(decimals uint8, err error) {
				if err != nil {
					log.Printf("Failed to get decimals for %s: %v", t.Name, err)
					return
				}
				info.mu.Lock()
				info.Decimals = decimals
				info.mu.Unlock()
			},
		)
	}

	// Execute all calls - callbacks are invoked automatically
	if err := batch.Execute(context.Background()); err != nil {
		log.Fatal(err)
	}

	// Process results
	for name, info := range results {
		fmt.Printf("%s: %s (%s) - %d decimals\n", name, info.Name, info.Symbol, info.Decimals)
	}
}
