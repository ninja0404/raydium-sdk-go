package autofill

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/programs/token"
	solanarpc "github.com/gagliardetto/solana-go/rpc"

	"github.com/nicoxiang/raydium-sdk-go/pkg/constants"
	"github.com/nicoxiang/raydium-sdk-go/pkg/program/amm"
	sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
	"github.com/nicoxiang/raydium-sdk-go/pkg/txbuilder"
	"github.com/nicoxiang/raydium-sdk-go/pkg/types"
)

// AmmSwapBaseIn performs an exact-input swap on Raydium AMM V4 pool.
//
// This is a low-level function where you specify the exact parameters.
// Use AmmSwapBaseInWithSlippage for automatic slippage calculation.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: AMM pool address (AmmInfo account)
//   - inputMint: input token mint address
//   - amountIn: exact input amount
//   - minimumAmountOut: minimum output amount (your slippage protection)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, and any error.
func AmmSwapBaseIn(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, inputMint solana.PublicKey,
	amountIn uint64,
	minimumAmountOut uint64,
	opts ...Option,
) (amm.SwapBaseInAccounts, amm.SwapBaseInArgs, []solana.Instruction, error) {
	if rpc == nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, err
	}
	if err := types.ValidateAmount("amountIn", amountIn); err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state and market info
	core, err := fetchAmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, err
	}

	// Determine swap direction
	isCoinToPC := inputMint == core.AmmInfo.CoinMintAddress
	var sourceMint, destMint solana.PublicKey
	if isCoinToPC {
		sourceMint = core.AmmInfo.CoinMintAddress
		destMint = core.AmmInfo.PcMintAddress
	} else {
		sourceMint = core.AmmInfo.PcMintAddress
		destMint = core.AmmInfo.CoinMintAddress
	}

	// Get token programs
	sourceProgram, destProgram, err := fetchMintPrograms(ctx, rpc, sourceMint, destMint)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, fmt.Errorf("fetch mint programs: %w", err)
	}

	// Derive user ATAs
	userSourceATA, _, err := findATAWithProgram(user, sourceMint, sourceProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, fmt.Errorf("derive user source ATA: %w", err)
	}
	userDestATA, _, err := findATAWithProgram(user, destMint, destProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, fmt.Errorf("derive user dest ATA: %w", err)
	}

	// Derive AMM authority
	ammAuthority, err := deriveAmmAuthority(uint8(core.AmmInfo.Nonce))
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, fmt.Errorf("derive amm authority: %w", err)
	}

	accts := amm.SwapBaseInAccounts{
		TokenProgram:               sourceProgram, // Main token program
		Amm:                        pool,
		AmmAuthority:               ammAuthority,
		AmmOpenOrders:              core.AmmInfo.AmmOpenOrders,
		AmmTargetOrders:            core.AmmInfo.AmmTargetOrders,
		PoolCoinTokenAccount:       core.AmmInfo.PoolCoinTokenAccount,
		PoolPcTokenAccount:         core.AmmInfo.PoolPcTokenAccount,
		SerumProgram:               core.AmmInfo.SerumProgramId,
		SerumMarket:                core.AmmInfo.SerumMarket,
		SerumBids:                  core.MarketState.Bids,
		SerumAsks:                  core.MarketState.Asks,
		SerumEventQueue:            core.MarketState.EventQueue,
		SerumCoinVaultAccount:      core.MarketState.BaseVault,
		SerumPcVaultAccount:        core.MarketState.QuoteVault,
		SerumVaultSigner:           core.VaultSigner,
		UerSourceTokenAccount:      userSourceATA,
		UerDestinationTokenAccount: userDestATA,
		UserSourceOwner:            user,
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: sourceMint, TokenProgram: sourceProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: destMint, TokenProgram: destProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, err
	}
	instrs := ataResult.Instructions
	existingSource := ataResult.Balances[userSourceATA.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(sourceMint, sourceProgram) && amountIn > existingSource {
		instrs = append(instrs, buildWrapWSOL(user, userSourceATA, amountIn-existingSource)...)
	}

	args := amm.SwapBaseInArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: minimumAmountOut,
	}

	ix, err := buildAmmSwapBaseInInstruction(accts, args)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, err
	}
	instrs = append(instrs, ix)

	// Auto unwrap WSOL if dest is WSOL
	if isWSOL(destMint, destProgram) {
		instrs = append(instrs, buildCloseAccount(userDestATA, user, user, destProgram))
	}

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts amm.SwapBaseInAccounts `json:"accounts"`
			Args     amm.SwapBaseInArgs     `json:"args"`
		}{accts, args})
	}
	return accts, args, instrs, nil
}

