package service

import (
	"github.com/SchemaBio/YiJian/server/internal/database"
	"gorm.io/gorm"
)

// resolveDB returns an explicitly injected *gorm.DB when non-nil, falling back
// to the legacy package DB only for zero-argument unit test callers.
func resolveDB(db *gorm.DB) *gorm.DB {
	if db != nil {
		return db
	}
	return database.GetDB()
}
