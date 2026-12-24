//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func availabilityTestPNG(t *testing.T, width int) string {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, png.Encode(&out, image.NewRGBA(image.Rect(0, 0, width, 16))))
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}

func TestAvailabilityVisionValidatesImageBeforeUsingIt(t *testing.T) {
	valid := availabilityTestPNG(t, 16)
	img, err := parseAvailabilityImage(valid)
	require.NoError(t, err)
	require.Equal(t, "image/png", img.mime)
	require.Len(t, img.digest, 64)
	for _, tc := range []struct{ input, reason string }{
		{"https://example.test/not-downloaded.png", "AVAILABILITY_INVALID_IMAGE"},
		{"data:image/svg+xml;base64,PHN2Zy8+", "AVAILABILITY_INVALID_IMAGE"},
		{"data:image/png;base64,????", "AVAILABILITY_INVALID_IMAGE"},
		{"data:image/png;base64,aGVsbG8=", "AVAILABILITY_INVALID_IMAGE"},
		{strings.Replace(valid, "image/png", "image/jpeg", 1), "AVAILABILITY_INVALID_IMAGE"},
		{"data:image/png;base64," + strings.Repeat("A", availabilityMaxImageBase64Size+4), "AVAILABILITY_IMAGE_TOO_LARGE"},
		{availabilityTestPNG(t, 8193), "AVAILABILITY_IMAGE_DIMENSIONS"},
	} {
		img, err := parseAvailabilityImage(tc.input)
		require.Nil(t, img)
		require.Equal(t, tc.reason, infraerrors.Reason(err))
	}
}

func TestAvailabilityVisionStreamCarriesTheAttachmentOnTheSelectedRoute(t *testing.T) {
	const prompt = "Describe this image."
	dataURL := availabilityTestPNG(t, 16)
	_, data, _ := strings.Cut(dataURL, ",")
	for _, tc := range []struct {
		name, platform, model, path, textField, imageField, wantImage string
		responses                                                     bool
		response                                                      func() *http.Response
	}{
		{"OpenAI Responses", PlatformOpenAI, "gpt-4o", "/v1/responses", "input.0.content.0.text", "input.0.content.1.image_url", dataURL, true, adaptiveCNResponsesTestResponse},
		{"Chat Completions", PlatformOpenAI, "gpt-4o", "/v1/chat/completions", "messages.0.content.0.text", "messages.0.content.1.image_url.url", dataURL, false, adaptiveCNChatTestResponse},
		{"Anthropic Messages", PlatformAnthropic, "claude-sonnet-4-6", "/v1/messages", "messages.0.content.0.text", "messages.0.content.1.source.data", data, false, adaptiveCNAnthropicTestResponse},
		{"Gemini", PlatformGemini, "gemini-2.5-flash", "/v1beta/models/gemini-2.5-flash:streamGenerateContent", "contents.0.parts.0.text", "contents.0.parts.1.inlineData.data", data, false, func() *http.Response {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(
					"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Gemini result\"}]},\"finishReason\":\"STOP\"}]}\n\n",
				)),
			}
		}},
		{"Grok Responses", PlatformGrok, "grok-4.3", "/v1/responses", "input.0.content.0.text", "input.0.content.1.image_url", dataURL, false, adaptiveCNResponsesTestResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{
				ID: 7, Name: "test account", Platform: tc.platform, Type: AccountTypeAPIKey, Status: StatusActive,
				Credentials: map[string]any{"api_key": "test-fixture-only", "base_url": "https://upstream.example"},
				Extra:       map[string]any{openai_compat.ExtraKeyResponsesSupported: tc.responses},
				AccountGroups: []AccountGroup{
					{GroupID: 12},
				},
			}
			upstream := &httpUpstreamRecorder{resp: tc.response()}
			svc, repo := availabilityVisionFixture(account, tc.model, upstream)
			var events []AvailabilityEvent
			collect := func(event AvailabilityEvent) error { events = append(events, event); return nil }
			input := AvailabilityStreamTurnInput{Prompt: prompt, ClientRequestID: "image-turn", ImageDataURL: dataURL}
			require.NoError(t, svc.StreamTurn(context.Background(), 17, 1, input, collect))
			require.Len(t, upstream.requests, 1)
			require.Equal(t, tc.path, upstream.lastReq.URL.Path)
			require.Equal(t, prompt, gjson.GetBytes(upstream.lastBody, tc.textField).String())
			require.Equal(t, tc.wantImage, gjson.GetBytes(upstream.lastBody, tc.imageField).String())
			require.Equal(t, AvailabilityTurnSucceeded, repo.turn.Status)
			require.True(t, repo.turn.HasImage)
			require.Equal(t, AvailabilityEventTurnCompleted, events[len(events)-1].Type)
			wire, err := json.Marshal(events)
			require.NoError(t, err)
			require.NotContains(t, string(wire), data)
			require.NotContains(t, string(wire), repo.turn.ImageDigest)

			// Reopening the same stream replays it once, but a changed or omitted
			// attachment may not reuse that request ID to spoof the result.
			require.NoError(t, svc.StreamTurn(context.Background(), 17, 1, input, collect))
			input.ImageDataURL = availabilityTestPNG(t, 20)
			require.ErrorIs(t, svc.StreamTurn(context.Background(), 17, 1, input, collect), ErrAvailabilityTurnConflict)
			input.ImageDataURL = ""
			require.ErrorIs(t, svc.StreamTurn(context.Background(), 17, 1, input, collect), ErrAvailabilityTurnConflict)
			require.Len(t, upstream.requests, 1)
		})
	}
}

