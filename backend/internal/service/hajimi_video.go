package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	hajimiVideoHost = "canvas.hajimi.chat"
	hajimiVideoBase = "https://" + hajimiVideoHost + "/v1"
)

var (
	// An unsuccessful transport does not prove that a submitted video was rejected.
	ErrHajimiVideoCreationUnconfirmed = errors.New("video submission could not be confirmed")
	hajimiVideoTaskIDPattern          = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	hajimiAspectRatioPattern          = regexp.MustCompile(`^[0-9]{1,2}:[0-9]{1,2}$`)
)

type HajimiVideoModel struct {
	Model        string              `json:"model"`
	Resolutions  []string            `json:"resolutions,omitempty"`
	AspectRatios []string            `json:"aspect_ratios,omitempty"`
	Duration     HajimiVideoDuration `json:"duration"`
	VideoInput   HajimiVideoInput    `json:"video_input"`
}

type HajimiVideoDuration struct {
	Min   int  `json:"min,omitempty"`
	Max   int  `json:"max,omitempty"`
	Fixed bool `json:"fixed,omitempty"`
}

type HajimiVideoInput struct {
	Modes                   []string                   `json:"modes"`
	ReferenceLimits         HajimiVideoReferenceLimits `json:"reference_limits"`
	RequiresVisualReference bool                       `json:"requires_visual_reference,omitempty"`
	AudioOnlyReferences     bool                       `json:"audio_only_references,omitempty"`
}

type HajimiVideoReferenceLimits struct {
	Image int `json:"image"`
	Video int `json:"video"`
	Audio int `json:"audio"`
	Total int `json:"total"`
}

func HajimiVideoModels() []HajimiVideoModel {
	// Use a bounded shared allowance where the provider has not published a
	// limit. Explicit per-model limits are preserved.
	standardInput := HajimiVideoInput{
		Modes:               []string{"text", "reference"},
		ReferenceLimits:     HajimiVideoReferenceLimits{Image: 9, Video: 3, Audio: 3, Total: 15},
		AudioOnlyReferences: true,
	}
	seedanceDuration := HajimiVideoDuration{Min: 4, Max: 15}
	portrait := []string{"9:16"}
	fullHD := []string{"1080p"}
	return []HajimiVideoModel{
		{Model: "seedance-2.0", Duration: seedanceDuration, VideoInput: standardInput},
		{Model: "seedance-2.0-900", Duration: seedanceDuration, VideoInput: standardInput},
		{Model: "sd 933", Resolutions: fullHD, AspectRatios: portrait, Duration: seedanceDuration, VideoInput: standardInput},
		{Model: "TK-seedance-2.0", Resolutions: fullHD, AspectRatios: portrait, Duration: seedanceDuration, VideoInput: standardInput},
		{Model: "TK-seedance-2.0-fast", Resolutions: fullHD, AspectRatios: portrait, Duration: seedanceDuration, VideoInput: standardInput},
		{Model: "dola-seedance-20-fast-text-video", Duration: HajimiVideoDuration{Fixed: true}, VideoInput: standardInput},
		{Model: "MiniMax-H3", Resolutions: []string{"720p"}, Duration: HajimiVideoDuration{Min: 3, Max: 15}, VideoInput: standardInput},
		{
			Model: "sd2.5pp", Resolutions: []string{"720p", "1080p"},
			AspectRatios: []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"},
			Duration:     HajimiVideoDuration{Min: 5, Max: 30},
			VideoInput: HajimiVideoInput{
				Modes:                   []string{"reference"},
				ReferenceLimits:         HajimiVideoReferenceLimits{Image: 30, Video: 10, Audio: 10, Total: 50},
				RequiresVisualReference: true,
			},
		},
	}
}

func lookupHajimiVideoModel(model string) (HajimiVideoModel, bool) {
	for _, candidate := range HajimiVideoModels() {
		if candidate.Model == model {
			return candidate, true
		}
	}
	return HajimiVideoModel{}, false
}

