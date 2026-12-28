package management

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// RefreshAccountUsage fetches one OAuth account's usage without running a model.
func (h *Handler) RefreshAccountUsage(c *gin.Context) {
	var body struct {
		AuthIndex string `json:"auth_index"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.AuthIndex) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "auth_index is required"})
		return
	}
	auth := h.authByIndex(body.AuthIndex)
	if auth == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "account not found"})
		return
	}
	if auth.Disabled || auth.Status == coreauth.StatusDisabled || auth.AuthKind() != coreauth.AuthKindOAuth {
		c.JSON(http.StatusBadRequest, gin.H{"error": "usage requires an enabled Claude or Codex OAuth account"})
		return
	}

	ctx := c.Request.Context()
	req, err := accountUsageRequest(ctx, auth)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported usage provider"})
		return
	}
	resp, err := h.authManager.HttpRequest(ctx, auth, req)
	if err != nil || resp == nil || resp.Body == nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "Could not reach the usage service."})
		return
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.WithError(errClose).Debug("closing account usage response")
		}
	}()
	if resp.StatusCode != http.StatusOK {
		c.JSON(http.StatusBadGateway, gin.H{"error": "Provider returned HTTP " + strconv.Itoa(resp.StatusCode) + "."})
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "Could not read provider usage."})
		return
	}
	signals := accountUsageSignals(auth.Provider, data)
	if len(signals) == 0 {
		c.JSON(http.StatusBadGateway, gin.H{"error": "No current usage windows from the provider."})
		return
	}
	quota, ok := h.authManager.ObserveAccountQuota(ctx, auth, signals)
	if !ok {
		c.JSON(http.StatusConflict, gin.H{"error": "Account changed during refresh."})
		return
	}
	c.JSON(http.StatusOK, gin.H{"quota": quotaObservationPayload(quota)})
}

// Only provider-owned usage endpoints may supply readings used for routing.
func accountUsageRequest(ctx context.Context, auth *coreauth.Auth) (*http.Request, error) {
	var url string
	headers := make(http.Header)
	headers.Set("Accept", "application/json")
	headers.Set("Content-Type", "application/json")
	switch strings.ToLower(strings.TrimSpace(auth.Provider)) {
	case "claude":
		url = "https://api.anthropic.com/api/oauth/usage"
		headers.Set("User-Agent", config.DefaultClaudeUserAgent)
		headers.Set("Anthropic-Beta", "oauth-2025-04-20")
	case "codex":
		url = "https://chatgpt.com/backend-api/wham/usage"
		headers.Set("User-Agent", config.DefaultCodexUserAgent)
		accountID, _ := auth.Metadata["account_id"].(string)
		if strings.TrimSpace(accountID) == "" {
			accountID, _ = extractCodexIDTokenClaims(auth)["chatgpt_account_id"].(string)
		}
		if strings.TrimSpace(accountID) != "" {
			headers.Set("Chatgpt-Account-Id", strings.TrimSpace(accountID))
		}
	default:
		return nil, http.ErrNotSupported
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header = headers
	return req, nil
}

// Translate usage into the same quota signals as an inference response.
// A missing percentage is distinct from a new window with zero usage.
func accountUsageSignals(provider string, data []byte) http.Header {
	signals := make(http.Header)
	now := time.Now().Unix()
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "claude":
		type window struct {
			Utilization *float64   `json:"utilization"`
			ResetsAt    *time.Time `json:"resets_at"`
		}
		var usage struct {
			FiveHour window `json:"five_hour"`
			SevenDay window `json:"seven_day"`
			Fable    window `json:"seven_day_overage_included"`
		}
		if err := json.Unmarshal(data, &usage); err != nil {
			return nil
		}
		for name, w := range map[string]window{"5h": usage.FiveHour, "7d": usage.SevenDay, "7d_oi": usage.Fable} {
			if w.Utilization == nil || *w.Utilization < 0 || (w.ResetsAt != nil && w.ResetsAt.Unix() <= now) {
				continue
			}
			prefix := "Anthropic-Ratelimit-Unified-" + name + "-"
			// The usage API reports a percentage while response headers carry a fraction.
			signals.Set(prefix+"Utilization", strconv.FormatFloat(*w.Utilization/100, 'f', -1, 64))
			if w.ResetsAt != nil {
				signals.Set(prefix+"Reset", strconv.FormatInt(w.ResetsAt.Unix(), 10))
			}
		}
	case "codex":
		type window struct {
			Seconds    int64    `json:"limit_window_seconds"`
			Used       *float64 `json:"used_percent"`
			ResetAt    int64    `json:"reset_at"`
			ResetAfter int64    `json:"reset_after_seconds"`
		}
		var usage struct {
			RateLimit struct {
				Primary   window `json:"primary_window"`
				Secondary window `json:"secondary_window"`
			} `json:"rate_limit"`
		}
		if err := json.Unmarshal(data, &usage); err != nil {
			return nil
		}
		for name, w := range map[string]window{"Primary": usage.RateLimit.Primary, "Secondary": usage.RateLimit.Secondary} {
			if w.Used == nil || *w.Used < 0 || (w.Seconds != 5*3600 && w.Seconds != 7*24*3600) {
				continue
			}
			prefix := "X-Codex-" + name + "-"
			if w.ResetAt > now {
				signals.Set(prefix+"Reset-At", strconv.FormatInt(w.ResetAt, 10))
			} else if w.ResetAt == 0 && w.ResetAfter > 0 && w.ResetAfter <= w.Seconds {
				signals.Set(prefix+"Reset-After-Seconds", strconv.FormatInt(w.ResetAfter, 10))
			} else if w.ResetAt != 0 || w.ResetAfter != 0 {
				continue
			}
			signals.Set(prefix+"Window-Minutes", strconv.FormatInt(w.Seconds/60, 10))
			signals.Set(prefix+"Used-Percent", strconv.FormatFloat(*w.Used, 'f', -1, 64))
		}
	}
	return signals
}
