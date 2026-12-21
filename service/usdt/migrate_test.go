package usdt

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const migrationTestSecret = "0x0101010101010101010101010101010101010101010101010101010101010101"

func configureMigrationChains(t *testing.T, polygonNodes ...string) {
	t.Helper()
	chains := map[string]operation_setting.UsdtChainSetting{}
	for i, pair := range evmChainUpgrades {
		firstURL := fmt.Sprintf("http://127.0.0.1:%d", 20000+i*2)
		secondURL := fmt.Sprintf("http://127.0.0.1:%d", 20001+i*2)
		if pair.Old == operation_setting.UsdtChainPolygon && len(polygonNodes) == 2 {
			firstURL, secondURL = polygonNodes[0], polygonNodes[1]
		}
		chains[pair.Old] = operation_setting.UsdtChainSetting{
			Enabled:               true,
			FactoryAddress:        testFactory,
			ImplementationAddress: testImpl,
			Verified:              true,
			RPCNodes: []operation_setting.UsdtRPCNode{
				{ID: fmt.Sprintf("old-%d-a", i), Name: "node a", Provider: fmt.Sprintf("provider-%d-a", i), URL: firstURL, Priority: 10, Enabled: true},
				{ID: fmt.Sprintf("old-%d-b", i), Name: "node b", Provider: fmt.Sprintf("provider-%d-b", i), URL: secondURL, Priority: 20, Enabled: true},
			},
			Finality:       operation_setting.UsdtFinalityFinalized,
			Confirmations:  1,
			MinAmount:      1,
			SweepThreshold: 1,
		}
	}
	raw, err := common.Marshal(chains)
	require.NoError(t, err)
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("usdt_setting"), map[string]string{
		"enabled": "true", "chains": string(raw), "rate_mode": "fixed", "fixed_rate": "1",
		"salt_secret": migrationTestSecret,
	}))
	chainIDCache.Clear()
	healthStore.Clear()
	conflictHolds.Clear()
	strainedAt.Clear()
}

func clearMigrationTestAddresses(userIDs ...int) {
	for _, pair := range evmChainUpgrades {
		model.DB.Where("chain = ?", pair.New).Delete(&model.UsdtDepositAddress{})
	}
	if len(userIDs) > 0 {
		model.DB.Where("user_id IN ?", userIDs).Delete(&model.UsdtDepositAddress{})
	}
}

func migrationVerifyStub(t *testing.T, calls *[]string, failOn string) verifyFactoryFunc {
	t.Helper()
	return func(_ context.Context, chainID, factory string) (FactoryCheck, error) {
		*calls = append(*calls, chainID)
		if chainID == failOn {
			return FactoryCheck{}, errors.New("provider refused the check")
		}
		if !strings.EqualFold(factory, migrationNewFactory) {
			return FactoryCheck{}, fmt.Errorf("unexpected factory %s", factory)
		}
		// The real verifier reads the staged chain configuration from the
		// settings repository, so it must already be visible before verify.
		staged := operation_setting.GetUsdtSetting().Chains[chainID]
		if !strings.EqualFold(staged.FactoryAddress, factory) {
			return FactoryCheck{}, fmt.Errorf("staged factory %q is not visible for %s", staged.FactoryAddress, chainID)
		}
		if staged.Verified {
			return FactoryCheck{}, fmt.Errorf("new factory for %s must not be marked verified before verification", chainID)
		}
		if len(staged.RPCNodes) < 2 {
			return FactoryCheck{}, fmt.Errorf("staged nodes for %s were not copied", chainID)
		}
		return FactoryCheck{
			Implementation: mustHex20(migrationNewImpl),
			Destination:    mustHex20("0xdddddddddddddddddddddddddddddddddddddddd"),
		}, nil
	}
}

const (
	migrationNewFactory = "0x8888888888888888888888888888888888888888"
	migrationNewImpl    = "0x9999999999999999999999999999999999999999"
)

