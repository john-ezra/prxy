package signature

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/signature/signaturetest"
)

// Generate the envelope at test time; no captured signature files are needed.
func antigravityCAQSFixture(t *testing.T) string {
	t.Helper()
	return signaturetest.AntigravityCAQS()
}
