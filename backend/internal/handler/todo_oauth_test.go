//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const todoTestTarget = "https://todo.example.org/api/meteor/connection/callback"

type todoTestKeys struct {
	groups      []service.Group
	keys        []service.APIKey
	created     int
	unavailable bool
}

func (k *todoTestKeys) GetAvailableGroups(context.Context, int64) ([]service.Group, error) {
	return append([]service.Group(nil), k.groups...), nil
}
func (k *todoTestKeys) List(_ context.Context, _ int64, params pagination.PaginationParams, _ service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	if k.unavailable {
		return nil, nil, errors.New("temporary backend failure")
	}
	// Deliberately do not filter here. The authorization boundary must
	// still exclude foreign, disabled, expired and ungrouped records.
	first := min(params.Offset(), len(k.keys))
	last := min(first+params.Limit(), len(k.keys))
	return k.keys[first:last], &pagination.PaginationResult{Pages: (len(k.keys) + params.Limit() - 1) / params.Limit()}, nil
}
func (k *todoTestKeys) GetByID(_ context.Context, id int64) (*service.APIKey, error) {
	if k.unavailable {
		return nil, errors.New("temporary backend failure")
	}
	for i := range k.keys {
		if k.keys[i].ID == id {
			return &k.keys[i], nil
		}
	}
	return nil, service.ErrAPIKeyNotFound
}
func (k *todoTestKeys) Create(_ context.Context, uid int64, req service.CreateAPIKeyRequest) (*service.APIKey, error) {
	if req.GroupID == nil || req.ExpiresInDays == nil || *req.ExpiresInDays != 90 || req.Name != "流星日程" {
		return nil, errors.New("invalid request")
	}
	k.created++
	key := service.APIKey{ID: int64(100 + k.created), Name: req.Name, Key: "private-generated", GroupID: req.GroupID, UserID: uid, Status: service.StatusActive}
	k.keys = append(k.keys, key)
	return &key, nil
}

type todoFixture struct {
	t *testing.T
	*TodoOAuth
	redis      *miniredis.Miniredis
	userRecord *service.User
	billing    *todoTestKeys
	req        todoRequest
	verifier   string
}

func todoSetup(t *testing.T) *todoFixture {
	t.Helper()
	cache, mr := testutil.NewTodoOAuthCache(t)
	uid, gid, other := int64(7), int64(5), int64(6)
	user := &service.User{ID: uid, TokenVersion: 13}
	k := &todoTestKeys{
		groups: []service.Group{{ID: gid, Name: "个人", Status: service.StatusActive}, {ID: other, Name: "暂停", Status: "disabled"}},
		keys: []service.APIKey{
			{ID: 22, Name: "常用", UserID: uid, GroupID: &gid, Key: "private-original", Status: service.StatusActive},
			{ID: 23, Name: "other", UserID: uid + 1, GroupID: &gid, Key: "private-other", Status: service.StatusActive},
			{ID: 24, Name: "else", UserID: uid, GroupID: &other, Status: service.StatusActive},
			{ID: 25, Name: "paused", UserID: uid, GroupID: &gid, Status: "disabled"},
			{ID: 26, Name: "empty", UserID: uid, GroupID: &gid, Status: service.StatusActive, Quota: 1, QuotaUsed: 1},
		}}
	h := &TodoOAuth{redirect: todoTestTarget, cache: cache, keys: k, user: func(context.Context, int64) (*service.User, error) { return user, nil }, models: func(context.Context, *service.Group) ([]string, error) { return []string{"text-1", "text-2"}, nil }}
	verifier, yes := todoRandom(), true
	req := todoRequest{Client: todoClient, Redirect: h.redirect, ResponseType: "code", Challenge: todoDigest(verifier), Method: "S256", State: todoRandom(), Scope: todoScope, GroupID: gid, Model: "text-1", KeyID: 22, Approved: &yes}
	return &todoFixture{t, h, mr, user, k, req, verifier}
}

