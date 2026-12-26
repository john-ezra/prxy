package openai

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"github.com/MoeForge/moego/json"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/clienterror"
	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	log "github.com/sirupsen/logrus"
)

const (
	gptImage15Model         = "gpt-image-1.5"
	defaultImagesToolModel  = "gpt-image-2"
	gptImage25FlareModel    = "gpt-image-2.5-flare"
	gptImage25SunburstModel = "gpt-image-2.5-sunburst"
	gptImage25Model         = "gpt-image-2.5"
	gptImage26FlareModel    = "gpt-image-2.6-flare"
	gptImage26SunburstModel = "gpt-image-2.6-sunburst"
	gptImage26Model         = "gpt-image-2.6"
	imagesHandlerType       = "openai-image"
	imagesGenerationsPath   = "/v1/images/generations"
	imagesEditsPath         = "/v1/images/edits"
)

type imagesStreamExecutionResult struct {
	Data            <-chan []byte
	UpstreamHeaders http.Header
	Errs            <-chan *interfaces.ErrorMessage
}

func setImagesSSEHeaders(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("Access-Control-Allow-Origin", "*")
}

func (h *OpenAIAPIHandler) newImagesStreamKeepAliveTicker() (func(), <-chan time.Time) {
	stop, keepAliveC, _ := h.newImagesStreamKeepAliveTickerWithReset()
	return stop, keepAliveC
}

func (h *OpenAIAPIHandler) newImagesStreamKeepAliveTickerWithReset() (func(), <-chan time.Time, func()) {
	if h == nil || h.BaseAPIHandler == nil {
		return func() {}, nil, func() {}
	}
	keepAliveC, stop, reset := handlers.NewStreamingKeepAliveTickerWithReset(handlers.StreamingKeepAliveInterval(h.CurrentConfig()))
	return stop, keepAliveC, reset
}

func advanceImagesSSENewlineCount(prev int, chunk []byte) int {
	count := prev
	for _, b := range chunk {
		switch b {
		case '\r':
			continue
		case '\n':
			if count < 2 {
				count++
			}
		default:
			count = 0
		}
	}
	return count
}

func ensureImagesSSEEventBoundary(w io.Writer, trailingNewlines int) int {
	if w == nil {
		return 2
	}
	switch trailingNewlines {
	case 0:
		_, _ = w.Write([]byte("\n\n"))
	case 1:
		_, _ = w.Write([]byte("\n"))
	}
	return 2
}

func (h *OpenAIAPIHandler) newImagesPreFirstTokenKeepAliveTicker() (func(), <-chan time.Time) {
	if h == nil || h.BaseAPIHandler == nil {
		return func() {}, nil
	}
	keepAliveC, stop := handlers.NewPreFirstTokenKeepAliveTicker(h.CurrentConfig())
	return stop, keepAliveC
}

func writeImagesStreamKeepAlive(c *gin.Context, flusher http.Flusher) {
	_, _ = c.Writer.Write([]byte(": keep-alive\n\n"))
	flusher.Flush()
}

func writeImagesStreamErrorEvent(c *gin.Context, errMsg *interfaces.ErrorMessage) *interfaces.ErrorMessage {
	original := errMsg
	errMsg = sanitizeResponsesStreamErrorMessage(errMsg)
	if errMsg == nil {
		return nil
	}
	if original != nil {
		*original = *errMsg
		errMsg = original
	}
	status := errMsg.StatusCode
	errText := responsesStreamErrorText(errMsg, status)
	body := handlers.BuildErrorResponseBody(status, errText)
	_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", string(body))
	return errMsg
}

func (h *OpenAIAPIHandler) waitImagesStreamExecution(c *gin.Context, flusher http.Flusher, cliCancel handlers.APIHandlerCancelFunc, execute func() imagesStreamExecutionResult) (imagesStreamExecutionResult, bool, bool) {
	stopKeepAlive, keepAliveC := h.newImagesPreFirstTokenKeepAliveTicker()
	defer stopKeepAlive()
	if keepAliveC == nil {
		return execute(), false, false
	}

	resultChan := make(chan imagesStreamExecutionResult, 1)
	go func() {
		resultChan <- execute()
	}()

	streamStarted := false
	for {
		select {
		case <-c.Request.Context().Done():
			if cliCancel != nil {
				cliCancel(c.Request.Context().Err())
			}
			<-resultChan
			return imagesStreamExecutionResult{}, streamStarted, true
		case result := <-resultChan:
			return result, streamStarted, false
		case <-keepAliveC:
			setImagesSSEHeaders(c)
			writeImagesStreamKeepAlive(c, flusher)
			streamStarted = true
		}
	}
}

