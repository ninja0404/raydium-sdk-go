package autofill

import (
	"context"
	"encoding/json"
	"fmt"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/programs/token"
	solanarpc "github.com/gagliardetto/solana-go/rpc"

	"github.com/nicoxiang/raydium-sdk-go/pkg/constants"
	"github.com/nicoxiang/raydium-sdk-go/pkg/program/launchpad"
	sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
	"github.com/nicoxiang/raydium-sdk-go/pkg/txbuilder"
	"github.com/nicoxiang/raydium-sdk-go/pkg/types"
)

// LaunchpadBuyExactIn buys tokens with exact quote input on Launchpad pool.
//
// This is a low-level function where you specify the exact parameters.
// Use LaunchpadBuyExactInWithSlippage for automatic slippage calculation.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: Launchpad pool address
//   - amountIn: exact quote (SOL) amount to spend
//   - minimumAmountOut: minimum base tokens to receive (your slippage protection)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, and any error.
func LaunchpadBuyExactIn(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool solana.PublicKey,
	amountIn uint64,
	minimumAmountOut uint64,
	opts ...Option,
) (launchpad.BuyExactInAccounts, launchpad.BuyExactInArgs, []solana.Instruction, error) {
	if rpc == nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, err
	}
	if err := types.ValidateAmount("amountIn", amountIn); err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state
	core, err := fetchLaunchpadPoolCore(ctx, rpc, pool)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, err
	}

	accts, err := buildLaunchpadBuyAccounts(ctx, rpc, user, pool, core)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, err
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: core.Pool.BaseMint, TokenProgram: accts.BaseTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: core.Pool.QuoteMint, TokenProgram: accts.QuoteTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, err
	}
	instrs := ataResult.Instructions
	existingQuote := ataResult.Balances[accts.UserQuoteToken.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) && amountIn > existingQuote {
		instrs = append(instrs, buildWrapWSOL(user, accts.UserQuoteToken, amountIn-existingQuote)...)
	}

	args := launchpad.BuyExactInArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: minimumAmountOut,
		ShareFeeRate:     0,
	}
	ix, err := launchpad.BuildBuyExactIn(accts, args)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, err
	}
	instrs = append(instrs, ix)

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts launchpad.BuyExactInAccounts `json:"accounts"`
			Args     launchpad.BuyExactInArgs     `json:"args"`
		}{accts, args})
	}
	return accts, args, instrs, nil
}

// LaunchpadBuyExactInWithSlippage buys tokens with exact quote input and automatic slippage calculation.
//
// This is the recommended high-level function for buys. It:
//   - Auto-wraps SOL to WSOL (only wraps the differential amount needed)
//   - Simulates the swap to estimate token output
//   - Applies slippage to calculate minimum acceptable tokens
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: Launchpad pool address
//   - amountIn: exact quote (SOL) amount to spend
//   - slippageBps: slippage tolerance in basis points (100 = 1%)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, simulated output, and any error.
func LaunchpadBuyExactInWithSlippage(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool solana.PublicKey,
	amountIn uint64,
	slippageBps uint64,
	opts ...Option,
) (launchpad.BuyExactInAccounts, launchpad.BuyExactInArgs, []solana.Instruction, uint64, error) {
	if rpc == nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}
	if err := types.ValidateAmount("amountIn", amountIn); err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}
	if err := types.ValidateSlippage(slippageBps); err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state
	core, err := fetchLaunchpadPoolCore(ctx, rpc, pool)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}

	accts, err := buildLaunchpadBuyAccounts(ctx, rpc, user, pool, core)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: core.Pool.BaseMint, TokenProgram: accts.BaseTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: core.Pool.QuoteMint, TokenProgram: accts.QuoteTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}
	instrs := ataResult.Instructions
	existingQuote := ataResult.Balances[accts.UserQuoteToken.String()]
	initialBase := ataResult.Balances[accts.UserBaseToken.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) && amountIn > existingQuote {
		instrs = append(instrs, buildWrapWSOL(user, accts.UserQuoteToken, amountIn-existingQuote)...)
	}

	// Simulate to get expected output
	simArgs := launchpad.BuyExactInArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: 1,
		ShareFeeRate:     0,
	}
	simIx, err := launchpad.BuildBuyExactIn(accts, simArgs)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}
	baseOutSim, err := simulateLaunchpadOutput(ctx, rpc, user, accts.UserBaseToken, initialBase, append(instrs, simIx)...)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}

	minAmountOut := applySlippage(baseOutSim, slippageBps)
	finalArgs := launchpad.BuyExactInArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: minAmountOut,
		ShareFeeRate:     0,
	}
	finalIx, err := launchpad.BuildBuyExactIn(accts, finalArgs)
	if err != nil {
		return launchpad.BuyExactInAccounts{}, launchpad.BuyExactInArgs{}, nil, 0, err
	}
	instrs = append(instrs, finalIx)

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts     launchpad.BuyExactInAccounts `json:"accounts"`
			Args         launchpad.BuyExactInArgs     `json:"args"`
			SimulatedOut uint64                       `json:"simulated_out"`
		}{accts, finalArgs, baseOutSim})
	}
	return accts, finalArgs, instrs, baseOutSim, nil
}

