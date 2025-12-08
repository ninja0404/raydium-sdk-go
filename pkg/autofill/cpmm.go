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
	"github.com/nicoxiang/raydium-sdk-go/pkg/program/cpmm"
	sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
	"github.com/nicoxiang/raydium-sdk-go/pkg/txbuilder"
	"github.com/nicoxiang/raydium-sdk-go/pkg/types"
)

// CpmmSwapBaseInput swaps exact input amount for output on CPMM pool.
//
// This is a low-level function where you specify the exact parameters.
// Use CpmmSwapBaseInputWithSlippage for automatic slippage calculation.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: CPMM pool address
//   - inputMint: input token mint address
//   - amountIn: exact input amount
//   - minimumAmountOut: minimum output amount (your slippage protection)
//   - opts: optional configurations
//
// Returns accounts, args, instructions, and any error.
func CpmmSwapBaseInput(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, inputMint solana.PublicKey,
	amountIn uint64,
	minimumAmountOut uint64,
	opts ...Option,
) (cpmm.SwapBaseInputAccounts, cpmm.SwapBaseInputArgs, []solana.Instruction, error) {
	if rpc == nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, err
	}
	if err := types.ValidateAmount("amountIn", amountIn); err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state and build accounts
	accts, err := cpmmAutofillSwapBaseInput(ctx, rpc, user, pool, inputMint)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, err
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Determine output mint and token programs
	core, err := fetchCpmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, err
	}
	var inputTokenProgram, outputTokenProgram, outputMint solana.PublicKey
	if inputMint == core.Pool.Token0Mint {
		inputTokenProgram = core.Pool.Token0Program
		outputTokenProgram = core.Pool.Token1Program
		outputMint = core.Pool.Token1Mint
	} else {
		inputTokenProgram = core.Pool.Token1Program
		outputTokenProgram = core.Pool.Token0Program
		outputMint = core.Pool.Token0Mint
	}

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: inputMint, TokenProgram: inputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: outputMint, TokenProgram: outputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, err
	}
	instrs := ataResult.Instructions
	existingInput := ataResult.Balances[accts.InputTokenAccount.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(inputMint, inputTokenProgram) && amountIn > existingInput {
		instrs = append(instrs, buildWrapWSOL(user, accts.InputTokenAccount, amountIn-existingInput)...)
	}

	args := cpmm.SwapBaseInputArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: minimumAmountOut,
	}
	ix, err := cpmm.BuildSwapBaseInput(accts, args)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, err
	}
	instrs = append(instrs, ix)

	// Auto unwrap WSOL if output is WSOL
	if isWSOL(outputMint, outputTokenProgram) {
		instrs = append(instrs, buildCloseAccount(accts.OutputTokenAccount, user, user, outputTokenProgram))
	}

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts cpmm.SwapBaseInputAccounts `json:"accounts"`
			Args     cpmm.SwapBaseInputArgs     `json:"args"`
		}{accts, args})
	}
	return accts, args, instrs, nil
}