func imagesModelParts(model string) (prefix string, baseModel string) {
	model = strings.TrimSpace(model)
	if idx := strings.LastIndex(model, "/"); idx >= 0 && idx < len(model)-1 {
		return strings.TrimSpace(model[:idx]), strings.TrimSpace(model[idx+1:])
	}
	return "", model
}

func imagesModelBase(model string) string {
	_, baseModel := imagesModelParts(model)
	return strings.ToLower(strings.TrimSpace(baseModel))
}

func isCodexImagesToolModel(model string) bool {
	switch imagesModelBase(model) {
	case gptImage15Model, defaultImagesToolModel, gptImage25FlareModel, gptImage25SunburstModel, gptImage25Model, gptImage26FlareModel, gptImage26SunburstModel, gptImage26Model:
		return true
	default:
		return false
	}
}

func rejectUnsupportedImagesModel(c *gin.Context, model string) bool {
	if isCodexImagesToolModel(model) {
		return false
	}

	c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
		Error: handlers.ErrorDetail{
			Message: fmt.Sprintf("Model %s is not supported on %s or %s. Use %s, %s, %s, %s, %s, %s, %s, %s.", model, imagesGenerationsPath, imagesEditsPath, gptImage15Model, defaultImagesToolModel, gptImage25FlareModel, gptImage25SunburstModel, gptImage25Model, gptImage26FlareModel, gptImage26SunburstModel, gptImage26Model),
			Type:    "invalid_request_error",
		},
	})
	return true
}

func buildOpenAICompatImagesJSONRequest(rawJSON []byte, imageModel string, stream bool) []byte {
	doc := ojson.NewDoc(rawJSON)
	if model := strings.TrimSpace(imageModel); model != "" {
		_ = doc.Set("model", model)
	}
	if stream {
		_ = doc.Set("stream", true)
	} else {
		_ = doc.Delete("stream")
	}
	return doc.Bytes()
}

func cloneMIMEHeader(src textproto.MIMEHeader) textproto.MIMEHeader {
	dst := make(textproto.MIMEHeader, len(src))
	for key, values := range src {
		dst[key] = append([]string(nil), values...)
	}
	return dst
}

