package germlineai

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/SchemaBio/Octopus/pkg/ai/engine"
	"github.com/SchemaBio/Octopus/pkg/ai/outputlocale"
	"github.com/SchemaBio/Octopus/pkg/ai/runtime"
	"github.com/SchemaBio/Octopus/pkg/ai/store"
	"github.com/SchemaBio/Octopus/pkg/ai/strictjson"
	"github.com/SchemaBio/Octopus/pkg/llm"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/assessment"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/hpo"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// Tenant is the historical service principal. End-user access is scoped by YiJian.
func Tenant() string {
	if os.Getenv("AI_SERVICE_TENANT") == "local" {
		return "local"
	}
	return "octopus-service"
}

type Failure struct {
	Status int
	Code   string
}

func (f *Failure) Error() string { return f.Code }
func (s *Server) extract(ctx context.Context, data []byte) (any, error) {
	var q struct {
		Text    string `json:"text"`
		Options struct {
			Locale   string `json:"locale"`
			Profile  string `json:"provider_profile_id"`
			Max      int    `json:"max_candidates"`
			Fallback bool   `json:"allow_local_fallback"`
		} `json:"options"`
	}
	if strictjson.Decode(data, &q) != nil || !outputlocale.Valid(q.Options.Locale) || strings.TrimSpace(q.Text) == "" || utf8.RuneCountInString(q.Text) > 10000 || q.Options.Max < 0 || q.Options.Max > 100 || q.Options.Fallback {
		return nil, &Failure{422, "BAD_REQUEST"}
	}
	if !s.rt.Config().Enabled || s.extractor == nil {
		return nil, &Failure{503, "KNOWLEDGE_NOT_LOADED"}
	}
	client, p, err := s.rt.ProviderForProfile(ctx, Tenant(), q.Options.Profile, 0)
	if err != nil {
		return nil, &Failure{422, "PROVIDER_UNAVAILABLE"}
	}
	ctx, cancel := context.WithTimeout(ctx, 270*time.Second)
	defer cancel()
	result, err := s.extractor.Extract(ctx, q.Text, hpo.ExtractOptions{Locale: q.Options.Locale, Provider: client, Model: p.Config.Model, MaxCandidates: q.Options.Max})
	switch {
	case errors.Is(err, llm.ErrRequestTimeout), errors.Is(err, context.DeadlineExceeded):
		return nil, &Failure{504, "AI_PROVIDER_TIMEOUT"}
	case errors.Is(err, llm.ErrInvalidOutput):
		return nil, &Failure{503, "AI_OUTPUT_INVALID"}
	case err != nil:
		return nil, &Failure{503, "AI_PROVIDER_UNAVAILABLE"}
	case result.ExecutionMode != "model" || result.Degraded:
		return nil, &Failure{503, "AI_OUTPUT_INVALID"}
	}
	return result, nil
}