func TestMigrateEvmAddressesKeepsOldAddressesAndIssuesNewOnes(t *testing.T) {
	clearMigrationTestAddresses(9101, 9102, 9103, 9104, 9105)
	t.Cleanup(func() { clearMigrationTestAddresses(9101, 9102, 9103, 9104, 9105) })
	configureMigrationChains(t)

	users := map[string]int{
		operation_setting.UsdtChainBSC:      9101,
		operation_setting.UsdtChainArbitrum: 9102,
		operation_setting.UsdtChainPolygon:  9103,
	}
	oldAddresses := map[string][20]byte{}
	for oldID, userID := range users {
		addr, err := EnsureUserAddress(oldID, userID)
		require.NoError(t, err)
		oldAddresses[oldID] = mustHex20(addr)
	}

	var calls []string
	result, err := migrateEvmAddresses(context.Background(), migrationNewFactory, migrationVerifyStub(t, &calls, ""))
	require.NoError(t, err)
	assert.Equal(t, []string{"bsc_v2", "arbitrum_v2", "polygon_v2"}, calls)
	assert.Equal(t, migrationNewFactory, result.Factory)
	assert.GreaterOrEqual(t, result.NewlyIssued, 3)
	require.Len(t, result.Chains, 3)

	setting := operation_setting.GetUsdtSetting()
	secret, err := ParseHex32(migrationTestSecret)
	require.NoError(t, err)
	newFactory, newImpl := mustHex20(migrationNewFactory), mustHex20(migrationNewImpl)

	for _, pair := range evmChainUpgrades {
		oldCfg, newCfg := setting.Chains[pair.Old], setting.Chains[pair.New]
		assert.False(t, oldCfg.Enabled, "the old network is hidden from users: %s", pair.Old)
		assert.True(t, oldCfg.Verified, "the old network keeps verifying saved addresses: %s", pair.Old)
		assert.Equal(t, testFactory, oldCfg.FactoryAddress)
		assert.Equal(t, testImpl, oldCfg.ImplementationAddress)

		assert.True(t, newCfg.Enabled, "the new network is shown to users: %s", pair.New)
		assert.True(t, newCfg.Verified)
		assert.Equal(t, migrationNewFactory, newCfg.FactoryAddress)
		assert.Equal(t, migrationNewImpl, newCfg.ImplementationAddress)
		require.Len(t, newCfg.RPCNodes, 2, "verification nodes are copied, not shared state")
		assert.Equal(t, oldCfg.RPCNodes[0].URL, newCfg.RPCNodes[0].URL)

		userID := users[pair.Old]
		oldRow, err := model.GetUsdtDepositAddress(userID, pair.Old)
		require.NoError(t, err)
		require.NotNil(t, oldRow, "the old address row must remain")
		assert.Equal(t, Hex20(oldAddresses[pair.Old]), oldRow.Address)

		newRow, err := model.GetUsdtDepositAddress(userID, pair.New)
		require.NoError(t, err)
		require.NotNil(t, newRow, "the existing user must get a new address")
		expected := WalletAddress(0xff, newFactory, newImpl, Salt(secret, userID))
		assert.Equal(t, Hex20(expected), newRow.Address)
		assert.Equal(t, oldRow.Salt, newRow.Salt, "the same per-user salt is preserved")

		// The saved old address still resolves to its owner.
		found, err := model.FindUsdtDepositAddress(pair.Old, oldRow.Address)
		require.NoError(t, err)
		require.NotNil(t, found)
		assert.Equal(t, userID, found.UserId)
	}

	// The scanner must still watch the old networks and also receive the new ones.
	state, err := BuildScannerState(0, 5000)
	require.NoError(t, err)
	scannerChains := map[string]ScannerChain{}
	for _, c := range state.Chains {
		scannerChains[c.ID] = c
	}
	for _, pair := range evmChainUpgrades {
		oldChain, ok := scannerChains[pair.Old]
		require.True(t, ok, "old scanner chain %s", pair.Old)
		assert.Equal(t, testFactory, oldChain.Factory)
		newChain, ok := scannerChains[pair.New]
		require.True(t, ok, "new scanner chain %s", pair.New)
		assert.Equal(t, migrationNewFactory, newChain.Factory)
		assert.Equal(t, migrationNewImpl, newChain.Implementation)
	}
	seenOld, seenNew := false, false
	for _, a := range state.Addresses {
		if a.Chain == operation_setting.UsdtChainPolygon && a.Address == Hex20(oldAddresses[operation_setting.UsdtChainPolygon]) {
			seenOld = true
		}
		if a.Chain == operation_setting.UsdtChainPolygonV2 &&
			a.Address == Hex20(WalletAddress(0xff, newFactory, newImpl, Salt(secret, 9103))) {
			seenNew = true
		}
	}
	assert.True(t, seenOld, "old address remains on the scanner watchlist")
	assert.True(t, seenNew, "new address is on the scanner watchlist")

	view, err := SettingsForAdmin()
	require.NoError(t, err)
	legacy := map[string]bool{}
	for _, c := range view.Chains {
		legacy[c.ID] = c.Legacy
	}
	for _, pair := range evmChainUpgrades {
		assert.True(t, legacy[pair.Old], "legacy badge for %s", pair.Old)
		assert.False(t, legacy[pair.New], "new network is not legacy: %s", pair.New)
	}

	// The legacy network cannot be shown to users again.
	enable := true
	err = UpdateSettings(SettingsPatch{Chains: map[string]ChainPatch{
		operation_setting.UsdtChainPolygon: {Enabled: &enable},
	}})
	require.Error(t, err)
	assert.False(t, operation_setting.GetUsdtSetting().Chains[operation_setting.UsdtChainPolygon].Enabled)

	// A user without an old address gets a v2 address on first request.
	newAddr, err := EnsureUserAddress(operation_setting.UsdtChainPolygonV2, 9104)
	require.NoError(t, err)
	assert.Equal(t, Hex20(WalletAddress(0xff, newFactory, newImpl, Salt(secret, 9104))), newAddr)

	// Re-running is idempotent: existing v2 addresses are kept, verification
	// is not repeated and no second address row is created.
	countBefore, err := model.CountUsdtDepositAddressesForChain(operation_setting.UsdtChainPolygonV2)
	require.NoError(t, err)
	callsBefore := len(calls)
	again, err := migrateEvmAddresses(context.Background(), migrationNewFactory, migrationVerifyStub(t, &calls, ""))
	require.NoError(t, err)
	assert.Equal(t, callsBefore, len(calls), "already verified v2 factories are not re-verified")
	assert.Zero(t, again.NewlyIssued)
	countAfter, err := model.CountUsdtDepositAddressesForChain(operation_setting.UsdtChainPolygonV2)
	require.NoError(t, err)
	assert.Equal(t, countBefore, countAfter)
}

