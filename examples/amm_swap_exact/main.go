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

	const (
		poolStr          = "58oQChx4yWmvKdwLLZzBi4ChoCc2fqCUWBkwMihLYQo2" // 替换为实际 AMM V4 池子地址
		inputMintStr     = "So11111111111111111111111111111111111111112"  // WSOL
		rpcURL           = rpc.MainNetBeta_RPC
		amountIn         = uint64(10_000_000) // 0.01 SOL (lamports)
		minimumAmountOut = uint64(9_000_000)  // 最小输出（自己计算滑点保护）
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

	// 底层调用：用户自己指定参数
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

	// 发送交易
	fmt.Println("\n=== Sending Transaction ===")
	sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
	if err != nil {
		log.Fatalf("send: %v", err)
	}

	fmt.Printf("Transaction sent: %s\n", sig)
	fmt.Printf("View on Solscan: https://solscan.io/tx/%s\n", sig)

	// === 精确输出的示例 ===
	// 如果要指定精确输出数量：
	//
	// const (
	//     outputMintStr = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v" // USDC
	//     amountOut     = uint64(1_000_000)  // 精确输出数量
	//     maxAmountIn   = uint64(1_100_000)  // 最大输入（滑点保护）
	// )
	// outputMint := solana.MustPublicKeyFromBase58(outputMintStr)
	//
	// accounts, args, instrs, err := autofill.AmmSwapBaseOut(
	//     ctx, client, user, pool, outputMint,
	//     maxAmountIn, amountOut,
	// )
}