// CpmmSwapBaseInputWithSlippage swaps exact input amount with automatic slippage calculation.
//
// This is the recommended high-level function for swaps. It:
//   - Auto-wraps SOL to WSOL (only wraps the differential amount needed)
//   - Simulates the swap to estimate token output
//   - Applies slippage to calculate minimum acceptable tokens
//   - Unwraps any remaining WSOL back to SOL after the swap
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: CPMM pool address
//   - inputMint: input token mint address
//   - amountIn: exact input amount
//   - slippageBps: slippage tolerance in basis points (100 = 1%)
//   - opts: optional configurations
//
// Returns:
//   - SwapBaseInputAccounts: auto-filled accounts
//   - SwapBaseInputArgs: instruction args with calculated minAmountOut
//   - []Instruction: complete instruction set
//   - uint64: simulated output amount (before slippage)
//   - error: validation or execution errors
func CpmmSwapBaseInputWithSlippage(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, inputMint solana.PublicKey,
	amountIn uint64,
	slippageBps uint64,
	opts ...Option,
) (cpmm.SwapBaseInputAccounts, cpmm.SwapBaseInputArgs, []solana.Instruction, uint64, error) {
	if rpc == nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, err
	}
	if err := types.ValidateAmount("amountIn", amountIn); err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, err
	}
	if err := types.ValidateSlippage(slippageBps); err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state
	core, err := fetchCpmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, err
	}

	// Determine input/output
	var inputVault, outputVault, outputMint solana.PublicKey
	var inputTokenProgram, outputTokenProgram solana.PublicKey
	if inputMint == core.Pool.Token0Mint {
		inputVault = core.Pool.Token0Vault
		outputVault = core.Pool.Token1Vault
		outputMint = core.Pool.Token1Mint
		inputTokenProgram = core.Pool.Token0Program
		outputTokenProgram = core.Pool.Token1Program
	} else if inputMint == core.Pool.Token1Mint {
		inputVault = core.Pool.Token1Vault
		outputVault = core.Pool.Token0Vault
		outputMint = core.Pool.Token0Mint
		inputTokenProgram = core.Pool.Token1Program
		outputTokenProgram = core.Pool.Token0Program
	} else {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, fmt.Errorf("input mint %s not found in pool", inputMint)
	}

	// Derive user ATAs
	userInputATA, _, err := findATAWithProgram(user, inputMint, inputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, fmt.Errorf("derive user input ATA: %w", err)
	}
	userOutputATA, _, err := findATAWithProgram(user, outputMint, outputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, fmt.Errorf("derive user output ATA: %w", err)
	}

	// Derive authority PDA
	authority, _, err := solana.FindProgramAddress([][]byte{[]byte("vault_and_lp_mint_auth_seed")}, cpmm.ProgramKey)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, fmt.Errorf("derive authority PDA: %w", err)
	}

	accts := cpmm.SwapBaseInputAccounts{
		Payer:              user,
		Authority:          authority,
		AmmConfig:          core.Pool.AmmConfig,
		PoolState:          pool,
		InputTokenAccount:  userInputATA,
		OutputTokenAccount: userOutputATA,
		InputVault:         inputVault,
		OutputVault:        outputVault,
		InputTokenProgram:  inputTokenProgram,
		OutputTokenProgram: outputTokenProgram,
		InputTokenMint:     inputMint,
		OutputTokenMint:    outputMint,
		ObservationState:   core.Pool.ObservationKey,
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: inputMint, TokenProgram: inputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: outputMint, TokenProgram: outputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, err
	}
	instrs := ataResult.Instructions
	existingInput := ataResult.Balances[userInputATA.String()]
	initialOutput := ataResult.Balances[userOutputATA.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(inputMint, inputTokenProgram) && amountIn > existingInput {
		instrs = append(instrs, buildWrapWSOL(user, userInputATA, amountIn-existingInput)...)
	}

	// Simulate to get expected output
	simArgs := cpmm.SwapBaseInputArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: 1,
	}
	simIx, err := cpmm.BuildSwapBaseInput(accts, simArgs)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, err
	}
	outputSim, err := simulateOutputDelta(ctx, rpc, user, userOutputATA, initialOutput, append(instrs, simIx)...)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, err
	}

	// Apply slippage
	minAmountOut := applySlippage(outputSim, slippageBps)
	finalArgs := cpmm.SwapBaseInputArgs{
		AmountIn:         amountIn,
		MinimumAmountOut: minAmountOut,
	}
	finalIx, err := cpmm.BuildSwapBaseInput(accts, finalArgs)
	if err != nil {
		return cpmm.SwapBaseInputAccounts{}, cpmm.SwapBaseInputArgs{}, nil, 0, err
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
			Accounts     cpmm.SwapBaseInputAccounts `json:"accounts"`
			Args         cpmm.SwapBaseInputArgs     `json:"args"`
			SimulatedOut uint64                     `json:"simulated_out"`
		}{accts, finalArgs, outputSim})
	}
	return accts, finalArgs, instrs, outputSim, nil
}