// LaunchpadBuyExactOut buys exact token amount on Launchpad pool.
//
// This is a low-level function where you specify the exact parameters.
// Use LaunchpadBuyExactOutWithSlippage for automatic slippage calculation.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: Launchpad pool address
//   - maximumAmountIn: maximum quote (SOL) amount to spend (your slippage protection)
//   - amountOut: exact base tokens to receive
//   - opts: optional configurations
//
// Returns accounts, args, instructions, and any error.
func LaunchpadBuyExactOut(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool solana.PublicKey,
	maximumAmountIn uint64,
	amountOut uint64,
	opts ...Option,
) (launchpad.BuyExactOutAccounts, launchpad.BuyExactOutArgs, []solana.Instruction, error) {
	if rpc == nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, err
	}
	if err := types.ValidateAmount("amountOut", amountOut); err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, err
	}
	if err := types.ValidateAmount("maximumAmountIn", maximumAmountIn); err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	core, err := fetchLaunchpadPoolCore(ctx, rpc, pool)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, err
	}

	buyInAccts, err := buildLaunchpadBuyAccounts(ctx, rpc, user, pool, core)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, err
	}
	accts := launchpad.BuyExactOutAccounts(buyInAccts)
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: core.Pool.BaseMint, TokenProgram: accts.BaseTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: core.Pool.QuoteMint, TokenProgram: accts.QuoteTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, err
	}
	instrs := ataResult.Instructions
	existingQuote := ataResult.Balances[accts.UserQuoteToken.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) && maximumAmountIn > existingQuote {
		instrs = append(instrs, buildWrapWSOL(user, accts.UserQuoteToken, maximumAmountIn-existingQuote)...)
	}

	args := launchpad.BuyExactOutArgs{
		AmountOut:       amountOut,
		MaximumAmountIn: maximumAmountIn,
		ShareFeeRate:    0,
	}
	ix, err := launchpad.BuildBuyExactOut(accts, args)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, err
	}
	instrs = append(instrs, ix)

	// Close remaining WSOL
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) {
		instrs = append(instrs, buildCloseAccount(accts.UserQuoteToken, user, user, accts.QuoteTokenProgram))
	}

	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts launchpad.BuyExactOutAccounts `json:"accounts"`
			Args     launchpad.BuyExactOutArgs     `json:"args"`
		}{accts, args})
	}
	return accts, args, instrs, nil
}

