package cliproxy

import (
	"context"
	"path/filepath"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	log "github.com/sirupsen/logrus"
)

// quotaHistoryFile sits beside the account files. Its name must not end in
// .json, which marks an account file, or in .cds, which marks cooldown state.
const quotaHistoryFile = "quota.history"

// startQuotaHistory records quota readings to a file in the auth directory.
func (s *Service) startQuotaHistory(ctx context.Context, cfg *config.Config) {
	if cfg == nil {
		return
	}
	authDir, errResolve := util.ResolveAuthDir(cfg.AuthDir)
	if errResolve != nil {
		log.Warnf("quota history is off: %v", errResolve)
		return
	}
	s.coreManager.StartQuotaHistory(ctx, filepath.Join(authDir, quotaHistoryFile))
}
