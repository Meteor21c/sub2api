//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func availabilityLargeTestPNG(t *testing.T, width, height int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{
				R: uint8((x*37 + y*17) % 256),
				G: uint8((x*13 + y*53 + x*y) % 256),
				B: uint8((x*71 + y*29 + (x ^ y)) % 256),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestAvailabilityCatalogMarksImageGenerationModality(t *testing.T) {
	group := &Group{ID: 23, Platform: PlatformOpenAI, Status: StatusActive}
	accounts := []Account{
		{
			ID: 38, Name: "Uapi_image", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"gpt-image-2":            "gpt-image-2",
					"gpt-image-2.6-sunburst": "gpt-image-2.6-sunburst",
					"gpt-6-astra":            "gpt-6-astra",
				},
			},
		},
		{
			ID: 169, Name: "uapi_banana_flash", Platform: PlatformGemini, Type: AccountTypeAPIKey,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"nano-banana-2":      "nano-banana-2",
					"gemini-3-pro-image": "gemini-3-pro-image",
					"gemini-3.1-pro":     "gemini-3.1-pro",
				},
			},
		},
		{
			ID: 29, Name: "grok_heavy", Platform: PlatformGrok, Type: AccountTypeOAuth,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"grok-imagine-image": "grok-imagine-image",
					"grok-4.6":           "grok-4.6",
				},
			},
		},
	}

	models := buildAvailabilityModels(group, accounts, map[string]AvailabilityLastTest{})
	byID := make(map[string]AvailabilityModel, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}

	for _, id := range []string{"gpt-image-2", "gpt-image-2.6-sunburst", "nano-banana-2", "gemini-3-pro-image", "grok-imagine-image"} {
		require.Equal(t, AvailabilityModalityImage, byID[id].Modality, "model %s should be image modality", id)
	}
	for _, id := range []string{"gpt-6-astra", "gemini-3.1-pro", "grok-4.6"} {
		require.Equal(t, AvailabilityModalityText, byID[id].Modality, "model %s should be text modality", id)
	}
}

