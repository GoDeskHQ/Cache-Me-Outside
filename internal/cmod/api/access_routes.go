package api

import "net/http"

// accessRoutes registers the dual-tier token, OAuth and scope endpoints.
// /api/v1/... reaches the same handlers through versionAlias.
func (s *Server) accessRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/account/token-scopes", s.authed(s.listScopes))
	m.HandleFunc("GET /api/account/tokens/scoped", s.authed(s.listUserTokens))
	m.HandleFunc("POST /api/account/tokens/scoped", s.authed(s.audited("account.token_create", s.createUserToken)))
	m.HandleFunc("DELETE /api/account/tokens/scoped/{id}", s.authed(s.audited("account.token_revoke", s.revokeUserToken)))

	m.HandleFunc("GET /api/admin/tokens", s.admin(s.listAdminTokens))
	m.HandleFunc("POST /api/admin/tokens", s.admin(s.audited("admin.token_create", s.createAdminToken)))
	m.HandleFunc("DELETE /api/admin/tokens/{id}", s.admin(s.audited("admin.token_revoke", s.revokeAdminToken)))

	m.HandleFunc("GET /api/account/oauth-clients", s.authed(s.listOAuthClients))
	m.HandleFunc("POST /api/account/oauth-clients", s.authed(s.audited("oauth.client_create", s.createOAuthClient)))
	m.HandleFunc("DELETE /api/account/oauth-clients/{id}", s.authed(s.audited("oauth.client_delete", s.deleteOAuthClient)))
	m.HandleFunc("GET /api/account/connected-apps", s.authed(s.listConnectedApps))
	m.HandleFunc("DELETE /api/account/connected-apps/{id}", s.authed(s.audited("oauth.grant_revoke", s.revokeConnectedApp)))

	m.HandleFunc("GET /api/oauth/authorize-info", s.authorizeInfo)
	m.HandleFunc("POST /api/oauth/authorize", s.authed(s.audited("oauth.authorize", s.authorizeDecide)))
	m.HandleFunc("POST /oauth/token", s.oauthToken)
	m.HandleFunc("POST /api/oauth/token", s.oauthToken)
}
