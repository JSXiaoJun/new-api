package usdt

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// MigratedChain describes one EVM network carried over to its v2 identifier.
type MigratedChain struct {
	Old          string `json:"old"`
	New          string `json:"new"`
	OldAddresses int64  `json:"old_addresses"`
	NewAddresses int64  `json:"new_addresses"`
	NewlyIssued  int    `json:"newly_issued"`
}

// MigrationResult is what MigrateEvmAddresses did. It is safe to run again:
// existing v2 addresses are kept and missing ones are issued.
type MigrationResult struct {
	Factory     string          `json:"factory"`
	Chains      []MigratedChain `json:"chains"`
	NewlyIssued int             `json:"newly_issued"`
}

func persistUsdtChains(setting operation_setting.UsdtSetting) error {
	chainsJSON, err := common.Marshal(setting.Chains)
	if err != nil {
		return err
	}
	return model.UpdateOptionsBulk(map[string]string{"usdt_setting.chains": string(chainsJSON)})
}

// MigrateEvmAddresses moves BSC, Arbitrum and Polygon users to the new
// address generation backed by the given DepositFactory. The original chain
// identifiers stay verified and watched: their old addresses, factory,
// configuration and scanner state are untouched so funds sent to a saved old
// address are still verified, credited and swept. The v2 chains are the ones
// shown to users from then on.
//
// The new factory is verified on all three networks before any chain is
// switched. A validation or verification failure leaves every original chain
// exactly as it was. The operation is idempotent: a retry reuses a verified
// v2 factory and issues only missing addresses.
func MigrateEvmAddresses(ctx context.Context, factoryAddress string) (MigrationResult, error) {
	return migrateEvmAddresses(ctx, factoryAddress, VerifyFactory)
}

// verifyFactoryFunc lets the migration tests exercise the switch and address
// issuance without an on-chain factory; production always passes VerifyFactory.
type verifyFactoryFunc func(context.Context, string, string) (FactoryCheck, error)

