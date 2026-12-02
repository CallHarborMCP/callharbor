package api

import (
	"net/http"
	"testing"
)

// aiProfileRoutes are the v1 AI profile operations. The list is the contract the
// OpenAPI document and the mounted mux must both match.
var aiProfileRoutes = []Route{
	{Method: http.MethodGet, Path: "/api/v1/ai-profiles"},
	{Method: http.MethodPost, Path: "/api/v1/ai-profiles"},
	{Method: http.MethodGet, Path: "/api/v1/ai-profiles/{profile_id}"},
	{Method: http.MethodPut, Path: "/api/v1/ai-profiles/{profile_id}"},
	{Method: http.MethodDelete, Path: "/api/v1/ai-profiles/{profile_id}"},
	{Method: http.MethodPut, Path: "/api/v1/ai-profiles/{profile_id}/default"},
	{Method: http.MethodPost, Path: "/api/v1/ai-profiles/{profile_id}/validate"},
}

// TestAIProfileV1RoutesAreInTheContractTable: every v1 AI profile operation is
// in the Routes table, so the OpenAPI drift test covers it and it cannot be
// mounted without being documented.
func TestAIProfileV1RoutesAreInTheContractTable(t *testing.T) {
	listed := map[string]bool{}
	for _, r := range Routes {
		listed[r.Method+" "+r.Path] = true
	}
	for _, r := range aiProfileRoutes {
		if !listed[r.Method+" "+r.Path] {
			t.Fatalf("%s %s is not in the Routes contract table", r.Method, r.Path)
		}
	}
}
