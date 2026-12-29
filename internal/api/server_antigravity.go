package api

import (
	"net/http"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/antigravity"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/lithium"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	log "github.com/sirupsen/logrus"
)

// configureLocalUsage follows the settings that read usage from the local
// CLIs. It runs at startup and under cfgMu before replacing the
// configuration. Unrelated reloads should not start another CLI check.
func (s *Server) configureLocalUsage(cfg *config.Config) {
	lithium.Enable(cfg != nil && cfg.LithiumEnabled && !cfg.Home.Enabled)
	enabled := cfg != nil && cfg.AntigravityEnabled && !cfg.Home.Enabled
	if s.antigravity != nil {
		if enabled && s.cfg.AuthDir == cfg.AuthDir {
			return
		}
		s.antigravity.Stop()
		s.antigravity = nil
	}
	if !enabled {
		return
	}
	dir, err := util.ResolveAuthDir(cfg.AuthDir)
	if err != nil {
		log.WithError(err).Warn("Antigravity quota monitoring is off")
		return
	}
	s.antigravity = antigravity.Start(filepath.Join(dir, "antigravity.history"))
}

func (s *Server) antigravityUsage(c *gin.Context) {
	if c.Request.Method == http.MethodPost {
		s.cfgMu.RLock()
		monitor := s.antigravity
		s.cfgMu.RUnlock()
		if monitor != nil {
			monitor.Refresh(c.Request.Context())
		}
	}

	// A reload may have disabled monitoring during the check.
	s.cfgMu.RLock()
	monitor := s.antigravity
	s.cfgMu.RUnlock()
	if monitor == nil {
		c.JSON(http.StatusOK, gin.H{"enabled": false})
		return
	}
	reading, warning := monitor.Latest()
	c.JSON(http.StatusOK, gin.H{
		"enabled": true, "updated_at": reading.UpdatedAt,
		"groups": reading.Groups, "error": warning,
	})
}
