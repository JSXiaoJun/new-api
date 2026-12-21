package setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateModelRequestRateLimitGroupReplacesOnlyValidJSON(t *testing.T) {
	previous := ModelRequestRateLimitGroup
	t.Cleanup(func() { ModelRequestRateLimitGroup = previous })

	require.NoError(t, UpdateModelRequestRateLimitGroupByJSONString(`{"vip":[20,10]}`))
	total, success, found := GetGroupRateLimit("vip")
	assert.True(t, found)
	assert.Equal(t, 20, total)
	assert.Equal(t, 10, success)

	require.Error(t, UpdateModelRequestRateLimitGroupByJSONString(`{"vip":[`))
	total, success, found = GetGroupRateLimit("vip")
	assert.True(t, found, "invalid JSON must keep the last valid group limits")
	assert.Equal(t, 20, total)
	assert.Equal(t, 10, success)
}
