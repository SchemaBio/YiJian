package service

import (
	octauth "github.com/SchemaBio/Octopus/pkg/auth"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/gin-gonic/gin"
)

const (
	TokenTypeAccess  = octauth.TokenTypeAccess
	TokenTypeRefresh = octauth.TokenTypeRefresh
)

type Claims = octauth.Claims

type JWTService struct {
	inner *octauth.JWTService
}

func NewJWTService(cfg *config.Config) *JWTService {
	var jwtCfg config.JWTConfig
	if cfg != nil {
		jwtCfg = cfg.JWT
	}
	return &JWTService{inner: octauth.NewJWTService(jwtCfg)}
}

func EffectiveTokenVersion(version int) int { return octauth.EffectiveTokenVersion(version) }

func (j *JWTService) GenerateToken(user *model.User) (string, string, string, error) {
	return j.GenerateSessionTokens(user, false)
}

func (j *JWTService) GenerateSessionTokens(user *model.User, remember bool) (string, string, string, error) {
	return j.inner.GenerateSessionTokens(octauth.Principal{
		ID:           user.ID,
		Email:        user.Email,
		Role:         string(user.SystemRole),
		IsActive:     user.IsActive,
		TokenVersion: user.TokenVersion,
	}, remember)
}

func (j *JWTService) ValidateToken(tokenString string) (*Claims, error) {
	return j.inner.ValidateToken(tokenString)
}

func (j *JWTService) ValidateAccessToken(tokenString string) (*Claims, error) {
	return j.inner.ValidateAccessToken(tokenString)
}

func (j *JWTService) ValidateRefreshToken(tokenString string) (*Claims, error) {
	return j.inner.ValidateRefreshToken(tokenString)
}

func (j *JWTService) RefreshToken(refreshTokenString string) (string, string, string, error) {
	return j.inner.RefreshToken(refreshTokenString)
}

func HashPassword(password string) (string, error)    { return octauth.HashPassword(password) }
func CheckPassword(password, hash string) bool        { return octauth.CheckPassword(password, hash) }
func SHA256Hash(input string) string                  { return octauth.SHA256Hash(input) }
func PreparePassword(raw, email string, enabled bool) string {
	return octauth.PreparePassword(raw, email, enabled)
}
func SetTokenCookies(c *gin.Context, cfg *config.JWTConfig, access, refresh string, remember bool) {
	octauth.SetTokenCookies(c, cfg, access, refresh, remember)
}
func ClearTokenCookies(c *gin.Context, cfg *config.JWTConfig) {
	octauth.ClearTokenCookies(c, cfg)
}
