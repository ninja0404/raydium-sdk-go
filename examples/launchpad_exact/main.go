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

// 示例：Launchpad 底层调用，用户自己指定参数。
func main() {
	ctx := context.Background()

	const (
		poolStr          = "YOUR_LAUNCHPAD_POOL_ADDRESS" // 替换为实际 Launchpad 池子地址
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
	user := signer.PublicKey()

	fmt.Printf("Pool: %s\n", pool)
	fmt.Printf("User: %s\n", user)
	fmt.Printf("Amount In: %d lamports (%.9f SOL)\n", amountIn, float64(amountIn)/1e9)
	fmt.Printf("Minimum Amount Out: %d tokens\n", minimumAmountOut)

	// ========== 示例 1: BuyExactIn (底层调用) ==========
	fmt.Println("\n========== BuyExactIn ==========")
	buyAccounts, buyArgs, buyInstrs, err := autofill.LaunchpadBuyExactIn(
		ctx, client, user, pool, amountIn, minimumAmountOut,
	)
	if err != nil {
		log.Fatalf("build buy instruction: %v", err)
	}
	fmt.Printf("BuyExactIn Args: AmountIn=%d, MinimumAmountOut=%d\n", buyArgs.AmountIn, buyArgs.MinimumAmountOut)

	// 发送买入交易
	sig, err := builder.BuildSignSend(ctx, signer, nil, buyInstrs...)
	if err != nil {
		log.Fatalf("send buy: %v", err)
	}
	fmt.Printf("Buy Transaction sent: %s\n", sig)

	_ = buyAccounts

	// ========== 示例 2: SellExactIn (底层调用) ==========
	// 注意：需要先有代币才能卖出
	fmt.Println("\n========== SellExactIn ==========")
	sellAmountIn := uint64(100_000) // 卖出数量
	sellMinimumOut := uint64(1)     // 最小获得 SOL

	sellAccounts, sellArgs, sellInstrs, err := autofill.LaunchpadSellExactIn(
		ctx, client, user, pool, sellAmountIn, sellMinimumOut,
	)
	if err != nil {
		log.Fatalf("build sell instruction: %v", err)
	}
	fmt.Printf("SellExactIn Args: AmountIn=%d, MinimumAmountOut=%d\n", sellArgs.AmountIn, sellArgs.MinimumAmountOut)

	// 发送卖出交易
	sig2, err := builder.BuildSignSend(ctx, signer, nil, sellInstrs...)
	if err != nil {
		log.Fatalf("send sell: %v", err)
	}
	fmt.Printf("Sell Transaction sent: %s\n", sig2)

	_ = sellAccounts

	// ========== 示例 3: BuyExactOut (底层调用) ==========
	fmt.Println("\n========== BuyExactOut ==========")
	buyOutMaxIn := uint64(20_000_000)  // 最大输入 SOL
	buyOutAmountOut := uint64(100_000) // 期望获得的代币数量

	buyOutAccounts, buyOutArgs, buyOutInstrs, err := autofill.LaunchpadBuyExactOut(
		ctx, client, user, pool, buyOutMaxIn, buyOutAmountOut,
	)
	if err != nil {
		log.Fatalf("build buy exact out instruction: %v", err)
	}
	fmt.Printf("BuyExactOut Args: MaximumAmountIn=%d, AmountOut=%d\n", buyOutArgs.MaximumAmountIn, buyOutArgs.AmountOut)

	// 发送交易
	sig3, err := builder.BuildSignSend(ctx, signer, nil, buyOutInstrs...)
	if err != nil {
		log.Fatalf("send buy exact out: %v", err)
	}
	fmt.Printf("BuyExactOut Transaction sent: %s\n", sig3)

	_ = buyOutAccounts
}