func IsHajimiVideoModel(model string) bool {
	_, exists := lookupHajimiVideoModel(model)
	return exists
}

func IsHajimiVideoAccount(account *Account) bool {
	if account == nil || account.Platform != PlatformGrok || account.Type != AccountTypeAPIKey {
		return false
	}
	base, err := url.Parse(strings.TrimSpace(account.GetCredential("base_url")))
	if err != nil || base.Scheme != "https" || base.User != nil || base.Opaque != "" ||
		!strings.EqualFold(base.Host, hajimiVideoHost) || base.ForceQuery || base.RawQuery != "" || base.Fragment != "" || base.RawPath != "" {
		return false
	}
	switch base.Path {
	case "", "/", "/v1", "/v1/":
		return true
	default:
		return false
	}
}

func buildHajimiVideoURL(cfg *config.Config, endpoint GrokMediaEndpoint, taskID string) (string, error) {
	base, err := redactedGrokBaseURLValidator(grokOperatorPolicyValidator(cfg))(hajimiVideoBase)
	if err != nil {
		return "", err
	}
	switch endpoint {
	case GrokMediaEndpointVideosGenerations:
		return base + "/videos", nil
	case GrokMediaEndpointVideoStatus, GrokMediaEndpointVideoContent:
		if !hajimiVideoTaskIDPattern.MatchString(taskID) {
			return "", &GrokMediaInputValidationError{Reason: "Invalid video task ID"}
		}
		target := base + "/videos/" + taskID
		if endpoint == GrokMediaEndpointVideoContent {
			target += "/content"
		}
		return target, nil
	default:
		return "", &GrokMediaInputValidationError{Reason: "This endpoint is unavailable for the selected video group"}
	}
}

type hajimiVideoReference struct {
	Kind string `json:"kind"`
	Data string `json:"data"`
}

type hajimiVideoReferenceURL struct {
	URL string `json:"url"`
}

type hajimiVideoCreateInput struct {
	Model           string                 `json:"model"`
	Prompt          string                 `json:"prompt"`
	Seconds         *float64               `json:"seconds"`
	Duration        *float64               `json:"duration"`
	Resolution      string                 `json:"resolution"`
	AspectRatio     string                 `json:"aspect_ratio"`
	Images          []json.RawMessage      `json:"images"`
	Videos          []json.RawMessage      `json:"videos"`
	Audios          []json.RawMessage      `json:"audios"`
	ReferenceImages []json.RawMessage      `json:"reference_images"`
	References      []hajimiVideoReference `json:"references"`
	Mode            string                 `json:"mode"`
	Audio           bool                   `json:"audio"`
	Watermark       bool                   `json:"watermark"`
	Count           *int                   `json:"count"`
	N               *int                   `json:"n"`
}

