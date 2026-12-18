package germlineai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SchemaBio/Octopus/pkg/ai/engine"
	"github.com/SchemaBio/Octopus/pkg/ai/evidence"
	"github.com/SchemaBio/Octopus/pkg/ai/retrieval"
	"github.com/SchemaBio/Octopus/pkg/ai/runtime"
	"github.com/SchemaBio/Octopus/pkg/ai/secure"
	"github.com/SchemaBio/YiJian/server/internal/germlineai/assessment"
	"path/filepath"
)

func TestSequenceQueryUsesPinnedDNAAndProteinAlternatives(t *testing.T) {
	q := retrieval.Query{Gene: "MYH3", HGVS: "NM_002470.4:c.2015G>A", ProteinHGVS: "NP_002461.2:p.Arg672His"}
	term := sequenceLiteratureTerm(q)
	for _, value := range []string{"MYH3", `"c.2015G>A"`, `"Arg672His"`, `"R672H"`} {
		if !strings.Contains(term, value) {
			t.Fatalf("missing exact variant alternative %q in %q", value, term)
		}
	}
	if !sequenceObjectMatched(q, "MYH3 R672H affects contraction") ||
		sequenceObjectMatched(q, "MYH3 Arg672Cys study") ||
		sequenceObjectMatched(q, "MYH13 R672H") {
		t.Fatal("variant or gene association was lost")
	}
}

func TestGermlinePubMedTermSupportsCNVAndPurposes(t *testing.T) {
	loss := retrieval.Query{
		Assembly:    "GRCh38",
		Chrom:       "chr17",
		Start:       1000,
		End:         50000,
		VariantType: "cnv_loss",
		Purpose:     "dosage_sensitivity",
	}
	lossTerm := germlinePubMedTerm(loss)
	for _, token := range []string{"haploinsufficiency", "chromosome 17 deletion 1000 50000"} {
		if !strings.Contains(lossTerm, token) {
			t.Fatalf("expected %q in CNV loss term %q", token, lossTerm)
		}
	}

	gain := retrieval.Query{
		Assembly:    "GRCh38",
		Chrom:       "chr22",
		Start:       2000,
		End:         90000,
		VariantType: "cnv_gain",
		Purpose:     "dosage_sensitivity",
	}
	gainTerm := germlinePubMedTerm(gain)
	for _, token := range []string{"triplosensitivity", "chromosome 22 duplication 2000 90000"} {
		if !strings.Contains(gainTerm, token) {
			t.Fatalf("expected %q in CNV gain term %q", token, gainTerm)
		}
	}

	funcQ := retrieval.Query{
		Gene:        "BRCA1",
		HGVS:        "c.68_69del",
		Purpose:     "functional_evidence",
		VariantType: "snv",
	}
	if !strings.Contains(germlinePubMedTerm(funcQ), "functional assay splicing") {
		t.Fatalf("missing functional purpose keywords: %q", germlinePubMedTerm(funcQ))
	}
}

