package cliproxy

import (
	"context"
	"path/filepath"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/tokenusage"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	log "github.com/sirupsen/logrus"
)

// The history files sit beside the account files. Their names must not end in
// .json, which marks an account file, or in .cds, which marks cooldown state.
const (
	quotaHistoryFile = "quota.history"
	tokenUsageFile   = "usage.history"
)

// startHistories records quota readings and token usage to files in the auth directory.
func (s *Service) startHistories(ctx context.Context, cfg *config.Config) {
	if cfg == nil {
		return
	}
	authDir, errResolve := util.ResolveAuthDir(cfg.AuthDir)
	if errResolve != nil {
		log.Warnf("quota history and token usage are off: %v", errResolve)
		return
	}
	s.coreManager.StartQuotaHistory(ctx, filepath.Join(authDir, quotaHistoryFile))
	tokenusage.Start(ctx, s.usageMgr(), filepath.Join(authDir, tokenUsageFile))
}
