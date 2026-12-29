package service

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/url"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	AvailabilityModalityText  = "text"
	AvailabilityModalityImage = "image"

	availabilityMaxGeneratedImages       = 4
	availabilityMaxLiveImageDataURLBytes = 16 << 20
	availabilityInlinePersistMaxBytes    = 64 << 10
	availabilityPreviewMaxDimension      = 512
	availabilityPreviewMaxPersistBytes   = 160 << 10
	availabilityMaxRemoteImageURLLen     = 2048
)

// AvailabilityGeneratedImage carries a generated image returned by an upstream
// image-generation probe. Live streams deliver the original output; persisted
// database records store bounded thumbnails (Preview=true) so history stays
// lightweight.
type AvailabilityGeneratedImage struct {
	URL      string `json:"url"`
	MimeType string `json:"mime_type,omitempty"`
	Preview  bool   `json:"preview,omitempty"`
}

func isNanoBananaImageModel(model string) bool {
	normalized := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(model)), "models/")
	if normalized == "" {
		return false
	}
	return normalized == "nano-banana" ||
		strings.HasPrefix(normalized, "nano-banana-") ||
		normalized == "gemini-nano-banana" ||
		strings.HasPrefix(normalized, "gemini-nano-banana-")
}

// isGeminiAccountTestImageModel extends isImageGenerationModel for admin
// availability and connectivity tests so real production aliases like
// nano-banana-2 / nano-banana-2.1 also send IMAGE response modalities without
// altering gateway billing/permission gate semantics.
func isGeminiAccountTestImageModel(model string) bool {
	return isImageGenerationModel(model) || isNanoBananaImageModel(model)
}

func isAvailabilityImageGenerationModel(models ...string) bool {
	for _, raw := range models {
		model := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "models/")
		if model == "" {
			continue
		}
		if isOpenAIImageModel(model) ||
			strings.HasPrefix(model, "dall-e-") ||
			isGrokImageGenerationModel(model) ||
			isGeminiAccountTestImageModel(model) ||
			isGeminiCompatibleImageModel(model) ||
			strings.HasPrefix(model, "imagen-") {
			return true
		}
	}
	return false
}

func detectImageMimeType(rawMime, outputFormat, b64Data string) string {
	switch strings.ToLower(strings.TrimSpace(outputFormat)) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	case "gif":
		return "image/gif"
	}
	if normalized := normalizeAllowedImageMime(rawMime); normalized != "" {
		return normalized
	}
	trimmed := strings.TrimSpace(b64Data)
	switch {
	case strings.HasPrefix(trimmed, "iVBOR"):
		return "image/png"
	case strings.HasPrefix(trimmed, "/9j/"):
		return "image/jpeg"
	case strings.HasPrefix(trimmed, "UklGR"):
		return "image/webp"
	case strings.HasPrefix(trimmed, "R0lGOD"):
		return "image/gif"
	default:
		return "image/png"
	}
}

func normalizeAllowedImageMime(raw string) string {
	mime := strings.ToLower(strings.TrimSpace(raw))
	if semi := strings.IndexByte(mime, ';'); semi >= 0 {
		mime = strings.TrimSpace(mime[:semi])
	}
	switch mime {
	case "image/png":
		return "image/png"
	case "image/jpeg", "image/jpg":
		return "image/jpeg"
	case "image/webp":
		return "image/webp"
	case "image/gif":
		return "image/gif"
	default:
		return ""
	}
}