func buildOpenAICompatImagesMultipartRequest(form *multipart.Form, imageModel string, stream bool) ([]byte, string, error) {
	if form == nil {
		return nil, "", fmt.Errorf("multipart form is nil")
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	if errWrite := writer.WriteField("model", imageModel); errWrite != nil {
		return nil, "", fmt.Errorf("write model field failed: %w", errWrite)
	}
	if stream {
		if errWrite := writer.WriteField("stream", "true"); errWrite != nil {
			return nil, "", fmt.Errorf("write stream field failed: %w", errWrite)
		}
	}
	for key, values := range form.Value {
		if key == "model" || key == "stream" {
			continue
		}
		for _, value := range values {
			if errWrite := writer.WriteField(key, value); errWrite != nil {
				return nil, "", fmt.Errorf("write form field %s failed: %w", key, errWrite)
			}
		}
	}

	for key, files := range form.File {
		for _, fileHeader := range files {
			if fileHeader == nil {
				continue
			}
			header := cloneMIMEHeader(fileHeader.Header)
			header.Set("Content-Disposition", multipart.FileContentDisposition(key, fileHeader.Filename))
			if header.Get("Content-Type") == "" {
				header.Set("Content-Type", "application/octet-stream")
			}
			part, errCreate := writer.CreatePart(header)
			if errCreate != nil {
				return nil, "", fmt.Errorf("create file field %s failed: %w", key, errCreate)
			}
			src, errOpen := fileHeader.Open()
			if errOpen != nil {
				return nil, "", fmt.Errorf("open upload file failed: %w", errOpen)
			}
			_, errCopy := io.Copy(part, src)
			if errClose := src.Close(); errClose != nil {
				log.Errorf("openai images: close upload file error: %v", errClose)
				if errCopy == nil {
					errCopy = errClose
				}
			}
			if errCopy != nil {
				return nil, "", fmt.Errorf("copy upload file failed: %w", errCopy)
			}
		}
	}

	if errClose := writer.Close(); errClose != nil {
		return nil, "", fmt.Errorf("close multipart writer failed: %w", errClose)
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}

func parseBoolField(raw string, fallback bool) bool {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return fallback
	}
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func (h *OpenAIAPIHandler) globalDisableImageGenerationAll() bool {
	if h == nil {
		return false
	}
	cfg := h.CurrentConfig()
	return cfg != nil && cfg.DisableImageGeneration == internalconfig.DisableImageGenerationAll
}

func (h *OpenAIAPIHandler) imagesEndpointDisabledForAllCredentials() bool {
	if !h.globalDisableImageGenerationAll() {
		return false
	}
	if h.AuthManager != nil && h.AuthManager.HasImageGenerationEnabledOverride() {
		return false
	}
	return true
}

func (h *OpenAIAPIHandler) withImageGenerationEligibility(ctx context.Context) context.Context {
	return handlers.WithImageGenerationEligibility(ctx, h.globalDisableImageGenerationAll())
}

func (h *OpenAIAPIHandler) ImagesGenerations(c *gin.Context) {
	if h.imagesEndpointDisabledForAllCredentials() {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}

	rawJSON, err := handlers.ReadRequestBody(c)
	if err != nil {
		c.JSON(clienterror.HTTPStatusFromErrorOr(err, http.StatusBadRequest), handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: fmt.Sprintf("Invalid request: %v", err),
				Type:    "invalid_request_error",
			},
		})
		return
	}
	if !json.Valid(rawJSON) {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Invalid request: body must be valid JSON",
				Type:    "invalid_request_error",
			},
		})
		return
	}

	imageModel := strings.Clone(strings.TrimSpace(ojson.GetBytesNoCopy(rawJSON, "model").String()))
	if imageModel == "" {
		imageModel = defaultImagesToolModel
	}
	if rejectUnsupportedImagesModel(c, imageModel) {
		return
	}

	prompt := strings.TrimSpace(ojson.GetBytesNoCopy(rawJSON, "prompt").String())
	if prompt == "" {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Invalid request: prompt is required",
				Type:    "invalid_request_error",
			},
		})
		return
	}

	stream := ojson.GetBytesNoCopy(rawJSON, "stream").Bool()

	imageReq := buildOpenAICompatImagesJSONRequest(rawJSON, imageModel, stream)
	h.handleRoutedImages(c, imageReq, imageModel, stream)
}

func (h *OpenAIAPIHandler) ImagesEdits(c *gin.Context) {
	if h.imagesEndpointDisabledForAllCredentials() {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}

	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if strings.HasPrefix(contentType, "application/json") {
		h.imagesEditsFromJSON(c)
		return
	}
	if strings.HasPrefix(contentType, "multipart/form-data") || contentType == "" {
		h.imagesEditsFromMultipart(c)
		return
	}

	c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
		Error: handlers.ErrorDetail{
			Message: fmt.Sprintf("Invalid request: unsupported Content-Type %q", contentType),
			Type:    "invalid_request_error",
		},
	})
}

func (h *OpenAIAPIHandler) imagesEditsFromMultipart(c *gin.Context) {
	form, err := c.MultipartForm()
	if err != nil {
		c.JSON(clienterror.HTTPStatusFromErrorOr(err, http.StatusBadRequest), handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: fmt.Sprintf("Invalid request: %v", err),
				Type:    "invalid_request_error",
			},
		})
		return
	}

	imageModel := strings.TrimSpace(c.PostForm("model"))
	if imageModel == "" {
		imageModel = defaultImagesToolModel
	}
	if rejectUnsupportedImagesModel(c, imageModel) {
		return
	}

	prompt := strings.TrimSpace(c.PostForm("prompt"))
	if prompt == "" {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Invalid request: prompt is required",
				Type:    "invalid_request_error",
			},
		})
		return
	}

	var imageFiles []*multipart.FileHeader
	if files := form.File["image[]"]; len(files) > 0 {
		imageFiles = files
	} else if files := form.File["image"]; len(files) > 0 {
		imageFiles = files
	}
	if len(imageFiles) == 0 {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Invalid request: image is required",
				Type:    "invalid_request_error",
			},
		})
		return
	}

	stream := parseBoolField(c.PostForm("stream"), false)

	imageReq, contentType, errBuild := buildOpenAICompatImagesMultipartRequest(form, imageModel, stream)
	if errBuild != nil {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: fmt.Sprintf("Invalid request: %v", errBuild),
				Type:    "invalid_request_error",
			},
		})
		return
	}
	c.Request.Header.Set("Content-Type", contentType)
	h.handleRoutedImages(c, imageReq, imageModel, stream)
}

