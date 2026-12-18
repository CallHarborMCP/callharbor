package chatgptsim

import (
	"net/http"
)

// revoke marks a refresh token revoked. Per RFC 7009 an unknown or already
// invalid token is not an error, so the answer is an empty 200 in every case
// except a malformed request.
func (s *Sim) revoke(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if r.PostForm.Get("token") == "" || r.PostForm.Get("token_type_hint") != "refresh_token" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts.Revocations++
	if rt, ok := s.refresh[r.PostForm.Get("token")]; ok && rt.clientID == r.PostForm.Get("client_id") {
		rt.state = refreshRevoked
	}
	w.WriteHeader(http.StatusOK)
}
