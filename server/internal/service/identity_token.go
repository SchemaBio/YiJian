package service

import (
	"time"

	octauth "github.com/SchemaBio/Octopus/pkg/auth"
)

const (
	IdentityTokenIssuer   = octauth.IdentityTokenIssuer
	IdentityTokenAudience = octauth.IdentityTokenAudience
	IdentityTokenType     = octauth.IdentityTokenType
)

type IdentityClaims = octauth.IdentityClaims

func SignIdentityToken(secret string, claims IdentityClaims, now time.Time) (string, error) {
	return octauth.SignIdentityToken(secret, claims, now)
}

func IdentityTokenLooksLike(token string) bool {
	return octauth.IdentityTokenLooksLike(token)
}

func ParseIdentityToken(secret, token string) (*IdentityClaims, error) {
	return octauth.ParseIdentityToken(secret, token)
}
