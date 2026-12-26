package executor

import (
	"net/http"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type issue7749StaticRTProvider struct {
	rt http.RoundTripper
}

func (p issue7749StaticRTProvider) RoundTripperFor(*cliproxyauth.Auth) http.RoundTripper {
	return p.rt
}