func TestAvailabilityVisionDoesNotSilentlyRunAnImageGenerationProbe(t *testing.T) {
	account := &Account{
		ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, AccountGroups: []AccountGroup{{GroupID: 12}},
	}
	upstream := &httpUpstreamRecorder{}
	svc, repo := availabilityVisionFixture(account, "gpt-image-2", upstream)
	collect := func(AvailabilityEvent) error { return nil }
	input := AvailabilityStreamTurnInput{Prompt: "Describe this.", ClientRequestID: "bad-image", ImageDataURL: "https://example.test/image.png"}
	require.Error(t, svc.StreamTurn(context.Background(), 17, 1, input, collect))
	require.Nil(t, repo.turn)
	input.ClientRequestID = "valid-image"
	input.ImageDataURL = availabilityTestPNG(t, 16)
	require.NoError(t, svc.StreamTurn(context.Background(), 17, 1, input, collect))
	require.Equal(t, AvailabilityTurnFailed, repo.turn.Status)
	require.Contains(t, repo.turn.Error, accountTestVisionUnsupported)
	require.Empty(t, upstream.requests)
}

func TestAvailabilityVisionGroupFailoverKeepsTheImageAndRedactsUpstreamEchoes(t *testing.T) {
	dataURL := availabilityTestPNG(t, 16)
	_, data, _ := strings.Cut(dataURL, ",")
	account := &Account{
		ID: 7, Name: "primary", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1,
		Credentials:   map[string]any{"api_key": "primary-fixture", "base_url": "https://upstream.example"},
		AccountGroups: []AccountGroup{{GroupID: 12}},
	}
	backup := *account
	backup.ID, backup.Name, backup.Priority = 8, "backup", 2
	backup.Credentials = map[string]any{"api_key": "backup-fixture", "base_url": "https://upstream.example"}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader("unsupported input: " + dataURL))},
		adaptiveCNAnthropicTestResponse(),
	}}
	svc, repo := availabilityVisionFixture(account, "claude-sonnet-4-6", upstream)
	repo.conversation.AccountID = nil
	accountRepo := svc.accountRepo.(*mockAccountRepoForPlatform)
	accountRepo.accounts = []Account{*account, backup}
	accountRepo.accountsByID[backup.ID] = &backup
	svc.accountTest.gatewayService = &GatewayService{accountRepo: accountRepo, groupRepo: svc.groupRepo, cfg: svc.accountTest.cfg}

	input := AvailabilityStreamTurnInput{Prompt: "Describe this.", ClientRequestID: "vision-failover", ImageDataURL: dataURL}
	require.NoError(t, svc.StreamTurn(context.Background(), 17, 1, input, func(AvailabilityEvent) error { return nil }))
	require.Equal(t, AvailabilityTurnSucceeded, repo.turn.Status)
	require.Len(t, upstream.bodies, 2)
	require.Equal(t, "primary-fixture", upstream.requests[0].Header.Get("x-api-key"))
	require.Equal(t, "backup-fixture", upstream.requests[1].Header.Get("x-api-key"))
	for _, body := range upstream.bodies {
		require.Equal(t, data, gjson.GetBytes(body, "messages.0.content.1.source.data").String())
	}
	wire, err := json.Marshal(repo.events)
	require.NoError(t, err)
	require.Contains(t, string(wire), "image data omitted")
	require.NotContains(t, string(wire), data)
}