// AmmSwapBaseInWithSlippage performs an exact-input swap with automatic slippage calculation.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: AMM pool address (AmmInfo account)
//   - inputMint: input token mint address
//   - amountIn: exact input amount
//   - slippageBps: slippage tolerance in basis points (100 = 1%)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, simulated output, and any error.
func AmmSwapBaseInWithSlippage(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, inputMint solana.PublicKey,
	amountIn uint64,
	slippageBps uint64,
	opts ...Option,
) (amm.SwapBaseInAccounts, amm.SwapBaseInArgs, []solana.Instruction, uint64, error) {
	if rpc == nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, err
	}
	if err := types.ValidateAmount("amountIn", amountIn); err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, err
	}
	if err := types.ValidateSlippage(slippageBps); err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state and market info
	core, err := fetchAmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, err
	}

	// Determine swap direction
	isCoinToPC := inputMint == core.AmmInfo.CoinMintAddress
	var sourceMint, destMint solana.PublicKey
	if isCoinToPC {
		sourceMint = core.AmmInfo.CoinMintAddress
		destMint = core.AmmInfo.PcMintAddress
	} else {
		sourceMint = core.AmmInfo.PcMintAddress
		destMint = core.AmmInfo.CoinMintAddress
	}

	// Get token programs
	sourceProgram, destProgram, err := fetchMintPrograms(ctx, rpc, sourceMint, destMint)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, fmt.Errorf("fetch mint programs: %w", err)
	}

	// Derive user ATAs
	userSourceATA, _, err := findATAWithProgram(user, sourceMint, sourceProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, fmt.Errorf("derive user source ATA: %w", err)
	}
	userDestATA, _, err := findATAWithProgram(user, destMint, destProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, fmt.Errorf("derive user dest ATA: %w", err)
	}

	// Derive AMM authority
	ammAuthority, err := deriveAmmAuthority(uint8(core.AmmInfo.Nonce))
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, fmt.Errorf("derive amm authority: %w", err)
	}

	accts := amm.SwapBaseInAccounts{
		TokenProgram:               sourceProgram,
		Amm:                        pool,
		AmmAuthority:               ammAuthority,
		AmmOpenOrders:              core.AmmInfo.AmmOpenOrders,
		AmmTargetOrders:            core.AmmInfo.AmmTargetOrders,
		PoolCoinTokenAccount:       core.AmmInfo.PoolCoinTokenAccount,
		PoolPcTokenAccount:         core.AmmInfo.PoolPcTokenAccount,
		SerumProgram:               core.AmmInfo.SerumProgramId,
		SerumMarket:                core.AmmInfo.SerumMarket,
		SerumBids:                  core.MarketState.Bids,
		SerumAsks:                  core.MarketState.Asks,
		SerumEventQueue:            core.MarketState.EventQueue,
		SerumCoinVaultAccount:      core.MarketState.BaseVault,
		SerumPcVaultAccount:        core.MarketState.QuoteVault,
		SerumVaultSigner:           core.VaultSigner,
		UerSourceTokenAccount:      userSourceATA,
		UerDestinationTokenAccount: userDestATA,
		UserSourceOwner:            user,
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: sourceMint, TokenProgram: sourceProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: destMint, TokenProgram: destProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, err
	}
	instrs := ataResult.Instructions
	existingSource := ataResult.Balances[userSourceATA.String()]
	initialDest := ataResult.Balances[userDestATA.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(sourceMint, sourceProgram) && amountIn > existingSource {
		instrs = append(instrs, buildWrapWSOL(user, userSourceATA, amountIn-existingSource)...)
	}

	// Simulate to get expected output
	simArgs := amm.SwapBaseInArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: 1,
	}
	simIx, err := buildAmmSwapBaseInInstruction(accts, simArgs)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, err
	}
	outputSim, err := simulateOutputDelta(ctx, rpc, user, userDestATA, initialDest, append(instrs, simIx)...)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, fmt.Errorf("simulate swap: %w", err)
	}

	// Apply slippage
	minAmountOut := applySlippage(outputSim, slippageBps)
	finalArgs := amm.SwapBaseInArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: minAmountOut,
	}

	finalIx, err := buildAmmSwapBaseInInstruction(accts, finalArgs)
	if err != nil {
		return amm.SwapBaseInAccounts{}, amm.SwapBaseInArgs{}, nil, 0, err
	}
	instrs = append(instrs, finalIx)

	// Auto unwrap WSOL if dest is WSOL
	if isWSOL(destMint, destProgram) {
		instrs = append(instrs, buildCloseAccount(userDestATA, user, user, destProgram))
	}

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts     amm.SwapBaseInAccounts `json:"accounts"`
			Args         amm.SwapBaseInArgs     `json:"args"`
			SimulatedOut uint64                 `json:"simulated_out"`
		}{accts, finalArgs, outputSim})
	}
	return accts, finalArgs, instrs, outputSim, nil
}

