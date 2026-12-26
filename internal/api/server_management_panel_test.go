package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/managementasset"
)

func TestBundledDashboardIgnoresUpstreamCache(t *testing.T) {
	t.Setenv("MANAGEMENT_STATIC_PATH", "")
	dir := t.TempDir()
	t.Setenv("WRITABLE_PATH", dir)
	server := newTestServerWithConfig(t, &config.Config{
		RemoteManagement: config.RemoteManagement{PanelGitHubRepository: config.DefaultPanelGitHubRepository},
	})
	path := filepath.Join(dir, "static", "management.html")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("old panel"), 0o600); err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	server.engine.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/management.html", nil))
	if rr.Code != http.StatusOK || !bytes.Equal(rr.Body.Bytes(), managementasset.DashboardHTML) {
		t.Fatalf("expected bundled dashboard despite upstream cache, got status %d", rr.Code)
	}
}
