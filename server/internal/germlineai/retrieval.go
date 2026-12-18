// Adapted from SepiLens 517d3b1 for the YiJian Octopus plugin. See LICENSE.
package germlineai

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/SchemaBio/Octopus/pkg/ai/evidence"
	"github.com/SchemaBio/Octopus/pkg/ai/retrieval"
	"github.com/SchemaBio/Octopus/pkg/ai/ssrf"
)

const defaultNCBIBaseURL = "https://eutils.ncbi.nlm.nih.gov/entrez/eutils/"

var (
	safeHGVS          = regexp.MustCompile(`^[A-Za-z0-9_.:>()*+?=-]+$`)
	aminoSubstitution = regexp.MustCompile(`^([A-Z][a-z]{2})([0-9]+)([A-Z][a-z]{2})$`)
	aminoLetters      = map[string]string{
		"Ala": "A", "Arg": "R", "Asn": "N", "Asp": "D", "Cys": "C",
		"Gln": "Q", "Glu": "E", "Gly": "G", "His": "H", "Ile": "I",
		"Leu": "L", "Lys": "K", "Met": "M", "Phe": "F", "Pro": "P",
		"Ser": "S", "Thr": "T", "Trp": "W", "Tyr": "Y", "Val": "V",
	}
)

func sequenceLiteratureTerm(q retrieval.Query) string {
	terms := []string{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value != "" && safeHGVS.MatchString(value) {
			terms = append(terms, `"`+value+`"`)
		}
	}
	dna := q.HGVS
	if i := strings.LastIndex(dna, ":"); i >= 0 {
		dna = dna[i+1:]
	}
	add(dna)
	protein := q.ProteinHGVS
	if i := strings.LastIndex(protein, ":"); i >= 0 {
		protein = protein[i+1:]
	}
	protein = strings.Trim(strings.TrimPrefix(protein, "p."), "()")
	add(protein)
	if m := aminoSubstitution.FindStringSubmatch(protein); len(m) == 4 && aminoLetters[m[1]] != "" && aminoLetters[m[3]] != "" {
		add(aminoLetters[m[1]] + m[2] + aminoLetters[m[3]])
	}
	if len(terms) == 0 {
		return strings.TrimSpace(q.Gene)
	}
	if strings.TrimSpace(q.Gene) == "" {
		return "(" + strings.Join(terms, " OR ") + ")"
	}
	return strings.TrimSpace(q.Gene) + " AND (" + strings.Join(terms, " OR ") + ")"
}

