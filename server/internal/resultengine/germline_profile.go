// Package resultengine wires the germline DomainProfile (8 germline variant
// tables, AutomaticACMG, SVCv4/CNV overlay projection, trio sample role
// remapping) into the shared Octopus pkg/resultengine.
package resultengine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	octengine "github.com/SchemaBio/Octopus/pkg/resultengine"
)

const (
	ACMGProfile  = "acmg-snv-points-v2"
	FieldProfile = octengine.DefaultFieldProfile
)

// Type aliases preserve full source compatibility with existing YiJian callers.
type (
	Engine   = octengine.Engine
	Request  = octengine.Request
	Response = octengine.Response
	Prepared = octengine.Prepared
	Filter   = octengine.Filter
	Overlay  = octengine.Overlay
	Column   = octengine.Column
	Reader   = octengine.Reader
)

var (
	germlineTables = map[string]bool{
		"snv-indel":   true,
		"cnv-segment": true,
		"cnv-exon":    true,
		"str":         true,
		"mei":         true,
		"mt":          true,
		"upd":         true,
		"roh":         true,
	}
	overlayFields = strings.Fields("adoptedACMG activeAcmgVersion svcv4Assessment svcv4AIResult acmgAIResult acmgSavedAt acmgSavedBy svcv4SavedAt svcv4SavedBy acmgVusSubclass acmgTrial reviewed focused interpretation acmgClassification acmgEvidence cnvAssessment cnvClassification cnvScore acmgScore acmgProfile acmgState acmgOverride acmgOverrideReason")
	numericFields = map[string]bool{
		"acmgScore": true, "cnvScore": true, "Position": true, "Start": true, "End": true,
		"Quality": true, "Depth": true, "VAF": true, "GnomAD_AF": true, "GnomAD_AF_EAS": true,
		"GnomAD_nhomalt_XX": true, "GnomAD_nhomalt_XY": true, "Pangolin_Gain": true,
		"Pangolin_Loss": true, "EVOScore": true, "AlphaMissense_AM": true, "copy_number": true,
		"score": true, "size": true, "Repeat_Count": true, "RepeatCount": true,
		"Heteroplasmy": true, "Heteroplasmy_Level": true, "NbVariants": true,
		"Percentage_Homozygosity": true, "Average_Depth": true, "Log2_Ratio": true,
		"Copy_Ratio": true, "Start_Position": true, "End_Position": true,
	}
	sampleFields   = []string{"Genotype", "Zygosity", "PhaseSet", "Depth", "AD", "VAF", "GQ", "PL"}
	transcriptName = regexp.MustCompile(`^ENST[0-9]+(?:\.[0-9]+)?$`)
)

// New returns an Octopus resultengine configured with the germline domain profile.
func New(root, assessments, temp string, opts ...octengine.Option) *Engine {
	allOpts := append([]octengine.Option{octengine.WithProfile(GermlineProfile{})}, opts...)
	return octengine.New(root, assessments, temp, allOpts...)
}

// Open opens a local Parquet file inside root using the shared Octopus reader.
func Open(ctx context.Context, root, path string, opts ...octengine.OpenOption) (*Reader, error) {
	return octengine.Open(ctx, root, path, opts...)
}

// RowID computes the stable SHA-256 row identifier.
func RowID(dataset, hash string, ordinal int64) string {
	return octengine.RowID(dataset, hash, ordinal)
}

// FieldType returns the germline UI column type classification.
func FieldType(name string) string {
	return GermlineProfile{}.FieldType(name)
}

// ValidateSampleColumnRoles validates trio proband/father/mother column role remapping.
func ValidateSampleColumnRoles(roles map[string]string) error {
	if len(roles) == 0 {
		return nil
	}
	if len(roles) != 3 {
		return fmt.Errorf("invalid sample role mapping")
	}
	seen := map[string]bool{}
	for _, role := range []string{"proband", "father", "mother"} {
		source, ok := roles[role]
		if !ok || (source != "" && source != "father" && source != "mother") || seen[source] {
			return fmt.Errorf("invalid sample role mapping")
		}
		seen[source] = true
	}
	return nil
}

// RemapSampleColumns remaps proband/father/mother genotype columns in-place.
func RemapSampleColumns(row map[string]interface{}, roles map[string]string) {
	if len(roles) == 0 {
		return
	}
	original := make(map[string]interface{}, len(row))
	for k, v := range row {
		original[k] = v
	}
	for _, role := range []string{"proband", "father", "mother"} {
		destination := ""
		if role != "proband" {
			destination = "_" + role
		}
		source := ""
		if roles[role] != "" {
			source = "_" + roles[role]
		}
		for _, field := range sampleFields {
			value, exists := original[field+source]
			if exists {
				row[field+destination] = value
			} else {
				delete(row, field+destination)
			}
		}
	}
}

