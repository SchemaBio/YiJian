package workflow

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUseLocalReferenceDir(t *testing.T) {
	referenceDir := t.TempDir()
	inputs, err := InputsForGenome("single", "hg38")
	if err != nil {
		t.Fatal(err)
	}
	customFASTA := "/mnt/data/database/custom.fa"
	inputs["SingleWES.fasta"] = customFASTA
	exampleRead := inputs["SingleWES.read_1"]

	UseLocalReferenceDir(inputs, "single", "hg38", referenceDir)
	if got, want := inputs["SingleWES.bed"], filepath.Join(referenceDir, "hg38_default.bed"); got != want {
		t.Errorf("BED = %v, want %v", got, want)
	}
	if got := inputs["SingleWES.ref_dir"]; got != referenceDir {
		t.Errorf("reference directory = %v, want %v", got, referenceDir)
	}
	if inputs["SingleWES.fasta"] != customFASTA || inputs["SingleWES.read_1"] != exampleRead {
		t.Errorf("custom or example input changed: %v", inputs)
	}
	cloudInputs, err := InputsForGenome("single", "hg38")
	if err != nil {
		t.Fatal(err)
	}
	if got := cloudInputs["SingleWES.bed"]; got != "/mnt/data/database/hg38_default.bed" {
		t.Errorf("cloud BED = %v", got)
	}
}

func TestUseLocalRuntimeConfig(t *testing.T) {
	templateDir := t.TempDir()
	confDir := filepath.Join(templateDir, "conf")
	inputsDir := filepath.Join(templateDir, "inputs")
	for _, dir := range []string{confDir, inputsDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	wdl12 := "version 1.2\nworkflow SingleWES {\n  input {\n    File runtime_config = \"conf/runtime.32C.json\"\n  }\n}\n"
	if err := os.WriteFile(filepath.Join(templateDir, "single.wdl"), []byte(wdl12), 0600); err != nil {
		t.Fatal(err)
	}

	t.Run("uses path from template inputs JSON directly", func(t *testing.T) {
		customPath := filepath.Join(confDir, "runtime.local.json")
		raw := `{"SingleWES.runtime_config":"` + filepath.ToSlash(customPath) + `"}`
		if err := os.WriteFile(filepath.Join(inputsDir, "single.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		inputs, err := InputsForGenome("single", "hg38")
		if err != nil {
			t.Fatal(err)
		}
		UseLocalRuntimeConfig(inputs, "single", templateDir)
		if got := inputs["SingleWES.runtime_config"]; got != filepath.ToSlash(customPath) {
			t.Fatalf("runtime_config = %v, want %q", got, filepath.ToSlash(customPath))
		}
	})

	t.Run("relocates example /path/to/schema-germline prefix in template inputs JSON", func(t *testing.T) {
		raw := `{"SingleWES.runtime_config":"/path/to/schema-germline/conf/runtime.16C.json"}`
		if err := os.WriteFile(filepath.Join(inputsDir, "single.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		inputs, err := InputsForGenome("single", "hg38")
		if err != nil {
			t.Fatal(err)
		}
		UseLocalRuntimeConfig(inputs, "single", templateDir)
		want := filepath.Join(confDir, "runtime.16C.json")
		if got := inputs["SingleWES.runtime_config"]; got != want {
			t.Fatalf("runtime_config = %v, want %q", got, want)
		}
	})

	t.Run("resolves relative runtime_config in task inputs against templateDir", func(t *testing.T) {
		inputs, err := InputsForGenome("single", "hg38")
		if err != nil {
			t.Fatal(err)
		}
		inputs["SingleWES.runtime_config"] = "conf/runtime.local.json"
		UseLocalRuntimeConfig(inputs, "single", templateDir)
		want := filepath.Join(confDir, "runtime.local.json")
		if got := inputs["SingleWES.runtime_config"]; got != want {
			t.Fatalf("runtime_config = %v, want %q", got, want)
		}
	})

	t.Run("preserves explicit absolute runtime_config in task inputs", func(t *testing.T) {
		inputs, err := InputsForGenome("single", "hg38")
		if err != nil {
			t.Fatal(err)
		}
		custom := filepath.Join(templateDir, "custom.json")
		inputs["SingleWES.runtime_config"] = custom
		UseLocalRuntimeConfig(inputs, "single", templateDir)
		if got := inputs["SingleWES.runtime_config"]; got != custom {
			t.Fatalf("custom runtime_config overwritten: got %v, want %q", got, custom)
		}
	})

	t.Run("falls back to templateDir conf/runtime.32C.json when no template inputs file exists", func(t *testing.T) {
		inputs, err := InputsForGenome("vcf2anno", "hg38")
		if err != nil {
			t.Fatal(err)
		}
		UseLocalRuntimeConfig(inputs, "vcf2anno", templateDir)
		want := filepath.Join(confDir, "runtime.32C.json")
		if got := inputs["VCF2Anno.runtime_config"]; got != want {
			t.Fatalf("runtime_config = %v, want %q", got, want)
		}
	})

	t.Run("strips runtime_config for legacy WDL checkout", func(t *testing.T) {
		legacyDir := t.TempDir()
		legacyWDL := "version 1.0\nworkflow SingleWES {\n  input {\n    String prefix\n  }\n}\n"
		if err := os.WriteFile(filepath.Join(legacyDir, "single.wdl"), []byte(legacyWDL), 0600); err != nil {
			t.Fatal(err)
		}
		inputs, err := InputsForGenome("single", "hg38")
		if err != nil {
			t.Fatal(err)
		}
		UseLocalRuntimeConfig(inputs, "single", legacyDir)
		if _, exists := inputs["SingleWES.runtime_config"]; exists {
			t.Fatalf("legacy checkout must omit runtime_config, got %v", inputs["SingleWES.runtime_config"])
		}
	})
}
