package service

import octauth "github.com/SchemaBio/Octopus/pkg/auth"

func ValidatePasswordStrength(password string) error {
	return octauth.ValidatePasswordStrength(password)
}

func ValidateStrongAdminPassword(password string) error {
	return octauth.ValidateStrongAdminPassword(password)
}
