package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type cardsRepository struct {
	service.ChannelMonitorV2Repository
	filter service.ChannelMonitorV2Filter
}

func (r *cardsRepository) GetConfig(context.Context) (*service.ChannelMonitorV2Config, error) {
	return &service.ChannelMonitorV2Config{Enabled: true, GroupIDs: []int64{7, 9}, RefreshIntervalSeconds: 300}, nil
}
func (r *cardsRepository) GetMatrix(_ context.Context, f service.ChannelMonitorV2Filter, _ service.ChannelMonitorV2Config, _ service.ChannelMonitorV2GroupBy, _ bool) (*service.ChannelMonitorV2Matrix, error) {
	r.filter = f
	return &service.ChannelMonitorV2Matrix{Items: []service.ChannelMonitorV2MatrixRow{
		{GroupID: new(int64(7)), GroupName: "Plus", ActiveGroup: &service.Group{RateMultiplier: .18}},
	}}, nil
}

func TestChannelMonitorV2CardRequestUsesViewerAndIgnoresClientIdentityAndScope(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rates    map[int64]float64
		rateErr  error
		expected string
	}{
		{"fallback to group", nil, nil, `"rate_multiplier":0.18`},
		{"use viewer override", map[int64]float64{7: .08, 9: .99}, nil, `"rate_multiplier":0.08`},
		{"lookup failure doesn't invent a rate", nil, errors.New("rate unavailable"), `"rate_multiplier":null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/channel-monitor-v2/cards?user_id=8&group_id=9&admin=true&range=24h", nil)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
			repo := &cardsRepository{}
			authorizer := &channelMonitorV2GroupAuthorizerStub{groups: []service.Group{{ID: 7}}, rates: tc.rates, rateErr: tc.rateErr}
			h := &ChannelMonitorV2Handler{service: service.NewChannelMonitorV2Service(repo), apiKeyService: authorizer}
			h.Cards(c)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
			require.Equal(t, []int64{42}, authorizer.calls)
			require.Equal(t, int64(42), authorizer.rateViewer)
			require.True(t, repo.filter.RestrictGroups)
			require.Equal(t, []int64{7}, repo.filter.AllowedGroupIDs)
			require.Empty(t, repo.filter.GroupIDs)
			require.Equal(t, "24h", repo.filter.Range)
			require.Contains(t, rec.Body.String(), tc.expected)
			require.NotContains(t, rec.Body.String(), "0.99")
			require.NotContains(t, rec.Body.String(), "request_count")
		})
	}
}

func TestChannelMonitorV2CardRequestRejectsBadRangeOrMissingViewer(t *testing.T) {
	for _, tc := range []struct {
		viewer int64
		want   int
	}{{0, 401}, {42, 400}} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/channel-monitor-v2/cards?range=1y", nil)
		if tc.viewer > 0 {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: tc.viewer})
		}
		h := NewChannelMonitorV2Handler(service.NewChannelMonitorV2Service(nil), nil)
		h.Cards(c)
		require.Equal(t, tc.want, rec.Code)
	}
}

func TestChannelMonitorV2LegacyUserDiagnosticsReturnNoRowsWithoutQuerying(t *testing.T) {
	for _, path := range []string{"/users", "/errors"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/channel-monitor-v2"+path+"?admin=1", nil)
		(&ChannelMonitorV2Handler{}).EmptyDiagnostics(c)
		require.Equal(t, http.StatusOK, rec.Code)
		require.JSONEq(t, `{"code":0,"message":"success","data":{"items":[]}}`, rec.Body.String())
	}
}
