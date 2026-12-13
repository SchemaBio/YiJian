package resultengine

import (
	"testing"

	octengine "github.com/SchemaBio/Octopus/pkg/resultengine"
)

func TestAdoptedSnapshotWinsOverNewSavedCalculator(t *testing.T) {
	p := GermlineProfile{}
	ctx := octengine.ProjectionContext{
		Overlay: map[string]interface{}{
			"acmgClassification": "Pathogenic",
			"adoptedACMG":        map[string]interface{}{"version": "legacy", "classification": "VUS", "score": 2},
		},
	}
	cls, _ := p.ProjectField("acmgClassification", ctx)
	score, _ := p.ProjectField("acmgScore", ctx)
	if cls != "VUS" || score != "2" {
		t.Fatal(cls, score)
	}
	ctx.Overlay["adoptedACMG"] = map[string]interface{}{"automatic": true, "version": "legacy"}
	ctx.Automatic = map[string]interface{}{"classification": "Pathogenic"}
	if got, _ := p.ProjectField("acmgClassification", ctx); got != "Pathogenic" {
		t.Fatal("automatic reference lost")
	}
}
