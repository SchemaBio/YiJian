package handler

import (
	octresp "github.com/SchemaBio/Octopus/pkg/response"
	"github.com/gin-gonic/gin"
)

type PaginatedResponse = octresp.PaginatedResponse

func Success(c *gin.Context, data interface{})             { octresp.Success(c, data) }
func SuccessCreated(c *gin.Context, data interface{})      { octresp.SuccessCreated(c, data) }
func SuccessList(c *gin.Context, items interface{}, total int64, page, pageSize int) {
	octresp.SuccessList(c, items, total, page, pageSize)
}
func Error(c *gin.Context, status int, message string) { octresp.Error(c, status, message) }
func ErrorBadRequest(c *gin.Context, message string)   { octresp.ErrorBadRequest(c, message) }
func ErrorUnauthorized(c *gin.Context, message string) { octresp.ErrorUnauthorized(c, message) }
func ErrorNotFound(c *gin.Context, message string)     { octresp.ErrorNotFound(c, message) }
func ErrorConflict(c *gin.Context, message string)     { octresp.ErrorConflict(c, message) }
func ErrorGone(c *gin.Context, message string)         { octresp.ErrorGone(c, message) }
func ErrorInternal(c *gin.Context, message string)     { octresp.ErrorInternal(c, message) }
func SanitizeAuthError(err error) string               { return octresp.SanitizeAuthError(err) }
