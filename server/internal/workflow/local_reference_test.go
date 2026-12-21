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
	if err := os.MkdirAll(confDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"runtime.32C.json", "runtime.16C.json", "runtime.local.json"} {
		if err := os.WriteFile(filepath.Join(confDir, name), []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	wdl12 := "version 1.2\nworkflow SingleWES {\n  input {\n    File runtime_config = \"conf/runtime.32C.json\"\n  }\n}\n"
	if err := os.WriteFile(filepath.Join(templateDir, "single.wdl"), []byte(wdl12), 0600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		executor string
		override string
		cpus     int
		want     string
	}{
		{"local 32C+", "local", "", 32, filepath.Join(confDir, "runtime.32C.json")},
		{"local 16C", "local", "", 16, filepath.Join(confDir, "runtime.16C.json")},
		{"local 8C desktop", "local", "", 8, filepath.Join(confDir, "runtime.local.json")},
		{"slurm defaults to 32C", "slurm", "", 8, filepath.Join(confDir, "runtime.32C.json")},
		{"override by conf filename", "local", "runtime.16C.json", 32, filepath.Join(confDir, "runtime.16C.json")},
		{"override by relative path", "local", filepath.Join("conf", "runtime.local.json"), 32, filepath.Join(confDir, "runtime.local.json")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs, err := InputsForGenome("single", "hg38")
			if err != nil {
				t.Fatal(err)
			}
			UseLocalRuntimeConfig(inputs, "single", templateDir, tc.executor, tc.override, tc.cpus)
			if got := inputs["SingleWES.runtime_config"]; got != tc.want {
				t.Fatalf("runtime_config = %v, want %q", got, tc.want)
			}
		})
	}

	t.Run("preserves custom user runtime_config", func(t *testing.T) {
		inputs, err := InputsForGenome("single", "hg38")
		if err != nil {
			t.Fatal(err)
		}
		custom := filepath.Join(templateDir, "custom.json")
		inputs["SingleWES.runtime_config"] = custom
		UseLocalRuntimeConfig(inputs, "single", templateDir, "local", "", 16)
		if got := inputs["SingleWES.runtime_config"]; got != custom {
			t.Fatalf("custom runtime_config overwritten: got %v, want %q", got, custom)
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
		UseLocalRuntimeConfig(inputs, "single", legacyDir, "local", "", 32)
		if _, exists := inputs["SingleWES.runtime_config"]; exists {
			t.Fatalf("legacy checkout must omit runtime_config, got %v", inputs["SingleWES.runtime_config"])
		}
	})
}
