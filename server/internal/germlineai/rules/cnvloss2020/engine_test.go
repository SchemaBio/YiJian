// Adapted from SepiLens 517d3b1 for the YiJian Octopus plugin. See LICENSE.
package cnvloss2020_test

import (
	"github.com/SchemaBio/YiJian/server/internal/germlineai/rules/cnvloss2020"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/rules/cnvrubric"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/variant/cnv"
	"testing"
)

func TestLossRequiresMaterial(t *testing.T) {
	e := cnvloss2020.NewEngine()
	if e.Evaluate(cnvloss2020.LossEvaluationInput{}).Classification != "insufficient_data" {
		t.Fatal("missing dataset scored")
	}
	in := cnvloss2020.LossEvaluationInput{CNV: cnv.AnnotatedCNV{CoverageComplete: true, CompleteHIOverlap: true, CompleteTSOverlap: true}, Evidence: []cnvrubric.Selection{{Code: "2A", Score: 100, SourceIDs: []string{"source"}, Verified: true, Facts: map[string]bool{"complete_hi_overlap": true}}}}
	r := e.Evaluate(in)
	if r.TotalScoreHundredths != 100 || r.Classification != "Pathogenic" {
		t.Fatalf("official loss 2A: %+v", r)
	}
	in.Evidence[0].Facts = nil
	if e.Evaluate(in).Classification != "insufficient_data" {
		t.Fatal("missing HI material scored")
	}
}