func sequenceObjectMatched(q retrieval.Query, content string) bool {
	if q.Gene == "" || !regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])`+regexp.QuoteMeta(q.Gene)+`([^A-Za-z0-9]|$)`).MatchString(content) {
		return false
	}
	for _, match := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(sequenceLiteratureTerm(q), -1) {
		if strings.Contains(strings.ToLower(content), strings.ToLower(match[1])) {
			return true
		}
	}
	return false
}

// germlinePubMedTerm builds domain-aware PubMed queries supporting HGVS DNA/protein
// expansions, directed retrieval purposes, and CNV coordinate-based lookups.
func germlinePubMedTerm(q retrieval.Query) string {
	if strings.TrimSpace(q.Terms) != "" {
		return strings.TrimSpace(q.Terms)
	}
	isCNV := strings.HasPrefix(q.VariantType, "cnv_") && q.Start > 0 && q.End >= q.Start
	if q.Gene == "" && q.HGVS == "" && !isCNV {
		return ""
	}
	term := strings.TrimSpace(q.Gene + " " + q.HGVS)
	if q.HGVS != "" {
		term = sequenceLiteratureTerm(q)
	}
	switch q.Purpose {
	case "functional_evidence":
		term = strings.TrimSpace(term + " functional assay splicing")
	case "gene_disease_validity":
		term = strings.TrimSpace(term + " gene disease inheritance")
	case "case_segregation":
		term = strings.TrimSpace(term + " case segregation inheritance")
	case "dosage_sensitivity":
		if q.VariantType == "cnv_loss" {
			term = strings.TrimSpace(term + " haploinsufficiency")
		} else if q.VariantType == "cnv_gain" {
			term = strings.TrimSpace(term + " triplosensitivity")
		}
	}
	if isCNV {
		event := "duplication"
		if q.VariantType == "cnv_loss" {
			event = "deletion"
		}
		term = strings.TrimSpace(term + fmt.Sprintf(" chromosome %s %s %d %d", strings.TrimPrefix(q.Chrom, "chr"), event, q.Start, q.End))
	}
	return term
}

func newGermlinePubMedRetriever(allowFakeIP bool) *retrieval.PubMedRetriever {
	r := retrieval.NewPubMedRetriever(allowFakeIP)
	r.QueryBuilder = germlinePubMedTerm
	r.ObjectMatcher = sequenceObjectMatched
	return r
}

// clinVarRetriever queries official NCBI ClinVar E-utilities with SSRF protection,
// budget accounting, and exact assembly/coordinate/allele matching.
type clinVarRetriever struct {
	HTTP       *http.Client
	BaseURL    string
	UserAgent  string
	MaxResults int
}

func newClinVarRetriever(allowFakeIP bool) *clinVarRetriever {
	return &clinVarRetriever{
		HTTP:       ssrf.NewNCBIRetrievalClient(allowFakeIP),
		BaseURL:    defaultNCBIBaseURL,
		UserAgent:  "SchemaBio-YiJian/0.6 (evidence verification)",
		MaxResults: 5,
	}
}

func (*clinVarRetriever) Name() string   { return "clinvar" }
func (*clinVarRetriever) IsOnline() bool { return true }

func (r *clinVarRetriever) get(ctx context.Context, path string, params url.Values) ([]byte, error) {
	if b, ok := retrieval.BudgetFromContext(ctx); ok {
		if err := b.Take(ctx); err != nil {
			return nil, err
		}
	}
	base := strings.TrimRight(r.BaseURL, "/")
	if base == "" {
		base = strings.TrimRight(defaultNCBIBaseURL, "/")
	}
	client := r.HTTP
	if client == nil {
		client = ssrf.NewNCBIRetrievalClient(false)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+path+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	ua := r.UserAgent
	if ua == "" {
		ua = "SchemaBio-YiJian/0.6 (evidence verification)"
	}
	req.Header.Set("User-Agent", ua)
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("official retrieval unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("official retrieval HTTP %d", res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, 8<<20))
}

func clinVarTerm(q retrieval.Query) string {
	if q.Gene == "" && q.HGVS == "" && q.Chrom == "" {
		return ""
	}
	term := strings.TrimSpace(q.Gene + " " + q.HGVS)
	if q.Chrom != "" {
		position := fmt.Sprintf("%d", q.Pos)
		if q.Start > 0 && q.End >= q.Start {
			position = fmt.Sprintf("%d:%d", q.Start, q.End)
		}
		coord := fmt.Sprintf("%s[chr] AND %s[chrpos37]", strings.TrimPrefix(q.Chrom, "chr"), position)
		if q.Assembly == "GRCh38" {
			coord = fmt.Sprintf("%s[chr] AND %s[chrpos38]", strings.TrimPrefix(q.Chrom, "chr"), position)
		}
		if term == "" {
			term = coord
		} else {
			term += " AND " + coord
		}
	}
	return strings.TrimSpace(term)
}

func (r *clinVarRetriever) Retrieve(ctx context.Context, q retrieval.Query) ([]evidence.Source, error) {
	term := clinVarTerm(q)
	if term == "" && len(q.IDs) == 0 {
		return nil, nil
	}
	maxRes := r.MaxResults
	if maxRes <= 0 {
		maxRes = 5
	}
	ids := q.IDs
	if len(ids) == 0 {
		b, err := r.get(ctx, "esearch.fcgi", url.Values{
			"db":      {"clinvar"},
			"term":    {term},
			"retmode": {"json"},
			"retmax":  {fmt.Sprintf("%d", maxRes)},
		})
		if err != nil {
			return nil, err
		}
		var search struct {
			Result struct {
				IDs []string `json:"idlist"`
			} `json:"esearchresult"`
		}
		if json.Unmarshal(b, &search) != nil {
			return nil, errors.New("malformed official search")
		}
		ids = search.Result.IDs
	}
	if len(ids) == 0 {
		return nil, nil
	}
	b, err := r.get(ctx, "efetch.fcgi", url.Values{
		"db":      {"clinvar"},
		"id":      {strings.Join(ids, ",")},
		"retmode": {"xml"},
	})
	if err != nil {
		return nil, err
	}
	var set struct {
		Records []struct {
			Accession string `xml:"Accession,attr"`
			Name      string `xml:"VariationName,attr"`
			Locations []struct {
				Assembly string `xml:"Assembly,attr"`
				Chrom    string `xml:"Chr,attr"`
				Start    int64  `xml:"positionVCF,attr"`
				Ref      string `xml:"referenceAlleleVCF,attr"`
				Alt      string `xml:"alternateAlleleVCF,attr"`
			} `xml:"ClassifiedRecord>SimpleAllele>Location>SequenceLocation"`
		} `xml:"VariationArchive"`
	}
	if xml.Unmarshal(b, &set) != nil {
		return nil, errors.New("malformed ClinVar record")
	}
	out := make([]evidence.Source, 0, len(set.Records))
	for _, v := range set.Records {
		matched := false
		for _, l := range v.Locations {
			matched = matched || (q.VariantType == "snv" && q.Pos > 0 && l.Assembly == q.Assembly && l.Chrom == strings.TrimPrefix(q.Chrom, "chr") && l.Start == q.Pos && l.Ref == q.Ref && l.Alt == q.Alt)
		}
		out = append(out, evidence.Source{
			ID:               v.Accession,
			Type:             evidence.SourceTypeClinVar,
			ClinVarID:        v.Accession,
			Title:            v.Name,
			URL:              "https://www.ncbi.nlm.nih.gov/clinvar/variation/" + v.Accession + "/",
			IdentifierValid:  true,
			RecordExists:     true,
			ObjectMatched:    matched,
			ValidationStatus: evidence.ValidationUnverified,
			RetrievedAt:      time.Now().UTC().Format(time.RFC3339),
		})
	}
	return out, nil
}
