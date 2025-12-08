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

	const (
		poolStr      = "BZUc4VGofZAQG18iwECGwZbqGn9E55T3mScXcM1kDB6g" // 替换为实际 AMM V4 池子地址
		inputMintStr = "So11111111111111111111111111111111111111112"  // WSOL
		rpcURL       = rpc.MainNetBeta_RPC
		amountIn     = uint64(10_000_000) // 0.01 SOL (lamports)
		slippageBps  = uint64(200)        // 2% 滑点
	)

	// 从环境变量读取私钥
	privateKeyB58 := os.Getenv("RAYDIUM_PRIVATE_KEY")
	if privateKeyB58 == "" {
		log.Fatal("RAYDIUM_PRIVATE_KEY environment variable is required")
	}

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

	// 获取报价（可选）
	fmt.Println("\n=== Getting Quote ===")
	quoteResult, err := quote.AmmSwapQuote(ctx, client, signer, pool, inputMint, amountIn, slippageBps)
	if err != nil {
		log.Fatalf("get quote: %v", err)
	}
	fmt.Printf("Expected Output: %d\n", quoteResult.ExpectedOut)
	fmt.Printf("Minimum Output: %d\n", quoteResult.MinOut)
	fmt.Printf("Price Impact: %d bps (%.2f%%)\n", quoteResult.PriceImpactBps, float64(quoteResult.PriceImpactBps)/100)

	// 构建带滑点的 swap 交易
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

	// 发送交易
	fmt.Println("\n=== Sending Transaction ===")
	sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
	if err != nil {
		log.Fatalf("send: %v", err)
	}

	fmt.Printf("Transaction sent: %s\n", sig)
	fmt.Printf("View on Solscan: https://solscan.io/tx/%s\n", sig)

	_ = accounts
}