func (h *OpenAIAPIHandler) imagesEditsFromJSON(c *gin.Context) {
	rawJSON, err := handlers.ReadRequestBody(c)
	if err != nil {
		c.JSON(clienterror.HTTPStatusFromErrorOr(err, http.StatusBadRequest), handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: fmt.Sprintf("Invalid request: %v", err),
				Type:    "invalid_request_error",
			},
		})
		return
	}
	if !json.Valid(rawJSON) {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Invalid request: body must be valid JSON",
				Type:    "invalid_request_error",
			},
		})
		return
	}

	imageModel := strings.Clone(strings.TrimSpace(ojson.GetBytesNoCopy(rawJSON, "model").String()))
	if imageModel == "" {
		imageModel = defaultImagesToolModel
	}
	if rejectUnsupportedImagesModel(c, imageModel) {
		return
	}

	prompt := strings.TrimSpace(ojson.GetBytesNoCopy(rawJSON, "prompt").String())
	if prompt == "" {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Invalid request: prompt is required",
				Type:    "invalid_request_error",
			},
		})
		return
	}

	stream := ojson.GetBytesNoCopy(rawJSON, "stream").Bool()

	imageReq := buildOpenAICompatImagesJSONRequest(rawJSON, imageModel, stream)
	h.handleRoutedImages(c, imageReq, imageModel, stream)
}
func (h *OpenAIAPIHandler) handleRoutedImages(c *gin.Context, imageReq []byte, imageModel string, stream bool) {
	if stream {
		h.streamRoutedImages(c, imageReq, imageModel)
		return
	}
	h.collectRoutedImages(c, imageReq, imageModel)
}

func (h *OpenAIAPIHandler) collectRoutedImages(c *gin.Context, imageReq []byte, imageModel string) {
	c.Header("Content-Type", "application/json")

	cliCtx, cliCancel := h.GetContextWithCancel(h, c, context.Background())
	cliCtx = handlers.WithDisallowFreeAuth(cliCtx)
	cliCtx = h.withImageGenerationEligibility(cliCtx)
	stopKeepAlive := h.StartNonStreamingKeepAlive(c, cliCtx)

	model := strings.TrimSpace(imageModel)
	resp, upstreamHeaders, errMsg := h.ExecuteImageWithAuthManager(cliCtx, imagesHandlerType, model, imageReq, "")
	stopKeepAlive()
	if errMsg != nil {
		h.WriteErrorResponse(c, errMsg)
		if errMsg.Error != nil {
			cliCancel(errMsg.Error)
		} else {
			cliCancel(nil)
		}
		return
	}

	handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
	_, _ = c.Writer.Write(resp)
	cliCancel(nil)
}

