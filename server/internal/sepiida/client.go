// Package sepiida delegates Sepiida API calls to Octopus pkg/sepiida.
package sepiida

import octsepiida "github.com/SchemaBio/Octopus/pkg/sepiida"

var ErrNotFound = octsepiida.ErrNotFound

type (
	HTTPStatusError = octsepiida.HTTPStatusError
	Client          = octsepiida.Client
)

func NewClient(baseURL, queryKey string) *Client {
	return octsepiida.NewClient(baseURL, queryKey)
}

func joinURL(baseURL, endpointPath string) (string, error) {
	return octsepiida.JoinURL(baseURL, endpointPath)
}
