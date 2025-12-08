package autofill

import (
	"context"
	"encoding/binary"
	"fmt"
	"reflect"
	"strings"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/programs/system"
	"github.com/gagliardetto/solana-go/programs/token"
	solanarpc "github.com/gagliardetto/solana-go/rpc"

	"github.com/nicoxiang/raydium-sdk-go/pkg/constants"
	sdkrpc "github.com/nicoxiang/raydium-sdk-go/pkg/rpc"
	"github.com/nicoxiang/raydium-sdk-go/pkg/txbuilder"
	"github.com/nicoxiang/raydium-sdk-go/pkg/types"
)

// applyPubkeyOverrides sets exported fields from a map (key: field name or snake_case).
func applyPubkeyOverrides(target interface{}, m map[string]solana.PublicKey) {
	if len(m) == 0 {
		return
	}
	val := reflect.ValueOf(target)
	if val.Kind() != reflect.Ptr {
		panic("target must be pointer to struct")
	}
	val = reflect.Indirect(val)
	if val.Kind() != reflect.Struct {
		panic("target must be struct")
	}
	t := val.Type()
	for i := 0; i < val.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		key := pickKey(field.Name, m)
		if key == "" {
			continue
		}
		if pk, ok := m[key]; ok {
			val.Field(i).Set(reflect.ValueOf(pk))
		}
	}
}

func pickKey(name string, m map[string]solana.PublicKey) string {
	candidates := []string{name, lowerCamel(name), snake(name)}
	for _, k := range candidates {
		if _, ok := m[k]; ok {
			return k
		}
	}
	return ""
}

func lowerCamel(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToLower(name[:1]) + name[1:]
}

func snake(name string) string {
	var parts []string
	cur := ""
	for i, r := range name {
		if i > 0 && r >= 'A' && r <= 'Z' {
			parts = append(parts, strings.ToLower(cur))
			cur = string(r)
		} else {
			cur += string(r)
		}
	}
	if cur != "" {
		parts = append(parts, strings.ToLower(cur))
	}
	return strings.Join(parts, "_")
}

func isZeroPK(pk solana.PublicKey) bool {
	return pk == (solana.PublicKey{})
}

// ataRequest holds parameters for a single ATA ensure check.
type ataRequest struct {
	Payer        solana.PublicKey
	Wallet       solana.PublicKey
	Mint         solana.PublicKey
	TokenProgram solana.PublicKey
	ATAProgram   solana.PublicKey
	ATAAddr      solana.PublicKey // derived
}

// ensureATABatchResult holds both instructions and balances from ATA batch check.
type ensureATABatchResult struct {
	Instructions []solana.Instruction
	Balances     map[string]uint64 // key: ATA address string
}

// ensureATABatch checks multiple ATAs in one batch RPC call and returns create instructions for missing ones.
func ensureATABatch(ctx context.Context, rpc *sdkrpc.Client, requests []ataRequest) ([]solana.Instruction, error) {
	result, err := ensureATABatchWithBalances(ctx, rpc, requests)
	if err != nil {
		return nil, err
	}
	return result.Instructions, nil
}

// ensureATABatchWithBalances checks multiple ATAs and also returns their balances.
func ensureATABatchWithBalances(ctx context.Context, rpc *sdkrpc.Client, requests []ataRequest) (ensureATABatchResult, error) {
	result := ensureATABatchResult{
		Balances: make(map[string]uint64),
	}
	if len(requests) == 0 {
		return result, nil
	}

	// derive ATA addresses
	addrs := make([]solana.PublicKey, len(requests))
	for i := range requests {
		ata, _, err := findATAWithProgram(requests[i].Wallet, requests[i].Mint, requests[i].TokenProgram, requests[i].ATAProgram)
		if err != nil {
			return result, err
		}
		requests[i].ATAAddr = ata
		addrs[i] = ata
	}

	// batch fetch
	amap, err := fetchAccountsBatch(ctx, rpc, addrs...)
	if err != nil {
		return result, err
	}

	// build create instructions for missing ATAs and extract balances
	for _, req := range requests {
		acc := amap[req.ATAAddr.String()]
		if acc != nil && acc.Owner.Equals(req.TokenProgram) {
			// exists - decode balance
			if acc.Data != nil {
				data := acc.Data.GetBinary()
				if len(data) > 0 {
					dec := bin.NewBinDecoder(data)
					var tokAcc token.Account
					if err := dec.Decode(&tokAcc); err == nil {
						result.Balances[req.ATAAddr.String()] = tokAcc.Amount
					}
				}
			}
			continue
		}
		// doesn't exist - create instruction, balance = 0
		result.Balances[req.ATAAddr.String()] = 0
		metas := []*solana.AccountMeta{
			solana.NewAccountMeta(req.Payer, true, true),
			solana.NewAccountMeta(req.ATAAddr, true, false),
			solana.NewAccountMeta(req.Wallet, false, false),
			solana.NewAccountMeta(req.Mint, false, false),
			solana.NewAccountMeta(constants.SystemProgramID, false, false),
			solana.NewAccountMeta(req.TokenProgram, false, false),
		}
		result.Instructions = append(result.Instructions, solana.NewInstruction(req.ATAProgram, metas, nil))
	}
	return result, nil
}

func findATAWithProgram(wallet, mint, tokenProgram, ataProgram solana.PublicKey) (solana.PublicKey, uint8, error) {
	return solana.FindProgramAddress([][]byte{
		wallet[:],
		tokenProgram[:],
		mint[:],
	}, ataProgram)
}

