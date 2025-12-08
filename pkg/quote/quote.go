// Package quote provides price calculation utilities for Raydium DEX.
package quote

import (
	"context"
	"fmt"
	"math/big"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/programs/token"

	"github.com/nicoxiang/raydium-sdk-go/pkg/autofill"
	"github.com/nicoxiang/raydium-sdk-go/pkg/program/clmm"
	"github.com/nicoxiang/raydium-sdk-go/pkg/program/cpmm"
	"github.com/nicoxiang/raydium-sdk-go/pkg/program/launchpad"
	sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
	"github.com/nicoxiang/raydium-sdk-go/pkg/types"
	"github.com/nicoxiang/raydium-sdk-go/pkg/wallet"
)

// QuoteResult contains the result of a price quote.
type QuoteResult struct {
	// ExpectedOut is the estimated output amount.
	ExpectedOut uint64

	// MinOut is the minimum output with slippage applied.
	MinOut uint64

	// PriceImpactBps is the estimated price impact in basis points.
	PriceImpactBps uint64

	// SpotPrice is the current pool price (scaled by 1e9).
	SpotPrice uint64

	// ExecutionPrice is the effective price after this trade (scaled by 1e9).
	ExecutionPrice uint64
}

// CpmmSwapQuote estimates the output for a CPMM swap.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - signer: wallet signer (required for simulation)
//   - pool: CPMM pool address
//   - inputMint: input token mint
//   - amountIn: input amount
//   - slippageBps: optional slippage for MinOut calculation (default 0)
//
// Returns QuoteResult with expected output and price metrics.
func CpmmSwapQuote(ctx context.Context, rpc *sdkrpc.Client, signer wallet.Signer, pool, inputMint solana.PublicKey, amountIn uint64, slippageBps ...uint64) (*QuoteResult, error) {
	if rpc == nil {
		return nil, types.ErrNilRPC
	}
	if signer == nil {
		return nil, types.ErrNilSigner
	}
	if amountIn == 0 {
		return nil, types.NewValidationError("amountIn", "must be greater than 0")
	}

	slip := uint64(0)
	if len(slippageBps) > 0 {
		slip = slippageBps[0]
	}

	// Use CpmmSwapBaseInputWithSlippage to get simulated output
	_, args, _, simOut, err := autofill.CpmmSwapBaseInputWithSlippage(ctx, rpc, signer.PublicKey(), pool, inputMint, amountIn, slip)
	if err != nil {
		return nil, fmt.Errorf("simulate swap: %w", err)
	}

	minOut := args.MinimumAmountOut

	// Get pool state for price calculation
	reserves, err := fetchCpmmReserves(ctx, rpc, pool)
	if err != nil {
		return nil, fmt.Errorf("fetch pool reserves: %w", err)
	}

	spotPrice, execPrice, impact := calculatePriceMetrics(reserves, amountIn, simOut, true)

	return &QuoteResult{
		ExpectedOut:    simOut,
		MinOut:         minOut,
		PriceImpactBps: impact,
		SpotPrice:      spotPrice,
		ExecutionPrice: execPrice,
	}, nil
}

