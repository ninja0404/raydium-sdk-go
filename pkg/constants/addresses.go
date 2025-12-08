package constants

import "github.com/gagliardetto/solana-go"

// Well-known program IDs
var (
	// SPL Programs
	SystemProgramID          = solana.SystemProgramID
	TokenProgramID           = solana.TokenProgramID
	Token2022ProgramID       = solana.MustPublicKeyFromBase58("TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb")
	AssociatedTokenProgramID = solana.SPLAssociatedTokenAccountProgramID
	SysvarRentProgramID      = solana.SysVarRentPubkey
	MetadataProgramID        = solana.MustPublicKeyFromBase58("metaqbxxUerdq28cj1RbAWkYQm3ybzjb6a8bt518x1s")
	MemoProgram              = solana.MustPublicKeyFromBase58("MemoSq4gqABAXKb96qnH8TysNcWxMyWCqXgDLGmfcHr")

	// Raydium Programs
	RaydiumCpmmProgramID      = solana.MustPublicKeyFromBase58("CPMMoo8L3F4NbTegBCKVNunggL7H1ZpdTHKxQB5qKP1C")
	RaydiumClmmProgramID      = solana.MustPublicKeyFromBase58("CAMMCzo5YL8w4VFF8KVHrK22GGUsp5VTaW7grrKgrWqK")
	RaydiumAmmProgramID       = solana.MustPublicKeyFromBase58("675kPX9MHTjS2zt1qfr1NYHuzeLXfQM9H24wFSUt1Mp8")
	RaydiumLaunchpadProgramID = solana.MustPublicKeyFromBase58("LanMV9sAd7wArD4vJFi2qDdfnVhFxYSUg6eADduJ3uj")
)

// Mainnet well-known accounts
var (
	// WSOL (Native Mint)
	WSOLMint = solana.WrappedSol

	// CPMM create pool fee recipient
	CpmmCreatePoolFee = solana.MustPublicKeyFromBase58("DNXgeM9EiiaAbaWvwjHj9fQQLAX5ZsfHyvmYUNRAdNC8")

	// AMM V4 global authority - shared by all AMM V4 pools
	RaydiumAmmAuthority = solana.MustPublicKeyFromBase58("5Q544fKrFoe6tsEbD7S8EmxGTJYAKtTVhAW5Q5pge4j1")
)

// PDA seeds
const (
	// CPMM seeds
	SeedCpmmAuthority   = "vault_and_lp_mint_auth_seed"
	SeedCpmmPoolLpMint  = "pool_lp_mint"
	SeedCpmmPoolVault   = "pool_vault"
	SeedCpmmAmmConfig   = "amm_config"
	SeedCpmmObservation = "observation"

	// CLMM seeds
	SeedClmmPosition         = "position"
	SeedClmmTickArray        = "tick_array"
	SeedClmmPoolState        = "pool"
	SeedClmmProtocolPosition = "protocol_position"

	// Launchpad seeds
	SeedLaunchpadAuthority      = "vault_auth_seed"
	SeedLaunchpadEventAuthority = "__event_authority"
)