// LaunchpadBuyExactOutWithSlippage buys exact token amount with automatic slippage calculation.
//
// This function simulates the transaction to determine the actual quote needed,
// then applies slippage tolerance to calculate the maximum input allowed.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: Launchpad pool address
//   - amountOut: exact base tokens to receive
//   - slippageBps: slippage tolerance in basis points (100 = 1%)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, simulated input, and any error.
func LaunchpadBuyExactOutWithSlippage(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool solana.PublicKey,
	amountOut uint64,
	slippageBps uint64,
	opts ...Option,
) (launchpad.BuyExactOutAccounts, launchpad.BuyExactOutArgs, []solana.Instruction, uint64, error) {
	if rpc == nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}
	if err := types.ValidateAmount("amountOut", amountOut); err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}
	if err := types.ValidateSlippage(slippageBps); err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	core, err := fetchLaunchpadPoolCore(ctx, rpc, pool)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}

	buyInAccts, err := buildLaunchpadBuyAccounts(ctx, rpc, user, pool, core)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}
	accts := launchpad.BuyExactOutAccounts(buyInAccts)
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: core.Pool.BaseMint, TokenProgram: accts.BaseTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: core.Pool.QuoteMint, TokenProgram: accts.QuoteTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}
	instrs := ataResult.Instructions
	existingQuote := ataResult.Balances[accts.UserQuoteToken.String()]

	// Estimate max input: use large value for simulation
	largeMaxIn := amountOut * 10
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) && largeMaxIn > existingQuote {
		instrs = append(instrs, buildWrapWSOL(user, accts.UserQuoteToken, largeMaxIn-existingQuote)...)
	}

	simArgs := launchpad.BuyExactOutArgs{
		AmountOut:       amountOut,
		MaximumAmountIn: largeMaxIn,
		ShareFeeRate:    0,
	}
	simIx, err := launchpad.BuildBuyExactOut(accts, simArgs)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}

	quoteConsumed, err := simulateLaunchpadInput(ctx, rpc, user, accts.UserQuoteToken, largeMaxIn, append(instrs, simIx)...)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}

	maxAmountIn := applySlippageUp(quoteConsumed, slippageBps)

	// Rebuild with correct wrap amount
	instrs = ataResult.Instructions
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) && maxAmountIn > existingQuote {
		instrs = append(instrs, buildWrapWSOL(user, accts.UserQuoteToken, maxAmountIn-existingQuote)...)
	}

	finalArgs := launchpad.BuyExactOutArgs{
		AmountOut:       amountOut,
		MaximumAmountIn: maxAmountIn,
		ShareFeeRate:    0,
	}
	finalIx, err := launchpad.BuildBuyExactOut(accts, finalArgs)
	if err != nil {
		return launchpad.BuyExactOutAccounts{}, launchpad.BuyExactOutArgs{}, nil, 0, err
	}
	instrs = append(instrs, finalIx)

	// Close remaining WSOL
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) {
		instrs = append(instrs, buildCloseAccount(accts.UserQuoteToken, user, user, accts.QuoteTokenProgram))
	}

	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts    launchpad.BuyExactOutAccounts `json:"accounts"`
			Args        launchpad.BuyExactOutArgs     `json:"args"`
			SimulatedIn uint64                        `json:"simulated_in"`
		}{accts, finalArgs, quoteConsumed})
	}
	return accts, finalArgs, instrs, quoteConsumed, nil
}

// LaunchpadSellExactIn sells exact token amount on Launchpad pool.
//
// This is a low-level function where you specify the exact parameters.
// Use LaunchpadSellExactInWithSlippage for automatic slippage calculation.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: Launchpad pool address
//   - amountIn: exact base tokens to sell
//   - minimumAmountOut: minimum quote (SOL) to receive (your slippage protection)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, and any error.
func LaunchpadSellExactIn(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool solana.PublicKey,
	amountIn uint64,
	minimumAmountOut uint64,
	opts ...Option,
) (launchpad.SellExactInAccounts, launchpad.SellExactInArgs, []solana.Instruction, error) {
	if rpc == nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, err
	}
	if err := types.ValidateAmount("amountIn", amountIn); err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	core, err := fetchLaunchpadPoolCore(ctx, rpc, pool)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, err
	}

	accts, err := buildLaunchpadSellAccounts(ctx, rpc, user, pool, core)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, err
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: core.Pool.BaseMint, TokenProgram: accts.BaseTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: core.Pool.QuoteMint, TokenProgram: accts.QuoteTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, err
	}
	instrs := ataResult.Instructions

	args := launchpad.SellExactInArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: minimumAmountOut,
		ShareFeeRate:     0,
	}
	ix, err := launchpad.BuildSellExactIn(accts, args)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, err
	}
	instrs = append(instrs, ix)

	// Auto unwrap WSOL if quote is WSOL
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) {
		instrs = append(instrs, buildCloseAccount(accts.UserQuoteToken, user, user, accts.QuoteTokenProgram))
	}

	// Close base ATA if requested
	if options.CloseInputATA {
		instrs = append(instrs, buildCloseAccount(accts.UserBaseToken, user, user, accts.BaseTokenProgram))
	}

	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts launchpad.SellExactInAccounts `json:"accounts"`
			Args     launchpad.SellExactInArgs     `json:"args"`
		}{accts, args})
	}
	return accts, args, instrs, nil
}

