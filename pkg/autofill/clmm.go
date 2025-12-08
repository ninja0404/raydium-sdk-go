package autofill

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/programs/token"
	solanarpc "github.com/gagliardetto/solana-go/rpc"

	"github.com/nicoxiang/raydium-sdk-go/pkg/constants"
	"github.com/nicoxiang/raydium-sdk-go/pkg/program/clmm"
	sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
	"github.com/nicoxiang/raydium-sdk-go/pkg/txbuilder"
	"github.com/nicoxiang/raydium-sdk-go/pkg/types"
)

const (
	// TICK_ARRAY_SIZE is the number of ticks in a tick array
	TICK_ARRAY_SIZE = 60
	// MIN_TICK is the minimum tick index
	MIN_TICK = -443636
	// MAX_TICK is the maximum tick index
	MAX_TICK = 443636
	// MAX_TICK_ARRAY_COUNT is the max number of tick arrays to include
	MAX_TICK_ARRAY_COUNT = 3
)

// ClmmSwap performs a swap on CLMM pool.
//
// This is a low-level function where you specify the exact parameters.
// Use ClmmSwapWithSlippage for automatic slippage calculation.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: CLMM pool address
//   - inputMint: input token mint address
//   - amount: swap amount (input or output depending on isBaseInput)
//   - otherAmountThreshold: minimum output (if isBaseInput) or max input (if !isBaseInput)
//   - isBaseInput: true for exact input swap, false for exact output swap
//   - opts: optional configurations
//
// Returns accounts, args, instructions, and any error.
func ClmmSwap(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, inputMint solana.PublicKey,
	amount uint64,
	otherAmountThreshold uint64,
	isBaseInput bool,
	opts ...Option,
) (clmm.SwapV2Accounts, clmm.SwapV2Args, []solana.Instruction, error) {
	if rpc == nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, err
	}
	if err := types.ValidateAmount("amount", amount); err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state
	core, err := fetchClmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, err
	}

	// Determine swap direction
	zeroForOne := inputMint == core.Pool.TokenMint0

	var inputTokenProgram, outputTokenProgram, outputMint solana.PublicKey
	var inputVault, outputVault solana.PublicKey
	if zeroForOne {
		inputTokenProgram = core.Token0Program
		outputTokenProgram = core.Token1Program
		outputMint = core.Pool.TokenMint1
		inputVault = core.Pool.TokenVault0
		outputVault = core.Pool.TokenVault1
	} else {
		inputTokenProgram = core.Token1Program
		outputTokenProgram = core.Token0Program
		outputMint = core.Pool.TokenMint0
		inputVault = core.Pool.TokenVault1
		outputVault = core.Pool.TokenVault0
	}

	// Derive user ATAs
	userInputATA, _, err := findATAWithProgram(user, inputMint, inputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, fmt.Errorf("derive user input ATA: %w", err)
	}
	userOutputATA, _, err := findATAWithProgram(user, outputMint, outputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, fmt.Errorf("derive user output ATA: %w", err)
	}

	// Calculate tick arrays
	tickArrays, err := getSwapTickArrays(ctx, rpc, pool, core.Pool, zeroForOne)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, fmt.Errorf("get tick arrays: %w", err)
	}

	accts := clmm.SwapV2Accounts{
		Payer:              user,
		AmmConfig:          core.Pool.AmmConfig,
		PoolState:          pool,
		InputTokenAccount:  userInputATA,
		OutputTokenAccount: userOutputATA,
		InputVault:         inputVault,
		OutputVault:        outputVault,
		ObservationState:   core.Pool.ObservationKey,
		InputVaultMint:     inputMint,
		OutputVaultMint:    outputMint,
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: inputMint, TokenProgram: inputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: outputMint, TokenProgram: outputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, err
	}
	instrs := ataResult.Instructions
	existingInput := ataResult.Balances[userInputATA.String()]

	// Calculate wrap amount
	wrapAmount := amount
	if !isBaseInput {
		// For exact output, use a larger estimate for wrapping
		wrapAmount = otherAmountThreshold
	}

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(inputMint, inputTokenProgram) && wrapAmount > existingInput {
		instrs = append(instrs, buildWrapWSOL(user, userInputATA, wrapAmount-existingInput)...)
	}

	// Calculate sqrt price limit (0 means no limit)
	sqrtPriceLimitX64 := getSqrtPriceLimit(zeroForOne)

	args := clmm.SwapV2Args{
		Amount:               amount,
		OtherAmountThreshold: otherAmountThreshold,
		SqrtPriceLimitX64:    sqrtPriceLimitX64,
		IsBaseInput:          isBaseInput,
	}

	ix, err := buildClmmSwapV2Instruction(accts, args, tickArrays)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, err
	}
	instrs = append(instrs, ix)

	// Auto unwrap WSOL if output is WSOL
	if isWSOL(outputMint, outputTokenProgram) {
		instrs = append(instrs, buildCloseAccount(userOutputATA, user, user, outputTokenProgram))
	}
	// Auto close WSOL input if we wrapped and it's exact output
	if !isBaseInput && isWSOL(inputMint, inputTokenProgram) {
		instrs = append(instrs, buildCloseAccount(userInputATA, user, user, inputTokenProgram))
	}

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts   clmm.SwapV2Accounts `json:"accounts"`
			Args       clmm.SwapV2Args     `json:"args"`
			TickArrays []solana.PublicKey  `json:"tick_arrays"`
		}{accts, args, tickArrays})
	}
	return accts, args, instrs, nil
}