// CpmmSwapBaseOutput swaps for exact output amount on CPMM pool.
//
// This is a low-level function where you specify the exact parameters.
// Use CpmmSwapBaseOutputWithSlippage for automatic slippage calculation.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: CPMM pool address
//   - outputMint: output token mint address
//   - maxAmountIn: maximum input amount (your slippage protection)
//   - amountOut: exact output amount
//   - opts: optional configurations
//
// Returns accounts, args, instructions, and any error.
func CpmmSwapBaseOutput(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, outputMint solana.PublicKey,
	maxAmountIn uint64,
	amountOut uint64,
	opts ...Option,
) (cpmm.SwapBaseOutputAccounts, cpmm.SwapBaseOutputArgs, []solana.Instruction, error) {
	if rpc == nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, err
	}
	if err := types.ValidateAmount("amountOut", amountOut); err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, err
	}
	if err := types.ValidateAmount("maxAmountIn", maxAmountIn); err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state
	core, err := fetchCpmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, err
	}

	// Determine input/output
	var inputVault, outputVault, inputMint solana.PublicKey
	var inputTokenProgram, outputTokenProgram solana.PublicKey
	if outputMint == core.Pool.Token0Mint {
		outputVault = core.Pool.Token0Vault
		inputVault = core.Pool.Token1Vault
		inputMint = core.Pool.Token1Mint
		outputTokenProgram = core.Pool.Token0Program
		inputTokenProgram = core.Pool.Token1Program
	} else if outputMint == core.Pool.Token1Mint {
		outputVault = core.Pool.Token1Vault
		inputVault = core.Pool.Token0Vault
		inputMint = core.Pool.Token0Mint
		outputTokenProgram = core.Pool.Token1Program
		inputTokenProgram = core.Pool.Token0Program
	} else {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, fmt.Errorf("output mint %s not found in pool", outputMint)
	}

	// Derive user ATAs
	userInputATA, _, err := findATAWithProgram(user, inputMint, inputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, fmt.Errorf("derive user input ATA: %w", err)
	}
	userOutputATA, _, err := findATAWithProgram(user, outputMint, outputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, fmt.Errorf("derive user output ATA: %w", err)
	}

	// Derive authority PDA
	authority, _, err := solana.FindProgramAddress([][]byte{[]byte("vault_and_lp_mint_auth_seed")}, cpmm.ProgramKey)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, fmt.Errorf("derive authority PDA: %w", err)
	}

	accts := cpmm.SwapBaseOutputAccounts{
		Payer:              user,
		Authority:          authority,
		AmmConfig:          core.Pool.AmmConfig,
		PoolState:          pool,
		InputTokenAccount:  userInputATA,
		OutputTokenAccount: userOutputATA,
		InputVault:         inputVault,
		OutputVault:        outputVault,
		InputTokenProgram:  inputTokenProgram,
		OutputTokenProgram: outputTokenProgram,
		InputTokenMint:     inputMint,
		OutputTokenMint:    outputMint,
		ObservationState:   core.Pool.ObservationKey,
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: inputMint, TokenProgram: inputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: outputMint, TokenProgram: outputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, err
	}
	instrs := ataResult.Instructions
	existingInput := ataResult.Balances[userInputATA.String()]

	// Auto wrap SOL -> WSOL if needed
	if isWSOL(inputMint, inputTokenProgram) && maxAmountIn > existingInput {
		instrs = append(instrs, buildWrapWSOL(user, userInputATA, maxAmountIn-existingInput)...)
	}

	args := cpmm.SwapBaseOutputArgs{
		MaxAmountIn: maxAmountIn,
		AmountOut:   amountOut,
	}
	ix, err := cpmm.BuildSwapBaseOutput(accts, args)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, err
	}
	instrs = append(instrs, ix)

	// Auto unwrap WSOL if output is WSOL
	if isWSOL(outputMint, outputTokenProgram) {
		instrs = append(instrs, buildCloseAccount(userOutputATA, user, user, outputTokenProgram))
	}
	// Auto close WSOL input if we wrapped
	if isWSOL(inputMint, inputTokenProgram) {
		instrs = append(instrs, buildCloseAccount(userInputATA, user, user, inputTokenProgram))
	}

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts cpmm.SwapBaseOutputAccounts `json:"accounts"`
			Args     cpmm.SwapBaseOutputArgs     `json:"args"`
		}{accts, args})
	}
	return accts, args, instrs, nil
}

