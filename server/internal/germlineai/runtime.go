package germlineai

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/SchemaBio/Octopus/pkg/ai/engine"
	"github.com/SchemaBio/Octopus/pkg/ai/retrieval"
	"github.com/SchemaBio/Octopus/pkg/ai/runtime"
	"github.com/SchemaBio/Octopus/pkg/ai/workflow"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/assessment"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/hpo"
	"os"
	"strings"
	"time"
)

type policy struct {
	AIEvidenceChain, BillACMGAI, BillSVCAI, BillCNVAI bool
	candidates                                        map[string]bool
}

func (p policy) AllowsCandidateAI(id string) bool { return p.candidates[id] }

type Server struct {
	rt          *runtime.Runtime
	cfg         policy
	extractor   *hpo.Extractor
	coordinator *retrieval.SearchCoordinator
}

func (s *Server) SetSearchCoordinator(sc *retrieval.SearchCoordinator) {
	if s != nil {
		s.coordinator = sc
	}
}

func (s *Server) searchCoordinator() *retrieval.SearchCoordinator {
	if s.coordinator != nil {
		return s.coordinator
	}
	if s.rt != nil {
		return s.rt.SearchCoordinator()
	}
	return nil
}
type domainEngine struct {
	*Server
	desc engine.Descriptor
}

func (e domainEngine) Descriptor() engine.Descriptor           { return e.desc }
func (e domainEngine) RulesContent() ([]byte, []string, error) { return Rules(e.desc.ID) }
func (e domainEngine) PackageDigest() string                   { return e.desc.PackageDigest }
func New(rt *runtime.Runtime) (*Server, error) {
	flag := func(k string) bool { return os.Getenv("AI_ASSISTANCE_"+k+"_ENABLED") == "true" }
	s := &Server{rt: rt, cfg: policy{flag("EVIDENCE_CHAIN"), flag("ACMG_BILLING"), flag("SVC_BILLING"), flag("CNV_BILLING"), map[string]bool{}}}
	for _, id := range strings.Split(os.Getenv("AI_CANDIDATE_ENGINES"), ",") {
		s.cfg.candidates[strings.TrimSpace(id)] = true
	}
	for _, id := range []engine.EngineID{EngineACMG2015, EngineCNVGain2020, EngineCNVLoss2020, EngineSVCv4} {
		b, _, err := Rules(id)
		if err != nil {
			return nil, err
		}
		exp := id == EngineSVCv4
		expEnabled := exp && !strings.EqualFold(strings.TrimSpace(os.Getenv("AI_EXPERIMENTAL_SVC_ENABLED")), "false")
		bill := s.cfg.BillCNVAI
		if exp {
			bill = s.cfg.BillSVCAI
		} else if id == EngineACMG2015 {
			bill = s.cfg.BillACMGAI
		}
		hash := engine.Hash(b)
		d := engine.Descriptor{
			ID:                     id,
			Name:                   string(id),
			Domain:                 "germline",
			RulesetHash:            hash,
			PackageDigest:          hash,
			AIAvailable:            rt.Config().Enabled && (expEnabled || (!exp && s.cfg.AllowsCandidateAI(string(id)))),
			BillingAvailable:       bill,
			ForbidClinicalApproval: exp,
			ExperimentalAvailable:  expEnabled,
		}
		if err = rt.RegisterEngine(domainEngine{s, d}); err != nil {
			return nil, err
		}
	}
	allowFakeIP := rt.Config().AllowFakeIPRetrieval
	pubmed := newGermlinePubMedRetriever(allowFakeIP)
	clinvar := newClinVarRetriever(allowFakeIP)
	s.coordinator = retrieval.NewSearchCoordinator(retrieval.CoordinatorConfig{}, pubmed, clinvar)
	rt.RegisterRetriever(clinvar)
	if dir := os.Getenv("AI_HPO_KNOWLEDGE_DIR"); dir != "" {
		idx, err := hpo.LoadDefaultIndex(dir)
		if err != nil {
			return nil, err
		}
		s.extractor = hpo.NewExtractor(idx, nil)
	}
	return s, nil
}
func (e domainEngine) Execute(ctx context.Context, x engine.ExecutionInput) (engine.EvaluationResult, any, error) {
	var req assessment.Request
	var res engine.EvaluationResult
	if json.Unmarshal(x.Payload, &req) != nil || req.EngineID != string(e.desc.ID) || req.Mode != x.Mode || req.Options.ProviderProfileID != x.ProfileID || x.SourcePolicyHash != e.rt.PolicyHash() {
		return res, nil, errors.New("invalid pinned evaluation")
	}
	kind := "evidence_only"
	if e.desc.ForbidClinicalApproval {
		kind = "experimental"
	} else if x.Approved && !assessment.InferClinicalContext(req) && req.Context.VariantOrigin == "germline_confirmed" {
		kind = "production"
	}
	at := time.Now().UTC()
	sources, gaps := assessment.Sources(req, x.Actor, e.rt.Config().SourcePolicies, at)
	raw, err := json.Marshal(evaluationInput{Actor: x.Actor, Request: req, Sources: sources, SourceGaps: gaps, InputHash: assessment.HashRequest(req), PolicyHash: x.SourcePolicyHash, RulesetHash: x.RulesetHash, AssessmentTime: at, ProfileVersion: x.ProfileVersion})
	if err != nil {
		return res, nil, err
	}
	v, snap, err := e.executeV2(ctx, workflow.Task{JobID: x.JobID, TenantID: x.TenantID, EngineID: req.EngineID, ResultKind: kind, Payload: raw, External: x.MarkExternal})
	if v != nil {
		r := v.(EvaluationResultPayload)
		res = engine.EvaluationResult{
			AssessmentID:       r.AssessmentID,
			SchemaVersion:      r.SchemaVersion,
			InputHash:          r.InputHash,
			SourcePolicyHash:   r.PolicyHash,
			LocalBaseline:      r.LocalBaseline,
			FailureCode:        r.FailureCode,
			RulesetHash:        r.RulesetHash,
			Revision:           r.Revision,
			ReviewStatus:       r.ReviewStatus,
			ClinicalUse:        r.ClinicalUse,
			DeliveryStatus:     r.DeliveryStatus,
			SettlementEligible: r.SettlementEligible,
			AgentProposal:      r.AgentProposal,
			RuleEngineResult:   r.RuleEngineResult,
			Usage: &engine.UsageMetrics{InputTokens: r.Usage.InputTokens,
				OutputTokens:      r.Usage.OutputTokens,
				RetrievalRequests: r.Usage.WebSearches,
				DurationMS:        r.Usage.DurationMS},
		}
	}
	return res, snap, err
}
