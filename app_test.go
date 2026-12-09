package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func setupFakeEnv(t *testing.T) (exl3Dir, modelDir string) {
	t.Helper()
	root := t.TempDir()
	exl3Dir = filepath.Join(root, "exllamav3")
	modelDir = filepath.Join(root, "models", "Qwen3.5-35B-A3B")

	if err := os.MkdirAll(filepath.Join(exl3Dir, ".venv", "Scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exl3Dir, "convert.py"), []byte("# stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exl3Dir, ".venv", "Scripts", "python.exe"), []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "model-00001.safetensors"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return exl3Dir, modelDir
}

func TestExtractModelName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`D:\Models\Qwen3.5-35B-A3B\`, "Qwen3.5-35B-A3B"},
		{`"D:\Models\Llama-3.3-70B"`, "Llama-3.3-70B"},
		{`/mnt/models/my-model/`, "my-model"},
		{`   `, ""},
	}
	for _, tc := range cases {
		if got := extractModelName(tc.in); got != tc.want {
			t.Errorf("extractModelName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateExl3AndModel(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	app := NewApp()

	ev := app.ValidateExl3Dir(exl3Dir)
	if !ev.Valid || !ev.ConvertPyExists || !ev.PythonExists {
		t.Fatalf("expected valid exl3 dir, got %+v", ev)
	}

	mv := app.ValidateModelDir(modelDir)
	if !mv.Valid || mv.ModelName != "Qwen3.5-35B-A3B" || !mv.HasConfigJSON || mv.SafetensorCount != 1 {
		t.Fatalf("unexpected model validation: %+v", mv)
	}
}

func TestRepoConfigSaveAndLoad(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	app := NewApp()

	cfg := DefaultQuantConfig()
	cfg.ModelPath = modelDir
	cfg.BPW = FlagState{Enabled: true, Value: "4.25"}
	cfg.HQ = FlagState{Enabled: true}
	cfg.CalData = FlagState{Enabled: true, Value: filepath.Join(exl3Dir, "cal_trace.safetensors")}

	savedPath, err := app.SaveRepoConfig(exl3Dir, cfg)
	if err != nil {
		t.Fatalf("SaveRepoConfig failed: %v", err)
	}
	wantPath := filepath.Join(exl3Dir, "quant_config", "Qwen3.5-35B-A3B.json")
	if savedPath != wantPath {
		t.Fatalf("savedPath = %q, want %q", savedPath, wantPath)
	}

	loaded, err := app.LoadRepoConfig(exl3Dir, modelDir)
	if err != nil {
		t.Fatalf("LoadRepoConfig failed: %v", err)
	}
	if !loaded.Found {
		t.Fatal("expected config to be found")
	}
	if loaded.Config.BPW.Value != "4.25" || !loaded.Config.HQ.Enabled || !loaded.Config.CalData.Enabled {
		t.Fatalf("loaded config mismatch: %+v", loaded.Config)
	}
}

func TestBuildCommandPlan_BPWAndCalData(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	calFile := filepath.Join(exl3Dir, "cal_trace.safetensors")
	if err := os.WriteFile(calFile, []byte("st"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	cfg := DefaultQuantConfig()
	cfg.ModelPath = modelDir
	cfg.BPW = FlagState{Enabled: true, Value: "4.25"}
	cfg.HQ = FlagState{Enabled: true}
	cfg.CalData = FlagState{Enabled: true, Value: calFile}

	plan := app.BuildCommandPlan(exl3Dir, cfg)
	if !plan.Valid {
		t.Fatalf("expected valid plan, got error: %s", plan.Error)
	}
	if plan.Resumable {
		t.Fatal("expected non-resumable fresh plan")
	}
	if !slices.Contains(plan.Args, "-b") || !slices.Contains(plan.Args, "4.25") {
		t.Fatalf("expected -b 4.25 in args: %v", plan.Args)
	}
	if !slices.Contains(plan.Args, "-cd") || !slices.Contains(plan.Args, calFile) {
		t.Fatalf("expected -cd %s in args: %v", calFile, plan.Args)
	}
	if !slices.Contains(plan.Args, "-hq") {
		t.Fatalf("expected -hq in args: %v", plan.Args)
	}
	if slices.Contains(plan.Args, "-rcp") {
		t.Fatalf("did not expect -rcp in args: %v", plan.Args)
	}
}

func TestBuildCommandPlan_RecipeOverridesBPWHeadHQ(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	recipeFile := filepath.Join(exl3Dir, "my_recipe_3.5bpw.yaml")
	recipeContent := "target_bpw: 3.5\nhead_bits: 5\ntensors:\n  \"*\": 4\n"
	if err := os.WriteFile(recipeFile, []byte(recipeContent), 0o644); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	info := app.InspectRecipeFile(recipeFile)
	if !info.Exists || info.TargetBPW != "3.5" || info.HeadBits != "5" {
		t.Fatalf("unexpected recipe info: %+v", info)
	}

	cfg := DefaultQuantConfig()
	cfg.ModelPath = modelDir
	cfg.Recipe = FlagState{Enabled: true, Value: recipeFile}
	cfg.BPW = FlagState{Enabled: true, Value: "4.0"}
	cfg.HeadBits = FlagState{Enabled: true, Value: "6"}
	cfg.HQ = FlagState{Enabled: true}

	plan := app.BuildCommandPlan(exl3Dir, cfg)
	if !plan.Valid {
		t.Fatalf("expected valid recipe plan, got error: %s", plan.Error)
	}
	if !slices.Contains(plan.Args, "-rcp") {
		t.Fatalf("expected -rcp in args: %v", plan.Args)
	}
	for _, forbidden := range []string{"-b", "-hb", "-hq"} {
		if slices.Contains(plan.Args, forbidden) {
			t.Fatalf("expected %s to be omitted when recipe is active, got %v", forbidden, plan.Args)
		}
	}
	if !strings.HasSuffix(plan.OutDir, "Qwen3.5-35B-A3B-exl3-my_recipe_3.5bpw") {
		t.Fatalf("unexpected outDir: %s", plan.OutDir)
	}
}

func TestBuildCommandPlan_NgramFileOverridesNgramBits(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	ngFile := filepath.Join(exl3Dir, "ngram_embedding.safetensors")
	if err := os.WriteFile(ngFile, []byte("ng"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	cfg := DefaultQuantConfig()
	cfg.ModelPath = modelDir
	cfg.NgramBits = FlagState{Enabled: true, Value: "6"}
	cfg.NgramFile = FlagState{Enabled: true, Value: ngFile}

	plan := app.BuildCommandPlan(exl3Dir, cfg)
	if !plan.Valid {
		t.Fatalf("expected valid plan, got %s", plan.Error)
	}
	if !slices.Contains(plan.Args, "-ngf") || slices.Contains(plan.Args, "-ngb") {
		t.Fatalf("expected -ngf without -ngb, got %v", plan.Args)
	}
}

func TestScanTmpWorkAndResumeDetection(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	app := NewApp()

	// Create one resumable work dir and one empty leftover dir for the repo, plus one unrelated dir.
	resumableDir := filepath.Join(exl3Dir, "tmp_work", "Qwen3.5-35B-A3B-4.0")
	emptyDir := filepath.Join(exl3Dir, "tmp_work", "Qwen3.5-35B-A3B-6.0")
	otherDir := filepath.Join(exl3Dir, "tmp_work", "OtherModel-4.0")
	for _, d := range []string{resumableDir, emptyDir, otherDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(resumableDir, "args.json"), []byte(`{"bits":4.0,"head_bits":6}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultQuantConfig()
	cfg.ModelPath = modelDir
	cfg.BPW = FlagState{Enabled: true, Value: "4.0"}

	plan := app.BuildCommandPlan(exl3Dir, cfg)
	if !plan.Valid || !plan.Resumable {
		t.Fatalf("expected resumable plan, got %+v", plan)
	}
	if !slices.Contains(plan.Args, "-r") {
		t.Fatalf("expected -r in resume args: %v", plan.Args)
	}

	runs, err := app.ScanTmpWork(exl3Dir, modelDir, plan.WorkDir)
	if err != nil {
		t.Fatalf("ScanTmpWork failed: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("expected 2 matching tmp_work dirs, got %d: %+v", len(runs), runs)
	}
	if !runs[0].Resumable || !runs[0].MatchesCurrent || runs[0].Name != "Qwen3.5-35B-A3B-4.0" {
		t.Fatalf("expected resumable current dir first, got %+v", runs[0])
	}
	if runs[1].Resumable || runs[1].Name != "Qwen3.5-35B-A3B-6.0" {
		t.Fatalf("expected non-resumable dir second, got %+v", runs[1])
	}

	// Refuse deleting outside tmp_work
	if err := app.DeleteTmpWorkDir(exl3Dir, modelDir); err == nil {
		t.Fatal("expected error when attempting to delete path outside tmp_work")
	}
	// Succeed deleting inside tmp_work
	if err := app.DeleteTmpWorkDir(exl3Dir, emptyDir); err != nil {
		t.Fatalf("DeleteTmpWorkDir failed: %v", err)
	}
	if _, err := os.Stat(emptyDir); !os.IsNotExist(err) {
		t.Fatal("expected emptyDir to be deleted")
	}
}
