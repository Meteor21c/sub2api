package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sync/atomic"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/gin-gonic/gin"
)

const geminiStreamPreludeLimit = 16 << 10

// prepareGeminiTextStream examines the startup frame before a compatibility
// adapter can flush synthetic content. Valid streams retain their original
// bytes, including event names and comments.
func (s *GeminiMessagesCompatService) prepareGeminiTextStream(ctx context.Context, c *gin.Context, resp *http.Response, account *Account, geminiBody []byte, model, mappedModel, requestID string) (prepareErr error) {
	if c.Writer.Written() || IsResponseCommitted(c) || geminiCachedContentBoundFromContext(ctx) ||
		isGeminiImageGenerationIntent(geminiBody, model, mappedModel) {
		return nil
	}
	rawType := resp.Header.Get("Content-Type")
	if mediaType, _, _ := mime.ParseMediaType(rawType); rawType != "" && mediaType != "text/event-stream" {
		return nil
	}

	body := resp.Body
	timeout := pkghttputil.DefaultUpstreamDrainTimeout
	if s.cfg != nil && s.cfg.Gateway.StreamDataIntervalTimeout > 0 {
		timeout = time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout) * time.Second
	}
	// Close cancels only this upstream attempt and wakes a blocked body read.
	var preludeDone atomic.Bool
	timer := time.AfterFunc(timeout, func() {
		if preludeDone.CompareAndSwap(false, true) {
			_ = body.Close()
		}
	})
	defer func() {
		if !preludeDone.Swap(true) {
			timer.Stop()
		} else if ctx.Err() == nil {
			prepareErr = recordGeminiTextStreamFailover(c, account, requestID, geminiResponseSignal{
				Status: http.StatusGatewayTimeout, Message: "Upstream Gemini stream timed out before output",
			})
		}
	}()

	reader := newBoundedSSELineReader(body, s.cfg)
	var prelude bytes.Buffer
	sawErrorEvent := false
	replay := func(lastLine []byte) {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(prelude.Bytes()), bytes.NewReader(lastLine), reader.reader), body}
	}
	for {
		line, err := reader.ReadLine()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if preludeDone.Load() {
			return nil
		}
		if err != nil && !errors.Is(err, io.EOF) {
			if errors.Is(err, io.ErrUnexpectedEOF) && !sawErrorEvent {
				return recordGeminiTextStreamFailover(c, account, requestID, geminiResponseSignal{
					Status: http.StatusBadGateway, Message: "Upstream Gemini stream disconnected before output",
				})
			}
			return err
		}

		trimmed := bytes.TrimSpace(line)
		if eventName, ok := bytes.CutPrefix(trimmed, []byte("event:")); ok && bytes.EqualFold(bytes.TrimSpace(eventName), []byte("error")) {
			sawErrorEvent = true
		}
		payload, data := bytes.CutPrefix(trimmed, []byte("data:"))
		payload = bytes.TrimSpace(payload)
		if data && len(payload) != 0 && !bytes.Equal(payload, []byte("[DONE]")) {
			if signal, ok := geminiStreamErrorSignal(payload); ok && signal.retryableStreamError() {
				return recordGeminiTextStreamFailover(c, account, requestID, signal)
			}
			replay(line)
			return nil
		}
		if prelude.Len()+len(line) > geminiStreamPreludeLimit ||
			(len(trimmed) != 0 && !data && !bytes.HasPrefix(trimmed, []byte(":")) &&
				!bytes.HasPrefix(trimmed, []byte("event:")) && !bytes.HasPrefix(trimmed, []byte("id:")) &&
				!bytes.HasPrefix(trimmed, []byte("retry:"))) {
			replay(line)
			return nil
		}
		if errors.Is(err, io.EOF) {
			if sawErrorEvent {
				return errors.New("upstream Gemini error event has no payload")
			}
			return recordGeminiTextStreamFailover(c, account, requestID, geminiResponseSignal{
				Status: http.StatusBadGateway, Reason: geminiSignalEmptyStreamReason, Message: "Upstream Gemini stream ended before output",
			})
		}
		_, _ = prelude.Write(line) // bytes.Buffer.Write always returns a nil error.
	}
}

func writeGeminiCompatStreamError(c *gin.Context, flusher http.Flusher, signal geminiResponseSignal, anthropic bool) error {
	errType := geminiSignalOpsErrorType(signal.Status)
	requestScoped := signal.Status == http.StatusBadRequest || signal.Status == http.StatusForbidden
	MarkOpsStreamErrorValue(c, OpsStreamError{
		ErrType: errType, Code: signal.Reason, Message: truncateString(sanitizeUpstreamErrorMessage(signal.Message), 512), IntendedStatus: signal.Status,
		CountTowardsSLA: !requestScoped, RequestScoped: requestScoped,
	})
	MarkResponseCommitted(c)
	message := "Upstream request failed"
	switch signal.Status {
	case http.StatusBadRequest:
		message = "Invalid request"
	case http.StatusUnauthorized:
		message = "Upstream authentication failed"
	case http.StatusForbidden:
		message = "Permission denied"
	case http.StatusNotFound:
		message = "Resource not found"
	case http.StatusTooManyRequests:
		message = "Upstream rate limit exceeded"
	case http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		message = "Upstream service temporarily unavailable"
	}
	payload := gin.H{"error": gin.H{"type": errType, "message": message}}
	event := ""
	if anthropic {
		event = "error"
		payload["type"] = "error"
	}
	writeSSE(c.Writer, event, payload)
	flusher.Flush()
	return fmt.Errorf("upstream Gemini stream failed (%d)", signal.Status)
}

func recordGeminiTextStreamFailover(c *gin.Context, account *Account, requestID string, signal geminiResponseSignal) error {
	failover := newGeminiStreamFailover(signal)
	message := truncateString(sanitizeUpstreamErrorMessage(signal.Message), 512)
	setOpsUpstreamError(c, signal.Status, message, "")
	event := OpsUpstreamErrorEvent{
		Platform: account.Platform, AccountID: account.ID, AccountName: account.Name,
		UpstreamStatusCode: signal.Status, UpstreamRequestID: requestID, Kind: "stream_error", Message: message,
	}
	event.ProxyID, event.ProxyName = opsUpstreamProxyAttribution(account)
	appendOpsUpstreamError(c, event)
	return failover
}
