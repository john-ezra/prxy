package auth

import (
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/claude"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// OAuthIdentity describes an account without retaining its tokens or storage.
// An empty AccountID under OAuthRequireSameAccount means the provider did not
// supply enough information to establish ownership across independent logins.
type OAuthIdentity struct {
	Provider       string
	AccountID      string
	Email          string
	OrganizationID string
}

// OAuthAccountIDFields returns the ordered provider metadata keys used for
// account matching. Hosts can use the same keys for indexed lookups. A new
// slice is returned on each call. A grant fingerprint is not an account ID.
func OAuthAccountIDFields(provider string) []string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codex":
		return []string{"account_id", "accountId", "chatgpt_account_id", "chatgptAccountId"}
	case "claude":
		return []string{"account_uuid"}
	}
	return nil
}

// ResolveOAuthIdentity reads the identity in a stored credential or a completed
// login. File compatibility also recognizes legacy and plugin account fields.
func ResolveOAuthIdentity(a *coreauth.Auth, policy OAuthReauthorizationPolicy) OAuthIdentity {
	if a == nil || !policy.valid() {
		return OAuthIdentity{}
	}
	id := OAuthIdentity{Provider: strings.TrimSpace(a.Provider)}
	var keys []string
	if policy == OAuthFileCompatibility {
		keys = []string{"account_id", "account_uuid", "sub", "user_id", "user_name"}
	} else {
		id.Provider = strings.ToLower(id.Provider)
		keys = OAuthAccountIDFields(id.Provider)
	}
	for _, key := range keys {
		if id.AccountID = grantString(a.Metadata, key); id.AccountID != "" {
			break
		}
	}
	if id.AccountID == "" {
		for _, key := range keys {
			if id.AccountID = strings.TrimSpace(a.Attributes[key]); id.AccountID != "" {
				break
			}
		}
	}
	if email, ok := a.Metadata["email"].(string); ok {
		id.Email = strings.TrimSpace(email)
	} else {
		id.Email = strings.TrimSpace(a.Attributes["email"])
		if id.Email == "" {
			id.Email = strings.TrimSpace(a.Attributes["account_email"])
		}
	}
	id.OrganizationID = grantString(a.Metadata, "organization_uuid")
	if id.OrganizationID == "" {
		id.OrganizationID = strings.TrimSpace(a.Attributes["organization_uuid"])
	}

	// Some browser flows set identity fields only on typed storage. Plugins
	// can supply raw credential JSON instead. Never retain the raw payload.
	switch s := a.Storage.(type) {
	case *codex.CodexTokenStorage:
		if s != nil {
			id.fill(s.Email, s.AccountID, "")
		}
	case *claude.ClaudeTokenStorage:
		if s != nil {
			id.fill(s.Email, s.AccountUUID, s.OrganizationUUID)
		}
	case interface{ RawJSON() []byte }:
		var fields map[string]any
		if raw := s.RawJSON(); len(raw) != 0 && json.Unmarshal(raw, &fields) == nil {
			id.fill(grantString(fields, "email"), "", grantString(fields, "organization_uuid"))
			for _, key := range keys {
				if id.AccountID != "" {
					break
				}
				id.AccountID = grantString(fields, key)
			}
		}
	}
	if policy == OAuthRequireSameAccount {
		if id.Provider == "codex" {
			id.AccountID = strings.ToLower(id.AccountID)
		}
		if len(keys) == 0 {
			id.AccountID = ""
		}
	}
	return id
}

func (id *OAuthIdentity) fill(email, account, organization string) {
	if id.Email == "" {
		id.Email = strings.TrimSpace(email)
	}
	if id.AccountID == "" {
		id.AccountID = strings.TrimSpace(account)
	}
	if id.OrganizationID == "" {
		id.OrganizationID = strings.TrimSpace(organization)
	}
}
