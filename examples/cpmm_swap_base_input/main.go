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

// 示例：CPMM swap，自动 wrap WSOL、自动账户推导、自动滑点保护。
func main() {
	ctx := context.Background()

	const (
		poolStr      = "De469KJo5CPBGEpqkMamKyECBgMcgr2jSRHZdKyRqfvz" // 替换为实际 CPMM 池子地址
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

	// 构建带滑点的 swap 交易
	accounts, args, instrs, simOut, err := autofill.CpmmSwapBaseInputWithSlippage(
		ctx, client, user, pool, inputMint, amountIn, slippageBps,
	)
	if err != nil {
		log.Fatalf("build instruction: %v", err)
	}

	fmt.Printf("\nSimulated output: %d\n", simOut)
	fmt.Printf("Minimum output (with slippage): %d\n", args.MinimumAmountOut)

	// 发送交易
	sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
	if err != nil {
		log.Fatalf("send: %v", err)
	}

	fmt.Printf("\nTransaction sent: %s\n", sig)
	fmt.Printf("View on Solscan: https://solscan.io/tx/%s\n", sig)

	_ = accounts
}
