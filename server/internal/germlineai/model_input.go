// Adapted from SepiLens 517d3b1 for the YiJian Octopus plugin. See LICENSE.
package germlineai

import "github.com/SchemaBio/Octopus/pkg/ai/evidence"

func mergeSources(a, b []evidence.Source) []evidence.Source {
	byID := map[string]bool{}
	for _, s := range a {
		byID[s.ID] = true
	}
	for _, s := range b {
		if !byID[s.ID] {
			a = append(a, s)
			byID[s.ID] = true
		}
	}
	return a
}
