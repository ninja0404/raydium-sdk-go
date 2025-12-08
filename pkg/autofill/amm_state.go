package autofill

import (
	"encoding/binary"
	"fmt"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
)

// ammPoolState represents the state of a Raydium AMM V4 pool.
type ammPoolState struct {
	Status                 uint64           `bin:"status"`
	Nonce                  uint64           `bin:"nonce"`
	OrderNum               uint64           `bin:"orderNum"`
	Depth                  uint64           `bin:"depth"`
	CoinDecimals           uint64           `bin:"coinDecimals"`
	PcDecimals             uint64           `bin:"pcDecimals"`
	State                  uint64           `bin:"state"`
	ResetFlag              uint64           `bin:"resetFlag"`
	MinSize                uint64           `bin:"minSize"`
	VolMaxCutRatio         uint64           `bin:"volMaxCutRatio"`
	AmountWaveRatio        uint64           `bin:"amountWaveRatio"`
	CoinLotSize            uint64           `bin:"coinLotSize"`
	PcLotSize              uint64           `bin:"pcLotSize"`
	MinPriceMultiplier     uint64           `bin:"minPriceMultiplier"`
	MaxPriceMultiplier     uint64           `bin:"maxPriceMultiplier"`
	SystemDecimalsValue    uint64           `bin:"systemDecimalsValue"`
	MinSeparateNumerator   uint64           `bin:"minSeparateNumerator"`
	MinSeparateDenominator uint64           `bin:"minSeparateDenominator"`
	TradeFeeNumerator      uint64           `bin:"tradeFeeNumerator"`
	TradeFeeDenominator    uint64           `bin:"tradeFeeDenominator"`
	PnlNumerator           uint64           `bin:"pnlNumerator"`
	PnlDenominator         uint64           `bin:"pnlDenominator"`
	SwapFeeNumerator       uint64           `bin:"swapFeeNumerator"`
	SwapFeeDenominator     uint64           `bin:"swapFeeDenominator"`
	NeedTakePnlCoin        uint64           `bin:"needTakePnlCoin"`
	NeedTakePnlPc          uint64           `bin:"needTakePnlPc"`
	TotalPnlPc             uint64           `bin:"totalPnlPc"`
	TotalPnlCoin           uint64           `bin:"totalPnlCoin"`
	PoolOpenTime           uint64           `bin:"poolOpenTime"`
	PunishPcAmount         uint64           `bin:"punishPcAmount"`
	PunishCoinAmount       uint64           `bin:"punishCoinAmount"`
	OrderbookToInitTime    uint64           `bin:"orderbookToInitTime"`
	SwapCoinInAmount       bin.Uint128      `bin:"swapCoinInAmount"`
	SwapPcOutAmount        bin.Uint128      `bin:"swapPcOutAmount"`
	SwapCoin2PcFee         uint64           `bin:"swapCoin2PcFee"`
	SwapPcInAmount         bin.Uint128      `bin:"swapPcInAmount"`
	SwapCoinOutAmount      bin.Uint128      `bin:"swapCoinOutAmount"`
	SwapPc2CoinFee         uint64           `bin:"swapPc2CoinFee"`
	PoolCoinTokenAccount   solana.PublicKey `bin:"poolCoinTokenAccount"`
	PoolPcTokenAccount     solana.PublicKey `bin:"poolPcTokenAccount"`
	CoinMintAddress        solana.PublicKey `bin:"coinMintAddress"`
	PcMintAddress          solana.PublicKey `bin:"pcMintAddress"`
	LpMintAddress          solana.PublicKey `bin:"lpMintAddress"`
	AmmOpenOrders          solana.PublicKey `bin:"ammOpenOrders"`
	SerumMarket            solana.PublicKey `bin:"serumMarket"`
	SerumProgramId         solana.PublicKey `bin:"serumProgramId"`
	AmmTargetOrders        solana.PublicKey `bin:"ammTargetOrders"`
	PoolWithdrawQueue      solana.PublicKey `bin:"poolWithdrawQueue"`
	PoolTempLpTokenAccount solana.PublicKey `bin:"poolTempLpTokenAccount"`
	AmmOwner               solana.PublicKey `bin:"ammOwner"`
	PnlOwner               solana.PublicKey `bin:"pnlOwner"`
}

func (a *ammPoolState) Unmarshal(data []byte) error {
	if len(data) < 752 {
		return fmt.Errorf("ammPoolState: data too short (%d < 752)", len(data))
	}
	dec := bin.NewBorshDecoder(data)
	return dec.Decode(a)
}

// serumMarketState represents the state of a Serum/OpenBook market.
type serumMarketState struct {
	AccountFlags           uint64
	OwnAddress             solana.PublicKey
	VaultSignerNonce       uint64
	BaseMint               solana.PublicKey
	QuoteMint              solana.PublicKey
	BaseVault              solana.PublicKey
	BaseDepositsTotal      uint64
	BaseFeesAccrued        uint64
	QuoteVault             solana.PublicKey
	QuoteDepositsTotal     uint64
	QuoteFeesAccrued       uint64
	QuoteDustThreshold     uint64
	RequestQueue           solana.PublicKey
	EventQueue             solana.PublicKey
	Bids                   solana.PublicKey
	Asks                   solana.PublicKey
	BaseLotSize            uint64
	QuoteLotSize           uint64
	FeeRateBps             uint64
	ReferrerRebatesAccrued uint64
}

func unmarshalSerumMarket(data []byte) (*serumMarketState, error) {
	if len(data) < 388 {
		return nil, fmt.Errorf("serumMarket: data too short (%d < 388)", len(data))
	}

	offset := 5 // skip padding

	accountFlags := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	ownAddress := solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32

	vaultSignerNonce := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	baseMint := solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32

	quoteMint := solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32

	baseVault := solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32

	baseDepositsTotal := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	baseFeesAccrued := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	quoteVault := solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32

	quoteDepositsTotal := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	quoteFeesAccrued := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	quoteDustThreshold := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	requestQueue := solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32

	eventQueue := solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32

	bids := solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32

	asks := solana.PublicKeyFromBytes(data[offset : offset+32])
	offset += 32

	baseLotSize := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	quoteLotSize := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	feeRateBps := binary.LittleEndian.Uint64(data[offset : offset+8])
	offset += 8

	referrerRebatesAccrued := binary.LittleEndian.Uint64(data[offset : offset+8])

	return &serumMarketState{
		AccountFlags:           accountFlags,
		OwnAddress:             ownAddress,
		VaultSignerNonce:       vaultSignerNonce,
		BaseMint:               baseMint,
		QuoteMint:              quoteMint,
		BaseVault:              baseVault,
		BaseDepositsTotal:      baseDepositsTotal,
		BaseFeesAccrued:        baseFeesAccrued,
		QuoteVault:             quoteVault,
		QuoteDepositsTotal:     quoteDepositsTotal,
		QuoteFeesAccrued:       quoteFeesAccrued,
		QuoteDustThreshold:     quoteDustThreshold,
		RequestQueue:           requestQueue,
		EventQueue:             eventQueue,
		Bids:                   bids,
		Asks:                   asks,
		BaseLotSize:            baseLotSize,
		QuoteLotSize:           quoteLotSize,
		FeeRateBps:             feeRateBps,
		ReferrerRebatesAccrued: referrerRebatesAccrued,
	}, nil
}
