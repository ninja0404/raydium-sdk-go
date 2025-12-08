# Examples

本目录包含 raydium-sdk-go 的使用示例。

## 前置准备

1. **准备私钥**：使用 base58 格式的私钥字符串
2. **配置 RPC**：推荐使用付费 RPC 以获得更好的性能
3. **准备 SOL**：账户需要有足够的 SOL 支付交易费用

## 示例列表

### CPMM (Constant Product Market Maker)

| 示例 | 文件 | 说明 |
|------|------|------|
| Swap (自动滑点) | `cpmm_swap_base_input/main.go` | 用 Token 兑换 Token，自动模拟计算滑点 |
| Swap (底层调用) | `cpmm_swap_exact/main.go` | 直接指定输入输出参数进行兑换 |

### CLMM (Concentrated Liquidity Market Maker)

| 示例 | 文件 | 说明 |
|------|------|------|
| Swap (自动滑点) | `clmm_swap/main.go` | 用 Token 兑换 Token，自动模拟计算滑点 |
| Swap (底层调用) | `clmm_swap_exact/main.go` | 直接指定输入输出参数进行兑换 |

### AMM V4

| 示例 | 文件 | 说明 |
|------|------|------|
| Swap (自动滑点) | `amm_swap/main.go` | 用 Token 兑换 Token，自动模拟计算滑点 |
| Swap (底层调用) | `amm_swap_exact/main.go` | 直接指定输入输出参数进行兑换 |

### Launchpad

| 示例 | 文件 | 说明 |
|------|------|------|
| 买入 (自动滑点) | `launchpad_buy/main.go` | 用 SOL 买入代币，自动模拟计算滑点 |
| 卖出 (自动滑点) | `launchpad_sell/main.go` | 卖出代币，自动计算滑点 |
| 底层调用 | `launchpad_exact/main.go` | 直接指定参数进行买入/卖出 |

## 运行示例

```bash
# 设置环境变量（私钥）
export RAYDIUM_PRIVATE_KEY="your-base58-private-key"

# CPMM Swap 示例（带滑点）
go run examples/cpmm_swap_base_input/main.go

# CPMM Swap 示例（底层调用）
go run examples/cpmm_swap_exact/main.go

# Launchpad 买入示例
go run examples/launchpad_buy/main.go

# Launchpad 卖出示例
go run examples/launchpad_sell/main.go

# Launchpad 底层调用示例
go run examples/launchpad_exact/main.go
```

## 代码示例

### 1. 初始化

```go
import (
    "context"
    
    "github.com/gagliardetto/solana-go"
    solanarpc "github.com/gagliardetto/solana-go/rpc"
    
    "github.com/nicoxiang/raydium-sdk-go/pkg/autofill"
    sdkconfig "github.com/nicoxiang/raydium-sdk-go/pkg/config"
    sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
    "github.com/nicoxiang/raydium-sdk-go/pkg/txbuilder"
    "github.com/nicoxiang/raydium-sdk-go/pkg/wallet"
)

func main() {
    ctx := context.Background()
    
    // 初始化 RPC 客户端
    cfg := sdkconfig.DefaultRPCConfig()
    cfg.RPCURL = solanarpc.MainNetBeta_RPC
    client := sdkrpc.NewClient(cfg)
    
    // 加载钱包
    signer, err := wallet.NewLocalFromBase58("your-base58-private-key")
    if err != nil {
        log.Fatal(err)
    }
    
    // 创建交易构建器
    builder := txbuilder.NewBuilder(client, solanarpc.CommitmentConfirmed)
    
    // ...
}
```

### 2. CPMM Swap（带滑点自动计算）

```go
pool := solana.MustPublicKeyFromBase58("池子地址")
inputMint := solana.MustPublicKeyFromBase58("输入代币地址")
amountIn := uint64(10_000_000)   // 输入数量
slippageBps := uint64(100)       // 1% 滑点

// 构建交易
accts, args, instrs, simOut, err := autofill.CpmmSwapBaseInputWithSlippage(
    ctx, client, signer.PublicKey(),
    pool, inputMint,
    amountIn, slippageBps,
)
if err != nil {
    log.Fatalf("构建交易失败: %v", err)
}

fmt.Printf("预计获得代币: %d\n", simOut)
fmt.Printf("最小获得（含滑点）: %d\n", args.MinimumAmountOut)

// 发送并等待确认
sig, err := builder.BuildSignSendAndConfirm(
    ctx, signer, nil,
    txbuilder.ConfirmationConfirmed,
    instrs...,
)
if err != nil {
    log.Fatalf("交易失败: %v", err)
}

fmt.Printf("交易成功: https://solscan.io/tx/%s\n", sig)
```

### 3. CPMM Swap（底层调用）

```go
pool := solana.MustPublicKeyFromBase58("池子地址")
inputMint := solana.MustPublicKeyFromBase58("输入代币地址")
amountIn := uint64(10_000_000)       // 输入数量
minimumAmountOut := uint64(9_000_000) // 最小输出（自己计算滑点保护）

// 构建交易
accts, args, instrs, err := autofill.CpmmSwapBaseInput(
    ctx, client, signer.PublicKey(),
    pool, inputMint,
    amountIn, minimumAmountOut,
)
if err != nil {
    log.Fatalf("构建交易失败: %v", err)
}

// 发送交易
sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
if err != nil {
    log.Fatalf("交易失败: %v", err)
}

fmt.Printf("交易成功: %s\n", sig)
```

### 4. Launchpad 买入（带滑点）

