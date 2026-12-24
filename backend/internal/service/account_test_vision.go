package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
	_ "golang.org/x/image/webp"
)

const (
	availabilityMaxImageBytes      = 5 << 20
	availabilityMaxImageBase64Size = ((availabilityMaxImageBytes + 2) / 3) * 4
	// Allow JSON escaping for the existing prompt limit as well as a full image.
	AvailabilityMaxTurnRequestBytes = availabilityMaxImageBase64Size + 6*availabilityMaxPromptLength + 4*1024
	accountTestVisionImageKey       = "account_test_vision_image"
)

// A vision attachment is request-scoped, separate from the existing account
// test options for image editing, first frames and voice input.
type accountTestVisionImage struct {
	dataURL string
	mime    string
	data    string
	digest  string
}

func parseAvailabilityImage(dataURL string) (*accountTestVisionImage, error) {
	if dataURL == "" {
		return nil, nil
	}
	invalid := infraerrors.BadRequest("AVAILABILITY_INVALID_IMAGE", "upload a valid PNG, JPEG, or WebP image")
	header, data, ok := strings.Cut(dataURL, ",")
	if !ok {
		return nil, invalid
	}
	format := ""
	switch header {
	case "data:image/png;base64":
		format = "png"
	case "data:image/jpeg;base64":
		format = "jpeg"
	case "data:image/webp;base64":
		format = "webp"
	default:
		return nil, invalid
	}
	tooLarge := infraerrors.BadRequest("AVAILABILITY_IMAGE_TOO_LARGE", "image must be 5 MB or smaller")
	if len(data) > availabilityMaxImageBase64Size {
		return nil, tooLarge
	}
	if data == "" || strings.ContainsAny(data, "\r\n") {
		return nil, invalid
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil {
		return nil, invalid
	}
	if len(decoded) > availabilityMaxImageBytes {
		return nil, tooLarge
	}
	config, actual, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil || actual != format || config.Width <= 0 || config.Height <= 0 {
		return nil, invalid
	}
	if config.Width > 8192 || config.Height > 8192 || config.Width*config.Height > 24_000_000 {
		return nil, infraerrors.BadRequest("AVAILABILITY_IMAGE_DIMENSIONS", "image must be at most 8192 pixels per side and 24 megapixels")
	}
	digest := sha256.Sum256(decoded)
	return &accountTestVisionImage{dataURL: dataURL, mime: "image/" + format, data: data, digest: hex.EncodeToString(digest[:])}, nil
}

func accountTestVisionImageFrom(c *gin.Context) *accountTestVisionImage {
	value, _ := c.Get(accountTestVisionImageKey)
	img, _ := value.(*accountTestVisionImage)
	return img
}

const accountTestVisionUnsupported = "This test route does not accept image input. Select a chat model that supports images."

func (img *accountTestVisionImage) responsesPart() map[string]any {
	return map[string]any{"type": "input_image", "image_url": img.dataURL}
}

func (img *accountTestVisionImage) geminiPart() map[string]any {
	return map[string]any{"inlineData": map[string]any{"mimeType": img.mime, "data": img.data}}
}

func (img *accountTestVisionImage) anthropicPart() map[string]any {
	return map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": img.mime, "data": img.data}}
}

// Providers can include an offending input value in an error, including a
// truncated prefix. Strip it before saving diagnostics for the test.
func (img *accountTestVisionImage) redactEcho(message string) string {
	if img != nil && img.data != "" {
		if i := strings.Index(message, img.data[:min(len(img.data), 48)]); i >= 0 {
			return message[:i] + "[image data omitted]"
		}
	}
	return message
}

func accountTestErrorBody(c *gin.Context, body []byte) string {
	return accountTestVisionImageFrom(c).redactEcho(string(body))
}

// applyAccountTestVisionToMessages adds the image before marshaling the probe.
// The existing payloads use a single user message; fail rather than risk
// marking an image test successful after sending only the text.
func applyAccountTestVisionToMessages(c *gin.Context, payload map[string]any, protocol string) error {
	img := accountTestVisionImageFrom(c)
	if img == nil {
		return nil
	}
	field, textType := "messages", "text"
	var part map[string]any
	switch protocol {
	case APIProtocolResponses:
		field, textType = "input", "input_text"
		part = img.responsesPart()
	case APIProtocolChatCompletions:
		part = map[string]any{"type": "image_url", "image_url": map[string]any{"url": img.dataURL}}
	case APIProtocolAnthropic:
		part = img.anthropicPart()
	default:
		return fmt.Errorf("unknown image input protocol")
	}
	messages, ok := payload[field].([]map[string]any)
	if !ok || len(messages) != 1 || messages[0]["role"] != "user" {
		return fmt.Errorf("failed to attach image to test payload")
	}
	switch text := messages[0]["content"].(type) {
	case string:
		messages[0]["content"] = []map[string]any{{"type": textType, "text": text}, part}
	case []map[string]any:
		messages[0]["content"] = append(text, part)
	default:
		return fmt.Errorf("failed to attach image to test message")
	}
	return nil
}