func migrateEvmAddresses(ctx context.Context, factoryAddress string, verify verifyFactoryFunc) (MigrationResult, error) {
	factory, err := ParseHex20(factoryAddress)
	if err != nil || factory == ([20]byte{}) {
		return MigrationResult{}, errors.New("invalid new factory address")
	}
	normalized := Hex20(factory)

	settingsMu.Lock()
	defer settingsMu.Unlock()

	setting := operation_setting.GetUsdtSetting()
	counts, err := model.CountUsdtDepositAddresses()
	if err != nil {
		return MigrationResult{}, err
	}

	// Refuse to take over a v2 network that already issued addresses from a
	// different factory: that would strand those addresses.
	for _, pair := range evmChainUpgrades {
		oldCfg := setting.Chains[pair.Old]
		if oldCfg.FactoryAddress != "" && strings.EqualFold(oldCfg.FactoryAddress, normalized) {
			return MigrationResult{}, fmt.Errorf("new factory %s is still the factory of %s", normalized, pair.Old)
		}
		cfg := setting.Chains[pair.New]
		if counts[pair.New] > 0 && (!cfg.Verified || !strings.EqualFold(cfg.FactoryAddress, normalized)) {
			return MigrationResult{}, fmt.Errorf("%s already has addresses from a different factory", pair.New)
		}
		if cfg.Verified && !strings.EqualFold(cfg.FactoryAddress, normalized) {
			return MigrationResult{}, fmt.Errorf("%s is already verified with a different factory", pair.New)
		}
	}

	// Stage each v2 chain with the original chain's verification nodes and
	// settings, plus the new factory. They stay hidden and unverified until
	// all three factories pass verification.
	staged := false
	for _, pair := range evmChainUpgrades {
		oldCfg := setting.Chains[pair.Old]
		newCfg := setting.Chains[pair.New]
		if newCfg.Verified && strings.EqualFold(newCfg.FactoryAddress, normalized) {
			continue
		}
		nodes := append([]operation_setting.UsdtRPCNode(nil), chainNodes(oldCfg)...)
		cfg := oldCfg
		cfg.RPCNodes = nodes
		cfg.RPCURL, cfg.SecondaryRPCURL = legacySlots(nodes)
		cfg.FactoryAddress = normalized
		cfg.ImplementationAddress = ""
		cfg.Verified = false
		cfg.Enabled = false
		setting.Chains[pair.New] = cfg
		staged = true
	}
	if staged {
		if err := persistUsdtChains(setting); err != nil {
			return MigrationResult{}, fmt.Errorf("save staged networks: %w", err)
		}
	}

	checks := make(map[string]FactoryCheck, len(evmChainUpgrades))
	for _, pair := range evmChainUpgrades {
		newCfg := setting.Chains[pair.New]
		if newCfg.Verified && strings.EqualFold(newCfg.FactoryAddress, normalized) {
			continue
		}
		check, err := verify(ctx, pair.New, normalized)
		if err != nil {
			return MigrationResult{}, fmt.Errorf("verify factory on %s: %w", pair.New, err)
		}
		checks[pair.New] = check
	}

	// Every network verified: switch users to the v2 identifiers while keeping
	// the original networks verified and scanned for saved old addresses.
	for _, pair := range evmChainUpgrades {
		oldCfg := setting.Chains[pair.Old]
		newCfg := setting.Chains[pair.New]
		if check, ok := checks[pair.New]; ok {
			newCfg.ImplementationAddress = Hex20(check.Implementation)
			newCfg.Verified = true
			newCfg.Enabled = oldCfg.Enabled
		} else if oldCfg.Enabled {
			newCfg.Enabled = true
		}
		oldCfg.Enabled = false
		setting.Chains[pair.Old] = oldCfg
		setting.Chains[pair.New] = newCfg
	}
	if err := persistUsdtChains(setting); err != nil {
		return MigrationResult{}, fmt.Errorf("save migrated networks: %w", err)
	}

	result := MigrationResult{Factory: normalized}
	for _, pair := range evmChainUpgrades {
		rows, err := model.ListUsdtDepositAddressesByChain(pair.Old)
		if err != nil {
			return result, err
		}
		newCfg := setting.Chains[pair.New]
		newChain, ok := LookupChain(pair.New)
		if !ok {
			return result, fmt.Errorf("unknown network %s", pair.New)
		}
		newFactory, err := ParseHex20(newCfg.FactoryAddress)
		if err != nil {
			return result, fmt.Errorf("%s factory: %w", pair.New, err)
		}
		implementation, err := ParseHex20(newCfg.ImplementationAddress)
		if err != nil {
			return result, fmt.Errorf("%s implementation: %w", pair.New, err)
		}
		issued := 0
		for _, row := range rows {
			existing, err := model.GetUsdtDepositAddress(row.UserId, pair.New)
			if err != nil {
				return result, err
			}
			if existing != nil {
				continue
			}
			salt, err := ParseHex32(row.Salt)
			if err != nil {
				return result, fmt.Errorf("address %d has an invalid salt", row.Id)
			}
			wallet := WalletAddress(newChain.Create2Prefix, newFactory, implementation, salt)
			if _, err := model.CreateUsdtDepositAddress(&model.UsdtDepositAddress{
				UserId: row.UserId, Chain: pair.New, Address: Hex20(wallet), Salt: Hex32(salt),
			}); err != nil {
				return result, fmt.Errorf("issue address for user %d on %s: %w", row.UserId, pair.New, err)
			}
			issued++
		}
		newCount, err := model.CountUsdtDepositAddressesForChain(pair.New)
		if err != nil {
			return result, err
		}
		result.Chains = append(result.Chains, MigratedChain{
			Old: pair.Old, New: pair.New, OldAddresses: int64(len(rows)),
			NewAddresses: newCount, NewlyIssued: issued,
		})
		result.NewlyIssued += issued
	}
	return result, nil
}