func TestGermlineSearchCoordinatorQueriesPubMedAndClinVar(t *testing.T) {
	var clinvarCalls atomic.Int32
	var pubmedCalls atomic.Int32
	ncbi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		db := r.URL.Query().Get("db")
		switch {
		case strings.HasSuffix(r.URL.Path, "/esearch.fcgi") && db == "clinvar":
			clinvarCalls.Add(1)
			term := r.URL.Query().Get("term")
			if !strings.Contains(term, "17[chr]") || !strings.Contains(term, "10542123[chrpos38]") {
				t.Errorf("unexpected clinvar term: %s", term)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"esearchresult":{"idlist":["999"]}}`))
		case strings.HasSuffix(r.URL.Path, "/efetch.fcgi") && db == "clinvar":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ClinVarResult-Set>
  <VariationArchive Accession="VCV000012345" VariationName="NM_002470.4(MYH3):c.2015G>A (p.Arg672His)">
    <ClassifiedRecord><SimpleAllele><Location>
      <SequenceLocation Assembly="GRCh38" Chr="17" positionVCF="10542123" referenceAlleleVCF="C" alternateAlleleVCF="T"/>
    </Location></SimpleAllele></ClassifiedRecord>
  </VariationArchive>
</ClinVarResult-Set>`))
		case strings.HasSuffix(r.URL.Path, "/esearch.fcgi") && db == "pubmed":
			pubmedCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"esearchresult":{"idlist":["12345678"]}}`))
		case strings.HasSuffix(r.URL.Path, "/efetch.fcgi") && db == "pubmed":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<PubmedArticleSet>
  <PubmedArticle>
    <MedlineCitation>
      <PMID>12345678</PMID>
      <Article>
        <ArticleTitle>Functional study of MYH3 R672H</ArticleTitle>
        <Abstract><AbstractText>MYH3 p.Arg672His impairs contractility.</AbstractText></Abstract>
      </Article>
    </MedlineCitation>
    <PubmedData><ArticleIdList><ArticleId IdType="doi">10.1000/test</ArticleId></ArticleIdList></PubmedData>
  </PubmedArticle>
</PubmedArticleSet>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ncbi.Close()

	pm := newGermlinePubMedRetriever(true)
	pm.HTTP = ncbi.Client()
	pm.BaseURL = ncbi.URL
	cv := newClinVarRetriever(true)
	cv.HTTP = ncbi.Client()
	cv.BaseURL = ncbi.URL
	coord := retrieval.NewSearchCoordinator(retrieval.CoordinatorConfig{}, pm, cv)

	s := &Server{coordinator: coord}
	q := retrieval.Query{
		Assembly:    "GRCh38",
		Chrom:       "chr17",
		Pos:         10542123,
		Ref:         "C",
		Alt:         "T",
		Gene:        "MYH3",
		HGVS:        "NM_002470.4:c.2015G>A",
		ProteinHGVS: "NP_002461.2:p.Arg672His",
		VariantType: "snv",
	}

	budget := &retrieval.Budget{Max: 12}
	ctx := retrieval.WithBudget(context.Background(), budget)
	directed := &directedRetrieval{
		Query: q,
		Needs: missingEvidencePlan("acmg_amp_2015", assessment.Result{EngineID: "acmg_amp_2015"}),
		Fetch: s.modelLiterature,
		Count: budget.Count,
	}

	// Step 1: variant_conflict -> clinvar
	if err := directed.Next(ctx); err != nil {
		t.Fatalf("clinvar directed retrieval failed: %v", err)
	}
	if clinvarCalls.Load() == 0 {
		t.Fatal("expected ClinVar retriever to be invoked")
	}
	var foundClinVar bool
	for _, src := range directed.Sources {
		if src.Type == evidence.SourceTypeClinVar && src.ClinVarID == "VCV000012345" && src.ObjectMatched {
			foundClinVar = true
		}
	}
	if !foundClinVar {
		t.Fatalf("expected object-matched ClinVar source, got %+v", directed.Sources)
	}

	// Step 2: functional_evidence -> pubmed
	if err := directed.Next(ctx); err != nil {
		t.Fatalf("pubmed directed retrieval failed: %v", err)
	}
	if pubmedCalls.Load() == 0 {
		t.Fatal("expected PubMed retriever to be invoked")
	}
	var foundPubMed bool
	for _, src := range directed.Sources {
		if src.Type == evidence.SourceTypePubMed && src.PMID == "12345678" && src.ObjectMatched {
			foundPubMed = true
		}
	}
	if !foundPubMed {
		t.Fatalf("expected object-matched PubMed source, got %+v", directed.Sources)
	}
}

func TestExperimentalSVCCanBeDisabledViaEnv(t *testing.T) {
	t.Setenv("AI_CANDIDATE_ENGINES", "acmg_amp_2015,cnv_gain_2020,cnv_loss_2020")
	t.Setenv("AI_EXPERIMENTAL_SVC_ENABLED", "false")
	key, err := secure.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(runtime.Config{
		StoreDriver: "sqlite",
		SQLitePath:  filepath.Join(t.TempDir(), "svc-gate.db"),
		MasterKey:   key,
		Enabled:     true,
		AIOnly:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if _, err := New(rt); err != nil {
		t.Fatal(err)
	}
	desc, err := rt.Registry().Lookup(engine.EngineID(EngineSVCv4))
	if err != nil {
		t.Fatal(err)
	}
	if desc.Enabled || desc.AIAvailable || desc.ExperimentalAvailable || !desc.ForbidClinicalApproval {
		t.Fatalf("expected svc_v4 experimental AI disabled, got %+v", desc)
	}
}
