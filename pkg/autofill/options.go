package autofill

import (
	"encoding/json"
	"io"

	"github.com/gagliardetto/solana-go"

	"github.com/nicoxiang/raydium-sdk-go/pkg/jito"
)

// Options configures autofill helpers.
type Options struct {
	Overrides           map[string]solana.PublicKey
	Preview             io.Writer
	KnownATAs           []solana.PublicKey // Skip ATA existence check for these addresses
	ExpectedOutput      uint64             // Skip simulation and use this as expected output
	CloseInputATA       bool               // Close input token ATA after swap (default: false)
	CloseOutputATA      bool               // Close output token ATA after swap (default: false)
	JitoTipLamports     uint64             // Jito tip amount in lamports (0 = no tip)
	JitoTipAccount      solana.PublicKey   // Jito tip account (if zero, uses random from predefined list)
	PriorityFeeLamports uint64             // Priority fee total in lamports (simple mode)
	PriorityFeePerCU    uint64             // Priority fee in microLamports per Compute Unit (advanced mode)
	ComputeLimit        uint32             // Compute unit limit (0 = use default 200000)
}

// Option functional option.
type Option func(*Options)

func WithOverrides(m map[string]solana.PublicKey) Option {
	return func(o *Options) { o.Overrides = m }
}

func WithPreview(w io.Writer) Option {
	return func(o *Options) { o.Preview = w }
}

// WithKnownATAs skips ATA existence check for the specified addresses.
func WithKnownATAs(atas ...solana.PublicKey) Option {
	return func(o *Options) { o.KnownATAs = append(o.KnownATAs, atas...) }
}

// WithExpectedOutput skips simulation and uses the provided value as expected output.
func WithExpectedOutput(out uint64) Option {
	return func(o *Options) { o.ExpectedOutput = out }
}

// WithCloseInputATA closes the input token ATA after swap.
func WithCloseInputATA() Option {
	return func(o *Options) { o.CloseInputATA = true }
}

// WithCloseOutputATA closes the output token ATA after swap.
func WithCloseOutputATA() Option {
	return func(o *Options) { o.CloseOutputATA = true }
}

// WithJitoTip adds a Jito tip transfer instruction at the end of the transaction.
func WithJitoTip(tipLamports uint64) Option {
	return func(o *Options) {
		o.JitoTipLamports = tipLamports
		if o.JitoTipAccount.IsZero() {
			o.JitoTipAccount = jito.GetRandomTipAccountLocal()
		}
	}
}

// WithJitoTipAccount specifies a custom Jito tip account.
func WithJitoTipAccount(account solana.PublicKey) Option {
	return func(o *Options) { o.JitoTipAccount = account }
}

// WithPriorityFee sets the total priority fee in lamports (simple mode).
func WithPriorityFee(lamports uint64) Option {
	return func(o *Options) { o.PriorityFeeLamports = lamports }
}

// WithPriorityFeePerCU sets the priority fee in microLamports per Compute Unit (advanced mode).
func WithPriorityFeePerCU(microLamports uint64) Option {
	return func(o *Options) { o.PriorityFeePerCU = microLamports }
}

// WithComputeLimit sets the compute unit limit for the transaction.
func WithComputeLimit(units uint32) Option {
	return func(o *Options) { o.ComputeLimit = units }
}

// MergeOverridesFromJSON merges base58 pubkeys from JSON blob into map.
func MergeOverridesFromJSON(dst map[string]solana.PublicKey, jsonBytes []byte) (map[string]solana.PublicKey, error) {
	if dst == nil {
		dst = make(map[string]solana.PublicKey)
	}
	var m map[string]string
	if err := json.Unmarshal(jsonBytes, &m); err != nil {
		return nil, err
	}
	for k, v := range m {
		pk, err := solana.PublicKeyFromBase58(v)
		if err != nil {
			return nil, err
		}
		dst[k] = pk
	}
	return dst, nil
}