// AutomaticACMG computes the deterministic AlphaMissense PP3/BP4 baseline score.
func AutomaticACMG(row map[string]interface{}) map[string]interface{} {
	result := map[string]interface{}{"profile": ACMGProfile, "state": "insufficient_evidence", "score": 0, "criteria": []interface{}{}}
	pending := func(s string) map[string]interface{} { result["pending"] = []string{s}; return result }
	kind := strings.ToLower(strings.TrimSpace(octengine.Text(row["Type"])))
	if (kind != "snp" && kind != "snv") || !strings.Contains(strings.ToLower(octengine.Text(row["Consequence"])), "missense_variant") {
		return pending("自动 PP3/BP4 仅适用于有明确错义后果的 SNP")
	}
	if !transcriptName.MatchString(strings.TrimSpace(octengine.Text(row["Transcript"]))) {
		return pending("当前转录本缺失、多值或无法对应 AlphaMissense")
	}
	raw := row["AlphaMissense_AM"]
	if raw == nil || strings.Contains(octengine.Text(raw), "&") {
		return pending("AlphaMissense 分值缺失或多值无法对应当前转录本")
	}
	score, err := strconv.ParseFloat(strings.TrimSpace(octengine.Text(raw)), 64)
	if err != nil {
		return pending("AlphaMissense 分值不可解析")
	}
	if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 1 {
		return pending("AlphaMissense 分值超出有效范围")
	}
	points, code, strength := 0, "", ""
	switch {
	case score >= .990:
		points, code, strength = 4, "PP3", "strong"
	case score >= .906:
		points, code, strength = 2, "PP3", "moderate"
	case score >= .792:
		points, code, strength = 1, "PP3", "supporting"
	case score < .100:
		points, code, strength = -2, "BP4", "moderate"
	case score < .170:
		points, code, strength = -1, "BP4", "supporting"
	}
	classification := ""
	if points > 0 {
		classification = "VUS"
	}
	if points < 0 {
		classification = "Likely_Benign"
	}
	result["score"], result["classification"] = points, classification
	if code != "" {
		result["criteria"] = []interface{}{map[string]interface{}{"code": code, "strength": strength, "source": "AlphaMissense", "value": score}}
		result["state"] = "classified"
	}
	return pending("疾病机制、病例/家系及实验室证据未由本自动初评评估")
}

// GermlineProfile implements octengine.DomainProfile for YiJian germline analysis.
type GermlineProfile struct{}

func (GermlineProfile) ValidateTable(table string) error {
	if !germlineTables[table] {
		return fmt.Errorf("unsupported table")
	}
	return nil
}

func (GermlineProfile) FieldProfileVersion() string { return FieldProfile }

func (GermlineProfile) OverlayFields() []string { return append([]string{}, overlayFields...) }

func (GermlineProfile) IsNumeric(name string) bool {
	if numericFields[name] {
		return true
	}
	return octengine.DefaultIsNumeric(name)
}

func (p GermlineProfile) FieldType(name string) string {
	if name == "reviewed" || name == "focused" {
		return "boolean"
	}
	if name == "acmgClassification" {
		return "enum"
	}
	if p.IsNumeric(name) {
		return "number"
	}
	return "text"
}

func (GermlineProfile) ValidateRowRemap(roles map[string]string) error {
	return ValidateSampleColumnRoles(roles)
}

func (GermlineProfile) RemapRow(row map[string]interface{}, roles map[string]string) {
	RemapSampleColumns(row, roles)
}

func (GermlineProfile) RemapRequiredColumns(roles map[string]string, needed map[string]bool) {
	if len(roles) == 0 {
		return
	}
	// If any sample-level column (or its _father/_mother variant) is requested,
	// ensure all source columns participating in the role permutation are projected.
	for _, field := range sampleFields {
		if needed[field] || needed[field+"_father"] || needed[field+"_mother"] {
			needed[field] = true
			needed[field+"_father"] = true
			needed[field+"_mother"] = true
		}
	}
}

func (GermlineProfile) NeedsAutomatic(table, sortCol, search string, filters []Filter, export bool) bool {
	if table != "snv-indel" {
		return false
	}
	if export || search != "" || strings.HasPrefix(sortCol, "acmg") {
		return true
	}
	for _, f := range filters {
		if strings.HasPrefix(f.Column, "acmg") {
			return true
		}
	}
	return false
}

func (GermlineProfile) AutomaticRequiredColumns(table string) []string {
	if table != "snv-indel" {
		return nil
	}
	return []string{"Type", "Consequence", "Transcript", "AlphaMissense_AM"}
}

func (GermlineProfile) ComputeAutomatic(table string, row map[string]interface{}) map[string]interface{} {
	if table != "snv-indel" {
		return nil
	}
	return AutomaticACMG(row)
}

