package management

import (
	"net/http"

	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// GetAccountUsageHistory returns the quota readings recorded for each account.
func (h *Handler) GetAccountUsageHistory(c *gin.Context) {
	accounts := map[string][]coreauth.QuotaReading{}
	var fable map[string][]coreauth.QuotaReading
	if h != nil && h.authManager != nil {
		accounts, fable = h.authManager.QuotaHistories()
	}
	history := gin.H{"accounts": accounts}
	if len(fable) > 0 {
		history["fable"] = fable
	}
	c.JSON(http.StatusOK, history)
}
