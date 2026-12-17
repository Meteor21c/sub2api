//go:build unit

package middleware

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTodoOAuthGatewayScope(t *testing.T) {
	token := "mtodo_" + strings.Repeat("A", 43)
	next := func(c *gin.Context) {
		key, bound := c.Request.Context().Value(todoBindingContext{}).(todoKeyBinding)
		if bound {
			require.Equal(t, int64(7), key.key.ID)
			require.Equal(t, "Bearer "+token, c.GetHeader("Authorization"))
			body, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			require.Contains(t, string(body), "text-1")
		} else {
			require.Equal(t, "Bearer ordinary", c.GetHeader("Authorization"))
		}
		c.Status(204)
	}
	auth := WithTodoGrants(next, func(_ context.Context, s string) (*service.APIKey, string, error) {
		if s == "mtodo_"+strings.Repeat("T", 43) {
			return nil, "", context.DeadlineExceeded
		}
		if s != token {
			return nil, "", ErrTodoGrantInvalid
		}
		return &service.APIKey{ID: 7, Key: "internal-only"}, "text-1", nil
	})
	engine := gin.New()
	for _, path := range []string{"/v1/chat/completions", "/v1/messages", "/v1/models"} {
		engine.Any(path, gin.HandlerFunc(auth))
	}
	for _, tc := range []struct {
		path, token, body string
		code              int
	}{
		{"/v1/chat/completions", token, `{"model":"text-1","messages":[]}`, 204},
		{"/v1/chat/completions", "ordinary", `{"model":"another"}`, 204},
		{"/v1/chat/completions", token, `{"model":"another"}`, 403},
		{"/v1/chat/completions", token, `{"model":"another","model":"text-1"}`, 403},
		{"/v1/chat/completions", token, `{"model":"text-1","MODEL":"text-1"}`, 403},
		{"/v1/chat/completions", token, `{"model":`, 400},
		{"/v1/chat/completions?x=1", token, "{}", 401},
		{"/v1/chat/completions", token + "b", "{}", 401},
		{"/v1/chat/completions", "mtodo_" + strings.Repeat("F", 43), "{}", 401},
		{"/v1/chat/completions", "mtodo_" + strings.Repeat("T", 43), "{}", 503},
		{"/v1/models", token, "{}", 401}, {"/v1/messages", token, "{}", 401},
	} {
		r := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		require.Equal(t, tc.code, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "internal-only")
	}
}
