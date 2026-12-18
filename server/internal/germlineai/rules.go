// Adapted from SepiLens 517d3b1 for the YiJian Octopus plugin. See LICENSE.
package germlineai

import (
	"encoding/json"
	"github.com/SchemaBio/Octopus/pkg/ai/engine"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/rules/acmg2015"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/rules/cnvgain2020"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/rules/cnvloss2020"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/rules/cnvrubric"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/rules/svcv4"
	"sort"
)

const (
	EngineACMG2015    = "acmg_amp_2015"
	EngineCNVLoss2020 = "cnv_loss_2020"
	EngineCNVGain2020 = "cnv_gain_2020"
	EngineSVCv4       = "svc_v4"
)

func Rules(id engine.EngineID) ([]byte, []string, error) {
	var content []byte
	var codes []string
	var e error
	switch id {
	case EngineSVCv4:
		content = svcv4.RulePackage()
		codes = svcv4.DeclaredCodes()
	case EngineACMG2015:
		content, e = json.Marshal(map[string]any{"criteria": acmg2015.CanonicalCriteria, "required_facts": acmg2015.RequiredFacts})
		for c := range acmg2015.CanonicalCriteria {
			codes = append(codes, string(c))
		}
	case EngineCNVLoss2020:
		content = cnvloss2020.Rules
	case EngineCNVGain2020:
		content = cnvgain2020.Rules
	default:
		return nil, nil, engine.ErrEngineDisabled
	}
	if len(codes) == 0 {
		for _, d := range cnvrubric.Parse(content) {
			codes = append(codes, d.Code)
		}
	}
	sort.Strings(codes)
	return content, codes, e
}
