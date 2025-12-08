SHELL := /bin/sh

.PHONY: gen gen-cpmm gen-clmm gen-amm gen-launchpad tidy clean

# Generate all program code
gen: gen-cpmm gen-clmm gen-amm gen-launchpad

# Generate CPMM program code (new IDL format)
gen-cpmm:
	go run ./internal/gen --idl idl/raydium_cpmm.json --pkg cpmm --out pkg/program/cpmm

# Generate CLMM program code (new IDL format)
gen-clmm:
	go run ./internal/gen --idl idl/raydium_clmm.json --pkg clmm --out pkg/program/clmm

# Generate AMM program code (legacy IDL format, need to specify program ID)
gen-amm:
	go run ./internal/gen --idl idl/raydium_amm.json --pkg amm --out pkg/program/amm --program-id 675kPX9MHTjS2zt1qfr1NYHuzeLXfQM9H24wFSUt1Mp8

# Generate Launchpad program code (new IDL format, filter core instructions)
gen-launchpad:
	go run ./internal/gen --idl idl/raydium_launchpad.json --pkg launchpad --out pkg/program/launchpad --filter "buy_exact_in,buy_exact_out,sell_exact_in,sell_exact_out"

# Tidy dependencies
tidy:
	go mod tidy

# Clean generated files
clean:
	rm -rf pkg/program/cpmm/*.go
	rm -rf pkg/program/clmm/*.go
	rm -rf pkg/program/amm/*.go
	rm -rf pkg/program/launchpad/*.go

