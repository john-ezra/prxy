package management

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/tokenusage"
)

// GetTokenUsage returns the tokens counted for each account and model by the
// hour, with their cost at list prices, from the since query's Unix second on.
func (h *Handler) GetTokenUsage(c *gin.Context) {
	var since int64
	if raw := c.Query("since"); raw != "" {
		parsed, errParse := strconv.ParseInt(raw, 10, 64)
		if errParse != nil || parsed < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "since must be a Unix time in seconds"})
			return
		}
		since = parsed
	}
	c.JSON(http.StatusOK, gin.H{
		"recording": tokenusage.Recording(),
		"usage":     tokenusage.Since(time.Unix(since, 0)),
	})
}