// AmmSwapBaseOut performs an exact-output swap on Raydium AMM V4 pool.
//
// This is a low-level function where you specify the exact parameters.
// Use AmmSwapBaseOutWithSlippage for automatic slippage calculation.
func AmmSwapBaseOut(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, outputMint solana.PublicKey,
	maxAmountIn uint64,
	amountOut uint64,
	opts ...Option,
) (amm.SwapBaseOutAccounts, amm.SwapBaseOutArgs, []solana.Instruction, error) {
	if rpc == nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, err
	}
	if err := types.ValidateAmount("amountOut", amountOut); err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, err
	}
	if err := types.ValidateAmount("maxAmountIn", maxAmountIn); err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state and market info
	core, err := fetchAmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, err
	}

	// Determine swap direction
	isPCToCoin := outputMint == core.AmmInfo.CoinMintAddress
	var sourceMint, destMint solana.PublicKey
	if isPCToCoin {
		sourceMint = core.AmmInfo.PcMintAddress
		destMint = core.AmmInfo.CoinMintAddress
	} else {
		sourceMint = core.AmmInfo.CoinMintAddress
		destMint = core.AmmInfo.PcMintAddress
	}

	// Get token programs
	sourceProgram, destProgram, err := fetchMintPrograms(ctx, rpc, sourceMint, destMint)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, fmt.Errorf("fetch mint programs: %w", err)
	}

	// Derive user ATAs
	userSourceATA, _, err := findATAWithProgram(user, sourceMint, sourceProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, fmt.Errorf("derive user source ATA: %w", err)
	}
	userDestATA, _, err := findATAWithProgram(user, destMint, destProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, fmt.Errorf("derive user dest ATA: %w", err)
	}

	// Derive AMM authority
	ammAuthority, err := deriveAmmAuthority(uint8(core.AmmInfo.Nonce))
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, fmt.Errorf("derive amm authority: %w", err)
	}

	accts := amm.SwapBaseOutAccounts{
		TokenProgram:               sourceProgram,
		Amm:                        pool,
		AmmAuthority:               ammAuthority,
		AmmOpenOrders:              core.AmmInfo.AmmOpenOrders,
		AmmTargetOrders:            core.AmmInfo.AmmTargetOrders,
		PoolCoinTokenAccount:       core.AmmInfo.PoolCoinTokenAccount,
		PoolPcTokenAccount:         core.AmmInfo.PoolPcTokenAccount,
		SerumProgram:               core.AmmInfo.SerumProgramId,
		SerumMarket:                core.AmmInfo.SerumMarket,
		SerumBids:                  core.MarketState.Bids,
		SerumAsks:                  core.MarketState.Asks,
		SerumEventQueue:            core.MarketState.EventQueue,
		SerumCoinVaultAccount:      core.MarketState.BaseVault,
		SerumPcVaultAccount:        core.MarketState.QuoteVault,
		SerumVaultSigner:           core.VaultSigner,
		UerSourceTokenAccount:      userSourceATA,
		UerDestinationTokenAccount: userDestATA,
		UserSourceOwner:            user,
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: sourceMint, TokenProgram: sourceProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: destMint, TokenProgram: destProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, err
	}
	instrs := ataResult.Instructions
	existingSource := ataResult.Balances[userSourceATA.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(sourceMint, sourceProgram) && maxAmountIn > existingSource {
		instrs = append(instrs, buildWrapWSOL(user, userSourceATA, maxAmountIn-existingSource)...)
	}

	args := amm.SwapBaseOutArgs{
		MaxAmountIn: maxAmountIn,
		AmountOut:   amountOut,
	}

	ix, err := buildAmmSwapBaseOutInstruction(accts, args)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, err
	}
	instrs = append(instrs, ix)

	// Auto close WSOL accounts
	if isWSOL(destMint, destProgram) {
		instrs = append(instrs, buildCloseAccount(userDestATA, user, user, destProgram))
	}
	if isWSOL(sourceMint, sourceProgram) {
		instrs = append(instrs, buildCloseAccount(userSourceATA, user, user, sourceProgram))
	}

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts amm.SwapBaseOutAccounts `json:"accounts"`
			Args     amm.SwapBaseOutArgs     `json:"args"`
		}{accts, args})
	}
	return accts, args, instrs, nil
}