// PrepareHajimiVideoCreate validates the model's settings and translates Studio's
// reference list before creating or reserving a chargeable task.
func PrepareHajimiVideoCreate(account *Account, body []byte, contentType string) ([]byte, error) {
	if !IsHajimiVideoAccount(account) {
		return nil, errors.New("video provider account is unavailable")
	}
	invalid := func(message string) ([]byte, error) {
		return nil, &GrokMediaInputValidationError{Reason: message}
	}
	if contentType != "" {
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil || mediaType != "application/json" {
			return invalid("Send a JSON request with reference URLs")
		}
	}
	if !utf8.Valid(body) || !json.Valid(body) {
		return invalid("Video request must contain valid UTF-8 JSON")
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() || !canonicalHajimiJSONKeys(root) {
		return invalid("Video request contains a duplicate or invalid parameter name")
	}
	for _, reference := range root.Get("references").Array() {
		if !reference.IsObject() || !canonicalHajimiJSONKeys(reference) {
			return invalid("Video reference contains a duplicate or invalid parameter name")
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var input hajimiVideoCreateInput
	if err := decoder.Decode(&input); err != nil {
		return invalid("Video request contains an invalid or unsupported parameter")
	}
	spec, ok := lookupHajimiVideoModel(input.Model)
	if !ok {
		return invalid("Model is unavailable in the selected video group")
	}
	if account.GetModelMapping()[input.Model] != input.Model {
		return invalid("Model mapping is invalid for the selected video group")
	}
	if strings.TrimSpace(input.Prompt) == "" {
		return invalid("Video prompt is required")
	}
	if input.Model == "sd2.5pp" && utf8.RuneCountInString(input.Prompt) > 20000 {
		return invalid("Video prompt cannot exceed 20000 characters")
	}
	if input.Audio || input.Watermark {
		return invalid("This video group does not accept output audio or watermark switches")
	}
	if (input.N != nil && *input.N != 1) || (input.Count != nil && *input.Count != 1) {
		return invalid("Generate one video per request")
	}
	if input.Seconds != nil && input.Duration != nil && *input.Seconds != *input.Duration {
		return invalid("Video seconds and duration must match")
	}
	seconds := input.Seconds
	if seconds == nil {
		seconds = input.Duration
	}
	if spec.Duration.Fixed {
		if seconds != nil {
			return invalid("This model uses a fixed video duration")
		}
	} else if seconds != nil && (*seconds < float64(spec.Duration.Min) || *seconds > float64(spec.Duration.Max)) {
		return invalid("Video duration is outside the selected model's limits")
	}
	if input.Model == "sd2.5pp" && (seconds == nil || *seconds != float64(int(*seconds))) {
		return invalid("This model requires an integer video duration from 5 to 30 seconds")
	}
	resolution := strings.TrimSpace(input.Resolution)
	if resolution != "" && len(spec.Resolutions) > 0 {
		index := slices.IndexFunc(spec.Resolutions, func(value string) bool { return strings.EqualFold(value, resolution) })
		if index < 0 {
			return invalid("Resolution is unavailable for the selected video model")
		}
		resolution = spec.Resolutions[index]
	}
	ratio := strings.TrimSpace(input.AspectRatio)
	if ratio != "" && (len(spec.AspectRatios) > 0 && !slices.Contains(spec.AspectRatios, ratio) ||
		len(spec.AspectRatios) == 0 && !hajimiAspectRatioPattern.MatchString(ratio)) {
		return invalid("Aspect ratio is unavailable for the selected video model")
	}
	references, err := collectHajimiVideoReferences(input, spec)
	if err != nil {
		return invalid(err.Error())
	}
	switch input.Mode {
	case "", "text", "reference":
	case "omni_reference":
		if input.Model != "sd2.5pp" {
			return invalid("Video input mode is unavailable for the selected model")
		}
	default:
		return invalid("Video input mode is unavailable for the selected model")
	}
	payload := map[string]any{"model": input.Model, "prompt": input.Prompt}
	if seconds != nil {
		payload["seconds"] = *seconds
	}
	if resolution != "" {
		payload["resolution"] = resolution
	}
	if ratio != "" {
		payload["aspect_ratio"] = ratio
	}
	if input.Model == "sd2.5pp" {
		payload["mode"] = "omni_reference"
		payload["references"] = references
		return json.Marshal(payload)
	}
	addHajimiReferenceArrays(payload, references, input.Model == "sd 933")
	return json.Marshal(payload)
}

func canonicalHajimiJSONKeys(object gjson.Result) bool {
	if hasDuplicateJSONObjectKeys(object) {
		return false
	}
	canonical := true
	object.ForEach(func(key, _ gjson.Result) bool {
		canonical = key.Str == strings.ToLower(key.Str)
		return canonical
	})
	return canonical
}

func collectHajimiVideoReferences(input hajimiVideoCreateInput, spec HajimiVideoModel) ([]hajimiVideoReference, error) {
	if len(input.References) > 0 && spec.Model != "sd2.5pp" {
		return nil, errors.New("Send separate images, videos and audios arrays for this model")
	}
	references := slices.Clone(input.References)
	for _, field := range []struct {
		values []json.RawMessage
		kind   string
	}{
		{input.Images, "image"},
		{input.Videos, "video"},
		{input.Audios, "audio"},
		{input.ReferenceImages, ""},
	} {
		for _, raw := range field.values {
			value, err := readHajimiVideoReferenceURL(raw)
			if err != nil {
				return nil, err
			}
			kind := field.kind
			if kind == "" {
				kind = "image"
				prefix, rest, found := strings.Cut(value, ":")
				if found && (prefix == "image" || prefix == "video" || prefix == "audio") {
					kind, value = prefix, rest
				}
			}
			references = append(references, hajimiVideoReference{Kind: kind, Data: strings.TrimSpace(value)})
		}
	}
	limits := spec.VideoInput.ReferenceLimits
	if len(references) > limits.Total {
		return nil, errors.New("Too many video reference materials")
	}
	counts := make(map[string]int)
	for _, reference := range references {
		switch reference.Kind {
		case "image", "video", "audio":
		default:
			return nil, errors.New("Invalid video reference type")
		}
		if !validHajimiVideoReference(reference, spec.Model == "sd2.5pp") {
			return nil, errors.New("Invalid video reference URL or media data")
		}
		counts[reference.Kind]++
	}
	if counts["image"] > limits.Image || counts["video"] > limits.Video || counts["audio"] > limits.Audio {
		return nil, errors.New("Too many reference images, videos or audio files for the selected model")
	}
	if spec.VideoInput.RequiresVisualReference && counts["image"]+counts["video"] == 0 {
		return nil, errors.New("This video model requires at least one reference image or video")
	}
	return references, nil
}

func readHajimiVideoReferenceURL(raw json.RawMessage) (string, error) {
	var value string
	if json.Unmarshal(raw, &value) == nil && strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value), nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var reference hajimiVideoReferenceURL
	if decoder.Decode(&reference) == nil && canonicalHajimiJSONKeys(gjson.ParseBytes(raw)) && strings.TrimSpace(reference.URL) != "" {
		return strings.TrimSpace(reference.URL), nil
	}
	return "", errors.New("Video references must provide a URL")
}

func validHajimiVideoReference(reference hajimiVideoReference, acceptsData bool) bool {
	if strings.HasPrefix(reference.Data, "data:") {
		if !acceptsData {
			return false
		}
		header, data, ok := strings.Cut(reference.Data, ",")
		if !ok || !strings.HasPrefix(header, "data:"+reference.Kind+"/") || !strings.HasSuffix(header, ";base64") {
			return false
		}
		limit := map[string]int64{"image": 10 << 20, "video": 100 << 20, "audio": 20 << 20}[reference.Kind]
		count, err := io.Copy(io.Discard, io.LimitReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)), limit+1))
		return err == nil && count > 0 && count <= limit
	}
	parsed, err := url.Parse(reference.Data)
	if err != nil || parsed.User != nil || parsed.Opaque != "" || parsed.Hostname() == "" ||
		parsed.Scheme != "https" && (parsed.Scheme != "http" || acceptsData) {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if address, err := netip.ParseAddr(host); err == nil {
		address = address.Unmap()
		return address.IsGlobalUnicast() && !address.IsPrivate() && !address.IsLinkLocalUnicast()
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".local") && !strings.HasSuffix(host, ".localhost")
}

