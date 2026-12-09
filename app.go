package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const quantConfigDirName = "quant_config"

// App holds application state and exposes methods to the WebView frontend.
type App struct {
	ctx        context.Context
	mu         sync.Mutex
	runningCmd *exec.Cmd
	stopping   bool
}

func NewApp() *App { return &App{} }

func (a *App) startup(ctx context.Context)  { a.ctx = ctx }
func (a *App) shutdown(ctx context.Context) { _ = a.StopQuantization() }

type AppSettings struct {
	LastExl3Dir   string `json:"lastExl3Dir"`
	LastModelPath string `json:"lastModelPath"`
}

type FlagState struct {
	Enabled bool   `json:"enabled"`
	Value   string `json:"value"`
}

// QuantConfig stores per-repo quantization settings in <exl3>/quant_config/<repo>.json.
type QuantConfig struct {
	ModelPath  string    `json:"modelPath"`
	ModelName  string    `json:"modelName"`
	OutputDir  string    `json:"outputDir"`
	UpdatedAt  string    `json:"updatedAt"`
	Recipe     FlagState `json:"recipe"`     // -rcp
	BPW        FlagState `json:"bpw"`        // -b
	ShardSize  FlagState `json:"shardSize"`  // -ss
	HeadBits   FlagState `json:"headBits"`   // -hb
	MTPBits    FlagState `json:"mtpBits"`    // -mb
	VisionBits FlagState `json:"visionBits"` // -vb
	NgramBits  FlagState `json:"ngramBits"`  // -ngb
	NgramFile  FlagState `json:"ngramFile"`  // -ngf
	EmbedBits  FlagState `json:"embedBits"`  // -eb
	HQ         FlagState `json:"hq"`         // -hq
	CalData    FlagState `json:"calData"`    // -cd
}

func DefaultQuantConfig() QuantConfig {
	return QuantConfig{
		BPW:        FlagState{Enabled: true, Value: "4.0"},
		ShardSize:  FlagState{Enabled: true, Value: "8192"},
		HeadBits:   FlagState{Enabled: true, Value: "6"},
		MTPBits:    FlagState{Enabled: true, Value: "4"},
		VisionBits: FlagState{Enabled: false, Value: "6"},
		NgramBits:  FlagState{Enabled: false, Value: "4"},
		EmbedBits:  FlagState{Enabled: true, Value: "16"},
	}
}

type Exl3Validation struct {
	Valid           bool   `json:"valid"`
	Exl3Dir         string `json:"exl3Dir"`
	ConvertPyExists bool   `json:"convertPyExists"`
	PythonExists    bool   `json:"pythonExists"`
	PythonPath      string `json:"pythonPath"`
	Error           string `json:"error"`
}

type ModelValidation struct {
	Valid           bool   `json:"valid"`
	ModelPath       string `json:"modelPath"`
	ModelName       string `json:"modelName"`
	HasConfigJSON   bool   `json:"hasConfigJson"`
	SafetensorCount int    `json:"safetensorCount"`
	Error           string `json:"error"`
}

type RecipeInfo struct {
	Exists    bool   `json:"exists"`
	Path      string `json:"path"`
	TargetBPW string `json:"targetBpw"`
	HeadBits  string `json:"headBits"`
	Error     string `json:"error"`
}

type LoadConfigResult struct {
	Found      bool        `json:"found"`
	ConfigPath string      `json:"configPath"`
	Config     QuantConfig `json:"config"`
}

type TmpWorkRun struct {
	Name           string `json:"name"`
	Path           string `json:"path"`
	Resumable      bool   `json:"resumable"`
	ModifiedAt     string `json:"modifiedAt"`
	ArgsSummary    string `json:"argsSummary"`
	MatchesCurrent bool   `json:"matchesCurrent"`
}

type CommandPlan struct {
	Valid      bool     `json:"valid"`
	Error      string   `json:"error"`
	ModelName  string   `json:"modelName"`
	OutDir     string   `json:"outDir"`
	WorkDir    string   `json:"workDir"`
	ConfigPath string   `json:"configPath"`
	PythonPath string   `json:"pythonPath"`
	Resumable  bool     `json:"resumable"`
	Args       []string `json:"args"`
	DisplayCmd string   `json:"displayCmd"`
}

