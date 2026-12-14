package middleware

import (
	"github.com/SchemaBio/YiJian/server/internal/database"
	"gorm.io/gorm"
)

func resolveDB(db *gorm.DB) *gorm.DB {
	if db != nil {
		return db
	}
	return database.GetDB()
}
