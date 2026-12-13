// Package pathsafe delegates filesystem containment checks to Octopus pkg/pathsafe.
package pathsafe

import octpathsafe "github.com/SchemaBio/Octopus/pkg/pathsafe"

func ResolveExistingWithin(root, candidate string) (string, error) {
	return octpathsafe.ResolveExistingWithin(root, candidate)
}

func RealPath(path string) (string, error) {
	return octpathsafe.RealPath(path)
}
