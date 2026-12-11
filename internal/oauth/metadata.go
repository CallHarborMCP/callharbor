package oauth

import (
	"encoding/json"
	"net/http"

	"github.com/zitadel/oidc/v3/pkg/oidc"
)

// AuthorizationServerMetadata returns the RFC 8414 metadata document. Every
// field is a value this server actually implements. The document intentionally
// omits openid, id_token response types and any signing algorithms, because
// none are supported.
//
// client_id_metadata_document_supported is advertised because CIMD resolution
// is implemented. registration_endpoint is advertised because dynamic client
// registration is served at /oauth/register.
// authorization_response_iss_parameter_supported is advertised because every
// authorization response carries iss (RFC 9207).
func (s *Server) AuthorizationServerMetadata() oidc.DiscoveryConfiguration {
	issuer := s.cfg.Issuer()
	return oidc.DiscoveryConfiguration{
		Issuer:                            issuer,
		AuthorizationEndpoint:             issuer + "/oauth/authorize",
		TokenEndpoint:                     issuer + "/oauth/token",
		RevocationEndpoint:                issuer + "/oauth/revoke",
		RegistrationEndpoint:              issuer + "/oauth/register",
		ClientIDMetadataDocumentSupported: true,
		ScopesSupported:                   []string{ScopeRead, ScopeCall},
		ResponseTypesSupported: []string{
			string(oidc.ResponseTypeCode),
		},
		GrantTypesSupported: []oidc.GrantType{
			oidc.GrantTypeCode,
			oidc.GrantTypeRefreshToken,
		},
		CodeChallengeMethodsSupported: []oidc.CodeChallengeMethod{
			oidc.CodeChallengeMethodS256,
		},
		TokenEndpointAuthMethodsSupported: []oidc.AuthMethod{
			oidc.AuthMethodNone,
		},
		RevocationEndpointAuthMethodsSupported: []oidc.AuthMethod{
			oidc.AuthMethodNone,
		},
		AuthorizationResponseIssParameterSupported: true,
	}
}

// handleMetadata serves the RFC 8414 metadata document. This server is not an
// OpenID Provider, so it does not serve /.well-known/openid-configuration.
func (s *Server) handleMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(s.AuthorizationServerMetadata())
}
