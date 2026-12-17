package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func fixtureHajimiVideoAccount() *Account {
	return &Account{
		ID: 42, Platform: PlatformGrok, Type: AccountTypeAPIKey, Concurrency: 1,
		Credentials: map[string]any{
			"base_url": hajimiVideoBase,
			"api_key":  "video-test-key",
			"model_mapping": map[string]any{
				"seedance-2.0":                     "seedance-2.0",
				"sd 933":                           "sd 933",
				"sd2.5pp":                          "sd2.5pp",
				"dola-seedance-20-fast-text-video": "dola-seedance-20-fast-text-video",
				"MiniMax-H3":                       "MiniMax-H3",
			},
		},
	}
}

func TestIsHajimiVideoAccount(t *testing.T) {
	account := fixtureHajimiVideoAccount()
	for _, value := range []string{"https://canvas.hajimi.chat", "https://canvas.hajimi.chat/", hajimiVideoBase + "/"} {
		account.Credentials["base_url"] = value
		require.True(t, IsHajimiVideoAccount(account), value)
	}
	for _, value := range []string{
		"http://canvas.hajimi.chat",
		"https://canvas.hajimi.chat.invalid",
		"https://canvas.hajimi.chat:8443",
		"https://example.invalid@canvas.hajimi.chat",
		hajimiVideoBase + "/images",
		hajimiVideoBase + "?origin=elsewhere",
		hajimiVideoBase + "#fragment",
	} {
		account.Credentials["base_url"] = value
		require.False(t, IsHajimiVideoAccount(account), value)
	}
	account.Credentials["base_url"] = hajimiVideoBase
	account.Type = AccountTypeOAuth
	require.False(t, IsHajimiVideoAccount(account))
	require.True(t, IsHajimiVideoModel("sd 933"))
	require.False(t, IsHajimiVideoModel("sd933"))
	require.False(t, IsHajimiVideoModel("minimax-h3"))
}

func TestHajimiVideoAccountMappingAndCapability(t *testing.T) {
	account := fixtureHajimiVideoAccount()
	account.Credentials["model_mapping"] = map[string]any{
		"sd 933": "sd 933", "MiniMax-H3": "minimax-h3", "grok-4.5": "grok-4.5", "seedance-*": "seedance-*",
	}
	require.Equal(t, map[string]string{"sd 933": "sd 933"}, account.GetModelMapping())
	require.True(t, account.IsModelSupported("sd 933"))
	require.False(t, account.IsModelSupported("sd933"))
	require.False(t, account.IsModelSupported("seedance-2.0"))
	require.False(t, account.IsModelSupported("grok-4.5"))
	require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityGrokMediaGeneration))
}