func (h *OpenAIAPIHandler) streamRoutedImages(c *gin.Context, imageReq []byte, imageModel string) {
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Streaming not supported",
				Type:    "server_error",
			},
		})
		return
	}

	cliCtx, cliCancel := h.GetContextWithCancel(h, c, context.Background())
	cliCtx = handlers.WithDisallowFreeAuth(cliCtx)
	cliCtx = h.withImageGenerationEligibility(cliCtx)
	model := strings.TrimSpace(imageModel)
	execution, streamStarted, canceled := h.waitImagesStreamExecution(c, flusher, cliCancel, func() imagesStreamExecutionResult {
		dataChan, upstreamHeaders, errChan := h.ExecuteImageStreamWithAuthManager(cliCtx, imagesHandlerType, model, imageReq, "")
		return imagesStreamExecutionResult{Data: dataChan, UpstreamHeaders: upstreamHeaders, Errs: errChan}
	})
	if canceled {
		return
	}
	dataChan := execution.Data
	upstreamHeaders := execution.UpstreamHeaders
	errChan := execution.Errs
	rawStopKeepAlive, keepAliveC := h.newImagesPreFirstTokenKeepAliveTicker()
	stopKeepAlive := func() {
		if rawStopKeepAlive != nil {
			rawStopKeepAlive()
			rawStopKeepAlive = nil
			keepAliveC = nil
		}
	}
	defer stopKeepAlive()

	for {
		select {
		case <-c.Request.Context().Done():
			cliCancel(c.Request.Context().Err())
			return
		case errMsg, ok := <-errChan:
			if !ok {
				errChan = nil
				continue
			}
			if streamStarted {
				writeImagesStreamErrorEvent(c, errMsg)
				flusher.Flush()
			} else {
				h.WriteErrorResponse(c, errMsg)
			}
			if errMsg != nil {
				cliCancel(errMsg.Error)
			} else {
				cliCancel(nil)
			}
			return
		case chunk, ok := <-dataChan:
			if !ok {
				stopKeepAlive()
				if errMsg, hasPendingError := handlers.PendingStreamError(errChan); hasPendingError {
					if streamStarted {
						writeImagesStreamErrorEvent(c, errMsg)
						flusher.Flush()
					} else {
						h.WriteErrorResponse(c, errMsg)
					}
					cliCancel(errMsg.Error)
					return
				}
				setImagesSSEHeaders(c)
				handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
				_, _ = c.Writer.Write([]byte("\n"))
				flusher.Flush()
				cliCancel(nil)
				return
			}

			stopKeepAlive()
			setImagesSSEHeaders(c)
			handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
			trailingNewlines := advanceImagesSSENewlineCount(2, chunk)
			_, _ = c.Writer.Write(chunk)
			flusher.Flush()
			streamStarted = true
			h.forwardRawImageStreamWithState(cliCtx, c, func(err error) { cliCancel(err) }, dataChan, errChan, trailingNewlines)
			return
		case <-keepAliveC:
			setImagesSSEHeaders(c)
			handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
			writeImagesStreamKeepAlive(c, flusher)
			streamStarted = true
		}
	}
}

func (h *OpenAIAPIHandler) forwardRawImageStream(ctx context.Context, c *gin.Context, cancel func(error), data <-chan []byte, errs <-chan *interfaces.ErrorMessage) {
	h.forwardRawImageStreamWithState(ctx, c, cancel, data, errs, 2)
}

func (h *OpenAIAPIHandler) forwardRawImageStreamWithState(ctx context.Context, c *gin.Context, cancel func(error), data <-chan []byte, errs <-chan *interfaces.ErrorMessage, trailingNewlines int) {
	stopKeepAlive, keepAliveC, resetKeepAlive := h.newImagesStreamKeepAliveTickerWithReset()
	defer stopKeepAlive()

	writeErrorEvent := func(errMsg *interfaces.ErrorMessage) {
		trailingNewlines = ensureImagesSSEEventBoundary(c.Writer, trailingNewlines)
		writeImagesStreamErrorEvent(c, errMsg)
		if flusher, ok := c.Writer.(http.Flusher); ok {
			flusher.Flush()
		}
	}

	handleChunk := func(chunk []byte, ok bool) bool {
		if !ok {
			if errMsg, hasPendingError := handlers.PendingStreamError(errs); hasPendingError {
				writeErrorEvent(errMsg)
				cancel(errMsg.Error)
				return true
			}
			cancel(nil)
			return true
		}
		if len(chunk) > 0 {
			resetKeepAlive()
			trailingNewlines = advanceImagesSSENewlineCount(trailingNewlines, chunk)
			_, _ = c.Writer.Write(chunk)
			if flusher, ok := c.Writer.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		return false
	}

	for {
		select {
		case <-c.Request.Context().Done():
			cancel(c.Request.Context().Err())
			return
		case <-ctx.Done():
			cancel(ctx.Err())
			return
		case errMsg, ok := <-errs:
			if ok && errMsg != nil {
				writeErrorEvent(errMsg)
				cancel(errMsg.Error)
				return
			}
			errs = nil
		case chunk, ok := <-data:
			if handleChunk(chunk, ok) {
				return
			}
		case <-keepAliveC:
			if trailingNewlines < 2 {
				continue
			}
			if flusher, ok := c.Writer.(http.Flusher); ok {
				writeImagesStreamKeepAlive(c, flusher)
			}
		}
	}
}
