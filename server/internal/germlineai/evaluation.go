// Adapted from SepiLens 517d3b1 for the YiJian Octopus plugin. See LICENSE.
package germlineai

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/SchemaBio/Octopus/pkg/ai/engine"
	"github.com/SchemaBio/Octopus/pkg/ai/evidence"
	"github.com/SchemaBio/Octopus/pkg/ai/store"
	"github.com/SchemaBio/Octopus/pkg/ai/strictjson"
	"github.com/SchemaBio/Octopus/pkg/ai/workflow"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/assessment"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/rules/svcv4"
	"time"
)

type EvaluationResultPayload struct {
	AssessmentID       string          `json:"assessment_id"`
	SchemaVersion      string          `json:"schema_version"`
	InputHash          string          `json:"input_hash"`
	PolicyHash         string          `json:"source_policy_hash"`
	LocalBaseline      any             `json:"local_baseline,omitempty"`
	FailureCode        string          `json:"failure_code,omitempty"`
	Revision           int             `json:"revision"`
	RulesetHash        string          `json:"ruleset_hash"`
	ProfileVersion     int             `json:"profile_version,omitempty"`
	PromptVersion      string          `json:"prompt_version"`
	ReviewStatus       string          `json:"review_status"`
	EvaluationID       string          `json:"evaluation_id"`
	EngineID           string          `json:"engine_id"`
	ResultKind         string          `json:"result_kind"`
	ClinicalUse        string          `json:"clinical_use"`
	DeliveryStatus     string          `json:"delivery_status"`     // "delivered" or "failed"
	SettlementEligible bool            `json:"settlement_eligible"` // whether billing gateway can settle 1 credit
	AgentProposal      any             `json:"agent_proposal"`
	RuleEngineResult   any             `json:"rule_engine_result"`
	ReviewerDecision   *ReviewDecision `json:"reviewer_decision"`
	ReviewRequired     bool            `json:"review_required"`
	Usage              ResourceUsage   `json:"usage"`
}

type ReviewDecision struct {
	ReviewerID     string `json:"reviewer_id"`
	Decision       string `json:"decision"`
	Reason         string `json:"reason"`
	HumanOverride  bool   `json:"human_override"`
	Classification string `json:"classification"`
	ReviewedAt     string `json:"reviewed_at"`
}

type ResourceUsage struct {
	InputTokens  int   `json:"input_tokens"`
	OutputTokens int   `json:"output_tokens"`
	WebSearches  int   `json:"web_searches"`
	DurationMS   int64 `json:"duration_ms"`
}

type evaluationInput struct {
	Actor          string             `json:"actor"`
	Request        assessment.Request `json:"request"`
	Sources        []evidence.Source  `json:"accepted_sources"`
	SourceGaps     []string           `json:"source_gaps"`
	InputHash      string             `json:"input_hash"`
	PolicyHash     string             `json:"policy_hash"`
	RulesetHash    string             `json:"ruleset_hash"`
	AssessmentTime time.Time          `json:"assessment_time"`
	ProfileVersion int                `json:"profile_version"`
}

func (s *Server) executeV2(ctx context.Context, t workflow.Task) (any, *evidence.EvidenceSnapshot, error) {
	var in evaluationInput
	if strictjson.Decode(t.Payload, &in) != nil || in.Request.SchemaVersion != assessment.SchemaVersion || in.InputHash != assessment.HashRequest(in.Request) {
		return nil, nil, errors.New("invalid pinned assessment")
	}
	if in.PolicyHash != s.rt.PolicyHash() {
		return nil, nil, errors.New("pinned source policy unavailable")
	}
	content, _, err := Rules(engine.EngineID(t.EngineID))
	if err != nil {
		return nil, nil, err
	}
	hash := engine.Hash(content)
	if t.EngineID == "svc_v4" {
		hash = svcv4.RulesetHash()
	}
	if hash != in.RulesetHash {
		return nil, nil, errors.New("pinned rule unavailable")
	}
	base := assessment.Evaluate(in.Request, in.Sources)
	base.Missing = append(base.Missing, in.SourceGaps...)
	result := EvaluationResultPayload{AssessmentID: t.JobID, SchemaVersion: assessment.SchemaVersion, InputHash: in.InputHash, PolicyHash: in.PolicyHash, EvaluationID: t.JobID, EngineID: t.EngineID, ResultKind: t.ResultKind, ClinicalUse: "requires_review", DeliveryStatus: "delivered", Revision: 1, ReviewStatus: "pending", ReviewRequired: true, RulesetHash: hash, LocalBaseline: base, RuleEngineResult: base}
	if t.ResultKind != "production" {
		result.ClinicalUse = "forbidden"
		if t.ResultKind == "experimental" {
			result.RuleEngineResult = nil
			result.AgentProposal = map[string]any{"experimental_result": base}
		}
	}
	snap := &evidence.EvidenceSnapshot{SnapshotID: store.RandomID("snp-"), EvaluationID: t.JobID, TenantID: t.TenantID, CreatedAt: in.AssessmentTime, Sources: in.Sources, Hash: ""}
	snap.HashVersion = "v2"
	snap.Annotations, _ = json.Marshal(in.Request)
	snap.Items = assessmentItems(t.EngineID, base.Criteria)
	snap.Provenance = evidence.ProvenanceMetadata{DatasetVersions: map[string]string{"input": in.InputHash, "source_policy": in.PolicyHash, "schema": assessment.SchemaVersion}, RetrievalMode: "off"}
	var problem error
	if in.Request.Mode == "ai_assisted" {
		problem = s.runAIV2(ctx, t, in, base, &result, snap)
		snap.CreatedAt = time.Now().UTC()
	}
	snap.Hash, err = evidence.SnapshotHash(*snap)
	if err != nil {
		return nil, nil, err
	}
	return result, snap, problem
}

func assessmentItems(id string, criteria []assessment.Criterion) []evidence.EvidenceItem {
	items := make([]evidence.EvidenceItem, 0, len(criteria))
	for _, c := range criteria {
		score := c.Strength
		if c.Score != nil {
			score = fmtScore(*c.Score)
		}
		items = append(items, evidence.EvidenceItem{ID: "criterion-" + c.Code, EngineID: id, RuleCode: c.Code, Status: evidence.EvidenceStatus(c.Status), SuggestedScore: score, SourceIDs: c.SourceIDs, CaseIDs: c.CaseIDs, Facts: c.Facts, Reason: c.Reason, MissingInformation: c.Missing, ReviewRequired: true})
	}
	return items
}