func (GermlineProfile) ProjectField(name string, ctx octengine.ProjectionContext) (interface{}, bool) {
	active := ctx.Overlay["activeAcmgVersion"]
	if snap, ok := ctx.Overlay["adoptedACMG"].(map[string]interface{}); ok {
		active = snap["version"]
		keys := map[string]string{
			"acmgClassification": "classification",
			"acmgScore":          "score",
			"acmgProfile":        "profile",
			"acmgState":          "state",
			"acmgVusSubclass":    "vusSubclass",
		}
		if key, found := keys[name]; found {
			if snap["automatic"] == true {
				return octengine.JSONText(ctx.Automatic[key]), true
			}
			return octengine.JSONText(snap[key]), true
		}
	}
	switch name {
	case "activeAcmgVersion":
		if active == nil {
			return "legacy", true
		}
		return octengine.JSONText(active), true
	case "acmgTrial":
		if active == "svcv4" {
			return "true", true
		}
		return "false", true
	case "acmgVusSubclass":
		if active == "svcv4" {
			return octengine.JSONText(octengine.Nested(ctx.Overlay, "svcv4Assessment", "result", "vusSubclass")), true
		}
		return nil, true
	case "cnvClassification":
		return octengine.JSONText(octengine.Nested(ctx.Overlay, "cnvAssessment", "classification")), true
	case "cnvScore":
		return octengine.JSONText(octengine.Nested(ctx.Overlay, "cnvAssessment", "totalScore")), true
	case "reviewed", "focused":
		if ctx.Overlay[name] == nil {
			return "false", true
		}
		return octengine.JSONText(ctx.Overlay[name]), true
	}

	acmg := map[string]string{
		"acmgClassification": "classification",
		"acmgScore":          "score",
		"acmgProfile":        "profile",
		"acmgState":          "state",
		"acmgEvidence":       "criteria",
	}
	if key, ok := acmg[name]; ok {
		if active == "svcv4" && name != "acmgEvidence" {
			if name == "acmgProfile" {
				return "svcv4-draft-reference", true
			}
			return octengine.JSONText(octengine.Nested(ctx.Overlay, "svcv4Assessment", "result", key)), true
		}
		if name == "acmgClassification" {
			if override := ctx.Overlay["acmgOverride"]; override != nil && override != "" {
				return octengine.JSONText(override), true
			}
		}
		if _, ok := ctx.Overlay["acmgEvidence"]; ok {
			v := ctx.Overlay[name]
			if name == "acmgClassification" && v == "" {
				return nil, true
			}
			return octengine.JSONText(v), true
		}
		if ctx.Table != "snv-indel" || !ctx.Fields["Type"] || !ctx.Fields["Consequence"] || !ctx.Fields["Transcript"] || !ctx.Fields["AlphaMissense_AM"] {
			switch key {
			case "profile":
				return ACMGProfile, true
			case "state":
				return "insufficient_evidence", true
			case "score":
				return "0", true
			case "criteria":
				return "[]", true
			}
			return nil, true
		}
		if v, ok := ctx.Automatic[key]; ok {
			return octengine.JSONText(v), true
		}
		if key == "classification" {
			return "", true
		}
		return nil, true
	}

	for _, field := range overlayFields {
		if name == field {
			return octengine.JSONText(ctx.Overlay[name]), true
		}
	}
	return nil, false
}

func (p GermlineProfile) ExtraSearchValues(ctx octengine.ProjectionContext) []interface{} {
	v, _ := p.ProjectField("acmgClassification", ctx)
	return []interface{}{v}
}

func (p GermlineProfile) ExportOverlayValue(col string, ctx octengine.ProjectionContext, rawOverlay map[string]json.RawMessage) (interface{}, bool, error) {
	if raw, ok := rawOverlay[col]; ok && col != "acmgEvidence" {
		if len(raw) > 0 && (raw[0] == '{' || raw[0] == '[') {
			v, err := octengine.PythonJSON(raw)
			return v, true, err
		}
	}
	if col == "acmgEvidence" {
		if raw, ok := rawOverlay[col]; ok {
			v, err := octengine.PythonJSON(raw)
			return v, true, err
		}
		if a, ok := ctx.Automatic["criteria"].([]interface{}); ok && len(a) > 0 {
			criterion := a[0].(map[string]interface{})
			v := fmt.Sprintf(`[{"code":%q,"strength":%q,"source":%q,"value":%s}]`,
				criterion["code"], criterion["strength"], criterion["source"],
				octengine.PythonFloat(criterion["value"].(float64)))
			return v, true, nil
		}
	}
	return nil, false, nil
}

func (GermlineProfile) DecorateRow(row map[string]interface{}, table, id string, index int64, o Overlay, exists bool, automatic map[string]interface{}) {
	if table == "snv-indel" && automatic == nil {
		automatic = AutomaticACMG(row)
	}
	row["file_row_number"], row["__ordinal"], row["__row_id"], row["__acmg"] = index, index, id, automatic
	row["__adjustments"], row["__adjustment_version"] = nil, nil
	if exists {
		row["__adjustments"], row["__adjustment_version"] = o.Payload, o.Version
	}
}

func (GermlineProfile) PrepareProfile(table string) (string, error) {
	if table != "snv-indel" {
		return "", fmt.Errorf("automatic ACMG is only supported for SNP/InDel")
	}
	return ACMGProfile, nil
}

func (GermlineProfile) BuildPreparedRecord(_ string, rowID string, row map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"rowId":          rowID,
		"profileVersion": ACMGProfile,
		"assessment":     AutomaticACMG(row),
	}
}