func TestMigrateEvmAddressesVerificationFailureChangesNothingVisible(t *testing.T) {
	users := []int{9201, 9202, 9203}
	clearMigrationTestAddresses(users...)
	t.Cleanup(func() { clearMigrationTestAddresses(users...) })
	configureMigrationChains(t)

	oldAddr, err := EnsureUserAddress(operation_setting.UsdtChainPolygon, 9201)
	require.NoError(t, err)

	var calls []string
	_, err = migrateEvmAddresses(context.Background(), migrationNewFactory, migrationVerifyStub(t, &calls, operation_setting.UsdtChainArbitrumV2))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "arbitrum_v2")

	setting := operation_setting.GetUsdtSetting()
	for _, pair := range evmChainUpgrades {
		oldCfg, newCfg := setting.Chains[pair.Old], setting.Chains[pair.New]
		assert.True(t, oldCfg.Enabled, "old network remains visible on failure: %s", pair.Old)
		assert.True(t, oldCfg.Verified)
		assert.Equal(t, testFactory, oldCfg.FactoryAddress)
		assert.False(t, newCfg.Enabled, "new network stays hidden on failure: %s", pair.New)
		assert.False(t, newCfg.Verified, "new network stays unverified on failure: %s", pair.New)
	}
	for _, pair := range evmChainUpgrades {
		rows, err := model.ListUsdtDepositAddressesByChain(pair.New)
		require.NoError(t, err)
		assert.Empty(t, rows, "no new address is issued before all factories verify")
	}
	still, err := model.FindUsdtDepositAddress(operation_setting.UsdtChainPolygon, oldAddr)
	require.NoError(t, err)
	require.NotNil(t, still)
	assert.Equal(t, 9201, still.UserId)

	// Retry after the RPC recovers.
	_, err = migrateEvmAddresses(context.Background(), migrationNewFactory, migrationVerifyStub(t, &calls, ""))
	require.NoError(t, err)
	setting = operation_setting.GetUsdtSetting()
	for _, pair := range evmChainUpgrades {
		assert.False(t, setting.Chains[pair.Old].Enabled)
		assert.True(t, setting.Chains[pair.New].Enabled)
		assert.True(t, setting.Chains[pair.New].Verified)
	}
	newRow, err := model.GetUsdtDepositAddress(9201, operation_setting.UsdtChainPolygonV2)
	require.NoError(t, err)
	require.NotNil(t, newRow)
}

