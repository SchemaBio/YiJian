package assistance

import (
	"context"
	"errors"
	"github.com/SchemaBio/Octopus/pkg/ai/runtime"
	"github.com/SchemaBio/YiJian/server/internal/germlineai"
	"gorm.io/gorm"
)

// Bind once during startup. GORM sessions and transactions share the database's
// plugin registry, so handlers and retention workers resolve the same runtime.
type runtimeBinding struct{ *germlineai.Server }

func (*runtimeBinding) Name() string              { return "yijian.germline.ai" }
func (*runtimeBinding) Initialize(*gorm.DB) error { return nil }
func BindRuntime(db *gorm.DB, rt *runtime.Runtime) error {
	if db == nil {
		return errors.New("AI requires database")
	}
	srv, err := germlineai.New(rt)
	if err != nil {
		return err
	}
	return db.Use(&runtimeBinding{srv})
}
func bindingFor(db *gorm.DB) *runtimeBinding {
	if db == nil || db.Config == nil {
		return nil
	}
	b, _ := db.Plugins[(&runtimeBinding{}).Name()].(*runtimeBinding)
	return b
}
func (s *Service) call(ctx context.Context, method, path, key string, body, out any) (int, error) {
	if s.native == nil {
		if s.Client == nil || s.Client.HTTP == nil {
			return 503, ErrUnavailable
		}
		return s.Client.Call(ctx, method, path, key, body, out)
	}
	status, err := s.native.Call(ctx, method, path, key, body, out)
	var failure *germlineai.Failure
	if errors.As(err, &failure) {
		return status, &UpstreamError{Status: status, Code: failure.Code, RequestID: key}
	}
	return status, err
}
