package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/gagliardetto/solana-go"
	solanarpc "github.com/gagliardetto/solana-go/rpc"

	"github.com/nicoxiang/raydium-sdk-go/pkg/autofill"
	sdkconfig "github.com/nicoxiang/raydium-sdk-go/pkg/config"
	sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
	"github.com/nicoxiang/raydium-sdk-go/pkg/txbuilder"
	"github.com/nicoxiang/raydium-sdk-go/pkg/wallet"
)

// 示例：Launchpad 卖出，自动计算滑点。
func main() {
	ctx := context.Background()

	const (
		poolStr     = "YOUR_LAUNCHPAD_POOL_ADDRESS" // 替换为实际 Launchpad 池子地址
		slippageBps = uint64(200)                   // 2% 滑点
		rpcURL      = solanarpc.MainNetBeta_RPC
	)

	// 从环境变量读取私钥
	privateKeyB58 := os.Getenv("RAYDIUM_PRIVATE_KEY")
	if privateKeyB58 == "" {
		log.Fatal("RAYDIUM_PRIVATE_KEY environment variable is required")
	}

	pool := solana.MustPublicKeyFromBase58(poolStr)

	cfg := sdkconfig.DefaultRPCConfig()
	cfg.RPCURL = rpcURL
	cfg.Timeout = 20 * time.Second
	client := sdkrpc.NewClient(cfg)
	builder := txbuilder.NewBuilder(client, solanarpc.CommitmentConfirmed)

	signer, err := wallet.NewLocalFromBase58(privateKeyB58)
	if err != nil {
		log.Fatalf("load signer: %v", err)
	}
	user := signer.PublicKey()

	// 先获取一下账户信息，确定用户持有的 base token 数量
	// 这里使用一个小额数量来预览账户
	acctsPreview, _, _, err := autofill.LaunchpadSellExactIn(ctx, client, user, pool, 1, 0)
	if err != nil {
		log.Fatalf("autofill preview: %v", err)
	}

	// 获取用户 base token 余额
	baseIn, err := fetchTokenBalance(ctx, client, acctsPreview.UserBaseToken)
	if err != nil {
		log.Fatalf("fetch base balance: %v", err)
	}
	if baseIn == 0 {
		log.Fatalf("user base balance is zero at %s", acctsPreview.UserBaseToken)
	}

	fmt.Printf("Pool: %s\n", pool)
	fmt.Printf("User: %s\n", user)
	fmt.Printf("Selling: %d tokens\n", baseIn)

	// 使用 LaunchpadSellExactInWithSlippage，自动计算滑点
	accts, args, instrs, simOut, err := autofill.LaunchpadSellExactInWithSlippage(ctx, client, user, pool, baseIn, slippageBps)
	if err != nil {
		log.Fatalf("sell with slippage: %v", err)
	}

	fmt.Printf("\nSimulated quote out: %d lamports (%.9f SOL)\n", simOut, float64(simOut)/1e9)
	fmt.Printf("Minimum quote out (with slippage): %d lamports (%.9f SOL)\n",
		args.MinimumAmountOut, float64(args.MinimumAmountOut)/1e9)

	sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
	if err != nil {
		log.Fatalf("send: %v", err)
	}

	fmt.Printf("\nTransaction sent: %s\n", sig)
	fmt.Printf("View on Solscan: https://solscan.io/tx/%s\n", sig)

	_ = accts
}

// fetchTokenBalance 获取 token 账户余额
func fetchTokenBalance(ctx context.Context, rpc *sdkrpc.Client, ata solana.PublicKey) (uint64, error) {
	res, err := rpc.Raw().GetTokenAccountBalance(ctx, ata, solanarpc.CommitmentConfirmed)
	if err != nil {
		return 0, err
	}
	if res == nil || res.Value == nil {
		return 0, fmt.Errorf("balance empty for %s", ata)
	}
	return strconv.ParseUint(res.Value.Amount, 10, 64)
}