// EvalResult bundles validation, command plan, tmp_work scan, and recipe info in a single IPC call.
type EvalResult struct {
	Exl3    Exl3Validation  `json:"exl3"`
	Model   ModelValidation `json:"model"`
	Plan    CommandPlan     `json:"plan"`
	TmpWork []TmpWorkRun    `json:"tmpWork"`
	Recipe  RecipeInfo      `json:"recipe"`
}

type LogEvent struct {
	Stream  string `json:"stream"`  // "stdout", "stderr", "sys"
	Text    string `json:"text"`
	Replace bool   `json:"replace"` // true when triggered by \r (in-place progress bar update)
}

type StatusEvent struct {
	Running  bool   `json:"running"`
	ExitCode int    `json:"exitCode"`
	Message  string `json:"message"`
	OutDir   string `json:"outDir"`
}

// --- Path helpers ---

func cleanUserPath(raw string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), `"'`))
}

func extractModelName(raw string) string {
	s := strings.TrimRight(cleanUserPath(raw), `/\`)
	if s == "" {
		return ""
	}
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." {
		return "unknown_model"
	}
	return s
}

func sanitizeFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteByte('_')
		} else {
			b.WriteRune(r)
		}
	}
	if out := strings.Trim(strings.TrimSpace(b.String()), "."); out != "" {
		return out
	}
	return "unknown_model"
}

func fileStem(p string) string {
	base := extractModelName(p)
	return sanitizeFilename(strings.TrimSuffix(base, filepath.Ext(base)))
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func resolveVenvPython(exl3Dir string) (string, bool) {
	winPy := filepath.Join(exl3Dir, ".venv", "Scripts", "python.exe")
	if fileExists(winPy) {
		return winPy, true
	}
	unixPy := filepath.Join(exl3Dir, ".venv", "bin", "python")
	if fileExists(unixPy) {
		return unixPy, true
	}
	return winPy, false
}

func repoConfigPath(exl3Dir, modelPath string) string {
	cleanExl3, modelName := cleanUserPath(exl3Dir), extractModelName(modelPath)
	if cleanExl3 == "" || modelName == "" {
		return ""
	}
	return filepath.Join(cleanExl3, quantConfigDirName, sanitizeFilename(modelName)+".json")
}

// --- App settings ---

func settingsFilePath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "exl3-quantizer", "settings.json"), nil
}

func (a *App) GetAppSettings() AppSettings {
	p, err := settingsFilePath()
	if err != nil {
		return AppSettings{}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return AppSettings{}
	}
	var s AppSettings
	_ = json.Unmarshal(data, &s)
	return s
}

func (a *App) SaveAppSettings(exl3Dir, modelPath string) error {
	p, err := settingsFilePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(AppSettings{
		LastExl3Dir:   cleanUserPath(exl3Dir),
		LastModelPath: cleanUserPath(modelPath),
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

// --- Native dialogs ---

func (a *App) BrowseDirectory(title, defaultDir string) (string, error) {
	if a.ctx == nil {
		return "", errors.New("app context not initialized")
	}
	opts := runtime.OpenDialogOptions{Title: title}
	if d := cleanUserPath(defaultDir); d != "" && dirExists(d) {
		opts.DefaultDirectory = d
	}
	return runtime.OpenDirectoryDialog(a.ctx, opts)
}

func (a *App) BrowseFile(title, defaultDir, filterName, filterPattern string) (string, error) {
	if a.ctx == nil {
		return "", errors.New("app context not initialized")
	}
	opts := runtime.OpenDialogOptions{Title: title}
	if d := cleanUserPath(defaultDir); d != "" {
		if dirExists(d) {
			opts.DefaultDirectory = d
		} else if dirExists(filepath.Dir(d)) {
			opts.DefaultDirectory = filepath.Dir(d)
		}
	}
	if filterPattern != "" {
		opts.Filters = []runtime.FileFilter{
			{DisplayName: filterName, Pattern: filterPattern},
			{DisplayName: "All Files", Pattern: "*.*"},
		}
	}
	return runtime.OpenFileDialog(a.ctx, opts)
}

// --- Validation & Evaluation (single IPC round-trip) ---

func validateExl3Dir(dir string) Exl3Validation {
	clean := cleanUserPath(dir)
	res := Exl3Validation{Exl3Dir: clean}
	if clean == "" {
		res.Error = "ExLlamaV3 directory is empty."
		return res
	}
	if !dirExists(clean) {
		res.Error = "Directory does not exist."
		return res
	}
	res.ConvertPyExists = fileExists(filepath.Join(clean, "convert.py"))
	res.PythonPath, res.PythonExists = resolveVenvPython(clean)

	switch {
	case !res.ConvertPyExists && !res.PythonExists:
		res.Error = "Missing convert.py and .venv\\Scripts\\python.exe."
	case !res.ConvertPyExists:
		res.Error = "convert.py not found in this directory."
	case !res.PythonExists:
		res.Error = ".venv\\Scripts\\python.exe not found (create venv first)."
	default:
		res.Valid = true
	}
	return res
}

func validateModelDir(dir string) ModelValidation {
	clean := cleanUserPath(dir)
	res := ModelValidation{ModelPath: clean, ModelName: extractModelName(clean)}
	if clean == "" {
		res.Error = "Local model path is empty."
		return res
	}
	if !dirExists(clean) {
		res.Error = "Model folder does not exist."
		return res
	}
	res.HasConfigJSON = fileExists(filepath.Join(clean, "config.json"))
	if entries, err := os.ReadDir(clean); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".safetensors") {
				res.SafetensorCount++
			}
		}
	}
	res.Valid = true
	return res
}

func inspectRecipeFile(path string) RecipeInfo {
	clean := cleanUserPath(path)
	res := RecipeInfo{Path: clean}
	if clean == "" {
		return res
	}
	if !fileExists(clean) {
		res.Error = "Recipe file not found."
		return res
	}
	res.Exists = true

	f, err := os.Open(clean)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for lineNum := 0; scanner.Scan() && lineNum < 200; lineNum++ {
		line := scanner.Text()
		if len(line) == 0 || line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		switch strings.TrimSpace(key) {
		case "target_bpw":
			res.TargetBPW = val
		case "head_bits":
			res.HeadBits = val
		}
	}
	return res
}

func resolveOutputRoot(cleanExl3, outputDir string) string {
	if custom := cleanUserPath(outputDir); custom != "" {
		return custom
	}
	if cleanExl3 != "" {
		return filepath.Join(cleanExl3, "quants")
	}
	return ""
}

func buildCommandPlan(exl3Check Exl3Validation, modelCheck ModelValidation, cfg QuantConfig) CommandPlan {
	cleanExl3 := exl3Check.Exl3Dir
	cleanModel := modelCheck.ModelPath
	modelName := modelCheck.ModelName

	recipePath := cleanUserPath(cfg.Recipe.Value)
	recipeActive := cfg.Recipe.Enabled && recipePath != ""

	ngramFilePath := cleanUserPath(cfg.NgramFile.Value)
	ngramFileActive := cfg.NgramFile.Enabled && ngramFilePath != ""

	calDataPath := cleanUserPath(cfg.CalData.Value)
	calDataActive := cfg.CalData.Enabled && calDataPath != ""

	bpwVal := strings.TrimSpace(cfg.BPW.Value)

	quantTag, workTag := "custom", "custom"
	switch {
	case !recipeActive && cfg.BPW.Enabled && bpwVal != "":
		quantTag, workTag = bpwVal+"bpw", bpwVal
	case recipeActive:
		stem := fileStem(recipePath)
		if stem == "" {
			stem = "recipe"
		}
		quantTag, workTag = stem, stem
	}

	plan := CommandPlan{
		ModelName:  modelName,
		PythonPath: exl3Check.PythonPath,
		ConfigPath: repoConfigPath(cleanExl3, cleanModel),
	}
	outRoot := resolveOutputRoot(cleanExl3, cfg.OutputDir)
	if modelName != "" && outRoot != "" {
		plan.OutDir = filepath.Join(outRoot, modelName+"-exl3-"+quantTag)
	}
	if cleanExl3 != "" && modelName != "" {
		plan.WorkDir = filepath.Join(cleanExl3, "tmp_work", modelName+"-"+workTag)
		plan.Resumable = fileExists(filepath.Join(plan.WorkDir, "args.json"))
	}

	if plan.Resumable {
		plan.Args = []string{"convert.py", "-w", plan.WorkDir, "-r"}
	} else {
		args := []string{"convert.py", "-i", cleanModel, "-o", plan.OutDir, "-w", plan.WorkDir}
		kvFlags := []struct {
			on   bool
			flag string
			val  string
		}{
			{!recipeActive && cfg.BPW.Enabled, "-b", bpwVal},
			{cfg.ShardSize.Enabled, "-ss", strings.TrimSpace(cfg.ShardSize.Value)},
			{!recipeActive && cfg.HeadBits.Enabled, "-hb", strings.TrimSpace(cfg.HeadBits.Value)},
			{cfg.MTPBits.Enabled, "-mb", strings.TrimSpace(cfg.MTPBits.Value)},
			{cfg.EmbedBits.Enabled, "-eb", strings.TrimSpace(cfg.EmbedBits.Value)},
			{cfg.VisionBits.Enabled, "-vb", strings.TrimSpace(cfg.VisionBits.Value)},
			{ngramFileActive, "-ngf", ngramFilePath},
			{!ngramFileActive && cfg.NgramBits.Enabled, "-ngb", strings.TrimSpace(cfg.NgramBits.Value)},
			{recipeActive, "-rcp", recipePath},
			{calDataActive, "-cd", calDataPath},
		}
		for _, f := range kvFlags {
			if f.on && f.val != "" {
				args = append(args, f.flag, f.val)
			}
		}
		if !recipeActive && cfg.HQ.Enabled {
			args = append(args, "-hq")
		}
		plan.Args = args
	}
	plan.DisplayCmd = formatCommand(plan.PythonPath, plan.Args)

	switch {
	case !exl3Check.Valid:
		plan.Error = exl3Check.Error
	case !modelCheck.Valid:
		plan.Error = modelCheck.Error
	case plan.Resumable:
		plan.Valid = true
	case cfg.Recipe.Enabled && recipePath == "":
		plan.Error = "Recipe (-rcp) is enabled, but no YAML file is selected."
	case recipeActive && !fileExists(recipePath):
		plan.Error = "Recipe file not found: " + recipePath
	case !recipeActive && (!cfg.BPW.Enabled || bpwVal == ""):
		plan.Error = "Enable Target BPW (-b) or provide a Recipe (-rcp)."
	case !recipeActive && !isPositiveFloat(bpwVal):
		plan.Error = "Target BPW (-b) must be a positive number (e.g. 4.0)."
	case cfg.NgramFile.Enabled && ngramFilePath == "":
		plan.Error = "N-gram File (-ngf) is enabled, but no file is selected."
	case ngramFileActive && !fileExists(ngramFilePath):
		plan.Error = "N-gram file not found: " + ngramFilePath
	case cfg.CalData.Enabled && calDataPath == "":
		plan.Error = "Calibration Data (-cd) is enabled, but no .safetensors file is selected."
	case calDataActive && !fileExists(calDataPath):
		plan.Error = "Calibration data file not found: " + calDataPath
	default:
		plan.Valid = true
	}

	return plan
}

// Evaluate performs all path validations, builds the command plan, scans tmp_work, and inspects the recipe in one call.
func (a *App) Evaluate(exl3Dir string, cfg QuantConfig) EvalResult {
	exl3 := validateExl3Dir(exl3Dir)
	model := validateModelDir(cfg.ModelPath)
	plan := buildCommandPlan(exl3, model, cfg)
	runs := scanTmpWork(exl3.Exl3Dir, model.ModelPath, plan.WorkDir)

	var recipe RecipeInfo
	if cfg.Recipe.Enabled && cleanUserPath(cfg.Recipe.Value) != "" {
		recipe = inspectRecipeFile(cfg.Recipe.Value)
	}

	return EvalResult{
		Exl3:    exl3,
		Model:   model,
		Plan:    plan,
		TmpWork: runs,
		Recipe:  recipe,
	}
}

// --- Per-repo config persistence ---

func (a *App) LoadRepoConfig(exl3Dir, modelPath string) (LoadConfigResult, error) {
	cfgPath := repoConfigPath(exl3Dir, modelPath)
	res := LoadConfigResult{ConfigPath: cfgPath, Config: DefaultQuantConfig()}
	if cfgPath == "" {
		return res, nil
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return res, err
	}
	cfg := DefaultQuantConfig()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return res, fmt.Errorf("invalid config JSON in %s: %w", cfgPath, err)
	}
	res.Found = true
	res.Config = cfg
	return res, nil
}

func (a *App) SaveRepoConfig(exl3Dir string, cfg QuantConfig) (string, error) {
	cleanExl3 := cleanUserPath(exl3Dir)
	if cleanExl3 == "" {
		return "", errors.New("ExLlamaV3 directory is required to save config")
	}
	cfg.ModelPath = cleanUserPath(cfg.ModelPath)
	cfg.ModelName = extractModelName(cfg.ModelPath)
	cfg.OutputDir = cleanUserPath(cfg.OutputDir)
	if cfg.ModelName == "" {
		return "", errors.New("local model path is required to save per-repo config")
	}
	cfg.Recipe.Value = cleanUserPath(cfg.Recipe.Value)
	cfg.NgramFile.Value = cleanUserPath(cfg.NgramFile.Value)
	cfg.CalData.Value = cleanUserPath(cfg.CalData.Value)
	cfg.UpdatedAt = time.Now().Format(time.RFC3339)

	cfgDir := filepath.Join(cleanExl3, quantConfigDirName)
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create %s: %w", cfgDir, err)
	}
	cfgPath := filepath.Join(cfgDir, sanitizeFilename(cfg.ModelName)+".json")
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	return cfgPath, os.WriteFile(cfgPath, data, 0o644)
}

// --- tmp_work detection & cleanup ---

func scanTmpWork(cleanExl3, cleanModel, currentWorkDir string) []TmpWorkRun {
	modelName := extractModelName(cleanModel)
	if cleanExl3 == "" || modelName == "" {
		return []TmpWorkRun{}
	}
	tmpWorkRoot := filepath.Join(cleanExl3, "tmp_work")
	entries, err := os.ReadDir(tmpWorkRoot)
	if err != nil {
		return []TmpWorkRun{}
	}

	prefixLower := strings.ToLower(modelName) + "-"
	normModel := filepath.Clean(cleanModel)
	normCur := ""
	if currentWorkDir != "" {
		normCur = filepath.Clean(cleanUserPath(currentWorkDir))
	}

	runs := make([]TmpWorkRun, 0)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirName := entry.Name()
		fullPath := filepath.Join(tmpWorkRoot, dirName)
		argsPath := filepath.Join(fullPath, "args.json")

		nameMatches := strings.HasPrefix(strings.ToLower(dirName), prefixLower) || strings.EqualFold(dirName, modelName)

		var argsData map[string]any
		resumable := false
		if raw, err := os.ReadFile(argsPath); err == nil {
			resumable = true
			_ = json.Unmarshal(raw, &argsData)
		}

		inDirMatches := false
		if inDir, ok := argsData["in_dir"].(string); ok && inDir != "" {
			inDirMatches = strings.EqualFold(filepath.Clean(inDir), normModel) ||
				strings.EqualFold(extractModelName(inDir), modelName)
		}
		if !nameMatches && !inDirMatches {
			continue
		}

		modTime := time.Time{}
		if info, err := entry.Info(); err == nil {
			modTime = info.ModTime()
		}
		if resumable {
			if info, err := os.Stat(argsPath); err == nil && info.ModTime().After(modTime) {
				modTime = info.ModTime()
			}
		}

		runs = append(runs, TmpWorkRun{
			Name:           dirName,
			Path:           fullPath,
			Resumable:      resumable,
			ModifiedAt:     modTime.Format("2006-01-02 15:04"),
			ArgsSummary:    summarizeArgsJSON(argsData),
			MatchesCurrent: normCur != "" && strings.EqualFold(filepath.Clean(fullPath), normCur),
		})
	}

	sort.Slice(runs, func(i, j int) bool {
		if runs[i].MatchesCurrent != runs[j].MatchesCurrent {
			return runs[i].MatchesCurrent
		}
		if runs[i].Resumable != runs[j].Resumable {
			return runs[i].Resumable
		}
		if runs[i].ModifiedAt != runs[j].ModifiedAt {
			return runs[i].ModifiedAt > runs[j].ModifiedAt
		}
		return runs[i].Name < runs[j].Name
	})
	return runs
}

func summarizeArgsJSON(args map[string]any) string {
	if args == nil {
		return "No args.json (empty or uninitialized work dir)"
	}
	parts := make([]string, 0, 4)
	if rcp, ok := args["recipe"].(string); ok && rcp != "" {
		parts = append(parts, "recipe: "+filepath.Base(rcp))
	} else if b, ok := args["bits"]; ok && b != nil {
		parts = append(parts, fmt.Sprintf("bits: %v", b))
	}
	if hb, ok := args["head_bits"]; ok && hb != nil {
		parts = append(parts, fmt.Sprintf("hb: %v", hb))
	}
	if cd, ok := args["cal_data"].(string); ok && cd != "" {
		parts = append(parts, "cal: "+filepath.Base(cd))
	}
	if hq, ok := args["hq"]; ok && hq != nil && hq != false && hq != float64(0) {
		parts = append(parts, "hq")
	}
	if len(parts) == 0 {
		return "args.json present"
	}
	return strings.Join(parts, " · ")
}

func (a *App) DeleteTmpWorkDir(exl3Dir, workDir string) error {
	a.mu.Lock()
	running := a.runningCmd != nil
	a.mu.Unlock()
	if running {
		return errors.New("cannot delete tmp_work while a quantization process is running")
	}
	cleanExl3, cleanWork := cleanUserPath(exl3Dir), cleanUserPath(workDir)
	if cleanExl3 == "" || cleanWork == "" {
		return errors.New("exl3Dir and workDir are required")
	}
	tmpWorkRoot := filepath.Clean(filepath.Join(cleanExl3, "tmp_work"))
	target := filepath.Clean(cleanWork)

	rel, err := filepath.Rel(tmpWorkRoot, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || strings.ContainsRune(rel, os.PathSeparator) {
		return errors.New("refusing to delete directory outside <exl3>/tmp_work")
	}
	return os.RemoveAll(target)
}

// --- Process execution ---

func isPositiveFloat(s string) bool {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return err == nil && v > 0
}

func formatCommand(exe string, args []string) string {
	if exe == "" {
		exe = `.venv\Scripts\python.exe`
	}
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteIfNeeded(exe))
	for _, arg := range args {
		parts = append(parts, quoteIfNeeded(arg))
	}
	return strings.Join(parts, " ")
}

func quoteIfNeeded(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, " \t\"") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

func (a *App) StartQuantization(exl3Dir string, cfg QuantConfig) error {
	cleanExl3 := cleanUserPath(exl3Dir)
	plan := buildCommandPlan(validateExl3Dir(cleanExl3), validateModelDir(cfg.ModelPath), cfg)
	if !plan.Valid {
		return errors.New(plan.Error)
	}

	if _, err := a.SaveRepoConfig(cleanExl3, cfg); err != nil {
		return fmt.Errorf("failed to save repo config: %w", err)
	}
	_ = a.SaveAppSettings(cleanExl3, cfg.ModelPath)

	if err := os.MkdirAll(filepath.Join(cleanExl3, "tmp_work"), 0o755); err != nil {
		return fmt.Errorf("failed to create tmp_work dir: %w", err)
	}
	if outRoot := resolveOutputRoot(cleanExl3, cfg.OutputDir); outRoot != "" {
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return fmt.Errorf("failed to create output base dir: %w", err)
		}
	}
	if !plan.Resumable {
		if err := os.MkdirAll(plan.WorkDir, 0o755); err != nil {
			return fmt.Errorf("failed to create work dir: %w", err)
		}
		if err := os.MkdirAll(plan.OutDir, 0o755); err != nil {
			return fmt.Errorf("failed to create output dir: %w", err)
		}
	}

	return a.launchConvert(cleanExl3, plan.PythonPath, plan.Args, plan.OutDir)
}

func (a *App) ResumeWorkDir(exl3Dir, workDir string) error {
	cleanExl3, cleanWork := cleanUserPath(exl3Dir), cleanUserPath(workDir)
	exl3Check := validateExl3Dir(cleanExl3)
	if !exl3Check.Valid {
		return errors.New(exl3Check.Error)
	}
	argsPath := filepath.Join(cleanWork, "args.json")
	if !fileExists(argsPath) {
		return errors.New("selected work directory has no args.json and cannot be resumed")
	}

	outDir := ""
	if raw, err := os.ReadFile(argsPath); err == nil {
		var parsed map[string]any
		if json.Unmarshal(raw, &parsed) == nil {
			if od, ok := parsed["out_dir"].(string); ok {
				outDir = od
			}
		}
	}
	return a.launchConvert(cleanExl3, exl3Check.PythonPath, []string{"convert.py", "-w", cleanWork, "-r"}, outDir)
}

func (a *App) launchConvert(exl3Dir, pythonPath string, args []string, outDir string) error {
	a.mu.Lock()
	if a.runningCmd != nil {
		a.mu.Unlock()
		return errors.New("a quantization job is already running")
	}

	cmd := exec.Command(pythonPath, args...)
	cmd.Dir = exl3Dir
	cmd.Env = append(os.Environ(), "HF_HUB_ENABLE_HF_TRANSFER=1", "PYTHONUNBUFFERED=1")
	configureCmd(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		a.mu.Unlock()
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		a.mu.Unlock()
		return err
	}
	if err := cmd.Start(); err != nil {
		a.mu.Unlock()
		return fmt.Errorf("failed to start convert.py: %w", err)
	}

	a.runningCmd = cmd
	a.stopping = false
	a.mu.Unlock()

	a.emitLog("sys", "Working dir: "+exl3Dir, false)
	a.emitLog("sys", "Running: "+formatCommand(pythonPath, args), false)
	a.emitStatus(StatusEvent{Running: true, Message: "Running", OutDir: outDir})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.streamPipe("stdout", stdout) }()
	go func() { defer wg.Done(); a.streamPipe("stderr", stderr) }()

	go func() {
		wg.Wait()
		waitErr := cmd.Wait()

		a.mu.Lock()
		wasStopped := a.stopping
		a.runningCmd = nil
		a.stopping = false
		a.mu.Unlock()

		exitCode := 0
		if waitErr != nil {
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				exitCode = exitErr.ExitCode()
			} else {
				exitCode = -1
			}
		}

		switch {
		case wasStopped:
			a.emitLog("sys", "Process stopped by user.", false)
			a.emitStatus(StatusEvent{Running: false, ExitCode: -1, Message: "Stopped", OutDir: outDir})
		case exitCode == 0:
			a.emitLog("sys", "Quantization complete! Output saved to: "+outDir, false)
			a.emitStatus(StatusEvent{Running: false, ExitCode: 0, Message: "Completed", OutDir: outDir})
		default:
			a.emitLog("stderr", fmt.Sprintf("ExLlamaV3 quantization failed with exit code %d.", exitCode), false)
			a.emitStatus(StatusEvent{Running: false, ExitCode: exitCode, Message: fmt.Sprintf("Failed (exit %d)", exitCode), OutDir: outDir})
		}
	}()

	return nil
}

func (a *App) StopQuantization() error {
	a.mu.Lock()
	cmd := a.runningCmd
	if cmd == nil {
		a.mu.Unlock()
		return nil
	}
	a.stopping = true
	a.mu.Unlock()

	a.emitLog("sys", "Stopping process...", false)
	return killProcessTree(cmd)
}

func (a *App) OpenFolder(path string) error {
	clean := cleanUserPath(path)
	if clean == "" {
		return errors.New("folder path is empty")
	}
	if _, err := os.Stat(clean); err != nil {
		return err
	}
	return openFolderInExplorer(clean)
}

func (a *App) emitLog(stream, text string, replace bool) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "quant:log", LogEvent{Stream: stream, Text: text, Replace: replace})
	}
}

func (a *App) emitStatus(ev StatusEvent) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "quant:status", ev)
	}
}

func (a *App) streamPipe(stream string, r io.Reader) {
	readLogStream(r, func(text string, replace bool) {
		a.emitLog(stream, text, replace)
	})
}

// readLogStream reads chunks split by \n or \r so tqdm progress bars update in place without flooding DOM nodes.
func readLogStream(r io.Reader, emit func(text string, replace bool)) {
	br := bufio.NewReaderSize(r, 16*1024)
	var buf bytes.Buffer
	lastWasCR := false

	flush := func(isCR bool) {
		if buf.Len() > 0 {
			emit(buf.String(), lastWasCR)
			buf.Reset()
		}
		lastWasCR = isCR
	}

	for {
		b, err := br.ReadByte()
		if err != nil {
			if buf.Len() > 0 {
				emit(buf.String(), lastWasCR)
			}
			return
		}
		switch b {
		case '\r':
			if next, peekErr := br.Peek(1); peekErr == nil && next[0] == '\n' {
				_, _ = br.ReadByte()
				flush(false)
			} else {
				flush(true)
			}
		case '\n':
			flush(false)
		default:
			buf.WriteByte(b)
		}
	}
}
