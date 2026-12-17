package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Only a confirmed revocation, deletion or expiry should ask the calendar
// to forget the grant. A lookup failure can recover without reauthorizing.
var ErrTodoGrantInvalid = errors.New("inactive calendar authorization")

type TodoGrantResolver func(context.Context, string) (*service.APIKey, string, error)
type todoKeyBinding struct{ key *service.APIKey }
type todoBindingContext struct{}

// The original Authorization header never contains the underlying key.
// Normal key checks, group allowlists, IP restrictions, budgets, usage and
// the provider's request validation all still run.
func WithTodoGrants(next APIKeyAuthMiddleware, resolve TodoGrantResolver) APIKeyAuthMiddleware {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		token, found := strings.CutPrefix(header, "Bearer mtodo_")
		if !found {
			next(c)
			return
		}
		refuse := func() {
			AbortWithError(c, http.StatusUnauthorized, "INVALID_TODO_GRANT", "Authorize Meteor Todo again")
		}
		if c.FullPath() != "/v1/chat/completions" || c.Request.Method != http.MethodPost || c.Request.URL.RawQuery != "" || c.ContentType() != "application/json" || len(token) != 43 || c.GetHeader("x-api-key") != "" || c.GetHeader("x-goog-api-key") != "" {
			refuse()
			return
		}
		k, model, err := resolve(c.Request.Context(), "mtodo_"+token)
		if err != nil && !errors.Is(err, ErrTodoGrantInvalid) {
			AbortWithError(c, http.StatusServiceUnavailable, "TODO_AUTH_UNAVAILABLE", "Could not verify calendar authorization")
			return
		}
		if err != nil || k == nil || k.Key == "" || model == "" {
			refuse()
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
		body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
		if err != nil || !json.Valid(body) {
			AbortWithError(c, 400, "INVALID_REQUEST", "Invalid chat body")
			return
		}
		fields := requestmodel.FromBodyCandidates(c.FullPath(), c.GetHeader("Content-Type"), body)
		var input struct {
			Model string `json:"model"`
		}
		_, ambiguous := requestmodel.ConflictingField(c.ContentType(), body)
		if ambiguous || json.Unmarshal(body, &input) != nil || input.Model != model || len(fields) != 1 || fields[0] != model {
			AbortWithError(c, 403, "MODEL_NOT_AUTHORIZED", "Select the model approved for Meteor Todo")
			return
		}
		requestmodel.ResetRequestBody(c.Request, body)
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), todoBindingContext{}, todoKeyBinding{key: k}))
		next(c)
	}
}

func resolveGatewayKey(ctx context.Context, s *service.APIKeyService, credential string) (*service.APIKey, error) {
	bound, ok := ctx.Value(todoBindingContext{}).(todoKeyBinding)
	if !ok {
		return s.GetByKey(ctx, credential)
	}
	k, err := s.GetByKey(ctx, bound.key.Key)
	if err != nil {
		return nil, err
	}
	if k == nil || k.ID != bound.key.ID || k.UserID != bound.key.UserID || k.GroupID == nil || bound.key.GroupID == nil || *k.GroupID != *bound.key.GroupID {
		return nil, service.ErrAPIKeyNotFound
	}
	return k, nil
}