// ClmmSwapWithSlippage performs a swap on CLMM pool with automatic slippage calculation.
//
// This is the recommended high-level function for swaps.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: CLMM pool address
//   - inputMint: input token mint address
//   - amountIn: exact input amount
//   - slippageBps: slippage tolerance in basis points (100 = 1%)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, simulated output, and any error.
func ClmmSwapWithSlippage(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, inputMint solana.PublicKey,
	amountIn uint64,
	slippageBps uint64,
	opts ...Option,
) (clmm.SwapV2Accounts, clmm.SwapV2Args, []solana.Instruction, uint64, error) {
	if rpc == nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, err
	}
	if err := types.ValidateAmount("amountIn", amountIn); err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, err
	}
	if err := types.ValidateSlippage(slippageBps); err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state
	core, err := fetchClmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, err
	}

	// Determine swap direction
	zeroForOne := inputMint == core.Pool.TokenMint0

	var inputTokenProgram, outputTokenProgram, outputMint solana.PublicKey
	var inputVault, outputVault solana.PublicKey
	if zeroForOne {
		inputTokenProgram = core.Token0Program
		outputTokenProgram = core.Token1Program
		outputMint = core.Pool.TokenMint1
		inputVault = core.Pool.TokenVault0
		outputVault = core.Pool.TokenVault1
	} else {
		inputTokenProgram = core.Token1Program
		outputTokenProgram = core.Token0Program
		outputMint = core.Pool.TokenMint0
		inputVault = core.Pool.TokenVault1
		outputVault = core.Pool.TokenVault0
	}

	// Derive user ATAs
	userInputATA, _, err := findATAWithProgram(user, inputMint, inputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, fmt.Errorf("derive user input ATA: %w", err)
	}
	userOutputATA, _, err := findATAWithProgram(user, outputMint, outputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, fmt.Errorf("derive user output ATA: %w", err)
	}

	// Calculate tick arrays
	tickArrays, err := getSwapTickArrays(ctx, rpc, pool, core.Pool, zeroForOne)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, fmt.Errorf("get tick arrays: %w", err)
	}

	accts := clmm.SwapV2Accounts{
		Payer:              user,
		AmmConfig:          core.Pool.AmmConfig,
		PoolState:          pool,
		InputTokenAccount:  userInputATA,
		OutputTokenAccount: userOutputATA,
		InputVault:         inputVault,
		OutputVault:        outputVault,
		ObservationState:   core.Pool.ObservationKey,
		InputVaultMint:     inputMint,
		OutputVaultMint:    outputMint,
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: inputMint, TokenProgram: inputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: outputMint, TokenProgram: outputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, err
	}
	instrs := ataResult.Instructions
	existingInput := ataResult.Balances[userInputATA.String()]
	initialOutput := ataResult.Balances[userOutputATA.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(inputMint, inputTokenProgram) && amountIn > existingInput {
		instrs = append(instrs, buildWrapWSOL(user, userInputATA, amountIn-existingInput)...)
	}

	// Simulate to get expected output
	sqrtPriceLimitX64 := getSqrtPriceLimit(zeroForOne)
	simArgs := clmm.SwapV2Args{
		Amount:               amountIn,
		OtherAmountThreshold: 1,
		SqrtPriceLimitX64:    sqrtPriceLimitX64,
		IsBaseInput:          true,
	}

	simIx, err := buildClmmSwapV2Instruction(accts, simArgs, tickArrays)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, err
	}
	outputSim, err := simulateOutputDelta(ctx, rpc, user, userOutputATA, initialOutput, append(instrs, simIx)...)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, fmt.Errorf("simulate swap: %w", err)
	}

	// Apply slippage
	minAmountOut := applySlippage(outputSim, slippageBps)
	finalArgs := clmm.SwapV2Args{
		Amount:               amountIn,
		OtherAmountThreshold: minAmountOut,
		SqrtPriceLimitX64:    sqrtPriceLimitX64,
		IsBaseInput:          true,
	}

	finalIx, err := buildClmmSwapV2Instruction(accts, finalArgs, tickArrays)
	if err != nil {
		return clmm.SwapV2Accounts{}, clmm.SwapV2Args{}, nil, 0, err
	}
	instrs = append(instrs, finalIx)

	// Auto unwrap WSOL if output is WSOL
	if isWSOL(outputMint, outputTokenProgram) {
		instrs = append(instrs, buildCloseAccount(userOutputATA, user, user, outputTokenProgram))
	}

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts     clmm.SwapV2Accounts `json:"accounts"`
			Args         clmm.SwapV2Args     `json:"args"`
			TickArrays   []solana.PublicKey  `json:"tick_arrays"`
			SimulatedOut uint64              `json:"simulated_out"`
		}{accts, finalArgs, tickArrays, outputSim})
	}
	return accts, finalArgs, instrs, outputSim, nil
}