// CpmmSwapBaseOutputWithSlippage swaps for exact output amount with automatic slippage calculation.
//
// This function simulates the transaction to determine the actual input needed,
// then applies slippage tolerance to calculate the maximum input allowed.
//
// Parameters:
//   - ctx: context for RPC calls
//   - rpc: RPC client wrapper
//   - user: user's public key
//   - pool: CPMM pool address
//   - outputMint: output token mint address
//   - amountOut: exact output amount
//   - slippageBps: slippage tolerance in basis points (100 = 1%)
//   - opts: optional configurations
//
// Returns:
//   - SwapBaseOutputAccounts: auto-filled accounts
//   - SwapBaseOutputArgs: instruction args with calculated maxAmountIn
//   - []Instruction: complete instruction set
//   - uint64: simulated input amount (before slippage)
//   - error: validation or execution errors
func CpmmSwapBaseOutputWithSlippage(
	ctx context.Context,
	rpc *sdkrpc.Client,
	user, pool, outputMint solana.PublicKey,
	amountOut uint64,
	slippageBps uint64,
	opts ...Option,
) (cpmm.SwapBaseOutputAccounts, cpmm.SwapBaseOutputArgs, []solana.Instruction, uint64, error) {
	if rpc == nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, types.ErrNilRPC
	}
	if err := types.ValidatePublicKey("user", user); err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, err
	}
	if err := types.ValidatePublicKey("pool", pool); err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, err
	}
	if err := types.ValidateAmount("amountOut", amountOut); err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, err
	}
	if err := types.ValidateSlippage(slippageBps); err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, err
	}

	options := &Options{}
	for _, opt := range opts {
		opt(options)
	}

	// Fetch pool state
	core, err := fetchCpmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, err
	}

	// Determine input/output
	var inputVault, outputVault, inputMint solana.PublicKey
	var inputTokenProgram, outputTokenProgram solana.PublicKey
	if outputMint == core.Pool.Token0Mint {
		outputVault = core.Pool.Token0Vault
		inputVault = core.Pool.Token1Vault
		inputMint = core.Pool.Token1Mint
		outputTokenProgram = core.Pool.Token0Program
		inputTokenProgram = core.Pool.Token1Program
	} else if outputMint == core.Pool.Token1Mint {
		outputVault = core.Pool.Token1Vault
		inputVault = core.Pool.Token0Vault
		inputMint = core.Pool.Token0Mint
		outputTokenProgram = core.Pool.Token1Program
		inputTokenProgram = core.Pool.Token0Program
	} else {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, fmt.Errorf("output mint %s not found in pool", outputMint)
	}

	// Derive user ATAs
	userInputATA, _, err := findATAWithProgram(user, inputMint, inputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, fmt.Errorf("derive user input ATA: %w", err)
	}
	userOutputATA, _, err := findATAWithProgram(user, outputMint, outputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, fmt.Errorf("derive user output ATA: %w", err)
	}

	// Derive authority PDA
	authority, _, err := solana.FindProgramAddress([][]byte{[]byte("vault_and_lp_mint_auth_seed")}, cpmm.ProgramKey)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, fmt.Errorf("derive authority PDA: %w", err)
	}

	accts := cpmm.SwapBaseOutputAccounts{
		Payer:              user,
		Authority:          authority,
		AmmConfig:          core.Pool.AmmConfig,
		PoolState:          pool,
		InputTokenAccount:  userInputATA,
		OutputTokenAccount: userOutputATA,
		InputVault:         inputVault,
		OutputVault:        outputVault,
		InputTokenProgram:  inputTokenProgram,
		OutputTokenProgram: outputTokenProgram,
		InputTokenMint:     inputMint,
		OutputTokenMint:    outputMint,
		ObservationState:   core.Pool.ObservationKey,
	}
	applyPubkeyOverrides(&accts, options.Overrides)

	// Batch ATA check
	ataReqs := []ataRequest{
		{Payer: user, Wallet: user, Mint: inputMint, TokenProgram: inputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
		{Payer: user, Wallet: user, Mint: outputMint, TokenProgram: outputTokenProgram, ATAProgram: constants.AssociatedTokenProgramID},
	}
	ataResult, err := ensureATABatchWithBalances(ctx, rpc, ataReqs)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, err
	}
	instrs := ataResult.Instructions
	existingInput := ataResult.Balances[userInputATA.String()]
	initialInput := existingInput

	// Simulate to estimate input needed (use large maxAmountIn)
	largeMaxIn := amountOut * 10 // estimate 10x, will be refined
	simArgs := cpmm.SwapBaseOutputArgs{
		MaxAmountIn: largeMaxIn,
		AmountOut:   amountOut,
	}

	// For WSOL input, we need to wrap enough
	if isWSOL(inputMint, inputTokenProgram) && largeMaxIn > existingInput {
		instrs = append(instrs, buildWrapWSOL(user, userInputATA, largeMaxIn-existingInput)...)
		initialInput = largeMaxIn
	}

	simIx, err := cpmm.BuildSwapBaseOutput(accts, simArgs)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, err
	}
	inputConsumed, err := simulateInputConsumed(ctx, rpc, user, userInputATA, initialInput, append(instrs, simIx)...)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, err
	}

	// Recalculate with actual input + slippage
	maxAmountIn := applySlippageUp(inputConsumed, slippageBps)

	// Rebuild instructions with correct wrap amount
	instrs = ataResult.Instructions
	if isWSOL(inputMint, inputTokenProgram) && maxAmountIn > existingInput {
		instrs = append(instrs, buildWrapWSOL(user, userInputATA, maxAmountIn-existingInput)...)
	}

	finalArgs := cpmm.SwapBaseOutputArgs{
		MaxAmountIn: maxAmountIn,
		AmountOut:   amountOut,
	}
	finalIx, err := cpmm.BuildSwapBaseOutput(accts, finalArgs)
	if err != nil {
		return cpmm.SwapBaseOutputAccounts{}, cpmm.SwapBaseOutputArgs{}, nil, 0, err
	}
	instrs = append(instrs, finalIx)

	// Auto unwrap WSOL if output is WSOL
	if isWSOL(outputMint, outputTokenProgram) {
		instrs = append(instrs, buildCloseAccount(userOutputATA, user, user, outputTokenProgram))
	}
	// Auto close WSOL input if we wrapped
	if isWSOL(inputMint, inputTokenProgram) {
		instrs = append(instrs, buildCloseAccount(userInputATA, user, user, inputTokenProgram))
	}

	// Finalize instructions
	instrs = finalizeInstructions(instrs, user, options)

	if options.Preview != nil {
		_ = json.NewEncoder(options.Preview).Encode(struct {
			Accounts    cpmm.SwapBaseOutputAccounts `json:"accounts"`
			Args        cpmm.SwapBaseOutputArgs     `json:"args"`
			SimulatedIn uint64                      `json:"simulated_in"`
		}{accts, finalArgs, inputConsumed})
	}
	return accts, finalArgs, instrs, inputConsumed, nil
}