func TestAvailabilityVisionAdaptiveChatDoesNotDuplicateTheImageProbe(t *testing.T) {
	account := adaptiveCNAccountTestAccount(7, PlatformZhipu)
	svc, upstream := adaptiveCNAccountTestService(account, adaptiveCNChatTestResponse())
	c, _ := newTestContext()
	img, err := parseAvailabilityImage(availabilityTestPNG(t, 16))
	require.NoError(t, err)
	c.Set(accountTestVisionImageKey, img)
	require.NoError(t, svc.TestAccountConnection(c, account.ID, "glm-4.6v", "Describe this.", AccountTestModeDefault))
	require.Len(t, upstream.requests, 1)
	require.Equal(t, img.dataURL, gjson.GetBytes(upstream.lastBody, "messages.0.content.1.image_url.url").String())
}

func TestAvailabilityVisionAntigravityPreservesInlineImageInBothProtocols(t *testing.T) {
	img, err := parseAvailabilityImage(availabilityTestPNG(t, 16))
	require.NoError(t, err)
	probe := &AntigravityGatewayService{}
	geminiBody, err := probe.buildGeminiTestRequestWithPrompt("project", "gemini-2.5-flash", "Describe this.", img)
	require.NoError(t, err)
	claudeBody, err := probe.buildClaudeTestRequest("project", "claude-sonnet-4-6", "Describe this.", img)
	require.NoError(t, err)
	for _, body := range [][]byte{geminiBody, claudeBody} {
		require.Equal(t, img.data, gjson.GetBytes(body, "request.contents.0.parts.1.inlineData.data").String())
		require.Equal(t, img.mime, gjson.GetBytes(body, "request.contents.0.parts.1.inlineData.mimeType").String())
	}
}

func availabilityVisionFixture(account *Account, model string, upstream *httpUpstreamRecorder) (*AvailabilityV2Service, *availabilityV2TestRepo) {
	accountRepo := &mockAccountRepoForPlatform{accountsByID: map[int64]*Account{account.ID: account}}
	groupRepo := &mockGroupRepoForGateway{groups: map[int64]*Group{12: {ID: 12, Platform: account.Platform, Status: StatusActive, Hydrated: true}}}
	repo := &availabilityV2TestRepo{
		conversationOwner: 17,
		conversation:      &AvailabilityConversation{ID: 1, GroupID: 12, AccountID: &account.ID, Model: model},
	}
	probe := &AccountTestService{accountRepo: accountRepo, cfg: &config.Config{}, httpUpstream: upstream}
	return NewAvailabilityV2Service(repo, accountRepo, groupRepo, nil, probe), repo
}
