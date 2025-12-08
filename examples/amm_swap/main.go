// Example: Raydium AMM V4 swap with automatic slippage calculation
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"

	"github.com/nicoxiang/raydium-sdk-go/pkg/autofill"
	sdkconfig "github.com/nicoxiang/raydium-sdk-go/pkg/config"
	"github.com/nicoxiang/raydium-sdk-go/pkg/quote"
	sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
	"github.com/nicoxiang/raydium-sdk-go/pkg/txbuilder"
	"github.com/nicoxiang/raydium-sdk-go/pkg/wallet"
)

// 示例：AMM V4 swap，自动 wrap WSOL、自动账户推导、自动滑点保护。
func main() {
	ctx := context.Background()

	// === Configuration ===
	poolStr := os.Getenv("AMM_POOL")
	if poolStr == "" {
		log.Fatal("AMM_POOL environment variable is required")
	}

	inputMintStr := os.Getenv("INPUT_MINT")
	if inputMintStr == "" {
		inputMintStr = "So11111111111111111111111111111111111111112" // WSOL default
	}

	rpcURL := os.Getenv("SOLANA_RPC_URL")
	if rpcURL == "" {
		rpcURL = rpc.MainNetBeta_RPC
	}

	privateKeyB58 := os.Getenv("SOLANA_PRIVATE_KEY")
	if privateKeyB58 == "" {
		log.Fatal("SOLANA_PRIVATE_KEY environment variable is required")
	}

	const (
		amountIn    = uint64(10_000_000) // 0.01 SOL (lamports)
		slippageBps = uint64(200)        // 2% slippage
	)

	// === Setup ===
	cfg := sdkconfig.DefaultRPCConfig()
	cfg.RPCURL = rpcURL
	cfg.Timeout = 20 * time.Second
	client := sdkrpc.NewClient(cfg)
	builder := txbuilder.NewBuilder(client, rpc.CommitmentConfirmed)

	signer, err := wallet.NewLocalFromBase58(privateKeyB58)
	if err != nil {
		log.Fatalf("load signer: %v", err)
	}

	pool := solana.MustPublicKeyFromBase58(poolStr)
	inputMint := solana.MustPublicKeyFromBase58(inputMintStr)
	user := signer.PublicKey()

	fmt.Printf("Pool: %s\n", pool)
	fmt.Printf("User: %s\n", user)
	fmt.Printf("Input Mint: %s\n", inputMint)
	fmt.Printf("Amount In: %d lamports (%.9f SOL)\n", amountIn, float64(amountIn)/1e9)
	fmt.Printf("Slippage: %d bps (%.2f%%)\n", slippageBps, float64(slippageBps)/100)

	// === Get Quote (Optional) ===
	fmt.Println("\n=== Getting Quote ===")
	quoteResult, err := quote.AmmSwapQuote(ctx, client, signer, pool, inputMint, amountIn, slippageBps)
	if err != nil {
		log.Fatalf("get quote: %v", err)
	}
	fmt.Printf("Expected Output: %d\n", quoteResult.ExpectedOut)
	fmt.Printf("Minimum Output: %d\n", quoteResult.MinOut)
	fmt.Printf("Price Impact: %d bps (%.2f%%)\n", quoteResult.PriceImpactBps, float64(quoteResult.PriceImpactBps)/100)

	// === Build Swap Transaction ===
	fmt.Println("\n=== Building Swap Transaction ===")
	accounts, args, instrs, simOut, err := autofill.AmmSwapBaseInWithSlippage(
		ctx, client, user, pool, inputMint, amountIn, slippageBps,
	)
	if err != nil {
		log.Fatalf("build instruction: %v", err)
	}

	fmt.Printf("Simulated output: %d\n", simOut)
	fmt.Printf("Minimum output (with slippage): %d\n", args.MinimumAmountOut)
	fmt.Printf("Serum Market: %s\n", accounts.SerumMarket)

	// === Send Transaction ===
	fmt.Println("\n=== Sending Transaction ===")
	sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
	if err != nil {
		log.Fatalf("send: %v", err)
	}

	fmt.Printf("Transaction sent: %s\n", sig)
	fmt.Printf("View on Solscan: https://solscan.io/tx/%s\n", sig)

	_ = accounts
}
