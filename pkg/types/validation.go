package types

import (
	"github.com/gagliardetto/solana-go"
)

// ValidatePublicKey checks if a public key is valid (non-zero).
func ValidatePublicKey(name string, pk solana.PublicKey) error {
	if pk.IsZero() {
		return NewValidationError(name, "public key is zero")
	}
	return nil
}

// ValidateSlippage checks if slippage is within valid range.
func ValidateSlippage(slippageBps uint64) error {
	if slippageBps > 10000 {
		return ErrInvalidSlippage
	}
	return nil
}

// ValidateAmount checks if amount is greater than 0.
func ValidateAmount(name string, amount uint64) error {
	if amount == 0 {
		return NewValidationError(name, "must be greater than 0")
	}
	return nil
}

// ValidateBuyParams checks buy operation parameters.
func ValidateBuyParams(amountOut, maxIn uint64) error {
	if amountOut == 0 {
		return NewValidationError("amountOut", "must be greater than 0")
	}
	if maxIn == 0 {
		return NewValidationError("maxIn", "must be greater than 0")
	}
	return nil
}

// ValidateSellParams checks sell operation parameters.
func ValidateSellParams(amountIn, minOut uint64) error {
	if amountIn == 0 {
		return NewValidationError("amountIn", "must be greater than 0")
	}
	return nil
}
