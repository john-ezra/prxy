package managementasset

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

var (
	//go:embed dashboard/index.html
	index string
	//go:embed dashboard/style.css
	style string
	//go:embed dashboard/app.js
	script string

	// DashboardHTML is the self-contained Prxy dashboard served at /management.html.
	DashboardHTML = buildDashboard()
)

func buildDashboard() []byte {
	// A dashboard can ship with builds that support different routing strategies.
	// Keep descriptions here and let the server decide which choices to offer.
	var options strings.Builder
	for _, choice := range []struct{ value, label, description string }{
		{"round-robin", "Round robin", "Take turns across eligible accounts."},
		{"weighted-round-robin", "Weighted round robin", "Split traffic according to each account’s weight."},
		{"fill-first", "Fill first", "Use the first eligible account until it’s unavailable."},
		{"soonest-reset-first", "Soonest reset first", "Favor the earliest weekly reset among equally eligible accounts."},
	} {
		if _, ok := config.NormalizeRoutingStrategy(choice.value); ok {
			fmt.Fprintf(&options, `<label><input type="radio" name="strategy" value="%s"><span>%s<small>%s</small></span></label>`, choice.value, choice.label, choice.description)
		}
	}
	return []byte(strings.NewReplacer(
		"<style></style>", "<style>"+style+"</style>",
		"<script></script>", "<script>"+script+"</script>",
		"<!-- strategies -->", options.String(),
	).Replace(index))
}

// ResolveFile returns an explicit panel override, or an empty path for the bundled dashboard.
func ResolveFile(configPath string, cfg *config.Config) (string, error) {
	repo := cfg.RemoteManagement.PanelGitHubRepository
	// A previous version may have cached the upstream panel in the default static directory.
	path := overridePath()
	if path == "" && resolveReleaseURL(repo) != "" {
		path = FilePath(configPath)
	}
	if path == "" {
		return "", nil
	}
	if _, err := os.Stat(path); err == nil {
		return path, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}

	// Let a custom download finish even if the client disconnects.
	if EnsureLatestManagementHTML(context.Background(), filepath.Dir(path), cfg.ProxyURL, repo) {
		return path, nil
	}
	return "", nil
}
