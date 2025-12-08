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

// 示例：Launchpad 买入，自动 wrap WSOL、自动账户推导、自动滑点保护。
func main() {
	ctx := context.Background()

	const (
		poolStr     = "YOUR_LAUNCHPAD_POOL_ADDRESS" // 替换为实际 Launchpad 池子地址
		rpcURL      = rpc.MainNetBeta_RPC
		amountIn    = uint64(10_000_000) // 0.01 SOL (lamports)
		slippageBps = uint64(100)        // 1% 滑点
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
	user := signer.PublicKey()

	fmt.Printf("Pool: %s\n", pool)
	fmt.Printf("User: %s\n", user)
	fmt.Printf("Amount In: %d lamports (%.9f SOL)\n", amountIn, float64(amountIn)/1e9)
	fmt.Printf("Slippage: %d bps (%.2f%%)\n", slippageBps, float64(slippageBps)/100)

	// 构建带滑点的买入交易
	accounts, args, instrs, simOut, err := autofill.LaunchpadBuyExactInWithSlippage(
		ctx, client, user, pool, amountIn, slippageBps,
	)
	if err != nil {
		log.Fatalf("build instruction: %v", err)
	}

	fmt.Printf("\nSimulated output: %d tokens\n", simOut)
	fmt.Printf("Minimum output (with slippage): %d tokens\n", args.MinimumAmountOut)

	// 发送交易
	sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
	if err != nil {
		log.Fatalf("send: %v", err)
	}

	fmt.Printf("\nTransaction sent: %s\n", sig)
	fmt.Printf("View on Solscan: https://solscan.io/tx/%s\n", sig)

	_ = accounts
}