```go
pool := solana.MustPublicKeyFromBase58("池子地址")
amountIn := uint64(10_000_000)   // 0.01 SOL
slippageBps := uint64(100)       // 1% 滑点

// 构建交易
accts, args, instrs, simOut, err := autofill.LaunchpadBuyExactInWithSlippage(
    ctx, client, signer.PublicKey(),
    pool, amountIn, slippageBps,
)
if err != nil {
    log.Fatalf("构建交易失败: %v", err)
}

fmt.Printf("预计获得代币: %d\n", simOut)
fmt.Printf("最小获得（含滑点）: %d\n", args.MinimumAmountOut)

// 发送并等待确认
sig, err := builder.BuildSignSendAndConfirm(
    ctx, signer, nil,
    txbuilder.ConfirmationConfirmed,
    instrs...,
)
if err != nil {
    log.Fatalf("交易失败: %v", err)
}

fmt.Printf("交易成功: https://solscan.io/tx/%s\n", sig)
```

### 5. Launchpad 卖出（带滑点）

```go
pool := solana.MustPublicKeyFromBase58("池子地址")
amountIn := uint64(1_000_000)    // 卖出数量
slippageBps := uint64(100)       // 1% 滑点

// 构建交易
accts, args, instrs, simOut, err := autofill.LaunchpadSellExactInWithSlippage(
    ctx, client, signer.PublicKey(),
    pool, amountIn, slippageBps,
)
if err != nil {
    log.Fatalf("构建交易失败: %v", err)
}

fmt.Printf("预计获得 SOL: %d lamports (%.9f SOL)\n", simOut, float64(simOut)/1e9)

// 发送并等待确认
sig, err := builder.BuildSignSendAndConfirm(
    ctx, signer, nil,
    txbuilder.ConfirmationConfirmed,
    instrs...,
)
if err != nil {
    log.Fatalf("交易失败: %v", err)
}

fmt.Printf("交易成功: https://solscan.io/tx/%s\n", sig)
```

### 6. Launchpad 底层调用

```go
pool := solana.MustPublicKeyFromBase58("池子地址")
amountIn := uint64(10_000_000)       // 输入数量
minimumAmountOut := uint64(100_000)  // 最小输出（自己设置滑点保护）

// 构建交易
accts, args, instrs, err := autofill.LaunchpadBuyExactIn(
    ctx, client, signer.PublicKey(),
    pool, amountIn, minimumAmountOut,
)
if err != nil {
    log.Fatalf("构建交易失败: %v", err)
}

// 发送交易
sig, err := builder.BuildSignSend(ctx, signer, nil, instrs...)
if err != nil {
    log.Fatalf("交易失败: %v", err)
}

fmt.Printf("交易成功: %s\n", sig)
```

## 错误处理

SDK 提供友好的错误消息：

```go
accts, args, instrs, err := autofill.CpmmSwapBaseInput(...)
if err != nil {
    // 错误消息示例：
    // - "program error [3012]: account 'user_input_token_account' not initialized"
    // - "validation error: amount - must be greater than 0"
    // - "slippage error: slippage must be between 0 and 10000 bps"
    log.Fatalf("错误: %v", err)
}
```

## 交易确认级别

```go
// 三种确认级别
txbuilder.ConfirmationProcessed  // 最快，但可能被回滚
txbuilder.ConfirmationConfirmed  // 推荐，已被超级多数确认
txbuilder.ConfirmationFinalized  // 最安全，不可逆
```

## 注意事项

1. **滑点设置**：生产环境建议 50-200 bps (0.5%-2%)
2. **交易确认**：重要交易建议使用 `ConfirmationConfirmed` 或 `ConfirmationFinalized`
3. **错误重试**：网络错误可以重试，程序错误（如余额不足）无需重试
4. **RPC 选择**：高频交易建议使用付费 RPC 服务

## API 参考

### CPMM

| 方法 | 说明 |
|------|------|
| `CpmmSwapBaseInput` | 底层调用：指定输入数量和最小输出 |
| `CpmmSwapBaseInputWithSlippage` | 高级方法：自动计算滑点 |
| `CpmmSwapBaseOutput` | 底层调用：指定最大输入和输出数量 |
| `CpmmSwapBaseOutputWithSlippage` | 高级方法：自动计算滑点 |

### CLMM

| 方法 | 说明 |
|------|------|
| `ClmmSwap` | 底层调用：指定金额、阈值、方向 |
| `ClmmSwapWithSlippage` | 高级方法：自动计算滑点 |

### AMM V4

| 方法 | 说明 |
|------|------|
| `AmmSwapBaseIn` | 底层调用：指定输入数量和最小输出 |
| `AmmSwapBaseInWithSlippage` | 高级方法：自动计算滑点 |
| `AmmSwapBaseOut` | 底层调用：指定最大输入和输出数量 |
| `AmmSwapBaseOutWithSlippage` | 高级方法：自动计算滑点 |

### Launchpad

| 方法 | 说明 |
|------|------|
| `LaunchpadBuyExactIn` | 底层调用：指定输入数量和最小输出 |
| `LaunchpadBuyExactInWithSlippage` | 高级方法：自动计算滑点 |
| `LaunchpadBuyExactOut` | 底层调用：指定最大输入和输出数量 |
| `LaunchpadBuyExactOutWithSlippage` | 高级方法：自动计算滑点 |
| `LaunchpadSellExactIn` | 底层调用：指定输入数量和最小输出 |
| `LaunchpadSellExactInWithSlippage` | 高级方法：自动计算滑点 |
| `LaunchpadSellExactOut` | 底层调用：指定最大输入和输出数量 |
| `LaunchpadSellExactOutWithSlippage` | 高级方法：自动计算滑点 |

