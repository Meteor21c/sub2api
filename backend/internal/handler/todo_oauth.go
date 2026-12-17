package handler

// Meteor Todo is a separate, registered OAuth client. Only the provider ever
// sees the account's API keys. Codes and grants are indexed by a digest and
// expire even when the user abandons the flow.
import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	todoClient  = "meteor-todo"
	todoScope   = "todo.chat"
	todoTTL     = 90 * 24 * time.Hour
	todoCodeTTL = 2 * time.Minute
)

var todoProof = regexp.MustCompile("^[A-Za-z0-9_-]{43}$")

// A single fixed registration. A loopback registration is only useful on a
// local test provider and must match its port exactly.
func ValidTodoCallback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || u.Path != "/api/meteor/connection/callback" || raw != u.Scheme+"://"+u.Host+u.Path {
		return false
	}
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
			return false
		}
	}
	return u.Scheme == "https" || u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != ""
}

type todoKeys interface {
	GetAvailableGroups(context.Context, int64) ([]service.Group, error)
	List(context.Context, int64, pagination.PaginationParams, service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error)
	GetByID(context.Context, int64) (*service.APIKey, error)
	Create(context.Context, int64, service.CreateAPIKeyRequest) (*service.APIKey, error)
}
type TodoOAuth struct {
	redirect string
	cache    *redis.Client
	keys     todoKeys
	user     func(context.Context, int64) (*service.User, error)
	models   func(context.Context, *service.Group) ([]string, error)
}

func NewTodoOAuth(redirect string, cache *redis.Client, h *Handlers, keys *service.APIKeyService) *TodoOAuth {
	if !ValidTodoCallback(redirect) || cache == nil || keys == nil || h == nil || h.Auth == nil || h.Gateway == nil {
		return nil
	}
	return &TodoOAuth{redirect: redirect, cache: cache, keys: keys, models: h.Gateway.todoModels,
		user: func(ctx context.Context, id int64) (*service.User, error) {
			user, err := h.Auth.userService.GetByID(ctx, id)
			if err != nil && !errors.Is(err, service.ErrUserNotFound) {
				return nil, err
			}
			if err != nil || user == nil || ensureLoginUserActive(user) != nil || h.Auth.ensureBackendModeAllowsUser(ctx, user) != nil {
				return nil, errTodoGrant
			}
			return user, nil
		}}
}

var errTodoGrant = middleware.ErrTodoGrantInvalid