func (f *todoFixture) call(handler gin.HandlerFunc, data any, status int) string {
	f.t.Helper()
	var req *http.Request
	switch v := data.(type) {
	case string:
		req = httptest.NewRequest("GET", "/", nil)
		req.Header.Set("Authorization", "Bearer "+v)
	case url.Values:
		req = httptest.NewRequest("POST", "/", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	default:
		b, err := json.Marshal(v)
		require.NoError(f.t, err)
		req = httptest.NewRequest("POST", "/", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	c.Request = req
	handler(c)
	c.Writer.WriteHeaderNow()
	require.Equal(f.t, status, w.Code, w.Body.String())
	require.Equal(f.t, "no-store", w.Header().Get("Cache-Control"))
	require.NotContains(f.t, w.Body.String(), "private-")
	return w.Body.String()
}
func (f *todoFixture) code() url.Values {
	f.t.Helper()
	var out struct {
		Data struct {
			Redirect string `json:"redirect_uri"`
		}
	}
	require.NoError(f.t, json.Unmarshal([]byte(f.call(f.Decide, f.req, 200)), &out))
	dest, err := url.Parse(out.Data.Redirect)
	require.NoError(f.t, err)
	require.Equal(f.t, f.req.State, dest.Query().Get("state"))
	require.Equal(f.t, todoTestTarget, dest.Scheme+"://"+dest.Host+dest.Path)
	require.Regexp(f.t, todoProof, dest.Query().Get("code"))
	return url.Values{"grant_type": {"authorization_code"}, "code": {dest.Query().Get("code")}, "client_id": {todoClient}, "redirect_uri": {f.redirect}, "code_verifier": {f.verifier}}
}
func (f *todoFixture) issue() string {
	f.t.Helper()
	params := f.code()
	var out map[string]any
	require.NoError(f.t, json.Unmarshal([]byte(f.call(f.Token, params, 200)), &out))
	require.Equal(f.t, "todo.chat", out["scope"])
	require.Equal(f.t, "text-1", out["model"])
	require.Equal(f.t, 7776000., out["expires_in"])
	f.call(f.Token, params, 400)
	return out["access_token"].(string)
}
func TestTodoOAuthFlow(t *testing.T) {
	f := todoSetup(t)
	noGroup := f.req
	noGroup.GroupID = 0
	require.JSONEq(t, `{"existingOnly":true,"groups":[{"id":5,"name":"个人"}]}`, todoData(t, f.call(f.Options, noGroup, 200)))
	require.JSONEq(t, `{"keys":[{"id":22,"name":"常用","limits":[]}],"models":["text-1","text-2"]}`, todoData(t, f.call(f.Options, f.req, 200)))
	token := f.issue()
	require.JSONEq(t, `{"group":"个人","group_id":5,"model":"text-1"}`, f.call(f.Status, token, 200))
	key, model, err := f.Resolve(t.Context(), token)
	require.NoError(t, err)
	require.Equal(t, int64(22), key.ID)
	require.Equal(t, "text-1", model)
	for _, key := range f.redis.Keys() {
		v, _ := f.redis.Get(key)
		require.NotContains(t, key+v, token)
		require.NotContains(t, key+v, "private-")
	}
	for range 2 {
		f.call(f.Revoke, url.Values{"token": {token}}, 200)
	}
	f.call(f.Status, token, 401)
	require.Zero(t, f.billing.created)
}
func todoData(t *testing.T, s string) string {
	t.Helper()
	var m struct{ Data json.RawMessage }
	require.NoError(t, json.Unmarshal([]byte(s), &m))
	return string(m.Data)
}
func TestTodoOAuthRejectsSubstitution(t *testing.T) {
	f := todoSetup(t)
	for _, mutate := range []func(*todoRequest){
		func(r *todoRequest) { r.Client = "meteor-agent" }, func(r *todoRequest) { r.Scope = "mcp" }, func(r *todoRequest) { r.State = "" },
		func(r *todoRequest) { r.Method = "plain" }, func(r *todoRequest) { r.Challenge = "abc" }, func(r *todoRequest) { r.Redirect += "/" },
		func(r *todoRequest) { r.Approved = nil }, func(r *todoRequest) { r.GroupID = 6 }, func(r *todoRequest) { r.Model = "text-9" },
		func(r *todoRequest) { r.KeyID = 0 }, func(r *todoRequest) { r.KeyID = 23 }, func(r *todoRequest) { r.KeyID = 24 },
		func(r *todoRequest) { r.KeyID = 25 }, func(r *todoRequest) { r.KeyID = 26 }, func(r *todoRequest) { r.Create = true },
	} {
		req := f.req
		mutate(&req)
		f.call(f.Decide, req, 400)
	}
	no := false
	cancel := f.req
	cancel.Approved = &no
	data := f.call(f.Decide, cancel, 200)
	require.Contains(t, data, "access_denied")
	require.Empty(t, f.redis.Keys())
	p := f.code()
	p.Set("code_verifier", todoRandom())
	f.call(f.Token, p, 400)
	p.Set("code_verifier", f.verifier)
	f.call(f.Token, p, 400)
	p = f.code()
	p.Set("redirect_uri", todoTestTarget+"/")
	f.call(f.Token, p, 400)
	p = f.code()
	f.redis.FastForward(3 * time.Minute)
	f.call(f.Token, p, 400)
	p = f.code()
	f.userRecord.TokenVersion++
	f.call(f.Token, p, 400)
	require.Zero(t, f.billing.created)
}
func TestTodoOAuthBoundaries(t *testing.T) {
	for _, change := range []func(*todoFixture){
		func(f *todoFixture) { f.userRecord.TokenVersion++ }, func(f *todoFixture) { f.billing.keys[0].UserID++ },
		func(f *todoFixture) { f.billing.keys[0].Status = "disabled" }, func(f *todoFixture) { f.billing.groups = nil },
		func(f *todoFixture) { f.redis.FastForward(todoTTL + time.Minute) },
	} {
		f := todoSetup(t)
		token := f.issue()
		change(f)
		f.call(f.Status, token, 401)
	}
	f := todoSetup(t)
	f.billing.keys = nil
	f.req.KeyID = 0
	f.req.Create = true
	f.call(f.Decide, f.req, 400)
	require.Empty(t, f.redis.Keys())
	// A pending code from an old build cannot create a new key either.
	code := todoRandom()
	raw, err := json.Marshal(todoCode{
		Grant:     todoGrant{UID: 7, Version: 13, GroupID: 5, Model: "text-1", Create: true},
		Challenge: f.req.Challenge, Redirect: f.redirect,
	})
	require.NoError(t, err)
	require.NoError(t, f.cache.Save(t.Context(), todoCacheKey("code", code), raw, todoCodeTTL))
	params := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {todoClient}, "redirect_uri": {f.redirect}, "code_verifier": {f.verifier}}
	f.call(f.Token, params, 400)
	require.Zero(t, f.billing.created)
}
func TestTodoOAuthRegistrationAndModels(t *testing.T) {
	require.True(t, ValidTodoCallback(todoTestTarget))
	require.True(t, ValidTodoCallback("http://127.0.0.1:12345/api/meteor/connection/callback"))
	for _, base := range []string{"http://example.org", "http://localhost:8080", "http://127.0.0.1:0", "http://127.0.0.1:70000", "https://a@site", "javascript://x"} {
		require.False(t, ValidTodoCallback(base+"/api/meteor/connection/callback"))
	}
	for _, extra := range []string{"?next=elsewhere", "#", "/", "?", "#x"} {
		require.False(t, ValidTodoCallback(todoTestTarget+extra))
	}
	require.Equal(t, []string{"deepseek-v4.1-flash", "gpt-5.4"}, todoTextModels([]string{"gpt-5.4", "gpt-image-2", "text-embedding-3", "deepseek-v4.1-flash", "veo3", "gpt-5.4", "*", "tts-1", "model\nunsafe"}))
}

func TestTodoOAuthTemporaryFailuresAreRetryable(t *testing.T) {
	f := todoSetup(t)
	token := f.issue()
	user := f.user
	f.user = func(context.Context, int64) (*service.User, error) { return nil, errors.New("backend unavailable") }
	f.call(f.Status, token, 503)
	f.call(f.Options, f.req, 503)
	f.user = user
	f.billing.unavailable = true
	f.call(f.Status, token, 503)
	f.billing.unavailable = false
	f.call(f.Status, token, 200)
	f.billing.keys = nil
	f.call(f.Status, token, 401)
}

func TestTodoOAuthOnlyOwnedGroupsWithUsableKeys(t *testing.T) {
	f := todoSetup(t)
	empty, old, later := int64(15), int64(16), int64(17)
	for _, id := range []int64{empty, old, later} {
		f.billing.groups = append(f.billing.groups, service.Group{ID: id, Name: "Other", Status: service.StatusActive})
	}
	past := time.Now().Add(-time.Hour)
	f.billing.keys = append(f.billing.keys,
		service.APIKey{ID: 30, UserID: 7, Status: service.StatusActive},
		service.APIKey{ID: 31, UserID: 7, GroupID: &old, ExpiresAt: &past, Status: service.StatusActive},
		service.APIKey{ID: 32, UserID: 8, GroupID: &empty, Status: service.StatusActive})
	f.billing.keys = append(f.billing.keys, make([]service.APIKey, 1000)...)
	f.billing.keys = append(f.billing.keys, service.APIKey{ID: 34, UserID: 7, GroupID: &later, Name: "Personal", Status: service.StatusActive})
	calls := 0
	f.models = func(_ context.Context, g *service.Group) ([]string, error) {
		calls++
		require.Equal(t, later, g.ID)
		return []string{"personal-model"}, nil
	}
	req := f.req
	req.GroupID = 0
	require.JSONEq(t, `{"existingOnly":true,"groups":[{"id":5,"name":"个人"},{"id":17,"name":"Other"}]}`, todoData(t, f.call(f.Options, req, 200)))
	req.GroupID = empty
	require.JSONEq(t, `{"models":[],"keys":[]}`, todoData(t, f.call(f.Options, req, 200)))
	req.GroupID = 6
	f.call(f.Options, req, 400)
	require.Zero(t, calls)
	req.GroupID = later
	require.JSONEq(t, `{"models":["personal-model"],"keys":[{"id":34,"name":"Personal","limits":[]}]}`, todoData(t, f.call(f.Options, req, 200)))
	require.Equal(t, 1, calls)
	f.billing.unavailable = true
	f.call(f.Options, req, 500)
	f.billing.unavailable = false
	f.billing.keys = nil
	req.GroupID = 0
	require.JSONEq(t, `{"existingOnly":true,"groups":[]}`, todoData(t, f.call(f.Options, req, 200)))
}

func TestTodoOAuthLegacyPageAndGrantCannotOptIntoKeyUsage(t *testing.T) {
	f := todoSetup(t)
	f.billing.keys[0].Quota = 5
	// An already open page sends share_limits even though it has no checkbox.
	raw, err := json.Marshal(f.req)
	require.NoError(t, err)
	var req map[string]any
	require.NoError(t, json.Unmarshal(raw, &req))
	delete(req, "share_key_usage")
	req["share_limits"] = true
	var decision struct {
		Redirect string `json:"redirect_uri"`
	}
	require.NoError(t, json.Unmarshal([]byte(todoData(t, f.call(f.Decide, req, 200))), &decision))
	dest, err := url.Parse(decision.Redirect)
	require.NoError(t, err)
	form := url.Values{"grant_type": {"authorization_code"}, "code": {dest.Query().Get("code")},
		"client_id": {todoClient}, "redirect_uri": {f.redirect}, "code_verifier": {f.verifier},
		"share_key_usage": {"true"}}
	payload := f.call(f.Token, form, 200)
	require.NotContains(t, payload, "limits")
	var exchanged struct {
		Token string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal([]byte(payload), &exchanged))
	require.NotContains(t, f.call(f.Status, exchanged.Token, 200), "limits")
	old := "mtodo_" + todoRandom()
	legacy := []byte(`{"UID":7,"Version":13,"GroupID":5,"KeyID":22,"Model":"text-1","ShareLimits":true}`)
	require.NoError(t, f.cache.Save(t.Context(), todoCacheKey("grant", old), legacy, todoTTL))
	require.NotContains(t, f.call(f.Status, old, 200), "limits")
}

func TestTodoOAuthKeyLimitsArePrivateAndCurrent(t *testing.T) {
	f := todoSetup(t)
	k := &f.billing.keys[0]
	now := time.Now().UTC().Truncate(time.Second)
	active, expired, expiry := now.Add(-time.Hour), now.Add(-25*time.Hour), now.Add(48*time.Hour)
	k.Quota, k.QuotaUsed = 8, 0.00125
	k.RateLimit5h, k.Usage5h, k.Window5hStart = 2, 0.25, &active
	k.RateLimit1d, k.Usage1d, k.Window1dStart = 3, 2.5, &expired
	k.RateLimit7d, k.Usage7d = 4, 3.5
	k.ExpiresAt = &expiry
	k.IPWhitelist = []string{"192.0.2.1"}
	expected := []todoLimit{
		{Period: "total", Limit: 8, Used: 0.00125},
		{Period: "5h", Limit: 2, Used: 0.25, ResetAt: new(active.Add(5 * time.Hour))},
		{Period: "1d", Limit: 3}, {Period: "7d", Limit: 4},
	}
	options := todoData(t, f.call(f.Options, f.req, 200))
	require.NotContains(t, options, "192.0.2.1")
	require.NotContains(t, options, "other")
	var choices struct{ Keys []todoKeyChoice }
	require.NoError(t, json.Unmarshal([]byte(options), &choices))
	require.Len(t, choices.Keys, 1)
	require.True(t, choices.Keys[0].Restricted)
	require.Equal(t, expected, choices.Keys[0].Limits)
	previous := f.issue()
	require.NotContains(t, f.call(f.Status, previous, 200), "limits")
	f.req.ShareKeyUsage = true
	var data struct {
		Token  string      `json:"access_token"`
		Limits []todoLimit `json:"limits"`
	}
	raw := f.call(f.Token, f.code(), 200)
	require.NoError(t, json.Unmarshal([]byte(raw), &data))
	require.Equal(t, expected, data.Limits)
	for _, field := range []string{"常用", "key_id", "restricted", "192.0.2.1", "expiresAt"} {
		require.NotContains(t, raw, field)
	}
	k.QuotaUsed = 1
	expected[0].Used = 1
	status := f.call(f.Status, data.Token, 200)
	require.NotContains(t, status, "常用")
	require.NotContains(t, status, "key_id")
	require.NoError(t, json.Unmarshal([]byte(status), &data))
	require.Equal(t, expected, data.Limits)
	require.NotContains(t, f.call(f.Status, previous, 200), "limits")
	f.call(f.Revoke, url.Values{"token": {data.Token}}, 200)
	f.call(f.Status, data.Token, 401)
	require.NotContains(t, f.call(f.Status, previous, 200), "limits")
}
