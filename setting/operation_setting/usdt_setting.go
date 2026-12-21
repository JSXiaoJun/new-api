package operation_setting

import (
	"maps"
	"strings"

	"github.com/QuantumNous/new-api/setting/config"
)

// USDT deposit chain identifiers. The on-chain facts for each (token contract,
// decimals, chain id) live in service/usdt, not in settings.
const (
	UsdtChainBSC      = "bsc"
	UsdtChainArbitrum = "arbitrum"
	UsdtChainPolygon  = "polygon"
	UsdtChainTron     = "tron"

	// The *_v2 identifiers are the second address generation of the EVM
	// networks. They are the same chains and tokens, but new addresses are
	// derived from a rotated DepositFactory. The original identifiers keep
	// their addresses, configuration and scanner watchlist so deposits sent
	// to a saved old address are still verified, credited and swept.
	UsdtChainBSCV2      = "bsc_v2"
	UsdtChainArbitrumV2 = "arbitrum_v2"
	UsdtChainPolygonV2  = "polygon_v2"
)

// UsdtChainOrder is the display order of the supported networks. The *_v2
// networks sit next to their original networks; the originals stop being
// shown to users once their successor is verified.
var UsdtChainOrder = []string{
	UsdtChainBSC, UsdtChainArbitrum, UsdtChainPolygon,
	UsdtChainBSCV2, UsdtChainArbitrumV2, UsdtChainPolygonV2,
	UsdtChainTron,
}

const (
	UsdtFinalityFinalized     = "finalized"
	UsdtFinalitySafe          = "safe"
	UsdtFinalityConfirmations = "confirmations"

	UsdtRateMarket = "market"
	UsdtRateFixed  = "fixed"
	// UsdtRateC2C credits at the CNY price of USDT on the OKX / Binance
	// peer-to-peer markets, divided by the top-up price (Price, CNY per quota
	// unit), so USDT buys as much quota as the same money paid online.
	UsdtRateC2C = "c2c"
)

// UsdtRPCNode is one verification endpoint of a network. URL may carry an API
// key and is never shown back to the browser. Provider is the operator the
// administrator names for a host new-api does not recognize; it can only
// merge endpoints into one provider, never split a known provider in two.
type UsdtRPCNode struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	// ProviderInferred marks a provider taken from the host of a legacy
	// two-slot URL rather than named by the administrator; it still counts,
	// as it did before node lists, and the settings page asks for a review.
	ProviderInferred bool   `json:"provider_inferred"`
	URL              string `json:"url"`
	Priority         int    `json:"priority"`
	Enabled          bool   `json:"enabled"`
}

// UsdtChainSetting is one network's deposit configuration. FactoryAddress and
// ImplementationAddress are 0x-prefixed lowercase hex on every chain,
// including TRON. Verified is set only by the factory check endpoint and is
// cleared whenever the factory changes.
type UsdtChainSetting struct {
	Enabled               bool   `json:"enabled"`
	FactoryAddress        string `json:"factory_address"`
	ImplementationAddress string `json:"implementation_address"`
	Verified              bool   `json:"verified"`
	// RPCNodes is the verification node list. A deposit is credited only when
	// two independent providers from it report exactly the same transfer. Nil
	// means the network still uses the two legacy fields below.
	RPCNodes []UsdtRPCNode `json:"rpc_nodes"`
	// RPCURL and SecondaryRPCURL are the legacy two-slot configuration
	// (comma-separated failover URLs). They are read once to build RPCNodes
	// and rewritten from RPCNodes on every save, so an older build rolled
	// back to still finds two different providers.
	RPCURL          string  `json:"rpc_url"`
	SecondaryRPCURL string  `json:"rpc_url_secondary"`
	Finality        string  `json:"finality"`
	Confirmations   int     `json:"confirmations"`
	MinAmount       float64 `json:"min_amount"`
	SweepThreshold  float64 `json:"sweep_threshold"`
}

// UsdtSetting is managed through the dedicated USDT settings endpoints, never
// the generic option API: the salt secret and a chain's factory are frozen
// once addresses exist, and the generic API cannot enforce that.
type UsdtSetting struct {
	Enabled bool `json:"enabled"`
	// AdminOnly shows USDT deposits to administrators only, for testing a
	// network with real funds before opening it to users.
	AdminOnly bool                        `json:"admin_only"`
	Chains    map[string]UsdtChainSetting `json:"chains"`
	RateMode  string                      `json:"rate_mode"`
	// FixedRate is the USD quota credited per USDT in fixed mode.
	FixedRate float64 `json:"fixed_rate"`
	// SaltSecret derives every deposit address (32-byte hex). Frozen once any
	// address is issued; a change would orphan funds sent to old addresses.
	SaltSecret string `json:"salt_secret"`
	// ScannerSecret signs scanner requests (HMAC-SHA256).
	ScannerSecret string `json:"scanner_secret"`
	// ScannerIPs optionally restricts scanner requests to these client IPs.
	ScannerIPs string `json:"scanner_ips"`
}

func defaultUsdtChains() map[string]UsdtChainSetting {
	return map[string]UsdtChainSetting{
		UsdtChainBSC:        {Finality: UsdtFinalityFinalized, MinAmount: 1, SweepThreshold: 1},
		UsdtChainArbitrum:   {Finality: UsdtFinalitySafe, MinAmount: 1, SweepThreshold: 1},
		UsdtChainPolygon:    {Finality: UsdtFinalityFinalized, MinAmount: 1, SweepThreshold: 1},
		UsdtChainBSCV2:      {Finality: UsdtFinalityFinalized, MinAmount: 1, SweepThreshold: 1},
		UsdtChainArbitrumV2: {Finality: UsdtFinalitySafe, MinAmount: 1, SweepThreshold: 1},
		UsdtChainPolygonV2:  {Finality: UsdtFinalityFinalized, MinAmount: 1, SweepThreshold: 1},
		UsdtChainTron:       {Finality: UsdtFinalityConfirmations, Confirmations: 20, MinAmount: 10, SweepThreshold: 50},
	}
}

var usdtSetting = UsdtSetting{
	AdminOnly: true,
	Chains:    defaultUsdtChains(),
	RateMode:  UsdtRateMarket,
	FixedRate: 1,
}

func init() {
	config.GlobalConfig.Register("usdt_setting", &usdtSetting)
}

// GetUsdtSetting returns a copy that callers may read without racing a
// concurrent settings update. Chains missing from storage get their defaults.
func GetUsdtSetting() UsdtSetting {
	out := usdtSetting
	out.Chains = maps.Clone(defaultUsdtChains())
	maps.Copy(out.Chains, usdtSetting.Chains)
	if out.RateMode != UsdtRateFixed && out.RateMode != UsdtRateC2C {
		out.RateMode = UsdtRateMarket
	}
	return out
}

// IsUsdtSettingOptionKey reports keys owned by the USDT settings endpoints.
func IsUsdtSettingOptionKey(key string) bool {
	return strings.HasPrefix(key, "usdt_setting.")
}