type todoRequest struct {
	Client       string `json:"client_id"`
	Redirect     string `json:"redirect_uri"`
	ResponseType string `json:"response_type"`
	Challenge    string `json:"code_challenge"`
	Method       string `json:"code_challenge_method"`
	State        string `json:"state"`
	Scope        string `json:"scope"`
	GroupID      int64  `json:"group_id"`
	Model        string `json:"model"`
	KeyID        int64  `json:"key_id"`
	Create       bool   `json:"create_key"`
	Approved     *bool  `json:"approved"`
}
type todoGrant struct {
	UID, Version, GroupID, KeyID int64
	Group, Model                 string
	Create                       bool
}
type todoCode struct {
	Grant               todoGrant
	Challenge, Redirect string
}
type todoChoice struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func todoRandom() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func todoDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
func todoCacheKey(kind, value string) string { return "todo:oauth:" + kind + ":" + todoDigest(value) }
func (h *TodoOAuth) read(c *gin.Context) (todoRequest, *service.User, bool) {
	c.Header("Cache-Control", "no-store")
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	var req todoRequest
	if !ok {
		response.Unauthorized(c, "Sign in to Meteor API")
		return req, nil, false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if c.ShouldBindJSON(&req) != nil || req.Client != todoClient || req.Redirect != h.redirect || req.ResponseType != "code" || req.Scope != todoScope || req.Method != "S256" || !todoProof.MatchString(req.Challenge) || !todoProof.MatchString(req.State) {
		response.BadRequest(c, "Invalid calendar authorization request")
		return req, nil, false
	}
	u, err := h.user(c.Request.Context(), subject.UserID)
	if err != nil && !errors.Is(err, errTodoGrant) {
		response.Error(c, 503, "Account temporarily unavailable")
		return req, nil, false
	}
	if err != nil || u == nil || u.ID != subject.UserID {
		response.Unauthorized(c, "Account unavailable")
		return req, nil, false
	}
	return req, u, true
}

func (h *TodoOAuth) groups(ctx context.Context, uid int64) ([]service.Group, error) {
	groups, err := h.keys.GetAvailableGroups(ctx, uid)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(groups, func(g service.Group) bool { return g.ID <= 0 || g.Status != service.StatusActive }), nil
}
func (h *TodoOAuth) choice(ctx context.Context, uid, gid int64) (*service.Group, []string, error) {
	groups, err := h.groups(ctx, uid)
	if err != nil {
		return nil, nil, err
	}
	for i := range groups {
		if groups[i].ID == gid {
			list, err := h.models(ctx, &groups[i])
			return &groups[i], list, err
		}
	}
	return nil, nil, errTodoGrant
}
func todoKeyOK(k *service.APIKey, uid, gid int64) bool {
	return k != nil && k.UserID == uid && k.ID > 0 && k.GroupID != nil && *k.GroupID == gid && k.IsActive() && !k.IsExpired() && !k.IsQuotaExhausted()
}

// Options is called only on the provider's own authenticated consent page.
// It never serializes a key, user profile, group config or upstream account.
func (h *TodoOAuth) Options(c *gin.Context) {
	req, u, ok := h.read(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if req.GroupID == 0 {
		groups, err := h.groups(ctx, u.ID)
		if err != nil {
			response.InternalError(c, "Groups unavailable")
			return
		}
		choices := []todoChoice{}
		for _, g := range groups {
			choices = append(choices, todoChoice{g.ID, g.Name})
		}
		response.Success(c, gin.H{"groups": choices})
		return
	}
	_, models, err := h.choice(ctx, u.ID, req.GroupID)
	if err != nil {
		response.BadRequest(c, "Group unavailable")
		return
	}
	keys, _, err := h.keys.List(ctx, u.ID, pagination.PaginationParams{Page: 1, PageSize: 1000, SortBy: "created_at", SortOrder: "desc"}, service.APIKeyListFilters{Status: service.StatusActive, GroupID: &req.GroupID})
	if err != nil {
		response.InternalError(c, "Billing options unavailable")
		return
	}
	choices := []todoChoice{}
	for i := range keys {
		if todoKeyOK(&keys[i], u.ID, req.GroupID) {
			choices = append(choices, todoChoice{keys[i].ID, keys[i].Name})
		}
	}
	response.Success(c, gin.H{"models": models, "keys": choices})
}

func (h *TodoOAuth) verify(ctx context.Context, g todoGrant) (*service.APIKey, error) {
	if g.Create && g.KeyID == 0 {
		return nil, nil
	}
	if g.KeyID <= 0 || g.Create {
		return nil, errTodoGrant
	}
	k, err := h.keys.GetByID(ctx, g.KeyID)
	if err != nil && !errors.Is(err, service.ErrAPIKeyNotFound) {
		return nil, err
	}
	if err != nil || !todoKeyOK(k, g.UID, g.GroupID) || k.ID != g.KeyID {
		return nil, errTodoGrant
	}
	return k, nil
}

func (h *TodoOAuth) Decide(c *gin.Context) {
	req, u, ok := h.read(c)
	if !ok {
		return
	}
	if req.Approved == nil {
		response.BadRequest(c, "Decision required")
		return
	}
	q := url.Values{"state": {req.State}}
	if !*req.Approved {
		q.Set("error", "access_denied")
	} else {
		ctx := c.Request.Context()
		group, models, err := h.choice(ctx, u.ID, req.GroupID)
		if err != nil || !slices.Contains(models, req.Model) {
			response.BadRequest(c, "Select a current group and text model")
			return
		}
		grant := todoGrant{UID: u.ID, Version: u.TokenVersion, GroupID: group.ID, Group: group.Name, Model: req.Model, KeyID: req.KeyID, Create: req.Create}
		if _, err = h.verify(ctx, grant); err != nil {
			response.BadRequest(c, "Select an active key for this group")
			return
		}
		code := todoRandom()
		raw, _ := json.Marshal(todoCode{Grant: grant, Challenge: req.Challenge, Redirect: h.redirect})
		if err = h.cache.Set(ctx, todoCacheKey("code", code), raw, todoCodeTTL).Err(); err != nil {
			response.Error(c, 503, "Authorization temporarily unavailable")
			return
		}
		q.Set("code", code)
	}
	response.Success(c, gin.H{"redirect_uri": h.redirect + "?" + q.Encode()})
}

func todoFailure(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_grant"})
}

func (h *TodoOAuth) Token(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	code, verifier := c.PostForm("code"), c.PostForm("code_verifier")
	if c.PostForm("grant_type") != "authorization_code" || c.PostForm("client_id") != todoClient || c.PostForm("redirect_uri") != h.redirect || !todoProof.MatchString(code) || !todoProof.MatchString(verifier) {
		todoFailure(c)
		return
	}
	ctx := c.Request.Context()
	var auth todoCode
	raw, err := h.cache.GetDel(ctx, todoCacheKey("code", code)).Bytes()
	if err != nil || json.Unmarshal(raw, &auth) != nil || auth.Redirect != h.redirect || subtle.ConstantTimeCompare([]byte(auth.Challenge), []byte(todoDigest(verifier))) != 1 {
		todoFailure(c)
		return
	}
	g := auth.Grant
	u, err := h.user(ctx, g.UID)
	if err != nil || u == nil || u.ID != g.UID || u.TokenVersion != g.Version {
		todoFailure(c)
		return
	}
	group, models, err := h.choice(ctx, u.ID, g.GroupID)
	if err != nil || !slices.Contains(models, g.Model) {
		todoFailure(c)
		return
	}
	g.Group = group.Name
	if _, err = h.verify(ctx, g); err != nil {
		todoFailure(c)
		return
	}
	if g.Create {
		days := int(todoTTL / (24 * time.Hour))
		key, err := h.keys.Create(ctx, g.UID, service.CreateAPIKeyRequest{Name: "流星日程", GroupID: &g.GroupID, ExpiresInDays: &days})
		if err != nil || !todoKeyOK(key, g.UID, g.GroupID) {
			todoFailure(c)
			return
		}
		g.KeyID = key.ID
		g.Create = false
	}
	token := "mtodo_" + todoRandom()
	saved, _ := json.Marshal(g)
	if err = h.cache.Set(ctx, todoCacheKey("grant", token), saved, todoTTL).Err(); err != nil {
		c.JSON(503, gin.H{"error": "temporarily_unavailable"})
		return
	}
	c.JSON(200, gin.H{"access_token": token, "token_type": "Bearer", "scope": todoScope, "expires_in": int(todoTTL.Seconds()), "group": g.Group, "group_id": g.GroupID, "model": g.Model})
}

func (h *TodoOAuth) lookup(ctx context.Context, token string) (todoGrant, *service.APIKey, error) {
	var g todoGrant
	if !strings.HasPrefix(token, "mtodo_") || !todoProof.MatchString(strings.TrimPrefix(token, "mtodo_")) {
		return g, nil, errTodoGrant
	}
	raw, err := h.cache.Get(ctx, todoCacheKey("grant", token)).Bytes()
	if err != nil && !errors.Is(err, redis.Nil) {
		return g, nil, err
	}
	if err != nil || json.Unmarshal(raw, &g) != nil || g.KeyID <= 0 || g.Create {
		return g, nil, errTodoGrant
	}
	u, err := h.user(ctx, g.UID)
	if err != nil {
		return g, nil, err
	}
	if u == nil || u.ID != g.UID || g.Version != u.TokenVersion {
		return g, nil, errTodoGrant
	}
	groups, err := h.groups(ctx, g.UID)
	if err != nil {
		return g, nil, err
	}
	active := slices.IndexFunc(groups, func(group service.Group) bool { return group.ID == g.GroupID })
	if active < 0 {
		return g, nil, errTodoGrant
	}
	g.Group = groups[active].Name
	key, err := h.verify(ctx, g)
	return g, key, err
}
func (h *TodoOAuth) Status(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok {
		c.Status(401)
		return
	}
	g, _, err := h.lookup(c.Request.Context(), token)
	if err != nil && !errors.Is(err, errTodoGrant) {
		c.Status(503)
		return
	}
	if err != nil {
		c.Status(401)
		return
	}
	c.JSON(200, gin.H{"group": g.Group, "group_id": g.GroupID, "model": g.Model})
}
func (h *TodoOAuth) Revoke(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
	token := c.PostForm("token")
	if strings.HasPrefix(token, "mtodo_") && todoProof.MatchString(strings.TrimPrefix(token, "mtodo_")) {
		if h.cache.Del(c.Request.Context(), todoCacheKey("grant", token)).Err() != nil {
			c.JSON(503, gin.H{"error": "temporarily_unavailable"})
			return
		}
	}
	c.Status(http.StatusOK)
}
func (h *TodoOAuth) Resolve(ctx context.Context, token string) (*service.APIKey, string, error) {
	g, key, err := h.lookup(ctx, token)
	return key, g.Model, err
}
