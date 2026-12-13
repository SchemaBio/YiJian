package service

import (
	"context"
	"net"
	"net/http"

	octllm "github.com/SchemaBio/Octopus/pkg/llm"
)

type chatMessage = octllm.Message
type LLMClientOption = octllm.ClientOption

func AllowPrivateLLMEndpoints(allow bool) LLMClientOption {
	return octllm.AllowPrivateEndpoints(allow)
}

type LLMClient struct {
	inner *octllm.Client
	http  *http.Client
}

func NewLLMClient(baseURL, apiKey, model string, opts ...LLMClientOption) *LLMClient {
	return &LLMClient{inner: octllm.NewClient(baseURL, apiKey, model, opts...)}
}

func (c *LLMClient) Chat(ctx context.Context, messages []chatMessage) (string, error) {
	if c.http != nil {
		c.inner.SetHTTPClient(c.http)
	}
	return c.inner.Chat(ctx, messages)
}

func (c *LLMClient) ChatStream(ctx context.Context, messages []chatMessage, onChunk func(content string) error) error {
	if c.http != nil {
		c.inner.SetHTTPClient(c.http)
	}
	return c.inner.ChatStream(ctx, messages, onChunk)
}

func validateLLMEndpoint(rawURL string, allowPrivate bool) error {
	return octllm.ValidateEndpoint(rawURL, allowPrivate)
}

func validatePublicHTTPSLLMEndpointWithResolver(rawURL string, lookup func(string) ([]net.IP, error)) error {
	return octllm.ValidatePublicHTTPSEndpointWithResolver(rawURL, lookup)
}