// LaunchpadSellExactInWithSlippage sells exact token amount with automatic slippage calculation.
//
// This is the recommended high-level function for sells. It:
//   - Simulates the swap to estimate quote output
//   - Applies slippage to calculate minimum acceptable quote
//   - Auto-unwraps WSOL to SOL after the swap
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: Launchpad pool address
//   - amountIn: exact base tokens to sell
//   - slippageBps: slippage tolerance in basis points (100 = 1%)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, simulated output, and any error.
func LaunchpadSellExactInWithSlippage(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool solana.PublicKey,
	amountIn uint64,
	slippageBps uint64,
	opts ...Option,
) (launchpad.SellExactInAccounts, launchpad.SellExactInArgs, []solana.Instruction, uint64, error) {
	if rpc == nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}
	if err := types.ValidateAmount("amountIn", amountIn); err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}
	if err := types.ValidateSlippage(slippageBps); err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	core, err := fetchLaunchpadPoolCore(ctx, rpc, pool)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}

	accts, err := buildLaunchpadSellAccounts(ctx, rpc, user, pool, core)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: core.Pool.BaseMint, TokenProgram: accts.BaseTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: core.Pool.QuoteMint, TokenProgram: accts.QuoteTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}
	instrs := ataResult.Instructions
	initialQuote := ataResult.Balances[accts.UserQuoteToken.String()]

	// Simulate to get expected output
	simArgs := launchpad.SellExactInArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: 0,
		ShareFeeRate:     0,
	}
	simIx, err := launchpad.BuildSellExactIn(accts, simArgs)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}
	quoteOutSim, err := simulateLaunchpadOutput(ctx, rpc, user, accts.UserQuoteToken, initialQuote, append(instrs, simIx)...)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}

	minAmountOut := applySlippage(quoteOutSim, slippageBps)
	finalArgs := launchpad.SellExactInArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: minAmountOut,
		ShareFeeRate:     0,
	}
	finalIx, err := launchpad.BuildSellExactIn(accts, finalArgs)
	if err != nil {
		return launchpad.SellExactInAccounts{}, launchpad.SellExactInArgs{}, nil, 0, err
	}
	instrs = append(instrs, finalIx)

	// Auto unwrap WSOL if quote is WSOL
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) {
		instrs = append(instrs, buildCloseAccount(accts.UserQuoteToken, user, user, accts.QuoteTokenProgram))
	}

	// Close base ATA if requested
	if options.CloseInputATA {
		instrs = append(instrs, buildCloseAccount(accts.UserBaseToken, user, user, accts.BaseTokenProgram))
	}

	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts     launchpad.SellExactInAccounts `json:"accounts"`
			Args         launchpad.SellExactInArgs     `json:"args"`
			SimulatedOut uint64                        `json:"simulated_out"`
		}{accts, finalArgs, quoteOutSim})
	}
	return accts, finalArgs, instrs, quoteOutSim, nil
}

