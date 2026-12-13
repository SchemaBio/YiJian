package resultengine

import (
	"encoding/json"
	"testing"

	octengine "github.com/SchemaBio/Octopus/pkg/resultengine"
)

func TestSavedSVCAIProjectionPreservesProposalWithoutChangingClassification(t *testing.T) {
	ai := map[string]interface{}{"requestId": "saved-request", "summary": "Synthetic SVC summary", "resultKind": "experimental", "suggestedClassification": "Pathogenic"}
	p := GermlineProfile{}
	ctx := octengine.ProjectionContext{
		Table:   "snv-indel",
		Overlay: map[string]interface{}{"svcv4AIResult": ai, "activeAcmgVersion": "legacy"},
	}
	var saved map[string]interface{}
	rawVal, _ := p.ProjectField("svcv4AIResult", ctx)
	value, ok := rawVal.(string)
	if !ok || json.Unmarshal([]byte(value), &saved) != nil || saved["requestId"] != "saved-request" {
		t.Fatal("saved AI snapshot missing from query projection")
	}
	activeVer, _ := p.ProjectField("activeAcmgVersion", ctx)
	acmgCls, _ := p.ProjectField("acmgClassification", ctx)
	if activeVer != "legacy" || acmgCls != nil {
		t.Fatal("AI snapshot changed active classification")
	}
}
