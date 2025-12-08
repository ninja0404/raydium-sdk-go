// Example: Raydium AMM V4 swap with direct parameter specification (low-level)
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
	sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
	"github.com/nicoxiang/raydium-sdk-go/pkg/txbuilder"
	"github.com/nicoxiang/raydium-sdk-go/pkg/wallet"
)

// 示例：AMM V4 swap 底层调用，用户自己指定滑点参数。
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

	// === Direct Parameters ===
	// User specifies exact amounts without automatic slippage calculation
	amountIn := uint64(10_000_000)        // Exact input amount
	minimumAmountOut := uint64(9_000_000) // Your calculated minimum output (slippage protection)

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

	// === Exact Input Swap (Low-Level) ===
	fmt.Println("\n=== Exact Input Swap (Low-Level) ===")
	fmt.Printf("Amount In: %d\n", amountIn)
	fmt.Printf("Minimum Amount Out: %d\n", minimumAmountOut)

	accounts, args, instrs, err := autofill.AmmSwapBaseIn(
		ctx, client, user, pool, inputMint,
		amountIn, minimumAmountOut,
	)
	if err != nil {
		log.Fatalf("build instruction: %v", err)
	}

	fmt.Printf("\nAMM Pool: %s\n", accounts.Amm)
	fmt.Printf("Serum Market: %s\n", accounts.SerumMarket)
	fmt.Printf("Pool Coin Vault: %s\n", accounts.PoolCoinTokenAccount)
	fmt.Printf("Pool PC Vault: %s\n", accounts.PoolPcTokenAccount)
	fmt.Printf("Amount In: %d\n", args.AmountIn)
	fmt.Printf("Minimum Amount Out: %d\n", args.MinimumAmountOut)

	// === Send Transaction ===
	fmt.Println("\n=== Sending Transaction ===")
	sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
	if err != nil {
		log.Fatalf("send: %v", err)
	}

	fmt.Printf("Transaction sent: %s\n", sig)
	fmt.Printf("View on Solscan: https://solscan.io/tx/%s\n", sig)

	// === Example: Exact Output Swap ===
	// To swap for an exact output amount instead:
	//
	// outputMint := inputMint // The token you want to receive
	// amountOut := uint64(1000000)        // Exact output amount you want
	// maxAmountIn := uint64(1100000)      // Maximum you're willing to pay
	//
	// accts, args, instrs, err := autofill.AmmSwapBaseOut(
	//     ctx, client, user, pool, outputMint,
	//     maxAmountIn, amountOut,
	// )
}