// AmmSwapBaseOutWithSlippage performs an exact-output swap with automatic slippage calculation.
func AmmSwapBaseOutWithSlippage(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, outputMint solana.PublicKey,
	amountOut uint64,
	slippageBps uint64,
	opts ...Option,
) (amm.SwapBaseOutAccounts, amm.SwapBaseOutArgs, []solana.Instruction, uint64, error) {
	if rpc == nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, err
	}
	if err := types.ValidateAmount("amountOut", amountOut); err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, err
	}
	if err := types.ValidateSlippage(slippageBps); err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state and market info
	core, err := fetchAmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, err
	}

	// Determine swap direction
	isPCToCoin := outputMint == core.AmmInfo.CoinMintAddress
	var sourceMint, destMint solana.PublicKey
	if isPCToCoin {
		sourceMint = core.AmmInfo.PcMintAddress
		destMint = core.AmmInfo.CoinMintAddress
	} else {
		sourceMint = core.AmmInfo.CoinMintAddress
		destMint = core.AmmInfo.PcMintAddress
	}

	// Get token programs
	sourceProgram, destProgram, err := fetchMintPrograms(ctx, rpc, sourceMint, destMint)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, fmt.Errorf("fetch mint programs: %w", err)
	}

	// Derive user ATAs
	userSourceATA, _, err := findATAWithProgram(user, sourceMint, sourceProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, fmt.Errorf("derive user source ATA: %w", err)
	}
	userDestATA, _, err := findATAWithProgram(user, destMint, destProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, fmt.Errorf("derive user dest ATA: %w", err)
	}

	// Derive AMM authority
	ammAuthority, err := deriveAmmAuthority(uint8(core.AmmInfo.Nonce))
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, fmt.Errorf("derive amm authority: %w", err)
	}

	accts := amm.SwapBaseOutAccounts{
		TokenProgram:               sourceProgram,
		Amm:                        pool,
		AmmAuthority:               ammAuthority,
		AmmOpenOrders:              core.AmmInfo.AmmOpenOrders,
		AmmTargetOrders:            core.AmmInfo.AmmTargetOrders,
		PoolCoinTokenAccount:       core.AmmInfo.PoolCoinTokenAccount,
		PoolPcTokenAccount:         core.AmmInfo.PoolPcTokenAccount,
		SerumProgram:               core.AmmInfo.SerumProgramId,
		SerumMarket:                core.AmmInfo.SerumMarket,
		SerumBids:                  core.MarketState.Bids,
		SerumAsks:                  core.MarketState.Asks,
		SerumEventQueue:            core.MarketState.EventQueue,
		SerumCoinVaultAccount:      core.MarketState.BaseVault,
		SerumPcVaultAccount:        core.MarketState.QuoteVault,
		SerumVaultSigner:           core.VaultSigner,
		UerSourceTokenAccount:      userSourceATA,
		UerDestinationTokenAccount: userDestATA,
		UserSourceOwner:            user,
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: sourceMint, TokenProgram: sourceProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: destMint, TokenProgram: destProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, err
	}
	instrs := ataResult.Instructions
	existingSource := ataResult.Balances[userSourceATA.String()]
	initialSource := existingSource

	// Estimate input needed (use large value for simulation)
	largeMaxIn := amountOut * 10

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(sourceMint, sourceProgram) && largeMaxIn > existingSource {
		instrs = append(instrs, buildWrapWSOL(user, userSourceATA, largeMaxIn-existingSource)...)
		initialSource = largeMaxIn
	}

	// Simulate to get input consumed
	simArgs := amm.SwapBaseOutArgs{
		MaxAmountIn: largeMaxIn,
		AmountOut:   amountOut,
	}
	simIx, err := buildAmmSwapBaseOutInstruction(accts, simArgs)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, err
	}
	inputConsumed, err := simulateInputConsumed(ctx, rpc, user, userSourceATA, initialSource, append(instrs, simIx)...)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, fmt.Errorf("simulate swap: %w", err)
	}

	// Apply slippage to get max input
	maxAmountIn := applySlippageUp(inputConsumed, slippageBps)

	// Rebuild instructions with correct wrap amount
	instrs = ataResult.Instructions
	if isWSOL(sourceMint, sourceProgram) && maxAmountIn > existingSource {
		instrs = append(instrs, buildWrapWSOL(user, userSourceATA, maxAmountIn-existingSource)...)
	}

	finalArgs := amm.SwapBaseOutArgs{
		MaxAmountIn: maxAmountIn,
		AmountOut:   amountOut,
	}
	finalIx, err := buildAmmSwapBaseOutInstruction(accts, finalArgs)
	if err != nil {
		return amm.SwapBaseOutAccounts{}, amm.SwapBaseOutArgs{}, nil, 0, err
	}
	instrs = append(instrs, finalIx)

	// Auto close WSOL accounts
	if isWSOL(destMint, destProgram) {
		instrs = append(instrs, buildCloseAccount(userDestATA, user, user, destProgram))
	}
	if isWSOL(sourceMint, sourceProgram) {
		instrs = append(instrs, buildCloseAccount(userSourceATA, user, user, sourceProgram))
	}

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts    amm.SwapBaseOutAccounts `json:"accounts"`
			Args        amm.SwapBaseOutArgs     `json:"args"`
			SimulatedIn uint64                  `json:"simulated_in"`
		}{accts, finalArgs, inputConsumed})
	}
	return accts, finalArgs, instrs, inputConsumed, nil
}