// ClmmSwapQuote estimates the output for a CLMM swap.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - signer: wallet signer (required for simulation)
//   - pool: CLMM pool address
//   - inputMint: input token mint
//   - amountIn: input amount
//   - slippageBps: optional slippage for MinOut calculation (default 0)
//
// Returns QuoteResult with expected output and price metrics.
func ClmmSwapQuote(ctx context.Context, rpc *sdkrpc.Client, signer wallet.Signer, pool, inputMint solana.PublicKey, amountIn uint64, slippageBps ...uint64) (*QuoteResult, error) {
	if rpc == nil {
		return nil, types.ErrNilRPC
	}
	if signer == nil {
		return nil, types.ErrNilSigner
	}
	if amountIn == 0 {
		return nil, types.NewValidationError("amountIn", "must be greater than 0")
	}

	slip := uint64(0)
	if len(slippageBps) > 0 {
		slip = slippageBps[0]
	}

	// Use ClmmSwapWithSlippage to get simulated output
	_, args, _, simOut, err := autofill.ClmmSwapWithSlippage(ctx, rpc, signer.PublicKey(), pool, inputMint, amountIn, slip)
	if err != nil {
		return nil, fmt.Errorf("simulate swap: %w", err)
	}

	minOut := args.OtherAmountThreshold

	// Get pool state for price calculation
	reserves, err := fetchClmmReserves(ctx, rpc, pool, inputMint)
	if err != nil {
		return nil, fmt.Errorf("fetch pool reserves: %w", err)
	}

	spotPrice, execPrice, impact := calculatePriceMetrics(reserves, amountIn, simOut, true)

	return &QuoteResult{
		ExpectedOut:    simOut,
		MinOut:         minOut,
		PriceImpactBps: impact,
		SpotPrice:      spotPrice,
		ExecutionPrice: execPrice,
	}, nil
}

// GetClmmPoolPrice returns the current spot price of a CLMM pool.
// Returns price as token1 per token0, scaled by 1e9.
func GetClmmPoolPrice(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (uint64, error) {
	if rpc == nil {
		return 0, types.ErrNilRPC
	}

	info, err := rpc.Raw().GetAccountInfo(ctx, pool)
	if err != nil {
		return 0, err
	}
	if info == nil || info.Value == nil || info.Value.Data == nil {
		return 0, fmt.Errorf("pool account not found")
	}

	var state clmm.PoolState
	if err := state.Unmarshal(info.Value.Data.GetBinary()); err != nil {
		return 0, fmt.Errorf("decode pool: %w", err)
	}

	// Convert sqrt_price_x64 to price
	// price = (sqrt_price_x64 / 2^64)^2 * 10^(decimals1 - decimals0)
	sqrtPriceX64 := state.SqrtPriceX64
	decimals0 := int(state.MintDecimals0)
	decimals1 := int(state.MintDecimals1)

	// price = sqrtPriceX64^2 / 2^128 * 10^(decimals1 - decimals0) * 1e9
	price := new(big.Int).SetUint64(sqrtPriceX64.Lo)
	if sqrtPriceX64.Hi > 0 {
		hi := new(big.Int).SetUint64(sqrtPriceX64.Hi)
		hi.Lsh(hi, 64)
		price.Add(price, hi)
	}
	price.Mul(price, price) // square

	// Divide by 2^128
	divisor := new(big.Int).Lsh(big.NewInt(1), 128)
	price.Div(price, divisor)

	// Apply decimal adjustment and scale to 1e9
	decimalDiff := decimals1 - decimals0
	if decimalDiff > 0 {
		price.Mul(price, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimalDiff)), nil))
	} else if decimalDiff < 0 {
		price.Div(price, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-decimalDiff)), nil))
	}

	price.Mul(price, big.NewInt(1e9))

	return price.Uint64(), nil
}

// AmmSwapQuote estimates the output for a Raydium AMM V4 swap.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - signer: wallet signer (required for simulation)
//   - pool: AMM pool address (AmmInfo account)
//   - inputMint: input token mint
//   - amountIn: input amount
//   - slippageBps: optional slippage for MinOut calculation (default 0)
//
// Returns QuoteResult with expected output and price metrics.
func AmmSwapQuote(ctx context.Context, rpc *sdkrpc.Client, signer wallet.Signer, pool, inputMint solana.PublicKey, amountIn uint64, slippageBps ...uint64) (*QuoteResult, error) {
	if rpc == nil {
		return nil, types.ErrNilRPC
	}
	if signer == nil {
		return nil, types.ErrNilSigner
	}
	if amountIn == 0 {
		return nil, types.NewValidationError("amountIn", "must be greater than 0")
	}

	slip := uint64(0)
	if len(slippageBps) > 0 {
		slip = slippageBps[0]
	}

	// Use AmmSwapBaseInWithSlippage to get simulated output
	_, args, _, simOut, err := autofill.AmmSwapBaseInWithSlippage(ctx, rpc, signer.PublicKey(), pool, inputMint, amountIn, slip)
	if err != nil {
		return nil, fmt.Errorf("simulate swap: %w", err)
	}

	minOut := args.MinimumAmountOut

	// Get pool state for price calculation
	reserves, err := fetchAmmReserves(ctx, rpc, pool, inputMint)
	if err != nil {
		return nil, fmt.Errorf("fetch pool reserves: %w", err)
	}

	spotPrice, execPrice, impact := calculatePriceMetrics(reserves, amountIn, simOut, true)

	return &QuoteResult{
		ExpectedOut:    simOut,
		MinOut:         minOut,
		PriceImpactBps: impact,
		SpotPrice:      spotPrice,
		ExecutionPrice: execPrice,
	}, nil
}

