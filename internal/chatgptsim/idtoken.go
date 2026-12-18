package chatgptsim

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"time"
)

// signIDToken returns an RS256 ID token for the code's subject, bound to the
// code's client and nonce. Faults alter exactly one property of the token.
// Only this file signs tokens; it is test tooling, not production crypto.
func (s *Sim) signIDToken(c *authCode, fault Fault) (string, error) {
	s.mu.Lock()
	now := s.now()
	s.mu.Unlock()
	aud := c.clientID
	nonce := c.nonce
	exp := now.Add(idTokenTTL)
	switch fault {
	case FaultWrongAud:
		aud = "some-other-client"
	case FaultWrongNonce:
		nonce += "-tampered"
	case FaultExpiredIDToken:
		exp = now.Add(-time.Hour)
	}
	return s.signClaims(c, aud, nonce, exp, now, fault == FaultBadSignature)
}

// signRefreshIDToken signs an ID token for a refresh response. The audience is
// the issued client. The nonce is empty unless the caller sets one, which is
// how the opt-in exercises both sides of the client's nonce rule.
func (s *Sim) signRefreshIDToken(c *authCode, nonce string) (string, error) {
	s.mu.Lock()
	now := s.now()
	s.mu.Unlock()
	return s.signClaims(c, c.clientID, nonce, now.Add(idTokenTTL), now, false)
}

// signClaims builds and signs an RS256 ID token. Only this package signs
// tokens; it is test tooling, not production crypto.
func (s *Sim) signClaims(c *authCode, aud, nonce string, exp, now time.Time, corrupt bool) (string, error) {
	s.mu.Lock()
	iss := s.issuer
	s.mu.Unlock()
	claims := map[string]any{
		"iss":            iss,
		"sub":            c.subject,
		"aud":            aud,
		"exp":            exp.Unix(),
		"iat":            now.Unix(),
		"auth_time":      now.Unix(),
		"email":          c.email,
		"email_verified": c.email != "",
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": s.kid})
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	if corrupt {
		sig[0] ^= 0xff
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
