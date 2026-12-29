package management

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/lithium"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/tokenusage"
)

// GetTokenUsage returns the tokens counted for each account and model by the
// hour, with their cost at list prices, from the since query's Unix second on.
// Where Lithium is read, what it counted for Antigravity is among them.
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
	from := time.Unix(since, 0)
	usage := tokenusage.Since(from)
	body := gin.H{"recording": tokenusage.Recording()}
	if counted, warning, on := lithium.Since(c.Request.Context(), from); on {
		usage = append(usage, counted...)
		slices.SortStableFunc(usage, func(a, b tokenusage.Entry) int { return cmp.Compare(a.At, b.At) })
		body["lithium"] = gin.H{"warning": warning}
	}
	body["usage"] = usage
	c.JSON(http.StatusOK, body)
}
