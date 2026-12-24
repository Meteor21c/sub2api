package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAvailabilityVisionHandlerLimitsRequestBeforeCallingService(t *testing.T) {
	h := NewAvailabilityV2Handler(nil)
	router := gin.New()
	router.POST("/conversations/:id/turns/stream", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 17})
		h.StreamTurn(c)
	})
	body := `{"image_data_url":"` + strings.Repeat("a", service.AvailabilityMaxTurnRequestBytes) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/conversations/42/turns/stream", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	router.ServeHTTP(out, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, out.Code)
	require.Contains(t, out.Body.String(), "request is too large")
}
