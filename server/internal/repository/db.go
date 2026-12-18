package repository

import (
	"github.com/SchemaBio/YiJian/server/internal/database"
	"gorm.io/gorm"
)

// resolveDB returns db when explicitly injected, falling back to the legacy
// package-level DB handle only for zero-argument test constructors.
func resolveDB(db *gorm.DB) *gorm.DB {
	if db != nil {
		return db
	}
	return database.GetDB()
}