func TestAvailabilityStreamDeliversOpenAIImageAndCompactsStoredThumbnail(t *testing.T) {
	largeB64 := availabilityLargeTestPNG(t, 640, 640)
	fullDataURL := "data:image/png;base64," + largeB64
	require.Greater(t, len(largeB64), availabilityInlinePersistMaxBytes)

	account := &Account{
		ID: 38, Name: "Uapi_image", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{
			"api_key":  "test-fixture-only",
			"base_url": "https://api.hajimi.chat",
		},
		AccountGroups: []AccountGroup{{GroupID: 12}},
	}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"data":[{"b64_json":"` + largeB64 + `","revised_prompt":"A cute cat astronaut"}],"usage":{"input_tokens":18,"output_tokens":1024,"total_tokens":1042}}`,
		)),
	}}
	svc, repo := availabilityVisionFixture(account, "gpt-image-2", upstream)

	var events []AvailabilityEvent
	err := svc.StreamTurn(context.Background(), 17, 1, AvailabilityStreamTurnInput{
		Prompt:          "draw a cat astronaut",
		ClientRequestID: "img-turn-1",
	}, func(event AvailabilityEvent) error {
		events = append(events, event)
		return nil
	})
	require.NoError(t, err)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "/v1/images/generations", upstream.lastReq.URL.Path)
	require.Equal(t, "draw a cat astronaut", gjson.GetBytes(upstream.lastBody, "prompt").String())

	// Live stream delivers full-resolution image in image event and turn_completed.
	var liveImageEvent *AvailabilityEvent
	var terminalEvent *AvailabilityEvent
	for i := range events {
		if events[i].Type == AvailabilityEventImage {
			liveImageEvent = &events[i]
		}
		if events[i].Type == AvailabilityEventTurnCompleted {
			terminalEvent = &events[i]
		}
	}
	require.NotNil(t, liveImageEvent)
	require.NotNil(t, liveImageEvent.Image)
	require.Equal(t, fullDataURL, liveImageEvent.Image.URL)
	require.False(t, liveImageEvent.Image.Preview)

	require.NotNil(t, terminalEvent)
	require.NotNil(t, terminalEvent.Turn)
	require.Equal(t, "A cute cat astronaut", terminalEvent.Turn.Content)
	require.Len(t, terminalEvent.Turn.Images, 1)
	require.Equal(t, fullDataURL, terminalEvent.Turn.Images[0].URL)
	require.False(t, terminalEvent.Turn.Images[0].Preview)
	require.NotNil(t, terminalEvent.Turn.Usage)
	require.Equal(t, 1042, terminalEvent.Turn.Usage.TotalTokens)

	// Persisted DB turn & event log store compact JPEG thumbnails so Postgres never bloats.
	require.Len(t, repo.turn.Images, 1)
	require.True(t, repo.turn.Images[0].Preview)
	require.Equal(t, "image/jpeg", repo.turn.Images[0].MimeType)
	require.Less(t, len(repo.turn.Images[0].URL), len(fullDataURL))

	for _, stored := range repo.events {
		if stored.Type == AvailabilityEventImage {
			require.NotNil(t, stored.Image)
			require.True(t, stored.Image.Preview)
		}
		if stored.Type == AvailabilityEventTurnCompleted && stored.Turn != nil && len(stored.Turn.Images) > 0 {
			require.True(t, stored.Turn.Images[0].Preview)
		}
	}
}

func TestAvailabilityStreamSupportsGeminiNanoBananaAndPlainJSON(t *testing.T) {
	tinyB64 := strings.TrimPrefix(availabilityTestPNG(t, 16), "data:image/png;base64,")
	account := &Account{
		ID: 169, Name: "uapi_banana_flash", Platform: PlatformGemini, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{
			"api_key":  "test-fixture-only",
			"base_url": "https://image.hajimi.chat",
			"model_mapping": map[string]any{
				"nano-banana-2": "nano-banana-2",
			},
		},
		AccountGroups: []AccountGroup{{GroupID: 12}},
	}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"candidates":[{"content":{"parts":[{"text":"done"},{"inline_data":{"mime_type":"image/png","data":"` + tinyB64 + `"}}]},"finishReason":"STOP"}]}`,
		)),
	}}
	svc, repo := availabilityVisionFixture(account, "nano-banana-2", upstream)

	var events []AvailabilityEvent
	err := svc.StreamTurn(context.Background(), 17, 1, AvailabilityStreamTurnInput{
		Prompt:          "draw a banana",
		ClientRequestID: "nano-turn-1",
	}, func(event AvailabilityEvent) error {
		events = append(events, event)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"TEXT", "IMAGE"}, []string{
		gjson.GetBytes(upstream.lastBody, "generationConfig.responseModalities.0").String(),
		gjson.GetBytes(upstream.lastBody, "generationConfig.responseModalities.1").String(),
	})
	require.Equal(t, AvailabilityTurnSucceeded, repo.turn.Status)
	require.Equal(t, "done", repo.turn.Content)
	require.Len(t, repo.turn.Images, 1)
	require.Equal(t, "data:image/png;base64,"+tinyB64, repo.turn.Images[0].URL)
}

func TestAvailabilitySanitizeGeneratedImageRejectsUnsafeURLs(t *testing.T) {
	for _, raw := range []string{
		"",
		"javascript:alert(1)",
		"data:image/svg+xml;base64,PHN2Zy8+",
		"data:text/html;base64,PGh0bWw+",
		"ftp://example.com/a.png",
		"https://user:pass@example.com/a.png",
	} {
		img, ok := sanitizeAvailabilityGeneratedImage(raw, "")
		require.False(t, ok, "should reject %q", raw)
		require.Nil(t, img)
	}

	okImg, ok := sanitizeAvailabilityGeneratedImage("https://cdn.example.com/out.png", "image/png")
	require.True(t, ok)
	require.Equal(t, "https://cdn.example.com/out.png", okImg.URL)
	require.Equal(t, "image/png", okImg.MimeType)
}
