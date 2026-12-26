package executor

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	openAICompatImageHandlerType            = "openai-image"
	openAICompatImagesGenerationsPath       = "/images/generations"
	openAICompatImagesEditsPath             = "/images/edits"
	openAICompatDefaultImageEndpoint        = openAICompatImagesGenerationsPath
	openAICompatMultipartMemory       int64 = 32 << 20
)

func prepareOpenAICompatImagesPayload(payload []byte, model string, contentType string, stream bool) ([]byte, string, error) {
	model = strings.TrimSpace(model)
	contentType = strings.TrimSpace(contentType)
	if json.Valid(payload) {
		doc := ojson.NewDoc(payload)
		if model != "" {
			helps.SetStringIfDifferentDoc(doc, "model", model)
		}
		if stream {
			helps.SetBoolIfDifferentDoc(doc, "stream", true)
		} else {
			_ = doc.Delete("stream")
		}
		return doc.Bytes(), "application/json", nil
	}

	mediaType, params, errParse := mime.ParseMediaType(contentType)
	if errParse != nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(mediaType)), "multipart/") {
		return payload, contentType, nil
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return nil, "", fmt.Errorf("multipart boundary is missing")
	}
	return rewriteOpenAICompatImagesMultipartPayload(payload, model, boundary, stream)
}

func cloneOpenAICompatMIMEHeader(src textproto.MIMEHeader) textproto.MIMEHeader {
	dst := make(textproto.MIMEHeader, len(src))
	for key, values := range src {
		dst[key] = append([]string(nil), values...)
	}
	return dst
}

func rewriteOpenAICompatImagesMultipartPayload(payload []byte, model string, boundary string, stream bool) ([]byte, string, error) {
	reader := multipart.NewReader(bytes.NewReader(payload), boundary)
	form, errRead := reader.ReadForm(openAICompatMultipartMemory)
	if errRead != nil {
		return nil, "", fmt.Errorf("read multipart form failed: %w", errRead)
	}
	defer func() {
		if errRemove := form.RemoveAll(); errRemove != nil {
			log.Errorf("openai compat executor: remove multipart form files error: %v", errRemove)
		}
	}()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if model != "" {
		if errWrite := writer.WriteField("model", model); errWrite != nil {
			return nil, "", fmt.Errorf("write model field failed: %w", errWrite)
		}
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
			header := cloneOpenAICompatMIMEHeader(fileHeader.Header)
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
				log.Errorf("openai compat executor: close upload file error: %v", errClose)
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

func compactionExpandError(err error) error {
	if err == nil {
		return nil
	}
	var hookErr *helps.CompactionHookError
	if errors.As(err, &hookErr) {
		return hookErr
	}
	return statusErr{code: http.StatusBadRequest, msg: err.Error()}
}

type statusErr struct {
	code                         int
	msg                          string
	cause                        error
	retryAfter                   *time.Duration
	requestScoped                bool
	requestStop                  bool
	credentialScoped             bool
	unauthorizedRefreshAttempted bool
	alternateTokenUnauthorized   bool
	unclassifiedUnauthorized     bool
	terminalUnauthorized         bool
	streamTruncated              bool
	transientRateLimit           bool
	transientTransport           bool
	// diagnostic is a content-free detail for logs only; it never reaches clients.
	diagnostic string
}

func (e statusErr) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return fmt.Sprintf("status %d", e.code)
}
func (e statusErr) Unwrap() error                        { return e.cause }
func (e statusErr) StatusCode() int                      { return e.code }
func (e statusErr) RetryAfter() *time.Duration           { return e.retryAfter }
func (e statusErr) IsRequestScoped() bool                { return e.requestScoped }
func (e statusErr) IsRequestStop() bool                  { return e.requestStop }
func (e statusErr) IsCredentialScoped() bool             { return e.credentialScoped }
func (e statusErr) IsUnauthorizedRefreshAttempted() bool { return e.unauthorizedRefreshAttempted }
func (e statusErr) IsAlternateTokenUnauthorized() bool   { return e.alternateTokenUnauthorized }
func (e statusErr) IsUnclassifiedUnauthorized() bool     { return e.unclassifiedUnauthorized }
func (e statusErr) IsTerminalUnauthorized() bool         { return e.terminalUnauthorized }

// LogDiagnostic lets upstream failure logs explain a sanitized client message.
func (e statusErr) LogDiagnostic() string { return e.diagnostic }

// IsStreamTruncated marks a locally synthesized failure for an accepted
// upstream stream that ended without its terminal frame.
func (e statusErr) IsStreamTruncated() bool { return e.streamTruncated }

// IsTransientRateLimit marks a transient per-model capacity/admission 429
// that must not be recorded as credential quota exhaustion.
func (e statusErr) IsTransientRateLimit() bool { return e.transientRateLimit }

func (e statusErr) ErrorCode() string {
	if e.transientTransport {
		return cliproxyauth.ErrorCodeTransientTransport
	}
	return ""
}

// parseRetryAfterHeader parses an HTTP Retry-After header in either the
// delay-seconds or HTTP-date form. A present, valid value always yields a
// non-nil result so that an explicit immediate retry (0 seconds or a past
// date) stays distinguishable from an absent hint; missing or malformed
// values yield nil and let body-derived hints apply.
func parseRetryAfterHeader(headers http.Header, now time.Time) *time.Duration {
	if headers == nil {
		return nil
	}
	raw := strings.TrimSpace(headers.Get("Retry-After"))
	if raw == "" {
		return nil
	}
	if seconds, errParse := strconv.ParseInt(raw, 10, 64); errParse == nil && seconds >= 0 {
		if seconds > int64(math.MaxInt64)/int64(time.Second) {
			// Out of representable range: clamp to the largest duration so
			// far-future deadlines only ever over-report recovery.
			delay := time.Duration(math.MaxInt64)
			return &delay
		}
		delay := time.Duration(seconds) * time.Second
		return &delay
	}
	if deadline, errParse := http.ParseTime(raw); errParse == nil {
		delay := deadline.Sub(now)
		if delay < 0 {
			delay = 0
		}
		return &delay
	}
	return nil
}
