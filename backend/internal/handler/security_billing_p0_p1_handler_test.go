//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestP0_LiveRejectsStandardModeUntilBillingImplemented(t *testing.T) {
	gin.SetMode(gin.TestMode)

	h := &OpenAIGatewayHandler{
		cfg: &config.Config{RunMode: config.RunModeStandard},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		groupID := int64(1)
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID:      10,
			GroupID: &groupID,
			Group:   &service.Group{ID: 1, Platform: service.PlatformOpenAI, AllowLive: true},
			User:    &service.User{ID: 20, Status: service.StatusActive},
		})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 20, Concurrency: 1})
		c.Next()
	})
	router.POST("/v1/live", h.Live)

	req := httptest.NewRequest(http.MethodPost, "/v1/live", strings.NewReader(`{"sdp":"v=0","session":{"model":"gpt-realtime"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusNotImplemented, rec.Code)
	require.Contains(t, rec.Body.String(), "not_implemented_error")
}

func TestP1_GrokCustomVoicesRejectsUnownedOrCrossTenantVoiceID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{RunMode: config.RunModeSimple}
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)

	gw := &service.OpenAIGatewayService{}
	groupID := int64(88)
	require.NoError(t, gw.BindGrokCustomVoiceOwner(context.Background(), &groupID, "voice_owned_by_100", 100, 1000, 501))

	h := &OpenAIGatewayHandler{
		gatewayService:      gw,
		billingCacheService: billing,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   &ConcurrencyHelper{concurrencyService: service.NewConcurrencyService(nil)},
		cfg:                 cfg,
	}

	for _, tc := range []struct {
		name     string
		method   string
		endpoint string
		userID   int64
		apiKeyID int64
	}{
		{name: "cross_tenant_get", method: http.MethodGet, endpoint: "custom-voices/voice_owned_by_100", userID: 200, apiKeyID: 2000},
		{name: "cross_tenant_audio", method: http.MethodGet, endpoint: "custom-voices/voice_owned_by_100/audio", userID: 200, apiKeyID: 2000},
		{name: "cross_tenant_patch", method: http.MethodPatch, endpoint: "custom-voices/voice_owned_by_100", userID: 200, apiKeyID: 2000},
		{name: "cross_tenant_delete", method: http.MethodDelete, endpoint: "custom-voices/voice_owned_by_100", userID: 200, apiKeyID: 2000},
		{name: "unknown_voice_get", method: http.MethodGet, endpoint: "custom-voices/voice_unknown", userID: 100, apiKeyID: 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
					ID:      tc.apiKeyID,
					GroupID: &groupID,
					Group:   &service.Group{ID: groupID, Platform: service.PlatformGrok},
					User:    &service.User{ID: tc.userID, Status: service.StatusActive},
				})
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: tc.userID, Concurrency: 1})
				c.Next()
			})
			router.Handle(tc.method, "/v1/custom-voices/*rest", func(c *gin.Context) {
				h.GrokVoice(c, tc.endpoint)
			})
			body := ""
			if tc.method == http.MethodPatch {
				body = `{"name":"hijacked"}`
			}
			req := httptest.NewRequest(tc.method, "/v1/"+tc.endpoint, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "Custom voice not found")
		})
	}
}

func TestP0_OpenAIResponsesWebSocket_CrossTenantPreviousResponseIDRejectedBeforeUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	groupID := int64(4299)
	account := service.Account{
		ID:          9991,
		Name:        "openai-shared-ws",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 4,
		Credentials: map[string]any{
			"api_key":  "sk-shared",
			"base_url": upstream.URL + "/v1",
		},
		Extra: map[string]any{
			"responses_websockets_v2_enabled": true,
			"responses_websockets_v2_mode":    service.OpenAIWSIngressModePassthrough,
		},
	}

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.IngressModeDefault = service.OpenAIWSIngressModePassthrough
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	accountRepo := &openAIWSUsageHandlerAccountRepoStub{account: account}
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCacheSvc.Stop)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		&compositeWSHTTPUpstream{},
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	// Bind resp_victim_ws_1 to Tenant A (user 1001, key 2001) on shared account 9991.
	require.NoError(t, gatewaySvc.BindOpenAIHTTPResponseOwner(context.Background(), groupID, "resp_victim_ws_1", 1001, 2001))

	cache := &concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	}
	h := &OpenAIGatewayHandler{
		cfg:                 cfg,
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
	}

	// Attacker is Tenant B (user 1002, key 2002) in the same group.
	attackerKey := &service.APIKey{
		ID:      2002,
		GroupID: &groupID,
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI},
		User:    &service.User{ID: 1002, Status: service.StatusActive},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), attackerKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1002, Concurrency: 1})
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	srv := httptest.NewServer(router)
	defer srv.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	conn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	require.NoError(t, conn.Write(writeCtx, coderws.MessageText, []byte(
		`{"type":"response.create","model":"gpt-5.4","previous_response_id":"resp_victim_ws_1","input":"steal context"}`,
	)))
	cancelWrite()

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, rawEvent, err := conn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "previous_response_not_found", gjson.GetBytes(rawEvent, "error.code").String())

	readCloseCtx, cancelReadClose := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, closeReadErr := conn.Read(readCloseCtx)
	cancelReadClose()
	require.Error(t, closeReadErr)
	var closeErr coderws.CloseError
	require.ErrorAs(t, closeReadErr, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
	require.Equal(t, int32(0), upstreamHits.Load(), "cross-tenant previous_response_id must never reach upstream")
}

func TestP0_OpenAIResponsesWebSocket_StandardModeRechecksBalanceOnTurn2(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var upstreamTurns atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		for {
			readCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			_, _, readErr := conn.Read(readCtx)
			cancel()
			if readErr != nil {
				return
			}
			turn := upstreamTurns.Add(1)
			resp := `{"type":"response.completed","response":{"id":"resp_bal_turn_` + string(rune('0'+turn)) + `","model":"gpt-5.4","usage":{"input_tokens":5,"output_tokens":5}}}`
			writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
			_ = conn.Write(writeCtx, coderws.MessageText, []byte(resp))
			cancelWrite()
		}
	}))
	defer upstream.Close()

	groupID := int64(4298)
	account := service.Account{
		ID:          9992,
		Name:        "openai-ws-balance-check",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 4,
		Credentials: map[string]any{
			"api_key":  "sk-bal",
			"base_url": upstream.URL + "/v1",
		},
		Extra: map[string]any{
			"responses_websockets_v2_enabled": true,
			"responses_websockets_v2_mode":    service.OpenAIWSIngressModePassthrough,
		},
	}

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeStandard
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.IngressModeDefault = service.OpenAIWSIngressModePassthrough
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

	balance := &atomic.Int64{}
	balance.Store(100) // $1.00 in cents
	billingCache := &wsTurnBalanceCacheMock{balanceCents: balance}
	billingCacheSvc := service.NewBillingCacheService(billingCache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCacheSvc.Stop)

	accountRepo := &openAIWSUsageHandlerAccountRepoStub{account: account}
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		&compositeWSHTTPUpstream{},
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	cache := &concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	}
	h := &OpenAIGatewayHandler{
		cfg:                 cfg,
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
	}

	apiKey := &service.APIKey{
		ID:      3001,
		GroupID: &groupID,
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard},
		User:    &service.User{ID: 3000, Status: service.StatusActive, Balance: 1.0},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 3000, Concurrency: 1})
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	srv := httptest.NewServer(router)
	defer srv.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	conn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()

	// Turn 1 succeeds while balance is $1.00.
	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	require.NoError(t, conn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","input":"turn 1"}`)))
	cancelWrite()

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, ev1, err := conn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(ev1, "type").String())

	// Exhaust balance to $0 before Turn 2.
	balance.Store(0)

	// Turn 2 must be rejected by BeforeTurn CheckBillingEligibility in standard mode!
	writeCtx2, cancelWrite2 := context.WithTimeout(context.Background(), 3*time.Second)
	require.NoError(t, conn.Write(writeCtx2, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","input":"turn 2 free spend"}`)))
	cancelWrite2()

	readCtx2, cancelRead2 := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = conn.Read(readCtx2)
	cancelRead2()
	require.Error(t, err)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
	require.Contains(t, closeErr.Reason, "billing check failed")
	require.Equal(t, int32(1), upstreamTurns.Load(), "Turn 2 with zero balance must never reach upstream")
}

type wsTurnBalanceCacheMock struct {
	service.BillingCache
	balanceCents *atomic.Int64
}

func (m *wsTurnBalanceCacheMock) GetUserBalance(_ context.Context, _ int64) (float64, error) {
	return float64(m.balanceCents.Load()) / 100.0, nil
}

func (m *wsTurnBalanceCacheMock) DeductUserBalance(_ context.Context, _ int64, _ float64) error {
	return nil
}

func TestP0_GrokRealtimeBillsObservedAudioEvenOnMalformedJSONClose(t *testing.T) {
	gin.SetMode(gin.TestMode)

	audioSent := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()

		// Send one upstream audio delta frame to mark audioObserved = true.
		writeCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		_ = conn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.output_audio.delta","delta":"AAAA"}`))
		cancel()
		close(audioSent)

		// Keep socket open until client triggers malformed JSON close.
		_, _, _ = conn.Read(r.Context())
	}))
	defer upstream.Close()

	groupID := int64(4310)
	account := service.Account{
		ID:          9995,
		Name:        "grok-realtime-test",
		Platform:    service.PlatformGrok,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 4,
		Credentials: map[string]any{
			"api_key":  "xai-test",
			"base_url": upstream.URL + "/v1",
		},
	}

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCacheSvc.Stop)
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 4)}
	accountRepo := &openAIWSUsageHandlerAccountRepoStub{account: account}
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		usageRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		&compositeWSHTTPUpstream{},
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	cache := &concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	}
	h := &OpenAIGatewayHandler{
		cfg:                 cfg,
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
	}

	realtimePrice := 0.05
	apiKey := &service.APIKey{
		ID:      3101,
		GroupID: &groupID,
		Group: &service.Group{
			ID:                       groupID,
			Platform:                 service.PlatformGrok,
			AudioRealtimePricePerMin: &realtimePrice,
		},
		User: &service.User{ID: 3100, Status: service.StatusActive},
	}
	done := make(chan struct{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 3100, Concurrency: 1})
		c.Next()
	})
	router.GET("/v1/realtime", func(c *gin.Context) {
		defer close(done)
		h.GrokRealtime(c)
	})
	srv := httptest.NewServer(router)
	defer srv.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	conn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/realtime?model=grok-voice-latest", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()

	// Read the audio delta frame so audioObserved is definitely set.
	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = conn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	<-audioSent
	time.Sleep(15 * time.Millisecond)

	// Send malformed JSON to trigger a non-expected proxy error (previously bypassed billing!).
	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	_ = conn.Write(writeCtx, coderws.MessageText, []byte(`{not-valid-json`))
	cancelWrite()

	// Complete the close handshake so coder/websocket's conn.Close returns immediately.
	readCloseCtx, cancelReadClose := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, closeErr := conn.Read(readCloseCtx)
	cancelReadClose()
	require.Error(t, closeErr)
	require.Equal(t, coderws.StatusInternalError, coderws.CloseStatus(closeErr))

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("GrokRealtime handler did not exit after malformed JSON")
	}

	select {
	case usageLog := <-usageRepo.created:
		require.NotNil(t, usageLog)
	case <-time.After(2 * time.Second):
		t.Fatal("observed realtime audio must still be billed after malformed JSON termination")
	}
}