// Call translates the persisted v2 request vocabulary into in-process runtime operations.
func (s *Server) Call(ctx context.Context, method, path, key string, body, out any) (int, error) {
	code, v, err := s.dispatch(ctx, method, path, key, body)
	if err != nil {
		var f *Failure
		if errors.As(err, &f) {
			return f.Status, f
		}
		switch {
		case errors.Is(err, store.ErrJobNotFound), errors.Is(err, store.ErrProfileNotFound):
			return 404, &Failure{404, "NOT_FOUND"}
		case errors.Is(err, store.ErrConflict):
			return 409, &Failure{409, "CONFLICT"}
		default:
			return 503, &Failure{503, "AI_RUNTIME_UNAVAILABLE"}
		}
	}
	if out != nil && v != nil {
		b, e := json.Marshal(v)
		if e != nil {
			return 500, e
		}
		return code, json.Unmarshal(b, out)
	}
	return code, nil
}
func (s *Server) dispatch(ctx context.Context, method, path, key string, body any) (int, any, error) {
	rt := s.rt
	data, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	bad := &Failure{422, "BAD_REQUEST"}
	switch method + " " + path {
	case "GET /readyz":
		return 200, nil, rt.Ready(ctx)
	case "GET /v2/capabilities":
		return 200, struct {
			runtime.CapabilitiesResponse
			HPO bool `json:"hpo_candidate_extraction_available"`
		}{rt.Capabilities(), rt.Config().Enabled && s.extractor != nil}, nil
	case "POST /v2/hpo/extract":
		v, err := s.extract(ctx, data)
		return 200, v, err
	case "POST /v2/evaluations":
		var q assessment.Request
		if strictjson.Decode(data, &q) != nil {
			return 0, nil, bad
		}
		q, err = assessment.Normalize(q)
		if err != nil || q.Mode != "ai_assisted" || q.Options.ProviderProfileID == "" || key == "" {
			return 0, nil, bad
		}
		id := engine.EngineID(q.EngineID)
		d, err := rt.Registry().Lookup(id)
		if err != nil || !d.AIAvailable {
			return 0, nil, &Failure{409, "RULESET_NOT_AVAILABLE"}
		}
		raw, err := json.Marshal(q)
		if err != nil {
			return 0, nil, bad
		}
		j, _, err := rt.SubmitEvaluation(ctx, runtime.EvaluationSubmission{TenantID: Tenant(), Actor: "octopus", EngineID: id, Mode: q.Mode, Locale: q.Options.Locale, ProfileID: q.Options.ProviderProfileID, IdempotencyKey: key, Payload: raw})
		return 202, map[string]string{"job_id": j.JobID}, err
	}
	parts := strings.Split(path, "/")
	if len(parts) < 4 || parts[0] != "" || parts[1] != "v2" || parts[3] == "" {
		return 0, nil, bad
	}
	id := parts[3]
	if parts[2] == "providers" && len(parts) == 4 {
		switch method {
		case "GET":
			_, err = rt.GetProfile(ctx, Tenant(), id, 0)
			return 200, nil, err
		case "DELETE":
			return 204, nil, rt.DeleteProfile(ctx, Tenant(), id)
		case "POST", "PUT":
			var cfg llm.ProviderConfig
			if strictjson.Decode(data, &cfg) != nil {
				return 0, nil, bad
			}
			cfg.AllowPrivate = rt.Config().AllowPrivateEndpoints
			if method == "POST" && id == "test" {
				v, err := rt.TestProvider(ctx, cfg)
				return 200, map[string]any{"capabilities": v}, err
			}
			if method == "PUT" {
				_, err = rt.SaveProfile(ctx, Tenant(), id, cfg)
				return 200, nil, err
			}
		}
	}
	if parts[2] == "evaluations" && len(parts) == 5 && parts[4] == "evidence" && method == "GET" {
		v, err := rt.GetSnapshot(ctx, Tenant(), id)
		return 200, v, err
	}
	if parts[2] == "jobs" {
		if method == "DELETE" && len(parts) == 4 {
			return 204, nil, rt.PurgeJob(ctx, Tenant(), id)
		}
		if len(parts) == 5 && parts[4] == "cancel" && method == "POST" {
			return 200, nil, rt.CancelJob(ctx, Tenant(), id)
		}
		if len(parts) == 5 && parts[4] == "result" && method == "GET" {
			j, err := rt.GetJob(ctx, Tenant(), id)
			if err != nil {
				return 0, nil, err
			}
			switch j.Status {
			case store.StatusCancelled:
				return 0, nil, &Failure{410, "CANCELLED"}
			case store.StatusQueued, store.StatusRunning:
				return 202, nil, nil
			case store.StatusFailed:
				if j.ResultJSON == "" {
					return 0, nil, &Failure{422, "AI_EVALUATION_FAILED"}
				}
			case store.StatusSucceeded:
			default:
				return 0, nil, bad
			}
			var v map[string]any
			if json.Unmarshal([]byte(j.ResultJSON), &v) != nil || v == nil {
				return 0, nil, &Failure{422, "INVALID_RESULT"}
			}
			v["result_kind"] = j.ResultKind
			v["evaluation_id"] = id
			v["review_required"] = true
			if j.Status == store.StatusFailed {
				v["settlement_eligible"] = false
				v["delivery_status"] = "failed"
			}
			return 200, v, nil
		}
	}
	return 0, nil, bad
}