// fetchAccountsBatch pulls multiple accounts in one RPC call.
func fetchAccountsBatch(ctx context.Context, rpc *sdkrpc.Client, addrs ...solana.PublicKey) (map[string]*solanarpc.Account, error) {
	if len(addrs) == 0 {
		return map[string]*solanarpc.Account{}, nil
	}
	keys := make([]string, 0, len(addrs))
	for _, a := range addrs {
		keys = append(keys, a.String())
	}
	res, err := rpc.Raw().GetMultipleAccountsWithOpts(ctx, addrs, &solanarpc.GetMultipleAccountsOpts{
		Commitment: solanarpc.CommitmentConfirmed,
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]*solanarpc.Account, len(addrs))
	for i, v := range res.Value {
		if v == nil {
			continue
		}
		out[keys[i]] = v
	}
	return out, nil
}

// buildWrapWSOL constructs transfer lamports -> ATA + sync_native.
func buildWrapWSOL(payer solana.PublicKey, wsolATA solana.PublicKey, lamports uint64) []solana.Instruction {
	if lamports == 0 {
		return nil
	}
	return []solana.Instruction{
		system.NewTransferInstruction(
			lamports,
			payer,
			wsolATA,
		).Build(),
		token.NewSyncNativeInstruction(wsolATA).Build(),
	}
}

// buildCloseAccount constructs a CloseAccount instruction for any Token Program.
func buildCloseAccount(account, destination, owner, tokenProgram solana.PublicKey) solana.Instruction {
	// CloseAccount instruction discriminator = 9
	data := []byte{9}
	metas := []*solana.AccountMeta{
		solana.NewAccountMeta(account, true, false),     // account to close (writable)
		solana.NewAccountMeta(destination, true, false), // destination for rent (writable)
		solana.NewAccountMeta(owner, false, true),       // owner (signer)
	}
	return solana.NewInstruction(tokenProgram, metas, data)
}

// Compute Budget Program ID
var computeBudgetProgramID = solana.MustPublicKeyFromBase58("ComputeBudget111111111111111111111111111111")

// Default compute unit limit
const defaultComputeLimit uint32 = 200000

// buildComputeBudgetInstructions creates Compute Budget instructions based on options.
func buildComputeBudgetInstructions(options Options) []solana.Instruction {
	var instrs []solana.Instruction

	// Determine compute limit
	computeLimit := options.ComputeLimit
	if computeLimit == 0 {
		computeLimit = defaultComputeLimit
	}

	// Calculate priority fee per CU
	var pricePerCU uint64
	if options.PriorityFeePerCU > 0 {
		pricePerCU = options.PriorityFeePerCU
	} else if options.PriorityFeeLamports > 0 {
		pricePerCU = (options.PriorityFeeLamports * 1_000_000) / uint64(computeLimit)
	}

	// SetComputeUnitLimit instruction (discriminator = 2)
	if options.ComputeLimit > 0 || options.PriorityFeeLamports > 0 {
		data := make([]byte, 5)
		data[0] = 2 // discriminator
		binary.LittleEndian.PutUint32(data[1:], computeLimit)
		instrs = append(instrs, solana.NewInstruction(
			computeBudgetProgramID,
			nil, // no accounts
			data,
		))
	}

	// SetComputeUnitPrice instruction (discriminator = 3)
	if pricePerCU > 0 {
		data := make([]byte, 9)
		data[0] = 3 // discriminator
		binary.LittleEndian.PutUint64(data[1:], pricePerCU)
		instrs = append(instrs, solana.NewInstruction(
			computeBudgetProgramID,
			nil, // no accounts
			data,
		))
	}

	return instrs
}

// prependComputeBudget adds Compute Budget instructions to the beginning of instruction list.
func prependComputeBudget(instrs []solana.Instruction, options Options) []solana.Instruction {
	cbInstrs := buildComputeBudgetInstructions(options)
	if len(cbInstrs) == 0 {
		return instrs
	}
	return append(cbInstrs, instrs...)
}

// finalizeInstructions adds Compute Budget (prepend) and Jito tip (append) instructions.
func finalizeInstructions(instrs []solana.Instruction, from solana.PublicKey, options *Options) []solana.Instruction {
	if options == nil {
		return instrs
	}
	// Prepend Compute Budget instructions
	instrs = prependComputeBudget(instrs, *options)

	// Append Jito tip if configured
	if options.JitoTipLamports > 0 && !options.JitoTipAccount.IsZero() {
		tipIx := system.NewTransferInstruction(options.JitoTipLamports, from, options.JitoTipAccount).Build()
		instrs = append(instrs, tipIx)
	}
	return instrs
}

// applySlippage calculates minimum output with slippage.
func applySlippage(amount uint64, slippageBps uint64) uint64 {
	if slippageBps >= 10_000 {
		return 0
	}
	return amount * (10_000 - slippageBps) / 10_000
}

// applySlippageUp calculates maximum input with slippage.
func applySlippageUp(amount uint64, slippageBps uint64) uint64 {
	if slippageBps >= 10_000 {
		return amount * 2
	}
	return amount * (10_000 + slippageBps) / 10_000
}

// isWSOL checks if the mint is WSOL.
func isWSOL(mint, tokenProgram solana.PublicKey) bool {
	return mint == constants.WSOLMint && tokenProgram == constants.TokenProgramID
}

// fetchMintPrograms fetches the token program for each mint.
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

// simulateOutputDelta simulates a swap and returns the output amount delta.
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

// simulateInputConsumed simulates a swap and returns the input amount consumed.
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
		return 0, fmt.Errorf("simulate tx: input increased (%d -> %d)", initialInput, acc.Amount)
	}
	return initialInput - acc.Amount, nil
}