// --- internal helpers ---

type ammPoolCore struct {
	AmmInfo     ammPoolState
	MarketState *serumMarketState
	VaultSigner solana.PublicKey
}

func fetchAmmPoolCore(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (ammPoolCore, error) {
	var result ammPoolCore

	// Fetch AMM account
	info, err := rpc.Raw().GetAccountInfo(ctx, pool)
	if err != nil {
		return result, fmt.Errorf("fetch pool account: %w", err)
	}
	if info == nil || info.Value == nil || info.Value.Data == nil {
		return result, fmt.Errorf("pool account %s not found", pool)
	}

	if err := result.AmmInfo.Unmarshal(info.Value.Data.GetBinary()); err != nil {
		return result, fmt.Errorf("decode pool: %w", err)
	}

	// Fetch Serum market state
	marketInfo, err := rpc.Raw().GetAccountInfo(ctx, result.AmmInfo.SerumMarket)
	if err != nil {
		return result, fmt.Errorf("fetch serum market: %w", err)
	}
	if marketInfo == nil || marketInfo.Value == nil || marketInfo.Value.Data == nil {
		return result, fmt.Errorf("serum market account not found")
	}

	result.MarketState, err = unmarshalSerumMarket(marketInfo.Value.Data.GetBinary())
	if err != nil {
		return result, fmt.Errorf("decode serum market: %w", err)
	}

	// Derive vault signer
	result.VaultSigner, err = deriveSerumVaultSigner(
		result.AmmInfo.SerumMarket,
		result.MarketState.VaultSignerNonce,
		result.AmmInfo.SerumProgramId,
	)
	if err != nil {
		return result, fmt.Errorf("derive vault signer: %w", err)
	}

	return result, nil
}

func deriveAmmAuthority(nonce uint8) (solana.PublicKey, error) {
	seeds := [][]byte{
		// AMM authority uses a single-byte nonce as seed
		{nonce},
	}
	pda, _, err := solana.FindProgramAddress(seeds, amm.ProgramKey)
	return pda, err
}

func deriveSerumVaultSigner(market solana.PublicKey, nonce uint64, serumProgram solana.PublicKey) (solana.PublicKey, error) {
	nonceBytes := make([]byte, 8)
	binary.LittleEndian.PutUint64(nonceBytes, nonce)

	// Remove trailing zeros from nonce bytes to match Serum's derivation
	nonceLen := 8
	for nonceLen > 0 && nonceBytes[nonceLen-1] == 0 {
		nonceLen--
	}
	if nonceLen == 0 {
		nonceLen = 1
	}

	seeds := [][]byte{
		market[:],
		nonceBytes[:nonceLen],
	}

	pda, _, err := solana.FindProgramAddress(seeds, serumProgram)
	return pda, err
}

// AMM swap instruction discriminators
var ammSwapBaseInDiscriminator = []byte{9}   // instruction index 9
var ammSwapBaseOutDiscriminator = []byte{11} // instruction index 11

func buildAmmSwapBaseInInstruction(accts amm.SwapBaseInAccounts, args amm.SwapBaseInArgs) (solana.Instruction, error) {
	// AMM uses simple instruction index + args encoding
	data := make([]byte, 1+16) // 1 byte discriminator + 8+8 bytes args
	data[0] = ammSwapBaseInDiscriminator[0]
	binary.LittleEndian.PutUint64(data[1:9], args.AmountIn)
	binary.LittleEndian.PutUint64(data[9:17], args.MinimumAmountOut)

	return solana.NewInstruction(amm.ProgramKey, accts.ToAccountMetas(), data), nil
}

func buildAmmSwapBaseOutInstruction(accts amm.SwapBaseOutAccounts, args amm.SwapBaseOutArgs) (solana.Instruction, error) {
	data := make([]byte, 1+16)
	data[0] = ammSwapBaseOutDiscriminator[0]
	binary.LittleEndian.PutUint64(data[1:9], args.MaxAmountIn)
	binary.LittleEndian.PutUint64(data[9:17], args.AmountOut)

	return solana.NewInstruction(amm.ProgramKey, accts.ToAccountMetas(), data), nil
}

// simulateAmmOutputDelta simulates an AMM swap and returns the output delta.
func simulateAmmOutputDelta(ctx context.Context, rpc *sdkrpc.Client, user, destATA solana.PublicKey, initialDest uint64, instrs ...solana.Instruction) (uint64, error) {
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
			Addresses: []solana.PublicKey{destATA},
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
	if acc.Amount < initialDest {
		return 0, fmt.Errorf("simulate tx: dest decreased (%d -> %d)", initialDest, acc.Amount)
	}
	return acc.Amount - initialDest, nil
}
