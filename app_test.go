package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testModelName = "test-model"

func setupFakeEnv(t *testing.T) (exl3Dir, modelDir string) {
	t.Helper()
	root := t.TempDir()
	exl3Dir = filepath.Join(root, "exllamav3")
	modelDir = filepath.Join(root, "models", testModelName)

	for _, d := range []string{filepath.Join(exl3Dir, ".venv", "Scripts"), modelDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(exl3Dir, "convert.py"):                     "# stub",
		filepath.Join(exl3Dir, ".venv", "Scripts", "python.exe"): "stub",
		filepath.Join(modelDir, "config.json"):                   "{}",
		filepath.Join(modelDir, "model-00001.safetensors"):       "x",
	}
	for p, c := range files {
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return exl3Dir, modelDir
}

func TestExtractModelName(t *testing.T) {
	cases := []struct{ in, want string }{
		{`C:\path\to\model-a\`, "model-a"},
		{`"X:\some dir\model-b"`, "model-b"},
		{`/path/to/model-c/`, "model-c"},
		{`   `, ""},
	}
	for _, tc := range cases {
		if got := extractModelName(tc.in); got != tc.want {
			t.Errorf("extractModelName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRepoConfigSaveAndLoad(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	app := NewApp()

	cfg := DefaultQuantConfig()
	cfg.ModelPath = modelDir
	cfg.BPW = FlagState{Enabled: true, Value: "4.25"}
	cfg.HQ = FlagState{Enabled: true}
	cfg.CalData = FlagState{Enabled: true, Value: filepath.Join(exl3Dir, "calibration.safetensors")}

	savedPath, err := app.SaveRepoConfig(exl3Dir, cfg)
	if err != nil {
		t.Fatalf("SaveRepoConfig failed: %v", err)
	}
	wantPath := filepath.Join(exl3Dir, "quant_config", testModelName+".json")
	if savedPath != wantPath {
		t.Fatalf("savedPath = %q, want %q", savedPath, wantPath)
	}

	loaded, err := app.LoadRepoConfig(exl3Dir, modelDir)
	if err != nil || !loaded.Found {
		t.Fatalf("LoadRepoConfig failed: found=%v err=%v", loaded.Found, err)
	}
	if loaded.Config.BPW.Value != "4.25" || !loaded.Config.HQ.Enabled || !loaded.Config.CalData.Enabled {
		t.Fatalf("loaded config mismatch: %+v", loaded.Config)
	}
}

func TestEvaluate_BPWAndCalData(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	calFile := filepath.Join(exl3Dir, "calibration.safetensors")
	if err := os.WriteFile(calFile, []byte("st"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	cfg := DefaultQuantConfig()
	cfg.ModelPath = modelDir
	cfg.BPW = FlagState{Enabled: true, Value: "4.25"}
	cfg.HQ = FlagState{Enabled: true}
	cfg.CalData = FlagState{Enabled: true, Value: calFile}

	res := app.Evaluate(exl3Dir, cfg)
	if !res.Exl3.Valid || !res.Model.Valid || !res.Plan.Valid {
		t.Fatalf("expected valid eval, got %+v", res)
	}
	for _, want := range []string{"-b", "4.25", "-cd", calFile, "-hq"} {
		if !slices.Contains(res.Plan.Args, want) {
			t.Fatalf("expected %q in args: %v", want, res.Plan.Args)
		}
	}
	if slices.Contains(res.Plan.Args, "-rcp") {
		t.Fatalf("did not expect -rcp in args: %v", res.Plan.Args)
	}
}

func TestEvaluate_RecipeOverridesBPWHeadHQ(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	recipeFile := filepath.Join(exl3Dir, "my_recipe_3.5bpw.yaml")
	if err := os.WriteFile(recipeFile, []byte("target_bpw: 3.5\nhead_bits: 5\ntensors:\n  \"*\": 4\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	cfg := DefaultQuantConfig()
	cfg.ModelPath = modelDir
	cfg.Recipe = FlagState{Enabled: true, Value: recipeFile}
	cfg.BPW = FlagState{Enabled: true, Value: "4.0"}
	cfg.HeadBits = FlagState{Enabled: true, Value: "6"}
	cfg.HQ = FlagState{Enabled: true}

	res := app.Evaluate(exl3Dir, cfg)
	if !res.Plan.Valid {
		t.Fatalf("expected valid recipe plan, got %s", res.Plan.Error)
	}
	if !res.Recipe.Exists || res.Recipe.TargetBPW != "3.5" || res.Recipe.HeadBits != "5" {
		t.Fatalf("unexpected recipe info: %+v", res.Recipe)
	}
	if !slices.Contains(res.Plan.Args, "-rcp") {
		t.Fatalf("expected -rcp in args: %v", res.Plan.Args)
	}
	for _, forbidden := range []string{"-b", "-hb", "-hq"} {
		if slices.Contains(res.Plan.Args, forbidden) {
			t.Fatalf("expected %s omitted with recipe, got %v", forbidden, res.Plan.Args)
		}
	}
	if !strings.HasSuffix(res.Plan.OutDir, testModelName+"-exl3-my_recipe_3.5bpw") {
		t.Fatalf("unexpected outDir: %s", res.Plan.OutDir)
	}
}

func TestEvaluate_NgramFileOverridesNgramBits(t *testing.T) {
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

	res := app.Evaluate(exl3Dir, cfg)
	if !res.Plan.Valid || !slices.Contains(res.Plan.Args, "-ngf") || slices.Contains(res.Plan.Args, "-ngb") {
		t.Fatalf("expected -ngf without -ngb, got %+v", res.Plan)
	}
}

func TestEvaluate_TmpWorkScanResumeAndDelete(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	app := NewApp()

	resumableDir := filepath.Join(exl3Dir, "tmp_work", testModelName+"-4.0")
	emptyDir := filepath.Join(exl3Dir, "tmp_work", testModelName+"-6.0")
	otherDir := filepath.Join(exl3Dir, "tmp_work", "other-model-4.0")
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

	res := app.Evaluate(exl3Dir, cfg)
	if !res.Plan.Valid || !res.Plan.Resumable || !slices.Contains(res.Plan.Args, "-r") {
		t.Fatalf("expected resumable plan, got %+v", res.Plan)
	}
	if len(res.TmpWork) != 2 || !res.TmpWork[0].Resumable || !res.TmpWork[0].MatchesCurrent || res.TmpWork[1].Resumable {
		t.Fatalf("unexpected tmpWork scan: %+v", res.TmpWork)
	}

	if err := app.DeleteTmpWorkDir(exl3Dir, modelDir); err == nil {
		t.Fatal("expected error deleting outside tmp_work")
	}
	if err := app.DeleteTmpWorkDir(exl3Dir, emptyDir); err != nil {
		t.Fatalf("DeleteTmpWorkDir failed: %v", err)
	}
	if dirExists(emptyDir) {
		t.Fatal("expected emptyDir to be deleted")
	}
}

func TestReadLogStream_CRReplaceVsNewline(t *testing.T) {
	input := "line 1\r\nprogress 10%\rprogress 50%\rprogress 100%\nline 2"
	type item struct {
		text    string
		replace bool
	}
	var got []item
	readLogStream(strings.NewReader(input), func(text string, replace bool) {
		got = append(got, item{text, replace})
	})
	want := []item{
		{"line 1", false},
		{"progress 10%", false},
		{"progress 50%", true},
		{"progress 100%", true},
		{"line 2", false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d items %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("item %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestEvaluate_DoesNotCreateTmpWorkAndSupportsCustomOutputDir(t *testing.T) {
	exl3Dir, modelDir := setupFakeEnv(t)
	app := NewApp()

	tmpWorkRoot := filepath.Join(exl3Dir, "tmp_work")
	if dirExists(tmpWorkRoot) {
		t.Fatal("expected tmp_work not to exist before Evaluate")
	}

	// Default OutputDir -> <exl3>/quants/<model>-exl3-4.0bpw, and tmp_work is NOT created during Evaluate.
	cfg := DefaultQuantConfig()
	cfg.ModelPath = modelDir
	res := app.Evaluate(exl3Dir, cfg)
	if !res.Plan.Valid {
		t.Fatalf("expected valid plan, got %s", res.Plan.Error)
	}
	if dirExists(tmpWorkRoot) {
		t.Fatal("expected Evaluate not to create tmp_work before quantization starts")
	}
	wantDefaultOut := filepath.Join(exl3Dir, "quants", testModelName+"-exl3-4.0bpw")
	if res.Plan.OutDir != wantDefaultOut {
		t.Fatalf("default OutDir = %q, want %q", res.Plan.OutDir, wantDefaultOut)
	}

	// Custom OutputDir -> <custom>/<model>-exl3-4.0bpw, and persists in per-repo config.
	customOut := filepath.Join(t.TempDir(), "custom_quants")
	cfg.OutputDir = customOut
	res2 := app.Evaluate(exl3Dir, cfg)
	wantCustomOut := filepath.Join(customOut, testModelName+"-exl3-4.0bpw")
	if res2.Plan.OutDir != wantCustomOut {
		t.Fatalf("custom OutDir = %q, want %q", res2.Plan.OutDir, wantCustomOut)
	}
	if _, err := app.SaveRepoConfig(exl3Dir, cfg); err != nil {
		t.Fatalf("SaveRepoConfig failed: %v", err)
	}
	loaded, err := app.LoadRepoConfig(exl3Dir, modelDir)
	if err != nil || !loaded.Found || loaded.Config.OutputDir != customOut {
		t.Fatalf("expected custom OutputDir to persist, got %+v (err=%v)", loaded, err)
	}
}