// --- internal helpers ---

type cpmmPoolCore struct {
	Pool cpmm.PoolState
}

func fetchCpmmPoolCore(ctx context.Context, rpc *sdkrpc.Client, pool solana.PublicKey) (cpmmPoolCore, error) {
	var result cpmmPoolCore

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

func cpmmAutofillSwapBaseInput(ctx context.Context, rpc *sdkrpc.Client, user, pool, inputMint solana.PublicKey) (cpmm.SwapBaseInputAccounts, error) {
	var accts cpmm.SwapBaseInputAccounts

	core, err := fetchCpmmPoolCore(ctx, rpc, pool)
	if err != nil {
		return accts, err
	}

	// Determine input/output
	var inputVault, outputVault, outputMint solana.PublicKey
	var inputTokenProgram, outputTokenProgram solana.PublicKey
	if inputMint == core.Pool.Token0Mint {
		inputVault = core.Pool.Token0Vault
		outputVault = core.Pool.Token1Vault
		outputMint = core.Pool.Token1Mint
		inputTokenProgram = core.Pool.Token0Program
		outputTokenProgram = core.Pool.Token1Program
	} else if inputMint == core.Pool.Token1Mint {
		inputVault = core.Pool.Token1Vault
		outputVault = core.Pool.Token0Vault
		outputMint = core.Pool.Token0Mint
		inputTokenProgram = core.Pool.Token1Program
		outputTokenProgram = core.Pool.Token0Program
	} else {
		return accts, fmt.Errorf("input mint %s not found in pool", inputMint)
	}

	// Derive user ATAs
	userInputATA, _, err := findATAWithProgram(user, inputMint, inputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return accts, fmt.Errorf("derive user input ATA: %w", err)
	}
	userOutputATA, _, err := findATAWithProgram(user, outputMint, outputTokenProgram, constants.AssociatedTokenProgramID)
	if err != nil {
		return accts, fmt.Errorf("derive user output ATA: %w", err)
	}

	// Derive authority PDA
	authority, _, err := solana.FindProgramAddress([][]byte{[]byte("vault_and_lp_mint_auth_seed")}, cpmm.ProgramKey)
	if err != nil {
		return accts, fmt.Errorf("derive authority PDA: %w", err)
	}

	accts = cpmm.SwapBaseInputAccounts{
		Payer:              user,
		Authority:          authority,
		AmmConfig:          core.Pool.AmmConfig,
		PoolState:          pool,
		InputTokenAccount:  userInputATA,
		OutputTokenAccount: userOutputATA,
		InputVault:         inputVault,
		OutputVault:        outputVault,
		InputTokenProgram:  inputTokenProgram,
		OutputTokenProgram: outputTokenProgram,
		InputTokenMint:     inputMint,
		OutputTokenMint:    outputMint,
		ObservationState:   core.Pool.ObservationKey,
	}

	return accts, nil
}

func simulateOutputDelta(ctx context.Context, rpc *sdkrpc.Client, user, outputATA solana.PublicKey, initialOutput uint64, instrs ...solana.Instruction) (uint64, error) {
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

func simulateInputConsumed(ctx context.Context, rpc *sdkrpc.Client, user, inputATA solana.PublicKey, initialInput uint64, instrs ...solana.Instruction) (uint64, error) {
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
