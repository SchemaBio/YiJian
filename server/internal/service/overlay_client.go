package service

import (
	"context"
	"net/http"

	octoverlay "github.com/SchemaBio/Octopus/pkg/overlay"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/model"
)

type (
	OverlayHTTPError      = octoverlay.HTTPError
	OverlayDeniedError    = octoverlay.DeniedError
	OverlayTransportError = octoverlay.TransportError
)

func OverlayDispatchOutcomeUnknown(err error) bool {
	return octoverlay.DispatchOutcomeUnknown(err)
}

type OverlayClient struct {
	inner          *octoverlay.Client
	client         *http.Client
	dispatchClient *http.Client
}

func NewOverlayClient(cfg config.OverlayConfig) *OverlayClient {
	prod := cfg.Product
	if prod == "" {
		prod = model.GermlineProduct
	}
	inner := octoverlay.NewClient(octoverlay.ClientConfig{
		Enabled:           cfg.Enabled,
		BaseURL:           cfg.BaseURL,
		SharedSecret:      cfg.SharedSecret,
		Product:           prod,
		Timeout:           cfg.Timeout,
		DispatchTimeout:   cfg.DispatchTimeout,
		FailOpen:          cfg.FailOpen,
		TaskAdmissionPath: cfg.TaskAdmissionPath,
		TaskEventPath:     cfg.TaskEventPath,
		TaskDispatchPath:  cfg.TaskDispatchPath,
		TaskCancelPath:    cfg.TaskCancelPath,
	})
	if inner == nil {
		return nil
	}
	return &OverlayClient{
		inner:          inner,
		client:         inner.HTTPClient(),
		dispatchClient: inner.DispatchHTTPClient(),
	}
}

// NewOverlayClientFromCore wraps an existing Octopus pkg/overlay.Client.
func NewOverlayClientFromCore(inner *octoverlay.Client) *OverlayClient {
	if inner == nil {
		return nil
	}
	return &OverlayClient{
		inner:          inner,
		client:         inner.HTTPClient(),
		dispatchClient: inner.DispatchHTTPClient(),
	}
}

// Core returns the underlying Octopus pkg/overlay.Client.
func (c *OverlayClient) Core() *octoverlay.Client {
	if c == nil {
		return nil
	}
	return c.inner
}

func (c *OverlayClient) AdmitTask(ctx context.Context, req model.OverlayTaskAdmissionRequest) error {
	if c == nil || c.inner == nil {
		return nil
	}
	prod := req.Product
	if prod == "" {
		prod = model.GermlineProduct
	}
	return c.inner.AdmitTask(ctx, octoverlay.TaskAdmissionRequest{
		Product:     prod,
		Action:      req.Action,
		Actor:       req.Actor,
		Task:        req.Task.ToOctopus(),
		RequestedAt: req.RequestedAt,
	})
}

func (c *OverlayClient) EmitTaskEvent(ctx context.Context, req model.OverlayTaskEventRequest) error {
	if c == nil || c.inner == nil {
		return nil
	}
	prod := req.Product
	if prod == "" {
		prod = model.GermlineProduct
	}
	return c.inner.EmitTaskEvent(ctx, octoverlay.TaskEventRequest{
		Product:        prod,
		EventID:        req.EventID,
		Version:        req.Version,
		Event:          req.Event,
		Actor:          req.Actor,
		Task:           req.Task.ToOctopus(),
		PreviousStatus: string(req.PreviousStatus),
		OccurredAt:     req.OccurredAt,
		Message:        req.Message,
	})
}

func (c *OverlayClient) DispatchCVMTask(ctx context.Context, req model.CVMDispatchRequest) (*model.CVMDispatchResponse, error) {
	if c == nil || c.inner == nil {
		return nil, &OverlayTransportError{Err: nil}
	}
	prod := req.Product
	if prod == "" {
		prod = model.GermlineProduct
	}
	return c.inner.DispatchCVMTask(ctx, octoverlay.CVMDispatchRequest{
		Product:     prod,
		Actor:       req.Actor,
		Task:        req.Task.ToOctopus(),
		AttemptID:   req.AttemptID,
		Execution:   req.Execution,
		RequestedAt: req.RequestedAt,
	})
}

func (c *OverlayClient) CancelCVMTask(ctx context.Context, req model.CVMCancelRequest) error {
	if c == nil || c.inner == nil {
		return nil
	}
	if req.Product == "" {
		req.Product = model.GermlineProduct
	}
	return c.inner.CancelCVMTask(ctx, req)
}

func (c *OverlayClient) ChargeCredits(ctx context.Context, req model.OverlayCreditChargeRequest) (*model.OverlayCreditResponse, error) {
	if c == nil || c.inner == nil {
		return &model.OverlayCreditResponse{Allowed: true}, nil
	}
	if req.Product == "" {
		req.Product = model.GermlineProduct
	}
	return c.inner.ChargeCredits(ctx, req)
}

func (c *OverlayClient) RefundCredits(ctx context.Context, req model.OverlayCreditRefundRequest) error {
	if c == nil || c.inner == nil {
		return nil
	}
	if req.Product == "" {
		req.Product = model.GermlineProduct
	}
	return c.inner.RefundCredits(ctx, req)
}

func (c *OverlayClient) LoadManagedStorage(ctx context.Context, storage *config.StorageConfig) error {
	if c == nil || c.inner == nil {
		return nil
	}
	managed, err := c.inner.LoadManagedStorage(ctx, storage.S3Bucket != "")
	if err != nil || managed == nil {
		return err
	}
	endpoint := "https://cos." + managed.Region + ".myqcloud.com"
	storage.S3Bucket, storage.S3Region = managed.Bucket, managed.Region
	storage.S3AccessKey, storage.S3SecretKey = managed.SecretID, managed.SecretKey
	storage.S3Endpoint, storage.S3PublicEndpoint = endpoint, endpoint
	storage.CVMReferenceBucket = managed.ReferenceBucket
	return nil
}

func (c *OverlayClient) postJSON(ctx context.Context, path string, payload interface{}, out interface{}) (int, []byte, error) {
	if c == nil || c.inner == nil {
		return 0, nil, nil
	}
	return c.inner.PostJSON(ctx, path, payload, out)
}

func overlayRequestMAC(secret, timestamp string, body []byte) string {
	return octoverlay.RequestMAC(secret, timestamp, body)
}
