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
	ctx context.Context

	mu         sync.Mutex
	runningCmd *exec.Cmd
	stopping   bool
}

// NewApp creates a new App instance.
func NewApp() *App {
	return &App{}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

func (a *App) shutdown(ctx context.Context) {
	_ = a.StopQuantization()
}

// AppSettings stores lightweight app-level preferences (last-used EXL3 folder).
type AppSettings struct {
	LastExl3Dir   string `json:"lastExl3Dir"`
	LastModelPath string `json:"lastModelPath"`
}

// FlagState represents a single toggleable CLI flag and its value.
type FlagState struct {
	Enabled bool   `json:"enabled"`
	Value   string `json:"value"`
}

// QuantConfig stores per-repo quantization configuration in <exl3>/quant_config/<repo>.json.
type QuantConfig struct {
	ModelPath  string    `json:"modelPath"`
	ModelName  string    `json:"modelName"`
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

// DefaultQuantConfig returns defaults matching quantize.bat.
func DefaultQuantConfig() QuantConfig {
	return QuantConfig{
		Recipe:     FlagState{Enabled: false, Value: ""},
		BPW:        FlagState{Enabled: true, Value: "4.0"},
		ShardSize:  FlagState{Enabled: true, Value: "8192"},
		HeadBits:   FlagState{Enabled: true, Value: "6"},
		MTPBits:    FlagState{Enabled: true, Value: "4"},
		VisionBits: FlagState{Enabled: false, Value: "6"},
		NgramBits:  FlagState{Enabled: false, Value: "4"},
		NgramFile:  FlagState{Enabled: false, Value: ""},
		EmbedBits:  FlagState{Enabled: true, Value: "16"},
		HQ:         FlagState{Enabled: false, Value: ""},
		CalData:    FlagState{Enabled: false, Value: ""},
	}
}

// Exl3Validation reports whether a local ExLlamaV3 installation directory is valid.
type Exl3Validation struct {
	Valid           bool   `json:"valid"`
	Exl3Dir         string `json:"exl3Dir"`
	ConvertPyExists bool   `json:"convertPyExists"`
	PythonExists    bool   `json:"pythonExists"`
	PythonPath      string `json:"pythonPath"`
	Error           string `json:"error"`
}

// ModelValidation reports whether a local model repository directory is valid.
type ModelValidation struct {
	Valid           bool   `json:"valid"`
	ModelPath       string `json:"modelPath"`
	ModelName       string `json:"modelName"`
	HasConfigJSON   bool   `json:"hasConfigJson"`
	SafetensorCount int    `json:"safetensorCount"`
	Error           string `json:"error"`
}

// RecipeInfo contains metadata parsed from a YAML recipe file.
type RecipeInfo struct {
	Exists    bool   `json:"exists"`
	Path      string `json:"path"`
	TargetBPW string `json:"targetBpw"`
	HeadBits  string `json:"headBits"`
	Error     string `json:"error"`
}

// LoadConfigResult is returned when looking up a per-repo config.
type LoadConfigResult struct {
	Found      bool        `json:"found"`
	ConfigPath string      `json:"configPath"`
	Config     QuantConfig `json:"config"`
}

// TmpWorkRun describes a previous quantization working directory found in tmp_work.
type TmpWorkRun struct {
	Name           string `json:"name"`
	Path           string `json:"path"`
	Resumable      bool   `json:"resumable"`
	ModifiedAt     string `json:"modifiedAt"`
	ArgsSummary    string `json:"argsSummary"`
	MatchesCurrent bool   `json:"matchesCurrent"`
}

// CommandPlan describes the resolved paths, arguments, and validation status for a run.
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

// LogEvent is emitted to the frontend console during process execution.
type LogEvent struct {
	Stream string `json:"stream"` // "stdout", "stderr", "sys"
	Text   string `json:"text"`
}

// StatusEvent is emitted when a quantization run starts or finishes.
type StatusEvent struct {
	Running  bool   `json:"running"`
	ExitCode int    `json:"exitCode"`
	Message  string `json:"message"`
	OutDir   string `json:"outDir"`
}

func cleanUserPath(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`)
	return strings.TrimSpace(s)
}

// extractModelName derives MODEL_NAME from a local folder path (matching quantize.bat).
func extractModelName(raw string) string {
	s := cleanUserPath(raw)
	s = strings.TrimRight(s, `/\`)
	if s == "" {
		return ""
	}
	// Handle both Windows and Unix separators regardless of host OS.
	lastSlash := strings.LastIndexAny(s, `/\`)
	var name string
	if lastSlash >= 0 {
		name = s[lastSlash+1:]
	} else {
		name = s
	}
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "unknown_model"
	}
	return name
}

func sanitizeFilename(name string) string {
	if name == "" {
		return "unknown_model"
	}
	var b strings.Builder
	for _, r := range name {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			b.WriteByte('_')
		default:
			if r < 32 {
				b.WriteByte('_')
			} else {
				b.WriteRune(r)
			}
		}
	}
	out := strings.Trim(strings.TrimSpace(b.String()), ".")
	if out == "" {
		return "unknown_model"
	}
	return out
}

func fileStem(p string) string {
	clean := cleanUserPath(p)
	clean = strings.TrimRight(clean, `/\`)
	lastSlash := strings.LastIndexAny(clean, `/\`)
	base := clean
	if lastSlash >= 0 {
		base = clean[lastSlash+1:]
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	return sanitizeFilename(stem)
}

func resolveVenvPython(exl3Dir string) (string, bool) {
	winPy := filepath.Join(exl3Dir, ".venv", "Scripts", "python.exe")
	if info, err := os.Stat(winPy); err == nil && !info.IsDir() {
		return winPy, true
	}
	// Fallback for Unix-style venvs (useful when testing on Linux/macOS).
	unixPy := filepath.Join(exl3Dir, ".venv", "bin", "python")
	if info, err := os.Stat(unixPy); err == nil && !info.IsDir() {
		return unixPy, true
	}
	return winPy, false
}

func settingsFilePath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "exl3-quantizer", "settings.json"), nil
}

// GetAppSettings loads the last-used EXL3 and model directories.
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
	if err := json.Unmarshal(data, &s); err != nil {
		return AppSettings{}
	}
	return s
}

// SaveAppSettings persists the last-used EXL3 and model directories.
func (a *App) SaveAppSettings(exl3Dir, modelPath string) error {
	p, err := settingsFilePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	s := AppSettings{
		LastExl3Dir:   cleanUserPath(exl3Dir),
		LastModelPath: cleanUserPath(modelPath),
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

// BrowseDirectory opens a native OS directory selection dialog.
func (a *App) BrowseDirectory(title, defaultDir string) (string, error) {
	if a.ctx == nil {
		return "", errors.New("app context not initialized")
	}
	opts := runtime.OpenDialogOptions{
		Title: title,
	}
	if d := cleanUserPath(defaultDir); d != "" {
		if info, err := os.Stat(d); err == nil && info.IsDir() {
			opts.DefaultDirectory = d
		}
	}
	return runtime.OpenDirectoryDialog(a.ctx, opts)
}

// BrowseFile opens a native OS file selection dialog.
func (a *App) BrowseFile(title, defaultDir, filterName, filterPattern string) (string, error) {
	if a.ctx == nil {
		return "", errors.New("app context not initialized")
	}
	opts := runtime.OpenDialogOptions{
		Title: title,
	}
	if d := cleanUserPath(defaultDir); d != "" {
		if info, err := os.Stat(d); err == nil {
			if info.IsDir() {
				opts.DefaultDirectory = d
			} else {
				opts.DefaultDirectory = filepath.Dir(d)
			}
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

// ValidateExl3Dir checks that convert.py and .venv python exist in the EXL3 folder.
func (a *App) ValidateExl3Dir(dir string) Exl3Validation {
	clean := cleanUserPath(dir)
	res := Exl3Validation{Exl3Dir: clean}
	if clean == "" {
		res.Error = "ExLlamaV3 directory is empty."
		return res
	}
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		res.Error = "Directory does not exist."
		return res
	}
	convertPy := filepath.Join(clean, "convert.py")
	if st, err := os.Stat(convertPy); err == nil && !st.IsDir() {
		res.ConvertPyExists = true
	}
	pyPath, pyOK := resolveVenvPython(clean)
	res.PythonPath = pyPath
	res.PythonExists = pyOK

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

// ValidateModelDir checks that the local model repository exists and inspects its contents.
func (a *App) ValidateModelDir(dir string) ModelValidation {
	clean := cleanUserPath(dir)
	res := ModelValidation{
		ModelPath: clean,
		ModelName: extractModelName(clean),
	}
	if clean == "" {
		res.Error = "Local model path is empty."
		return res
	}
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		res.Error = "Model folder does not exist."
		return res
	}
	if st, err := os.Stat(filepath.Join(clean, "config.json")); err == nil && !st.IsDir() {
		res.HasConfigJSON = true
	}
	entries, err := os.ReadDir(clean)
	if err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".safetensors") {
				res.SafetensorCount++
			}
		}
	}
	res.Valid = true
	return res
}

// InspectRecipeFile checks a YAML recipe file and parses top-level target_bpw / head_bits if present.
func (a *App) InspectRecipeFile(path string) RecipeInfo {
	clean := cleanUserPath(path)
	res := RecipeInfo{Path: clean}
	if clean == "" {
		return res
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() {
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
		// Ignore indented keys (e.g., under tensors:)
		if len(line) == 0 || line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.Trim(strings.TrimSpace(parts[1]), `"'`)
		switch key {
		case "target_bpw":
			res.TargetBPW = val
		case "head_bits":
			res.HeadBits = val
		}
	}
	return res
}

func repoConfigPath(exl3Dir, modelPath string) string {
	cleanExl3 := cleanUserPath(exl3Dir)
	modelName := extractModelName(modelPath)
	if cleanExl3 == "" || modelName == "" {
		return ""
	}
	return filepath.Join(cleanExl3, quantConfigDirName, sanitizeFilename(modelName)+".json")
}

// LoadRepoConfig loads a previously saved per-repo config from <exl3>/quant_config/<repo>.json.
func (a *App) LoadRepoConfig(exl3Dir, modelPath string) (LoadConfigResult, error) {
	cfgPath := repoConfigPath(exl3Dir, modelPath)
	res := LoadConfigResult{
		ConfigPath: cfgPath,
		Config:     DefaultQuantConfig(),
	}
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

// SaveRepoConfig saves a repo's quantization config into <exl3>/quant_config/<repo>.json.
func (a *App) SaveRepoConfig(exl3Dir string, cfg QuantConfig) (string, error) {
	cleanExl3 := cleanUserPath(exl3Dir)
	if cleanExl3 == "" {
		return "", errors.New("ExLlamaV3 directory is required to save config")
	}
	cfg.ModelPath = cleanUserPath(cfg.ModelPath)
	cfg.ModelName = extractModelName(cfg.ModelPath)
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
	if err := os.WriteFile(cfgPath, data, 0o644); err != nil {
		return "", err
	}
	return cfgPath, nil
}

// ScanTmpWork checks <exl3>/tmp_work for previous runs matching the given model repository.
func (a *App) ScanTmpWork(exl3Dir, modelPath, currentWorkDir string) ([]TmpWorkRun, error) {
	cleanExl3 := cleanUserPath(exl3Dir)
	cleanModel := cleanUserPath(modelPath)
	modelName := extractModelName(cleanModel)
	if cleanExl3 == "" || modelName == "" {
		return []TmpWorkRun{}, nil
	}

	tmpWorkRoot := filepath.Join(cleanExl3, "tmp_work")
	entries, err := os.ReadDir(tmpWorkRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return []TmpWorkRun{}, nil
		}
		return nil, err
	}

	prefixLower := strings.ToLower(modelName) + "-"
	normModelLower := strings.ToLower(filepath.Clean(cleanModel))
	normCurrentWork := ""
	if currentWorkDir != "" {
		normCurrentWork = strings.ToLower(filepath.Clean(cleanUserPath(currentWorkDir)))
	}

	runs := make([]TmpWorkRun, 0)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirName := entry.Name()
		fullPath := filepath.Join(tmpWorkRoot, dirName)
		argsPath := filepath.Join(fullPath, "args.json")

		nameMatches := strings.HasPrefix(strings.ToLower(dirName), prefixLower) ||
			strings.EqualFold(dirName, modelName)

		var argsData map[string]interface{}
		resumable := false
		if raw, err := os.ReadFile(argsPath); err == nil {
			resumable = true
			_ = json.Unmarshal(raw, &argsData)
		}

		inDirMatches := false
		if argsData != nil {
			if inDir, ok := argsData["in_dir"].(string); ok && inDir != "" {
				if strings.EqualFold(filepath.Clean(inDir), normModelLower) ||
					strings.EqualFold(extractModelName(inDir), modelName) {
					inDirMatches = true
				}
			}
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

		summary := summarizeArgsJSON(argsData)
		matchesCur := normCurrentWork != "" && strings.EqualFold(filepath.Clean(fullPath), normCurrentWork)

		runs = append(runs, TmpWorkRun{
			Name:           dirName,
			Path:           fullPath,
			Resumable:      resumable,
			ModifiedAt:     modTime.Format("2006-01-02 15:04"),
			ArgsSummary:    summary,
			MatchesCurrent: matchesCur,
		})
	}

	// Sort: matching current first, then resumable first, then newest first.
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

	return runs, nil
}

func summarizeArgsJSON(args map[string]interface{}) string {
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

// DeleteTmpWorkDir removes a specific work directory after verifying it resides inside <exl3>/tmp_work.
func (a *App) DeleteTmpWorkDir(exl3Dir, workDir string) error {
	if a.IsRunning() {
		return errors.New("cannot delete tmp_work while a quantization process is running")
	}
	cleanExl3 := cleanUserPath(exl3Dir)
	cleanWork := cleanUserPath(workDir)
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

// BuildCommandPlan constructs the exact convert.py command, output/work paths, and validation state.
func (a *App) BuildCommandPlan(exl3Dir string, cfg QuantConfig) CommandPlan {
	cleanExl3 := cleanUserPath(exl3Dir)
	cleanModel := cleanUserPath(cfg.ModelPath)
	modelName := extractModelName(cleanModel)

	exl3Check := a.ValidateExl3Dir(cleanExl3)
	modelCheck := a.ValidateModelDir(cleanModel)

	recipePath := cleanUserPath(cfg.Recipe.Value)
	recipeActive := cfg.Recipe.Enabled && recipePath != ""

	ngramFilePath := cleanUserPath(cfg.NgramFile.Value)
	ngramFileActive := cfg.NgramFile.Enabled && ngramFilePath != ""

	calDataPath := cleanUserPath(cfg.CalData.Value)
	calDataActive := cfg.CalData.Enabled && calDataPath != ""

	bpwVal := strings.TrimSpace(cfg.BPW.Value)

	var quantTag, workTag string
	if !recipeActive && cfg.BPW.Enabled && bpwVal != "" {
		quantTag = bpwVal + "bpw"
		workTag = bpwVal
	} else if recipeActive {
		stem := fileStem(recipePath)
		if stem == "" {
			stem = "recipe"
		}
		quantTag = stem
		workTag = stem
	} else {
		quantTag = "custom"
		workTag = "custom"
	}

	plan := CommandPlan{
		ModelName:  modelName,
		PythonPath: exl3Check.PythonPath,
		ConfigPath: repoConfigPath(cleanExl3, cleanModel),
	}
	if cleanExl3 != "" && modelName != "" {
		plan.OutDir = filepath.Join(cleanExl3, "quants", modelName+"-exl3-"+quantTag)
		plan.WorkDir = filepath.Join(cleanExl3, "tmp_work", modelName+"-"+workTag)
	}

	// Check if exact target work dir is resumable (matching quantize.bat's args.json check).
	if plan.WorkDir != "" {
		if st, err := os.Stat(filepath.Join(plan.WorkDir, "args.json")); err == nil && !st.IsDir() {
			plan.Resumable = true
		}
	}

	// Build argument list.
	if plan.Resumable {
		plan.Args = []string{"convert.py", "-w", plan.WorkDir, "-r"}
	} else {
		args := []string{
			"convert.py",
			"-i", cleanModel,
			"-o", plan.OutDir,
			"-w", plan.WorkDir,
		}
		if !recipeActive && cfg.BPW.Enabled && bpwVal != "" {
			args = append(args, "-b", bpwVal)
		}
		if cfg.ShardSize.Enabled && strings.TrimSpace(cfg.ShardSize.Value) != "" {
			args = append(args, "-ss", strings.TrimSpace(cfg.ShardSize.Value))
		}
		if !recipeActive && cfg.HeadBits.Enabled && strings.TrimSpace(cfg.HeadBits.Value) != "" {
			args = append(args, "-hb", strings.TrimSpace(cfg.HeadBits.Value))
		}
		if cfg.MTPBits.Enabled && strings.TrimSpace(cfg.MTPBits.Value) != "" {
			args = append(args, "-mb", strings.TrimSpace(cfg.MTPBits.Value))
		}
		if cfg.EmbedBits.Enabled && strings.TrimSpace(cfg.EmbedBits.Value) != "" {
			args = append(args, "-eb", strings.TrimSpace(cfg.EmbedBits.Value))
		}
		if cfg.VisionBits.Enabled && strings.TrimSpace(cfg.VisionBits.Value) != "" {
			args = append(args, "-vb", strings.TrimSpace(cfg.VisionBits.Value))
		}
		if ngramFileActive {
			args = append(args, "-ngf", ngramFilePath)
		} else if cfg.NgramBits.Enabled && strings.TrimSpace(cfg.NgramBits.Value) != "" {
			args = append(args, "-ngb", strings.TrimSpace(cfg.NgramBits.Value))
		}
		if recipeActive {
			args = append(args, "-rcp", recipePath)
		}
		if calDataActive {
			args = append(args, "-cd", calDataPath)
		}
		if !recipeActive && cfg.HQ.Enabled {
			args = append(args, "-hq")
		}
		plan.Args = args
	}

	plan.DisplayCmd = formatCommand(plan.PythonPath, plan.Args)

	// Validate inputs & files.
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

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func isPositiveFloat(s string) bool {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return err == nil && v > 0
}

func formatCommand(exe string, args []string) string {
	if exe == "" {
		exe = ".venv\\Scripts\\python.exe"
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

// IsRunning returns whether a convert.py subprocess is currently executing.
func (a *App) IsRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.runningCmd != nil
}

// StartQuantization auto-saves the per-repo config and launches convert.py.
func (a *App) StartQuantization(exl3Dir string, cfg QuantConfig) error {
	cleanExl3 := cleanUserPath(exl3Dir)
	plan := a.BuildCommandPlan(cleanExl3, cfg)
	if !plan.Valid {
		return errors.New(plan.Error)
	}

	// Auto-save per-repo config and app settings before starting.
	if _, err := a.SaveRepoConfig(cleanExl3, cfg); err != nil {
		return fmt.Errorf("failed to save repo config: %w", err)
	}
	_ = a.SaveAppSettings(cleanExl3, cfg.ModelPath)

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

// ResumeWorkDir resumes an existing job in tmp_work using `convert.py -w <workDir> -r`.
func (a *App) ResumeWorkDir(exl3Dir, workDir string) error {
	cleanExl3 := cleanUserPath(exl3Dir)
	cleanWork := cleanUserPath(workDir)
	exl3Check := a.ValidateExl3Dir(cleanExl3)
	if !exl3Check.Valid {
		return errors.New(exl3Check.Error)
	}
	if !fileExists(filepath.Join(cleanWork, "args.json")) {
		return errors.New("selected work directory has no args.json and cannot be resumed")
	}

	outDir := ""
	if raw, err := os.ReadFile(filepath.Join(cleanWork, "args.json")); err == nil {
		var parsed map[string]interface{}
		if json.Unmarshal(raw, &parsed) == nil {
			if od, ok := parsed["out_dir"].(string); ok {
				outDir = od
			}
		}
	}

	args := []string{"convert.py", "-w", cleanWork, "-r"}
	return a.launchConvert(cleanExl3, exl3Check.PythonPath, args, outDir)
}

func (a *App) launchConvert(exl3Dir, pythonPath string, args []string, outDir string) error {
	a.mu.Lock()
	if a.runningCmd != nil {
		a.mu.Unlock()
		return errors.New("a quantization job is already running")
	}

	cmd := exec.Command(pythonPath, args...)
	cmd.Dir = exl3Dir
	cmd.Env = append(os.Environ(),
		"HF_HUB_ENABLE_HF_TRANSFER=1",
		"PYTHONUNBUFFERED=1",
	)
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

	a.emitLog("sys", "Working dir: "+exl3Dir)
	a.emitLog("sys", "Running: "+formatCommand(pythonPath, args))
	a.emitStatus(StatusEvent{Running: true, Message: "Running", OutDir: outDir})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		a.streamPipe("stdout", stdout)
	}()
	go func() {
		defer wg.Done()
		a.streamPipe("stderr", stderr)
	}()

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
			a.emitLog("sys", "Process stopped by user.")
			a.emitStatus(StatusEvent{Running: false, ExitCode: -1, Message: "Stopped", OutDir: outDir})
		case exitCode == 0:
			a.emitLog("sys", "Quantization complete! Output saved to: "+outDir)
			a.emitStatus(StatusEvent{Running: false, ExitCode: 0, Message: "Completed", OutDir: outDir})
		default:
			a.emitLog("stderr", fmt.Sprintf("ExLlamaV3 quantization failed with exit code %d.", exitCode))
			a.emitStatus(StatusEvent{Running: false, ExitCode: exitCode, Message: fmt.Sprintf("Failed (exit %d)", exitCode), OutDir: outDir})
		}
	}()

	return nil
}

// StopQuantization terminates the running convert.py process tree.
func (a *App) StopQuantization() error {
	a.mu.Lock()
	cmd := a.runningCmd
	if cmd == nil {
		a.mu.Unlock()
		return nil
	}
	a.stopping = true
	a.mu.Unlock()

	a.emitLog("sys", "Stopping process...")
	return killProcessTree(cmd)
}

// OpenFolder opens a directory in Windows Explorer.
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

func (a *App) emitLog(stream, text string) {
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, "quant:log", LogEvent{Stream: stream, Text: text})
}

func (a *App) emitStatus(ev StatusEvent) {
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, "quant:status", ev)
}

func (a *App) streamPipe(stream string, r io.Reader) {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)
	scanner.Split(scanLinesOrCR)
	for scanner.Scan() {
		line := scanner.Text()
		if line != "" {
			a.emitLog(stream, line)
		}
	}
}

// scanLinesOrCR splits on \n, \r\n, or standalone \r so tqdm progress bars stream live.
func scanLinesOrCR(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		if data[i] == '\r' && i+1 < len(data) && data[i+1] == '\n' {
			return i + 2, data[0:i], nil
		}
		return i + 1, data[0:i], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}