func addHajimiReferenceArrays(payload map[string]any, references []hajimiVideoReference, objectArrays bool) {
	for _, reference := range references {
		field := reference.Kind + "s"
		values, _ := payload[field].([]any)
		var value any = reference.Data
		if objectArrays {
			value = hajimiVideoReferenceURL{URL: reference.Data}
		}
		payload[field] = append(values, value)
	}
}

type hajimiVideoTask struct {
	ID          string `json:"id"`
	Model       string `json:"model"`
	Status      string `json:"status"`
	Progress    int    `json:"progress"`
	CreatedAt   int64  `json:"created_at"`
	CompletedAt int64  `json:"completed_at"`
}

func NormalizeHajimiVideoStatus(body []byte, taskID, contentPath string) ([]byte, error) {
	var task hajimiVideoTask
	if err := json.Unmarshal(body, &task); err != nil || !hajimiVideoTaskIDPattern.MatchString(task.ID) ||
		(taskID != "" && task.ID != taskID) {
		return nil, errors.New("Video provider returned an invalid task response")
	}
	status := "pending"
	switch task.Status {
	case "queued", "in_progress":
	case "completed":
		status = "done"
	case "failed", "expired", "cancelled", "canceled":
		status = "failed"
	default:
		return nil, errors.New("Video provider returned an unknown task status")
	}
	value := map[string]any{
		"id": task.ID, "request_id": task.ID, "object": "video",
		"status": status, "progress": min(100, max(0, task.Progress)),
	}
	if IsHajimiVideoModel(task.Model) {
		value["model"] = task.Model
	}
	if task.CreatedAt > 0 {
		value["created_at"] = task.CreatedAt
	}
	if status == "done" {
		value["progress"] = 100
		if contentPath == "" {
			contentPath = "/v1/videos/" + task.ID + "/content"
		}
		value["video"] = map[string]string{"url": contentPath}
		if task.CompletedAt > 0 {
			value["completed_at"] = task.CompletedAt
		}
	}
	if status == "failed" {
		value["error"] = map[string]string{"message": "视频生成失败"}
	}
	return json.Marshal(value)
}