func sanitizeAvailabilityGeneratedImage(rawURL, rawMime string) (*AvailabilityGeneratedImage, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, false
	}
	if strings.HasPrefix(trimmed, "data:") {
		if len(trimmed) > availabilityMaxLiveImageDataURLBytes {
			return nil, false
		}
		header, payload, ok := strings.Cut(trimmed, ",")
		if !ok || !strings.HasSuffix(strings.ToLower(header), ";base64") {
			return nil, false
		}
		mimePart := strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(header), ";base64"), "data:")
		mime := normalizeAllowedImageMime(mimePart)
		if mime == "" {
			mime = normalizeAllowedImageMime(rawMime)
		}
		if mime == "" {
			return nil, false
		}
		cleanPayload := strings.Join(strings.Fields(payload), "")
		if cleanPayload == "" {
			return nil, false
		}
		return &AvailabilityGeneratedImage{
			URL:      "data:" + mime + ";base64," + cleanPayload,
			MimeType: mime,
		}, true
	}

	if len(trimmed) > availabilityMaxRemoteImageURLLen {
		return nil, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return nil, false
	}
	mime := normalizeAllowedImageMime(rawMime)
	return &AvailabilityGeneratedImage{
		URL:      parsed.String(),
		MimeType: mime,
	}, true
}

func cloneAvailabilityImages(input []AvailabilityGeneratedImage) []AvailabilityGeneratedImage {
	if len(input) == 0 {
		return nil
	}
	out := make([]AvailabilityGeneratedImage, len(input))
	copy(out, input)
	return out
}

func buildPersistableAvailabilityImages(input []AvailabilityGeneratedImage) []AvailabilityGeneratedImage {
	if len(input) == 0 {
		return nil
	}
	out := make([]AvailabilityGeneratedImage, 0, min(len(input), availabilityMaxGeneratedImages))
	for _, img := range input {
		if len(out) >= availabilityMaxGeneratedImages {
			break
		}
		if compacted, ok := compactAvailabilityImageForStorage(img); ok {
			out = append(out, compacted)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func compactAvailabilityImageForStorage(img AvailabilityGeneratedImage) (AvailabilityGeneratedImage, bool) {
	sanitized, ok := sanitizeAvailabilityGeneratedImage(img.URL, img.MimeType)
	if !ok {
		return AvailabilityGeneratedImage{}, false
	}
	if !strings.HasPrefix(sanitized.URL, "data:") {
		return *sanitized, true
	}
	_, payload, _ := strings.Cut(sanitized.URL, ",")
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return AvailabilityGeneratedImage{}, false
		}
	}
	if len(decoded) <= availabilityInlinePersistMaxBytes {
		return AvailabilityGeneratedImage{
			URL:      sanitized.URL,
			MimeType: sanitized.MimeType,
			Preview:  img.Preview,
		}, true
	}

	src, _, err := image.Decode(bytes.NewReader(decoded))
	if err != nil {
		return AvailabilityGeneratedImage{}, false
	}
	for _, attempt := range []struct {
		maxDim  int
		quality int
	}{
		{availabilityPreviewMaxDimension, 76},
		{320, 65},
	} {
		thumbBytes, ok := encodeAvailabilityJPEGPreview(src, attempt.maxDim, attempt.quality)
		if !ok || len(thumbBytes) > availabilityPreviewMaxPersistBytes {
			continue
		}
		return AvailabilityGeneratedImage{
			URL:      "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(thumbBytes),
			MimeType: "image/jpeg",
			Preview:  true,
		}, true
	}
	return AvailabilityGeneratedImage{}, false
}

func encodeAvailabilityJPEGPreview(src image.Image, maxDim, quality int) ([]byte, bool) {
	if src == nil || maxDim <= 0 {
		return nil, false
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, false
	}
	dstW, dstH := w, h
	if w > maxDim || h > maxDim {
		if w >= h {
			dstW = maxDim
			dstH = max(1, (h*maxDim+w/2)/w)
		} else {
			dstH = maxDim
			dstW = max(1, (w*maxDim+h/2)/h)
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, bounds, xdraw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

func compactAvailabilityEventForStorage(event AvailabilityEvent) AvailabilityEvent {
	compacted := event
	if event.Image != nil {
		if stored, ok := compactAvailabilityImageForStorage(*event.Image); ok {
			compacted.Image = &stored
		} else {
			compacted.Image = nil
		}
	}
	if event.Turn != nil && len(event.Turn.Images) > 0 {
		turnCopy := cloneAvailabilityTurn(event.Turn)
		turnCopy.Images = buildPersistableAvailabilityImages(event.Turn.Images)
		compacted.Turn = turnCopy
	}
	return compacted
}
