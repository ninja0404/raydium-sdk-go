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

// 示例：CPMM 底层调用，用户自己指定 amountIn 和 minimumAmountOut。
func main() {
	ctx := context.Background()

	const (
		poolStr          = "YOUR_POOL_ADDRESS"                           // 替换为实际 CPMM 池子地址
		inputMintStr     = "So11111111111111111111111111111111111111112" // WSOL
		rpcURL           = rpc.MainNetBeta_RPC
		amountIn         = uint64(10_000_000) // 0.01 SOL (lamports)
		minimumAmountOut = uint64(1)          // 最小输出（自己计算滑点保护）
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
	fmt.Printf("Amount In: %d\n", amountIn)
	fmt.Printf("Minimum Amount Out: %d\n", minimumAmountOut)

	// 构建底层 swap 交易（不模拟，直接使用用户指定的参数）
	accounts, args, instrs, err := autofill.CpmmSwapBaseInput(
		ctx, client, user, pool, inputMint, amountIn, minimumAmountOut,
	)
	if err != nil {
		log.Fatalf("build instruction: %v", err)
	}

	fmt.Printf("\nArgs: AmountIn=%d, MinimumAmountOut=%d\n", args.AmountIn, args.MinimumAmountOut)

	// 发送交易
	sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
	if err != nil {
		log.Fatalf("send: %v", err)
	}

	fmt.Printf("\nTransaction sent: %s\n", sig)
	fmt.Printf("View on Solscan: https://solscan.io/tx/%s\n", sig)

	_ = accounts
}