// --- internal helpers ---

type clmmPoolCore struct {
	Pool          clmm.PoolState
	Token0Program solana.PublicKey
	Token1Program solana.PublicKey
}

func fetchClmmPoolCore(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (clmmPoolCore, error) {
	var result clmmPoolCore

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

	// Fetch token programs from mint owners
	token0Program, token1Program, err := fetchMintPrograms(ctx, rpc, result.Pool.TokenMint0, result.Pool.TokenMint1)
	if err != nil {
		return result, fmt.Errorf("fetch mint programs: %w", err)
	}
	result.Token0Program = token0Program
	result.Token1Program = token1Program

	return result, nil
}

// getSwapTickArrays calculates the tick array addresses needed for a swap.
func getSwapTickArrays(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey, poolState clmm.PoolState, zeroForOne bool) ([]solana.PublicKey, error) {
	tickSpacing := int32(poolState.TickSpacing)
	currentTick := poolState.TickCurrent

	tickArrays := make([]solana.PublicKey, 0, MAX_TICK_ARRAY_COUNT)

	// Calculate current tick array start index
	currentStartIndex := getTickArrayStartIndex(currentTick, tickSpacing)

	// Direction: zeroForOne means price decreases (tick decreases), else price increases (tick increases)
	tickArrayStep := tickSpacing * TICK_ARRAY_SIZE
	if zeroForOne {
		tickArrayStep = -tickArrayStep
	}

	// Get up to MAX_TICK_ARRAY_COUNT tick arrays
	startIndex := currentStartIndex
	for i := 0; i < MAX_TICK_ARRAY_COUNT; i++ {
		// Validate tick array bounds
		if startIndex < MIN_TICK || startIndex > MAX_TICK {
			break
		}

		tickArrayAddr, err := deriveTickArrayAddress(pool, startIndex)
		if err != nil {
			return nil, fmt.Errorf("derive tick array %d: %w", i, err)
		}
		tickArrays = append(tickArrays, tickArrayAddr)

		// Move to next tick array
		startIndex += tickArrayStep
	}

	if len(tickArrays) == 0 {
		return nil, fmt.Errorf("no valid tick arrays found")
	}

	return tickArrays, nil
}

// getTickArrayStartIndex calculates the start index of the tick array containing the given tick.
func getTickArrayStartIndex(tick int32, tickSpacing int32) int32 {
	ticksInArray := tickSpacing * TICK_ARRAY_SIZE
	startIndex := tick / ticksInArray * ticksInArray
	if tick < 0 && tick%ticksInArray != 0 {
		startIndex -= ticksInArray
	}
	return startIndex
}

// deriveTickArrayAddress derives the PDA for a tick array.
func deriveTickArrayAddress(pool solana.PublicKey, startIndex int32) (solana.PublicKey, error) {
	startIndexBytes := make([]byte, 4)
	binary.LittleEndian.PutUint32(startIndexBytes, uint32(startIndex))

	seeds := [][]byte{
		[]byte("tick_array"),
		pool[:],
		startIndexBytes,
	}
	addr, _, err := solana.FindProgramAddress(seeds, clmm.ProgramKey)
	return addr, err
}

// getSqrtPriceLimit returns the sqrt price limit based on swap direction.
func getSqrtPriceLimit(zeroForOne bool) bin.Uint128 {
	// Use min/max sqrt price as limit (essentially no limit)
	if zeroForOne {
		// Min sqrt price (price going down) - MIN_SQRT_PRICE_X64
		return bin.Uint128{Lo: 4295048016, Hi: 0}
	}
	// Max sqrt price (price going up) - MAX_SQRT_PRICE_X64
	// 79226673515401279992447579055 = 0x4295a52a55b38c49eff // This is split into Hi/Lo
	return bin.Uint128{Lo: 0xFFFFFFFFFFFFFFFF, Hi: 0x10000000000000000 - 1}
}

// buildClmmSwapV2Instruction builds the SwapV2 instruction with remaining accounts (tick arrays).
func buildClmmSwapV2Instruction(accts clmm.SwapV2Accounts, args clmm.SwapV2Args, tickArrays []solana.PublicKey) (solana.Instruction, error) {
	// Get base accounts
	baseMetas := accts.ToAccountMetas()

	// Add tick arrays as remaining accounts (writable, not signer)
	for _, ta := range tickArrays {
		baseMetas = append(baseMetas, solana.NewAccountMeta(ta, true, false))
	}

	// Encode args
	buf := bytes.NewBuffer(nil)
	buf.Write(clmm.SwapV2Discriminator)
	if err := bin.NewBorshEncoder(buf).Encode(args); err != nil {
		return nil, fmt.Errorf("encode args: %w", err)
	}

	return solana.NewInstruction(clmm.ProgramKey, baseMetas, buf.Bytes()), nil
}

// simulateClmmOutputDelta simulates a CLMM swap and returns the output amount.
func simulateClmmOutputDelta(ctx context.Context, rpc *sdkrpc.Client, user, outputATA solana.PublicKey, initialOutput uint64, instrs ...solana.Instruction) (uint64, error) {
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