func TestMigrateEvmAddressesRefusesTheOldFactory(t *testing.T) {
	configureMigrationChains(t)
	calls := []string{}
	_, err := migrateEvmAddresses(context.Background(), testFactory, migrationVerifyStub(t, &calls, ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "still the factory")
	assert.Empty(t, calls)
}

func TestMigrateEvmAddressesRefusesADifferentVerifiedFactory(t *testing.T) {
	clearMigrationTestAddresses(9301)
	configureMigrationChains(t)
	_, err := EnsureUserAddress(operation_setting.UsdtChainBSC, 9301)
	require.NoError(t, err)
	// Simulate an already-migrated v2 network with a different factory.
	allChains := operation_setting.GetUsdtSetting().Chains
	bscV2 := allChains[operation_setting.UsdtChainBSCV2]
	bscV2.Verified = true
	bscV2.FactoryAddress = "0x7777777777777777777777777777777777777777"
	allChains[operation_setting.UsdtChainBSCV2] = bscV2
	raw, err := common.Marshal(allChains)
	require.NoError(t, err)
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("usdt_setting"), map[string]string{"chains": string(raw)}))
	chainIDCache.Clear()

	calls := []string{}
	_, err = migrateEvmAddresses(context.Background(), migrationNewFactory, migrationVerifyStub(t, &calls, ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "different factory")
	assert.Empty(t, calls)
	t.Cleanup(func() { clearMigrationTestAddresses(9301) })
}

func TestOldAndNewAddressesRemainCreditableAfterMigration(t *testing.T) {
	fake, primary, secondary := newFakePolygon(t)
	clearMigrationTestAddresses(9501)
	t.Cleanup(func() { clearMigrationTestAddresses(9501) })
	configureMigrationChains(t, primary, secondary)
	require.NoError(t, model.DB.Create(&model.User{
		Id: 9501, Username: "usdt-migrated-owner", AffCode: "aff9501", Status: common.UserStatusEnabled,
	}).Error)

	oldAddr, err := EnsureUserAddress(operation_setting.UsdtChainPolygon, 9501)
	require.NoError(t, err)
	calls := []string{}
	_, err = migrateEvmAddresses(context.Background(), migrationNewFactory, migrationVerifyStub(t, &calls, ""))
	require.NoError(t, err)
	newRow, err := model.GetUsdtDepositAddress(9501, operation_setting.UsdtChainPolygonV2)
	require.NoError(t, err)
	require.NotNil(t, newRow)
	assert.NotEqual(t, oldAddr, newRow.Address)

	polygon, _ := LookupChain(operation_setting.UsdtChainPolygon)
	from := mustHex20("0x00000000000000000000000000000000000000aa")
	fake.hashes[100] = "0xblock100"
	fake.hashes[101] = "0xblock101"
	fake.receipts[txHash(9501)] = receipt("0x1", 100, "0xblock100",
		transferLog(polygon.USDT, from, mustHex20(oldAddr), big.NewInt(2_000_000), 0))
	fake.receipts[txHash(9502)] = receipt("0x1", 100, "0xblock100",
		transferLog(polygon.USDT, from, mustHex20(newRow.Address), big.NewInt(3_000_000), 0))

	// A deposit to the saved old address is still credited.
	outcomes, err := ProcessTransaction(context.Background(), operation_setting.UsdtChainPolygon, txHash(9501), -1, 0, model.UsdtDepositSourceScan, "", false)
	require.NoError(t, err)
	require.Len(t, outcomes, 1)
	assert.Equal(t, model.UsdtDepositCredited, outcomes[0].Status)
	assert.Equal(t, 9501, outcomes[0].UserId)

	// A deposit to the new address is credited too.
	outcomes, err = ProcessTransaction(context.Background(), operation_setting.UsdtChainPolygonV2, txHash(9502), -1, 0, model.UsdtDepositSourceScan, "", false)
	require.NoError(t, err)
	require.Len(t, outcomes, 1)
	assert.Equal(t, model.UsdtDepositCredited, outcomes[0].Status)
	assert.Equal(t, 9501, outcomes[0].UserId)

	assert.Equal(t, int(5*common.QuotaPerUnit), userQuota(t, 9501))
}
