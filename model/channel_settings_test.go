package model

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	filterdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestChannelValidateSettingsRejectsInvalidHTTPTransport(t *testing.T) {
	tests := []struct {
		name    string
		setting dto.ChannelSettings
		wantErr string
	}{
		{
			name:    "auto with shards is valid",
			setting: dto.ChannelSettings{HTTPProtocol: "auto", HTTP2ConnectionShards: 4},
		},
		{
			name:    "http1 with shards greater than one rejected",
			setting: dto.ChannelSettings{HTTPProtocol: "http1", HTTP2ConnectionShards: 2},
			wantErr: "http2_connection_shards",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{}
			channel.SetSetting(tt.setting)
			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestChannelValidateSettingsRejectsInvalidClientDisconnectPolicy(t *testing.T) {
	tests := []struct {
		name       string
		mode       string
		maxSeconds int
		wantErr    string
	}{
		{name: "zero keeps the global read time", maxSeconds: 0},
		{name: "the longest allowed read time", maxSeconds: 86400},
		{name: "a negative read time is rejected", maxSeconds: -1, wantErr: "client_disconnect_max_seconds"},
		{name: "a read time above the limit is rejected", maxSeconds: 86401, wantErr: "client_disconnect_max_seconds"},
		{name: "continue is accepted", mode: dto.ClientDisconnectModeContinue},
		{name: "newapi is accepted", mode: dto.ClientDisconnectModeNewAPI},
		{name: "sub2api is accepted", mode: dto.ClientDisconnectModeSub2API},
		{name: "an unknown mode is rejected", mode: "stop", wantErr: "client_disconnect_mode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{}
			channel.SetOtherSettings(dto.ChannelOtherSettings{
				ClientDisconnectMode:       tt.mode,
				ClientDisconnectMaxSeconds: tt.maxSeconds,
			})
			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

// An edit that submits only settings, as the channel list's disconnect toggle
// does, must not clear the channel's other columns.
func TestChannelUpdateOfSettingsOnlyKeepsOtherColumns(t *testing.T) {
	setupChannelStatusTest(t)

	baseURL := "https://api.example.com"
	channel := Channel{
		Type:          1,
		Key:           "sk-settings-only",
		Name:          "settings-only",
		Status:        common.ChannelStatusEnabled,
		BaseURL:       &baseURL,
		Models:        "gpt-4o",
		Group:         "default",
		OtherSettings: `{"vertex_key_type":"json"}`,
	}
	require.NoError(t, DB.Create(&channel).Error)

	edit := Channel{Id: channel.Id}
	edit.OtherSettings = `{"continue_after_client_disconnect":true}`
	require.NoError(t, edit.Update())

	var stored Channel
	require.NoError(t, DB.First(&stored, channel.Id).Error)
	assert.Equal(t, channel.Type, stored.Type)
	assert.Equal(t, channel.Name, stored.Name)
	assert.Equal(t, channel.Models, stored.Models)
	assert.Equal(t, channel.Group, stored.Group)
	assert.Equal(t, common.ChannelStatusEnabled, stored.Status)
	require.NotNil(t, stored.BaseURL)
	assert.Equal(t, baseURL, *stored.BaseURL)
	assert.JSONEq(t, `{"continue_after_client_disconnect":true}`, stored.OtherSettings)
}

// SetChannelsClientDisconnect writes only the mode into the settings JSON,
// clears the legacy boolean, and leaves every other column and setting alone.
func TestSetChannelsClientDisconnectWritesOnlySettings(t *testing.T) {
	setupChannelStatusTest(t)

	baseURL := "https://api.example.com"
	channel := Channel{
		Type:          1,
		Key:           "sk-batch-disconnect",
		Name:          "batch-disconnect",
		Status:        common.ChannelStatusEnabled,
		BaseURL:       &baseURL,
		Models:        "gpt-4o",
		Group:         "default",
		OtherSettings: `{"vertex_key_type":"json","continue_after_client_disconnect":true,"client_disconnect_max_seconds":60}`,
	}
	require.NoError(t, DB.Create(&channel).Error)

	changed, err := SetChannelsClientDisconnect([]int{channel.Id}, dto.ClientDisconnectModeSub2API)
	require.NoError(t, err)
	assert.Equal(t, 1, changed)

	var stored Channel
	require.NoError(t, DB.First(&stored, channel.Id).Error)
	assert.Equal(t, channel.Models, stored.Models)
	assert.Equal(t, channel.Group, stored.Group)
	require.NotNil(t, stored.BaseURL)
	assert.Equal(t, baseURL, *stored.BaseURL)

	var settings dto.ChannelOtherSettings
	require.NoError(t, common.UnmarshalJsonStr(stored.OtherSettings, &settings))
	assert.Equal(t, dto.ClientDisconnectModeSub2API, settings.ClientDisconnectMode)
	assert.Nil(t, settings.ContinueAfterClientDisconnect, "the legacy boolean is cleared")
	assert.Equal(t, 60, settings.ClientDisconnectMaxSeconds, "the read-time override is kept")
	assert.Equal(t, dto.VertexKeyTypeJSON, settings.VertexKeyType)

	// Applying the same mode again changes nothing.
	changed, err = SetChannelsClientDisconnect([]int{channel.Id}, dto.ClientDisconnectModeSub2API)
	require.NoError(t, err)
	assert.Zero(t, changed)
}

func TestChannelSortOptionsAcceptClientDisconnect(t *testing.T) {
	options := NewChannelSortOptions("client_disconnect", "asc", false)
	assert.Equal(t, ChannelSortClientDisconnect, options.SortBy)
	assert.Equal(t, "asc", options.SortOrder)

	options = NewChannelSortOptions("client_disconnect", "bogus", false)
	assert.Equal(t, "desc", options.SortOrder)
}

func TestAdvancedCustomChannelRequiresModelListRouteOnlyWhenUpdateChecksEnabled(t *testing.T) {
	inferenceRoute := dto.AdvancedCustomRoute{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
		Converter:    "none",
	}

	tests := []struct {
		name          string
		checksEnabled bool
		routes        []dto.AdvancedCustomRoute
		wantErr       string
	}{
		{
			name:   "legacy channel without discovery route remains valid",
			routes: []dto.AdvancedCustomRoute{inferenceRoute},
		},
		{
			name:          "enabled checks require discovery route",
			checksEnabled: true,
			routes:        []dto.AdvancedCustomRoute{inferenceRoute},
			wantErr:       dto.AdvancedCustomModelListPath,
		},
		{
			name:          "enabled checks accept discovery route",
			checksEnabled: true,
			routes: []dto.AdvancedCustomRoute{
				inferenceRoute,
				{
					IncomingPath: dto.AdvancedCustomModelListPath,
					UpstreamPath: dto.AdvancedCustomModelListPath,
					Converter:    "none",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{Type: constant.ChannelTypeAdvancedCustom}
			channel.SetOtherSettings(dto.ChannelOtherSettings{
				UpstreamModelUpdateCheckEnabled: tt.checksEnabled,
				AdvancedCustom: &dto.AdvancedCustomConfig{
					Routes: tt.routes,
				},
			})

			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestInferencePresetSettingsAndDatabaseRoundTrip(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "presets.db"))
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
			table := db.Table("inference_preset_channels").Session(&gorm.Session{})
			require.NoError(t, table.AutoMigrate(&Channel{}))
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable("inference_preset_channels")) })
			var version string
			if dialect == "sqlite" {
				require.NoError(t, db.Raw("select sqlite_version()").Scan(&version).Error)
			} else {
				require.NoError(t, db.Raw("select version()").Scan(&version).Error)
			}
			t.Logf("%s version: %s", dialect, version)
			for _, channelType := range []int{constant.ChannelTypeVLLM, constant.ChannelTypeSGLang} {
				t.Run(fmt.Sprint(channelType), func(t *testing.T) {
					channel := &Channel{Type: channelType, Key: "EMPTY", Name: "inference", Status: common.ChannelStatusEnabled}
					require.NoError(t, channel.ValidateSettings())
					require.NotNil(t, channel.GetOtherSettings().AdvancedCustom)
					require.NoError(t, table.Create(channel).Error)
					for range 2 {
						var loaded Channel
						require.NoError(t, table.First(&loaded, channel.Id).Error)
						assert.Equal(t, channelType, loaded.Type)
						assert.Empty(t, loaded.OtherSettings)
						defaults := loaded.GetOtherSettings().AdvancedCustom
						require.NotNil(t, defaults)
						assert.True(t, defaults.SupportsPath("/v1/messages"))
						assert.Empty(t, loaded.OtherSettings, "reading defaults must not rewrite saved settings")
						defaults.Routes[0].UpstreamPath = "/changed-locally"
						assert.Equal(t, "/v1/chat/completions", loaded.GetOtherSettings().AdvancedCustom.Routes[0].UpstreamPath)
					}
					settings := dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/chat/completions", UpstreamPath: "/custom/chat", Models: []string{"allowed"}, Auth: &dto.AdvancedCustomRouteAuth{Type: "none"}}}}}
					channel.SetOtherSettings(settings)
					require.NoError(t, channel.ValidateSettings())
					require.NoError(t, table.Save(channel).Error)
					for range 2 {
						var loaded Channel
						require.NoError(t, table.First(&loaded, channel.Id).Error)
						actual := loaded.GetOtherSettings().AdvancedCustom
						require.Equal(t, common.GetAdvancedCustomPreset(channelType), actual, "named channels must ignore editable advanced_custom overrides")
						assert.Equal(t, channel.OtherSettings, loaded.OtherSettings)
						for _, tc := range []struct {
							path, model string
							allowed     bool
						}{
							{"/v1/chat/completions", "allowed", true},
							{"/v1/chat/completions", "other", true},
							{"/v1/messages", "allowed", true},
							{"/v1/images/generations", "allowed", false},
						} {
							ok, _ := ChannelSatisfiesFilters(&loaded, tc.model, []filterdto.ChannelFilter{{Kind: filterdto.FilterRequestPath, RequestPath: tc.path}})
							assert.Equal(t, tc.allowed, ok)
						}
						endpoints := getPricingEndpointTypesForAbility(AbilityWithChannel{ChannelType: channelType, Ability: Ability{Model: "allowed", ChannelId: loaded.Id}}, map[int]*dto.AdvancedCustomConfig{loaded.Id: actual})
						expectedEndpoints := []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse, constant.EndpointTypeAnthropic, constant.EndpointTypeEmbeddings}
						if channelType == constant.ChannelTypeSGLang {
							expectedEndpoints = append(expectedEndpoints, constant.EndpointTypeJinaRerank)
						}
						assert.ElementsMatch(t, expectedEndpoints, endpoints)
					}
				})
			}
		})
	}
}