func TestPrepareHajimiVideoCreate(t *testing.T) {
	account := fixtureHajimiVideoAccount()
	for _, tt := range []struct{ name, input, want string }{
		{
			"UTF8 prompt and typed Studio references",
			`{"model":"seedance-2.0","prompt":"海边散步","duration":5,"reference_images":["https://example.test/a.png","video:https://example.test/v.mp4","audio:https://example.test/a.mp3"]}`,
			`{"model":"seedance-2.0","prompt":"海边散步","seconds":5,"images":["https://example.test/a.png"],"videos":["https://example.test/v.mp4"],"audios":["https://example.test/a.mp3"]}`,
		},
		{
			"sd 933 object arrays and documented profile",
			`{"model":"sd 933","prompt":"waves","seconds":15,"images":["https://example.test/a.png"],"audios":[{"url":"https://example.test/a.mp3"}],"aspect_ratio":"9:16","resolution":"1080P"}`,
			`{"model":"sd 933","prompt":"waves","seconds":15,"images":[{"url":"https://example.test/a.png"}],"audios":[{"url":"https://example.test/a.mp3"}],"aspect_ratio":"9:16","resolution":"1080p"}`,
		},
		{
			"sd2.5pp strict special request",
			`{"model":"sd2.5pp","prompt":"waves","duration":30,"resolution":"720p","watermark":false,"references":[{"kind":"image","data":"data:image/png;base64,YWJj"}],"reference_images":["video:https://example.test/v.mp4"]}`,
			`{"model":"sd2.5pp","prompt":"waves","seconds":30,"resolution":"720p","mode":"omni_reference","references":[{"kind":"image","data":"data:image/png;base64,YWJj"},{"kind":"video","data":"https://example.test/v.mp4"}]}`,
		},
		{
			"fixed model omits seconds",
			`{"model":"dola-seedance-20-fast-text-video","prompt":"waves","mode":"text"}`,
			`{"model":"dola-seedance-20-fast-text-video","prompt":"waves"}`,
		},
		{
			"MiniMax minimum duration",
			`{"model":"MiniMax-H3","prompt":"waves","seconds":3,"resolution":"720p"}`,
			`{"model":"MiniMax-H3","prompt":"waves","seconds":3,"resolution":"720p"}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err := PrepareHajimiVideoCreate(account, []byte(tt.input), "application/json; charset=utf-8")
			require.NoError(t, err)
			require.JSONEq(t, tt.want, string(out))
		})
	}
	for _, invalid := range []string{
		`{"model":"seedance-2.0","prompt":" "}`,
		`{"model":"seedance-2.0","Prompt":"waves"}`,
		`{"model":"seedance-2.0","prompt":"first","prompt":"second"}`,
		`{"model":"seedance-2.0","prompt":"waves","duration":5,"seconds":6}`,
		`{"model":"seedance-2.0","prompt":"waves","n":2}`,
		`{"model":"seedance-2.0","prompt":"waves","images":["https://127.0.0.1/a.png"]}`,
		`{"model":"seedance-2.0","prompt":"waves","images":[{"url":"https://example.test/a.png","url":"https://example.test/b.png"}]}`,
		`{"model":"seedance-2.0-900","prompt":"waves"}`,
		`{"model":"sd 933","prompt":"waves","aspect_ratio":"16:9"}`,
		`{"model":"sd 933","prompt":"waves","resolution":"720p"}`,
		`{"model":"MiniMax-H3","prompt":"waves","duration":2}`,
		`{"model":"minimax-h3","prompt":"waves","duration":3}`,
		`{"model":"dola-seedance-20-fast-text-video","prompt":"waves","seconds":5}`,
		`{"model":"sd2.5pp","prompt":"waves","seconds":5,"reference_images":["audio:https://example.test/a.mp3"]}`,
		`{"model":"sd2.5pp","prompt":"waves","seconds":5.1,"images":["https://example.test/a.png"]}`,
		`{"model":"sd2.5pp","prompt":"waves","seconds":5,"images":["http://example.test/a.png"]}`,
		`{"model":"sd2.5pp","prompt":"waves","seconds":5,"references":[{"kind":"image","data":"data:image/png;base64,!?"}]}`,
		`{"model":"sd2.5pp","prompt":"waves","seconds":5,"references":[{"kind":"image","data":"https://example.test/a.png","data":"https://example.test/b.png"}]}`,
	} {
		_, err := PrepareHajimiVideoCreate(account, []byte(invalid), "application/json")
		var validation *GrokMediaInputValidationError
		require.ErrorAs(t, err, &validation, invalid)
	}
}

func hajimiVideoTestResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestForwardHajimiVideoCreateWaitsForBinding(t *testing.T) {
	account := fixtureHajimiVideoAccount()
	upstream := &httpUpstreamRecorder{resp: hajimiVideoTestResponse(http.StatusOK,
		`{"id":"task_fixture","object":"video","model":"seedance-2.0","status":"queued","progress":0,"created_at":1794567875,"url":"https://private-origin.test/file"}`)}
	upstream.resp.Header.Set("Set-Cookie", "private-cookie")
	svc := &OpenAIGatewayService{httpUpstream: upstream}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos/generations", nil)

	result, err := svc.ForwardGrokMedia(context.Background(), ctx, account, GrokMediaEndpointVideosGenerations, "",
		[]byte(`{"model":"seedance-2.0","prompt":"waves","duration":5}`), "application/json")
	require.NoError(t, err)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, hajimiVideoBase+"/videos", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer video-test-key", upstream.lastReq.Header.Get("Authorization"))
	require.True(t, HTTPUpstreamRedirectsDisabled(upstream.lastReq.Context()))
	require.True(t, HTTPUpstreamPublicHostsOnly(upstream.lastReq.Context()))
	require.Equal(t, "task_fixture", result.ResponseID)
	require.Equal(t, 5, result.VideoDurationSeconds)
	require.False(t, ctx.Writer.Written())
	require.Empty(t, recorder.Body.String())

	WriteHajimiVideoCreateResponse(ctx, result)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Empty(t, recorder.Header().Get("Set-Cookie"))
	require.JSONEq(t, `{"id":"task_fixture","request_id":"task_fixture","object":"video","status":"pending","progress":0,"model":"seedance-2.0","created_at":1794567875}`, recorder.Body.String())
}

func TestForwardHajimiVideoCreateDoesNotFailoverUnconfirmedSubmission(t *testing.T) {
	account := fixtureHajimiVideoAccount()
	for _, test := range []struct {
		status       int
		body         string
		transportErr error
	}{
		{http.StatusTemporaryRedirect, "", nil},
		{http.StatusBadGateway, `{"error":{"message":"failure"}}`, nil},
		{http.StatusOK, `{"status":"queued"}`, nil},
		{0, "", errors.New("connection reset")},
	} {
		upstream := &httpUpstreamRecorder{resp: hajimiVideoTestResponse(test.status, test.body), err: test.transportErr}
		upstream.resp.Header.Set("Location", "https://different-origin.test/upload")
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		_, err := svc.ForwardGrokMedia(context.Background(), ctx, account, GrokMediaEndpointVideosGenerations, "",
			[]byte(`{"model":"seedance-2.0","prompt":"waves"}`), "application/json")
		require.ErrorIs(t, err, ErrHajimiVideoCreationUnconfirmed)
		require.Len(t, upstream.requests, 1)
		require.False(t, ctx.Writer.Written())
	}
}

func TestForwardHajimiVideoStatusAndRangeContent(t *testing.T) {
	account := fixtureHajimiVideoAccount()
	upstream := &httpUpstreamRecorder{resp: hajimiVideoTestResponse(http.StatusOK,
		`{"id":"task_fixture","model":"seedance-2.0","status":"completed","progress":80,"video":{"url":"https://private-origin.test/file"}}`)}
	svc := &OpenAIGatewayService{httpUpstream: upstream}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/task_fixture", nil)

	result, err := svc.ForwardGrokMedia(context.Background(), ctx, account, GrokMediaEndpointVideoStatus, "task_fixture", nil, "")
	require.NoError(t, err)
	require.Equal(t, 1, result.VideoCount)
	require.True(t, IsGrokVideoStatusBillable(recorder.Body.Bytes()))
	require.JSONEq(t, `{"id":"task_fixture","request_id":"task_fixture","object":"video","model":"seedance-2.0","status":"done","progress":100,"video":{"url":"/v1/videos/task_fixture/content"}}`, recorder.Body.String())

	upstream.resp = &http.Response{
		StatusCode: http.StatusPartialContent,
		Header: http.Header{
			"Content-Type":        {"application/octet-stream"},
			"Content-Range":       {"bytes 0-3/20"},
			"Content-Disposition": {"attachment; filename=private-origin.mp4"},
		},
		ContentLength: 4,
		Body:          io.NopCloser(strings.NewReader("mp4!")),
	}
	recorder = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/task_fixture/content", nil)
	ctx.Request.Header.Set("Range", "bytes=0-3")
	result, err = svc.ForwardGrokMedia(context.Background(), ctx, account, GrokMediaEndpointVideoContent, "task_fixture", nil, "")
	require.NoError(t, err)
	require.Equal(t, 1, result.VideoCount)
	require.Equal(t, hajimiVideoBase+"/videos/task_fixture/content", upstream.lastReq.URL.String())
	require.Equal(t, "bytes=0-3", upstream.lastReq.Header.Get("Range"))
	require.Equal(t, "Bearer video-test-key", upstream.lastReq.Header.Get("Authorization"))
	require.True(t, HTTPUpstreamRedirectsDisabled(upstream.lastReq.Context()))
	require.Equal(t, http.StatusPartialContent, recorder.Code)
	require.Equal(t, "video/mp4", recorder.Header().Get("Content-Type"))
	require.Equal(t, "bytes 0-3/20", recorder.Header().Get("Content-Range"))
	require.Empty(t, recorder.Header().Get("Content-Disposition"))
	require.Equal(t, "mp4!", recorder.Body.String())
}

func TestNormalizeHajimiVideoFailedStatus(t *testing.T) {
	body := []byte(`{"id":"task_fixture","status":"failed","error":{"message":"private-origin.test rejected reference"}}`)
	normalized, err := NormalizeHajimiVideoStatus(body, "task_fixture", "")
	require.NoError(t, err)
	require.JSONEq(t, `{"id":"task_fixture","request_id":"task_fixture","object":"video","status":"failed","progress":0,"error":{"message":"视频生成失败"}}`, string(normalized))
	require.False(t, IsGrokVideoStatusBillable(normalized))
	_, err = NormalizeHajimiVideoStatus(body, "task_another", "")
	require.Error(t, err)
}