// LaunchpadSellExactOut sells tokens for exact quote output on Launchpad pool.
//
// This is a low-level function where you specify the exact parameters.
// Use LaunchpadSellExactOutWithSlippage for automatic slippage calculation.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: Launchpad pool address
//   - maximumAmountIn: maximum base tokens to sell (your slippage protection)
//   - amountOut: exact quote (SOL) to receive
//   - opts: optional configurations
//
// Returns accounts, args, instructions, and any error.
func LaunchpadSellExactOut(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool solana.PublicKey,
	maximumAmountIn uint64,
	amountOut uint64,
	opts ...Option,
) (launchpad.SellExactOutAccounts, launchpad.SellExactOutArgs, []solana.Instruction, error) {
	if rpc == nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, err
	}
	if err := types.ValidateAmount("amountOut", amountOut); err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, err
	}
	if err := types.ValidateAmount("maximumAmountIn", maximumAmountIn); err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	core, err := fetchLaunchpadPoolCore(ctx, rpc, pool)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, err
	}

	sellInAccts, err := buildLaunchpadSellAccounts(ctx, rpc, user, pool, core)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, err
	}
	accts := launchpad.SellExactOutAccounts(sellInAccts)
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: core.Pool.BaseMint, TokenProgram: accts.BaseTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: core.Pool.QuoteMint, TokenProgram: accts.QuoteTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, err
	}
	instrs := ataResult.Instructions

	args := launchpad.SellExactOutArgs{
		AmountOut:       amountOut,
		MaximumAmountIn: maximumAmountIn,
		ShareFeeRate:    0,
	}
	ix, err := launchpad.BuildSellExactOut(accts, args)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, err
	}
	instrs = append(instrs, ix)

	// Auto unwrap WSOL
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) {
		instrs = append(instrs, buildCloseAccount(accts.UserQuoteToken, user, user, accts.QuoteTokenProgram))
	}

	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts launchpad.SellExactOutAccounts `json:"accounts"`
			Args     launchpad.SellExactOutArgs     `json:"args"`
		}{accts, args})
	}
	return accts, args, instrs, nil
}

// LaunchpadSellExactOutWithSlippage sells tokens for exact quote output with automatic slippage calculation.
//
// This function simulates the transaction to determine the actual base tokens needed,
// then applies slippage tolerance to calculate the maximum input allowed.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: Launchpad pool address
//   - amountOut: exact quote (SOL) to receive
//   - slippageBps: slippage tolerance in basis points (100 = 1%)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, simulated input, and any error.
func LaunchpadSellExactOutWithSlippage(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool solana.PublicKey,
	amountOut uint64,
	slippageBps uint64,
	opts ...Option,
) (launchpad.SellExactOutAccounts, launchpad.SellExactOutArgs, []solana.Instruction, uint64, error) {
	if rpc == nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}
	if err := types.ValidateAmount("amountOut", amountOut); err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}
	if err := types.ValidateSlippage(slippageBps); err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	core, err := fetchLaunchpadPoolCore(ctx, rpc, pool)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}

	sellInAccts, err := buildLaunchpadSellAccounts(ctx, rpc, user, pool, core)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}
	accts := launchpad.SellExactOutAccounts(sellInAccts)
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: core.Pool.BaseMint, TokenProgram: accts.BaseTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: core.Pool.QuoteMint, TokenProgram: accts.QuoteTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}
	instrs := ataResult.Instructions
	initialBase := ataResult.Balances[accts.UserBaseToken.String()]

	// Estimate max input
	largeMaxIn := amountOut * 10
	simArgs := launchpad.SellExactOutArgs{
		AmountOut:       amountOut,
		MaximumAmountIn: largeMaxIn,
		ShareFeeRate:    0,
	}
	simIx, err := launchpad.BuildSellExactOut(accts, simArgs)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}

	baseConsumed, err := simulateLaunchpadInput(ctx, rpc, user, accts.UserBaseToken, initialBase, append(instrs, simIx)...)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}

	maxAmountIn := applySlippageUp(baseConsumed, slippageBps)
	finalArgs := launchpad.SellExactOutArgs{
		AmountOut:       amountOut,
		MaximumAmountIn: maxAmountIn,
		ShareFeeRate:    0,
	}
	finalIx, err := launchpad.BuildSellExactOut(accts, finalArgs)
	if err != nil {
		return launchpad.SellExactOutAccounts{}, launchpad.SellExactOutArgs{}, nil, 0, err
	}
	instrs = append(instrs, finalIx)

	// Auto unwrap WSOL
	if isWSOL(core.Pool.QuoteMint, accts.QuoteTokenProgram) {
		instrs = append(instrs, buildCloseAccount(accts.UserQuoteToken, user, user, accts.QuoteTokenProgram))
	}

	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts    launchpad.SellExactOutAccounts `json:"accounts"`
			Args        launchpad.SellExactOutArgs     `json:"args"`
			SimulatedIn uint64                         `json:"simulated_in"`
		}{accts, finalArgs, baseConsumed})
	}
	return accts, finalArgs, instrs, baseConsumed, nil
}