// GetAmmPoolPrice returns the current spot price of a Raydium AMM V4 pool.
// Returns price as pc per coin, scaled by 1e9.
func GetAmmPoolPrice(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (uint64, error) {
	if rpc == nil {
		return 0, types.ErrNilRPC
	}

	info, err := rpc.Raw().GetAccountInfo(ctx, pool)
	if err != nil {
		return 0, err
	}
	if info == nil || info.Value == nil || info.Value.Data == nil {
		return 0, fmt.Errorf("pool account not found")
	}

	var state ammPoolStateQuote
	if err := state.unmarshal(info.Value.Data.GetBinary()); err != nil {
		return 0, fmt.Errorf("decode pool: %w", err)
	}

	// Fetch pool token accounts for actual reserves
	res, err := rpc.Raw().GetMultipleAccounts(ctx, state.poolCoinTokenAccount, state.poolPcTokenAccount)
	if err != nil {
		return 0, err
	}

	var coinReserves, pcReserves uint64
	if len(res.Value) >= 2 {
		if res.Value[0] != nil && res.Value[0].Data != nil {
			dec := bin.NewBinDecoder(res.Value[0].Data.GetBinary())
			var acc token.Account
			if err := dec.Decode(&acc); err == nil {
				coinReserves = acc.Amount
			}
		}
		if res.Value[1] != nil && res.Value[1].Data != nil {
			dec := bin.NewBinDecoder(res.Value[1].Data.GetBinary())
			var acc token.Account
			if err := dec.Decode(&acc); err == nil {
				pcReserves = acc.Amount
			}
		}
	}

	if coinReserves == 0 {
		return 0, fmt.Errorf("pool has zero coin reserves")
	}

	// Price = pc_reserves / coin_reserves (scaled by 1e9)
	price := new(big.Int).SetUint64(pcReserves)
	price.Mul(price, big.NewInt(1e9))
	price.Div(price, new(big.Int).SetUint64(coinReserves))

	return price.Uint64(), nil
}

// LaunchpadBuyQuote estimates the token output for buying on Launchpad.
func LaunchpadBuyQuote(ctx context.Context, rpc *sdkrpc.Client, signer wallet.Signer, pool solana.PublicKey, quoteAmountIn uint64, slippageBps ...uint64) (*QuoteResult, error) {
	if rpc == nil {
		return nil, types.ErrNilRPC
	}
	if signer == nil {
		return nil, types.ErrNilSigner
	}
	if quoteAmountIn == 0 {
		return nil, types.NewValidationError("quoteAmountIn", "must be greater than 0")
	}

	slip := uint64(0)
	if len(slippageBps) > 0 {
		slip = slippageBps[0]
	}

	// Use LaunchpadBuyExactInWithSlippage to get simulated output
	_, args, _, simOut, err := autofill.LaunchpadBuyExactInWithSlippage(ctx, rpc, signer.PublicKey(), pool, quoteAmountIn, slip)
	if err != nil {
		return nil, fmt.Errorf("simulate buy: %w", err)
	}

	minOut := args.MinimumAmountOut

	// Get pool state
	reserves, err := fetchLaunchpadReserves(ctx, rpc, pool)
	if err != nil {
		return nil, fmt.Errorf("fetch pool reserves: %w", err)
	}

	spotPrice, execPrice, impact := calculatePriceMetrics(reserves, quoteAmountIn, simOut, true)

	return &QuoteResult{
		ExpectedOut:    simOut,
		MinOut:         minOut,
		PriceImpactBps: impact,
		SpotPrice:      spotPrice,
		ExecutionPrice: execPrice,
	}, nil
}

// LaunchpadSellQuote estimates the quote output for selling on Launchpad.
func LaunchpadSellQuote(ctx context.Context, rpc *sdkrpc.Client, signer wallet.Signer, pool solana.PublicKey, baseAmountIn uint64, slippageBps ...uint64) (*QuoteResult, error) {
	if rpc == nil {
		return nil, types.ErrNilRPC
	}
	if signer == nil {
		return nil, types.ErrNilSigner
	}
	if baseAmountIn == 0 {
		return nil, types.NewValidationError("baseAmountIn", "must be greater than 0")
	}

	slip := uint64(0)
	if len(slippageBps) > 0 {
		slip = slippageBps[0]
	}

	// Use LaunchpadSellExactInWithSlippage to get simulated output
	_, args, _, simOut, err := autofill.LaunchpadSellExactInWithSlippage(ctx, rpc, signer.PublicKey(), pool, baseAmountIn, slip)
	if err != nil {
		return nil, fmt.Errorf("simulate sell: %w", err)
	}

	minOut := args.MinimumAmountOut

	// Get pool state
	reserves, err := fetchLaunchpadReserves(ctx, rpc, pool)
	if err != nil {
		return nil, fmt.Errorf("fetch pool reserves: %w", err)
	}

	spotPrice, execPrice, impact := calculatePriceMetrics(reserves, simOut, baseAmountIn, false)

	return &QuoteResult{
		ExpectedOut:    simOut,
		MinOut:         minOut,
		PriceImpactBps: impact,
		SpotPrice:      spotPrice,
		ExecutionPrice: execPrice,
	}, nil
}

// GetCpmmPoolPrice returns the current spot price of a CPMM pool.
// Returns price as token1 per token0, scaled by 1e9.
func GetCpmmPoolPrice(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (uint64, error) {
	if rpc == nil {
		return 0, types.ErrNilRPC
	}

	reserves, err := fetchCpmmReserves(ctx, rpc, pool)
	if err != nil {
		return 0, err
	}

	if reserves.BaseReserves == 0 {
		return 0, fmt.Errorf("pool has zero base reserves")
	}

	price := new(big.Int).SetUint64(reserves.QuoteReserves)
	price.Mul(price, big.NewInt(1e9))
	price.Div(price, new(big.Int).SetUint64(reserves.BaseReserves))

	return price.Uint64(), nil
}

// GetLaunchpadPoolPrice returns the current spot price of a Launchpad pool.
// Returns price as quote per base, scaled by 1e9.
func GetLaunchpadPoolPrice(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (uint64, error) {
	if rpc == nil {
		return 0, types.ErrNilRPC
	}

	reserves, err := fetchLaunchpadReserves(ctx, rpc, pool)
	if err != nil {
		return 0, err
	}

	if reserves.BaseReserves == 0 {
		return 0, fmt.Errorf("pool has zero base reserves")
	}

	price := new(big.Int).SetUint64(reserves.QuoteReserves)
	price.Mul(price, big.NewInt(1e9))
	price.Div(price, new(big.Int).SetUint64(reserves.BaseReserves))

	return price.Uint64(), nil
}

// --- internal helpers ---

type poolReserves struct {
	BaseReserves  uint64
	QuoteReserves uint64
}

func fetchAmmReserves(ctx context.Context, rpc *sdkrpc.Client, pool, inputMint solana.PublicKey) (poolReserves, error) {
	info, err := rpc.Raw().GetAccountInfo(ctx, pool)
	if err != nil {
		return poolReserves{}, err
	}
	if info == nil || info.Value == nil || info.Value.Data == nil {
		return poolReserves{}, fmt.Errorf("pool account not found")
	}

	var state ammPoolStateQuote
	if err := state.unmarshal(info.Value.Data.GetBinary()); err != nil {
		return poolReserves{}, fmt.Errorf("decode pool: %w", err)
	}

	// Fetch pool token accounts for actual reserves
	res, err := rpc.Raw().GetMultipleAccounts(ctx, state.poolCoinTokenAccount, state.poolPcTokenAccount)
	if err != nil {
		return poolReserves{}, err
	}

	var coinAmount, pcAmount uint64
	if len(res.Value) >= 2 {
		if res.Value[0] != nil && res.Value[0].Data != nil {
			dec := bin.NewBinDecoder(res.Value[0].Data.GetBinary())
			var acc token.Account
			if err := dec.Decode(&acc); err == nil {
				coinAmount = acc.Amount
			}
		}
		if res.Value[1] != nil && res.Value[1].Data != nil {
			dec := bin.NewBinDecoder(res.Value[1].Data.GetBinary())
			var acc token.Account
			if err := dec.Decode(&acc); err == nil {
				pcAmount = acc.Amount
			}
		}
	}

	// Determine which is base/quote based on input mint
	if inputMint == state.coinMintAddress {
		return poolReserves{BaseReserves: coinAmount, QuoteReserves: pcAmount}, nil
	}
	return poolReserves{BaseReserves: pcAmount, QuoteReserves: coinAmount}, nil
}

func fetchClmmReserves(ctx context.Context, rpc *sdkrpc.Client, pool, inputMint solana.PublicKey) (poolReserves, error) {
	info, err := rpc.Raw().GetAccountInfo(ctx, pool)
	if err != nil {
		return poolReserves{}, err
	}
	if info == nil || info.Value == nil || info.Value.Data == nil {
		return poolReserves{}, fmt.Errorf("pool account not found")
	}

	var state clmm.PoolState
	if err := state.Unmarshal(info.Value.Data.GetBinary()); err != nil {
		return poolReserves{}, fmt.Errorf("decode pool: %w", err)
	}

	// Fetch pool token accounts for actual reserves
	res, err := rpc.Raw().GetMultipleAccounts(ctx, state.TokenVault0, state.TokenVault1)
	if err != nil {
		return poolReserves{}, err
	}

	var vault0Amount, vault1Amount uint64
	if len(res.Value) >= 2 {
		if res.Value[0] != nil && res.Value[0].Data != nil {
			dec := bin.NewBinDecoder(res.Value[0].Data.GetBinary())
			var acc token.Account
			if err := dec.Decode(&acc); err == nil {
				vault0Amount = acc.Amount
			}
		}
		if res.Value[1] != nil && res.Value[1].Data != nil {
			dec := bin.NewBinDecoder(res.Value[1].Data.GetBinary())
			var acc token.Account
			if err := dec.Decode(&acc); err == nil {
				vault1Amount = acc.Amount
			}
		}
	}

	// Determine which is base/quote based on input mint
	if inputMint == state.TokenMint0 {
		return poolReserves{BaseReserves: vault0Amount, QuoteReserves: vault1Amount}, nil
	}
	return poolReserves{BaseReserves: vault1Amount, QuoteReserves: vault0Amount}, nil
}

func fetchCpmmReserves(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (poolReserves, error) {
	info, err := rpc.Raw().GetAccountInfo(ctx, pool)
	if err != nil {
		return poolReserves{}, err
	}
	if info == nil || info.Value == nil || info.Value.Data == nil {
		return poolReserves{}, fmt.Errorf("pool account not found")
	}

	var state cpmm.PoolState
	if err := state.Unmarshal(info.Value.Data.GetBinary()); err != nil {
		return poolReserves{}, fmt.Errorf("decode pool: %w", err)
	}

	// Fetch pool token accounts for actual reserves
	res, err := rpc.Raw().GetMultipleAccounts(ctx, state.Token0Vault, state.Token1Vault)
	if err != nil {
		return poolReserves{}, err
	}

	var baseReserves, quoteReserves uint64
	if len(res.Value) >= 2 {
		if res.Value[0] != nil && res.Value[0].Data != nil {
			dec := bin.NewBinDecoder(res.Value[0].Data.GetBinary())
			var acc token.Account
			if err := dec.Decode(&acc); err == nil {
				baseReserves = acc.Amount
			}
		}
		if res.Value[1] != nil && res.Value[1].Data != nil {
			dec := bin.NewBinDecoder(res.Value[1].Data.GetBinary())
			var acc token.Account
			if err := dec.Decode(&acc); err == nil {
				quoteReserves = acc.Amount
			}
		}
	}

	return poolReserves{BaseReserves: baseReserves, QuoteReserves: quoteReserves}, nil
}

func fetchLaunchpadReserves(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (poolReserves, error) {
	info, err := rpc.Raw().GetAccountInfo(ctx, pool)
	if err != nil {
		return poolReserves{}, err
	}
	if info == nil || info.Value == nil || info.Value.Data == nil {
		return poolReserves{}, fmt.Errorf("pool account not found")
	}

	var state launchpad.PoolState
	if err := state.Unmarshal(info.Value.Data.GetBinary()); err != nil {
		return poolReserves{}, fmt.Errorf("decode pool: %w", err)
	}

	// Launchpad uses virtual reserves
	return poolReserves{
		BaseReserves:  state.VirtualBase,
		QuoteReserves: state.VirtualQuote,
	}, nil
}

func calculatePriceMetrics(reserves poolReserves, quoteAmount, baseAmount uint64, isBuy bool) (spotPrice, execPrice, impactBps uint64) {
	if reserves.BaseReserves == 0 || baseAmount == 0 {
		return 0, 0, 0
	}

	// Spot price = quote_reserves / base_reserves (scaled by 1e9)
	spot := new(big.Int).SetUint64(reserves.QuoteReserves)
	spot.Mul(spot, big.NewInt(1e9))
	spot.Div(spot, new(big.Int).SetUint64(reserves.BaseReserves))
	spotPrice = spot.Uint64()

	// Execution price = quote_amount / base_amount (scaled by 1e9)
	exec := new(big.Int).SetUint64(quoteAmount)
	exec.Mul(exec, big.NewInt(1e9))
	exec.Div(exec, new(big.Int).SetUint64(baseAmount))
	execPrice = exec.Uint64()

	// Price impact calculation
	if spotPrice > 0 {
		if isBuy {
			if execPrice > spotPrice {
				impactBps = (execPrice - spotPrice) * 10000 / spotPrice
			}
		} else {
			if spotPrice > execPrice {
				impactBps = (spotPrice - execPrice) * 10000 / spotPrice
			}
		}
	}

	return spotPrice, execPrice, impactBps
}

// ammPoolStateQuote is a minimal AMM pool state for price quote calculations.
type ammPoolStateQuote struct {
	poolCoinTokenAccount solana.PublicKey
	poolPcTokenAccount   solana.PublicKey
	coinMintAddress      solana.PublicKey
}

func (a *ammPoolStateQuote) unmarshal(data []byte) error {
	if len(data) < 752 {
		return fmt.Errorf("ammPoolState: data too short")
	}
	// Skip to the token account fields (offset: 32*8 + 32*4 = 416 bytes for u64 fields + u128 fields)
	// Actual offsets based on AmmPoolState structure:
	// - 32 u64 fields = 256 bytes
	// - 4 u128 fields = 64 bytes
	// - Total header = 320 bytes
	// Then: poolCoinTokenAccount (32), poolPcTokenAccount (32), coinMintAddress (32), pcMintAddress (32)
	offset := 320
	a.poolCoinTokenAccount = solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32
	a.poolPcTokenAccount = solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32
	a.coinMintAddress = solana.PublicKeyFromBytes(data[offset : offset+32])
	return nil
}