func WriteHajimiVideoCreateResponse(c *gin.Context, result *OpenAIForwardResult) {
	if c == nil || result == nil || len(result.hajimiVideoCreate) == 0 {
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Data(http.StatusOK, "application/json", result.hajimiVideoCreate)
}

func (s *OpenAIGatewayService) forwardHajimiVideo(
	ctx context.Context, c *gin.Context, account *Account, endpoint GrokMediaEndpoint,
	taskID string, body []byte, contentType string,
) (*OpenAIForwardResult, error) {
	startTime := time.Now()
	create := endpoint == GrokMediaEndpointVideosGenerations
	var requestInfo GrokMediaRequestInfo
	if create {
		requestInfo = ParseGrokMediaRequest(contentType, body)
		var err error
		body, err = PrepareHajimiVideoCreate(account, body, contentType)
		if err != nil {
			return nil, err
		}
	}
	target, err := buildHajimiVideoURL(s.cfg, endpoint, taskID)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(account.GetCredential("api_key"))
	if token == "" {
		return nil, errors.New("Video provider credential is unavailable")
	}

	upstreamCtx := ctx
	if create {
		// Complete the acceptance lookup after a downstream disconnect so the
		// chargeable provider task can still be bound to its reservation.
		ctx, cancel := detachUpstreamContext(ctx)
		defer cancel()
		upstreamCtx, cancel = context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
	}
	if upstreamCtx == nil {
		upstreamCtx = context.Background()
	}
	var reader io.Reader
	if create {
		reader = bytes.NewReader(body)
	}
	upstreamCtx = WithHTTPUpstreamPublicHostsOnly(WithHTTPUpstreamRedirectsDisabled(upstreamCtx))
	req, err := http.NewRequestWithContext(upstreamCtx, endpoint.httpMethod(), target, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if create {
		req.Header.Set("Content-Type", "application/json")
	}
	content := endpoint == GrokMediaEndpointVideoContent
	if content {
		req.Header.Set("Accept", "video/mp4, application/octet-stream")
		if c != nil {
			req.Header.Set("Range", c.GetHeader("Range"))
		}
	}
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	resp, err := s.httpUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(startTime).Milliseconds())
	if err != nil {
		if create {
			return nil, ErrHajimiVideoCreationUnconfirmed
		}
		return nil, errors.New("Video provider request could not be completed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if create && (resp.StatusCode < 400 || resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == 499) {
			return nil, ErrHajimiVideoCreationUnconfirmed
		}
		return nil, writeHajimiVideoHTTPError(c, resp, content)
	}
	result := &OpenAIForwardResult{
		ResponseID:       taskID,
		UpstreamEndpoint: req.URL.Path,
		Duration:         time.Since(startTime),
	}
	if content {
		if err := streamHajimiVideoContent(c, resp); err != nil {
			return nil, err
		}
		result.VideoCount = 1
		return result, nil
	}

	data, err := readUpstreamResponseBodyLimited(resp.Body, 1<<20)
	if err != nil {
		if create {
			return nil, ErrHajimiVideoCreationUnconfirmed
		}
		return nil, errors.New("Video status response is unavailable")
	}
	status, err := NormalizeHajimiVideoStatus(data, taskID, grokMediaContentProxyURL(c, taskID))
	if err != nil {
		if create {
			return nil, ErrHajimiVideoCreationUnconfirmed
		}
		return nil, err
	}
	if create {
		// The handler publishes this response only after durable billing and
		// ownership have been bound to the accepted provider task.
		result.hajimiVideoCreate = status
		result.ResponseID = extractGrokMediaVideoRequestID(status)
		result.Model = requestInfo.Model
		result.BillingModel = requestInfo.Model
		result.UpstreamModel = account.GetMappedModel(requestInfo.Model)
		result.VideoResolution = gjson.GetBytes(body, "resolution").String()
		result.VideoDurationSeconds = int(gjson.GetBytes(body, "seconds").Int())
		return result, nil
	}
	metadata := grokMediaUsageFromResponse(endpoint, requestInfo, status)
	result.Model = metadata.Model
	result.BillingModel = metadata.BillingModel
	result.VideoCount = metadata.VideoCount
	result.VideoTaskFailed = metadata.VideoTaskFailed
	c.Header("Cache-Control", "private, no-store")
	c.Data(http.StatusOK, "application/json", status)
	return result, nil
}

func writeHajimiVideoHTTPError(c *gin.Context, response *http.Response, content bool) error {
	status := http.StatusBadGateway
	message := "Video provider request failed"
	switch response.StatusCode {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		status = http.StatusBadRequest
		message = "The selected video model rejected these request parameters"
		if content {
			status = http.StatusConflict
			message = "Video content is unavailable or the task has not completed"
		}
	case http.StatusNotFound:
		status = http.StatusNotFound
		message = "The requested video resource is unavailable"
	case http.StatusTooManyRequests:
		status = http.StatusTooManyRequests
		message = "The selected video group is busy. Try again later"
	case http.StatusRequestedRangeNotSatisfiable:
		if content {
			status = http.StatusRequestedRangeNotSatisfiable
			message = "The requested video range is unavailable"
			c.Header("Content-Range", response.Header.Get("Content-Range"))
		}
	}
	MarkResponseCommitted(c)
	writeGrokMediaErrorResponse(c, status, grokMediaErrorType(status), message, "")
	return errors.New(message)
}

func streamHajimiVideoContent(c *gin.Context, response *http.Response) error {
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	switch {
	case strings.HasPrefix(mediaType, "video/"):
	case mediaType == "application/octet-stream":
		mediaType = "video/mp4"
	default:
		return errors.New("Video provider returned an invalid media type")
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		return errors.New("Video provider returned an invalid media response")
	}

	// Forward range and length only. Upstream filenames, URLs and cookies are
	// intentionally excluded from the client-facing download.
	response.Header.Del("Content-Disposition")
	response.Header.Set("Content-Type", mediaType)
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	return writeGrokMediaContentResponse(c, response)
}