// --- internal helpers ---

type launchpadPoolCore struct {
	Pool launchpad.PoolState
}

func fetchLaunchpadPoolCore(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (launchpadPoolCore, error) {
	var result launchpadPoolCore

	info, err := rpc.Raw().GetAccountInfo(ctx, pool)
	if err != nil {
		return result, fmt.Errorf("fetch pool account: %w", err)
	}
	if info == nil || info.Value == nil || info.Value.Data == nil {
		return result, fmt.Errorf("pool account %s not found", pool)
	}

	if err := result.Pool.Unmarshal(info.Value.Data.GetBinary()); err != nil {
		return result, fmt.Errorf("decode pool: %w", err)
	}

	return result, nil
}

func buildLaunchpadBuyAccounts(ctx context.Context, rpc *sdkrpc.Client, user, pool solana.PublicKey, core launchpadPoolCore) (launchpad.BuyExactInAccounts, error) {
	var accts launchpad.BuyExactInAccounts

	// Determine token programs from mint owners
	baseTokenProgram, quoteTokenProgram, err := fetchMintPrograms(ctx, rpc, core.Pool.BaseMint, core.Pool.QuoteMint)
	if err != nil {
		return accts, err
	}

	// Derive user ATAs
	userBaseATA, _, err := findATAWithProgram(user, core.Pool.BaseMint, baseTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return accts, fmt.Errorf("derive user base ATA: %w", err)
	}
	userQuoteATA, _, err := findATAWithProgram(user, core.Pool.QuoteMint, quoteTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return accts, fmt.Errorf("derive user quote ATA: %w", err)
	}

	// Derive authority PDA
	authority, _, err := solana.FindProgramAddress([][]byte{[]byte("vault_auth_seed")}, launchpad.ProgramKey)
	if err != nil {
		return accts, fmt.Errorf("derive authority PDA: %w", err)
	}

	// Derive event authority PDA
	eventAuthority, _, err := solana.FindProgramAddress([][]byte{[]byte("__event_authority")}, launchpad.ProgramKey)
	if err != nil {
		return accts, fmt.Errorf("derive event authority PDA: %w", err)
	}

	accts = launchpad.BuyExactInAccounts{
		Payer:             user,
		Authority:         authority,
		GlobalConfig:      core.Pool.GlobalConfig,
		PlatformConfig:    core.Pool.PlatformConfig,
		PoolState:         pool,
		UserBaseToken:     userBaseATA,
		UserQuoteToken:    userQuoteATA,
		BaseVault:         core.Pool.BaseVault,
		QuoteVault:        core.Pool.QuoteVault,
		BaseTokenMint:     core.Pool.BaseMint,
		QuoteTokenMint:    core.Pool.QuoteMint,
		BaseTokenProgram:  baseTokenProgram,
		QuoteTokenProgram: quoteTokenProgram,
		EventAuthority:    eventAuthority,
		Program:           launchpad.ProgramKey,
	}

	return accts, nil
}

func buildLaunchpadSellAccounts(ctx context.Context, rpc *sdkrpc.Client, user, pool solana.PublicKey, core launchpadPoolCore) (launchpad.SellExactInAccounts, error) {
	buyAccts, err := buildLaunchpadBuyAccounts(ctx, rpc, user, pool, core)
	if err != nil {
		return launchpad.SellExactInAccounts{}, err
	}
	return launchpad.SellExactInAccounts(buyAccts), nil
}

func fetchMintPrograms(ctx context.Context, rpc *sdkrpc.Client, baseMint, quoteMint solana.PublicKey) (solana.PublicKey, solana.PublicKey, error) {
	baseProgram := constants.TokenProgramID
	quoteProgram := constants.TokenProgramID

	amap, err := fetchAccountsBatch(ctx, rpc, baseMint, quoteMint)
	if err != nil {
		return baseProgram, quoteProgram, err
	}
	if acc := amap[baseMint.String()]; acc != nil {
		baseProgram = acc.Owner
	}
	if acc := amap[quoteMint.String()]; acc != nil {
		quoteProgram = acc.Owner
	}
	return baseProgram, quoteProgram, nil
}

func simulateLaunchpadOutput(ctx context.Context, rpc *sdkrpc.Client, user, outputATA solana.PublicKey, initialOutput uint64, instrs ...solana.Instruction) (uint64, error) {
	builder := txbuilder.NewBuilder(rpc, solanarpc.CommitmentConfirmed)
	tx, err := builder.BuildTransaction(ctx, user, instrs...)
	if err != nil {
		return 0, fmt.Errorf("build tx for simulate: %w", err)
	}
	res, err := rpc.SimulateTransaction(ctx, tx, &solanarpc.SimulateTransactionOpts{
		SigVerify:              false,
		ReplaceRecentBlockhash: true,
		Commitment:             solanarpc.CommitmentProcessed,
		Accounts: &solanarpc.SimulateTransactionAccountsOpts{
			Encoding:  solana.EncodingBase64,
			Addresses: []solana.PublicKey{outputATA},
		},
	})
	if err != nil {
		return 0, fmt.Errorf("simulate tx: %w", err)
	}
	if res == nil || res.Value == nil {
		return 0, fmt.Errorf("simulate tx: empty result")
	}
	if res.Value.Err != nil {
		return 0, types.ParseSimulationError(res.Value.Err, res.Value.Logs)
	}
	if len(res.Value.Accounts) == 0 || res.Value.Accounts[0] == nil || res.Value.Accounts[0].Data == nil {
		return 0, fmt.Errorf("simulate tx: missing account data")
	}
	data := res.Value.Accounts[0].Data.GetBinary()
	if len(data) == 0 {
		return 0, fmt.Errorf("simulate tx: account empty data")
	}
	dec := bin.NewBinDecoder(data)
	var acc token.Account
	if err := dec.Decode(&acc); err != nil {
		return 0, fmt.Errorf("decode token account: %w", err)
	}
	if acc.Amount < initialOutput {
		return 0, fmt.Errorf("simulate tx: output decreased (%d -> %d)", initialOutput, acc.Amount)
	}
	outputDelta := acc.Amount - initialOutput
	if outputDelta == 0 {
		return 0, fmt.Errorf("simulate tx: zero output. Logs: %v", res.Value.Logs)
	}
	return outputDelta, nil
}

func simulateLaunchpadInput(ctx context.Context, rpc *sdkrpc.Client, user, inputATA solana.PublicKey, initialInput uint64, instrs ...solana.Instruction) (uint64, error) {
	builder := txbuilder.NewBuilder(rpc, solanarpc.CommitmentConfirmed)
	tx, err := builder.BuildTransaction(ctx, user, instrs...)
	if err != nil {
		return 0, fmt.Errorf("build tx for simulate: %w", err)
	}
	res, err := rpc.SimulateTransaction(ctx, tx, &solanarpc.SimulateTransactionOpts{
		SigVerify:              false,
		ReplaceRecentBlockhash: true,
		Commitment:             solanarpc.CommitmentProcessed,
		Accounts: &solanarpc.SimulateTransactionAccountsOpts{
			Encoding:  solana.EncodingBase64,
			Addresses: []solana.PublicKey{inputATA},
		},
	})
	if err != nil {
		return 0, fmt.Errorf("simulate tx: %w", err)
	}
	if res == nil || res.Value == nil {
		return 0, fmt.Errorf("simulate tx: empty result")
	}
	if res.Value.Err != nil {
		return 0, types.ParseSimulationError(res.Value.Err, res.Value.Logs)
	}
	if len(res.Value.Accounts) == 0 || res.Value.Accounts[0] == nil || res.Value.Accounts[0].Data == nil {
		return 0, fmt.Errorf("simulate tx: missing account data")
	}
	data := res.Value.Accounts[0].Data.GetBinary()
	if len(data) == 0 {
		return 0, fmt.Errorf("simulate tx: account empty data")
	}
	dec := bin.NewBinDecoder(data)
	var acc token.Account
	if err := dec.Decode(&acc); err != nil {
		return 0, fmt.Errorf("decode token account: %w", err)
	}
	if initialInput < acc.Amount {
		return 0, nil // no input consumed
	}
	return initialInput - acc.Amount, nil
}
