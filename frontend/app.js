(() => {
  'use strict';

  // Detect Wails runtime; fall back to an in-memory mock when previewed in a regular browser.
  const isWails = !!(window.go && window.go.main && window.go.main.App);

  const mockStorage = {
    settings: { lastExl3Dir: '', lastModelPath: '' },
    repoConfigs: {},
  };

  function stripQuotes(s) {
    return (s || '').trim().replace(/^["']+|["']+$/g, '').trim();
  }

  function extractModelNameJS(raw) {
    const clean = stripQuotes(raw).replace(/[\\/]+$/, '');
    if (!clean) return '';
    const parts = clean.split(/[\\/]/);
    return parts[parts.length - 1] || '';
  }

  const backend = isWails
    ? window.go.main.App
    : {
        async GetAppSettings() {
          return mockStorage.settings;
        },
        async SaveAppSettings(exl3Dir, modelPath) {
          mockStorage.settings = { lastExl3Dir: exl3Dir, lastModelPath: modelPath };
        },
        async BrowseDirectory(title) {
          return window.prompt(title, '') || '';
        },
        async BrowseFile(title) {
          return window.prompt(title, '') || '';
        },
        async ValidateExl3Dir(dir) {
          const clean = stripQuotes(dir);
          if (!clean) return { valid: false, exl3Dir: '', error: 'ExLlamaV3 directory is empty.' };
          return {
            valid: true,
            exl3Dir: clean,
            convertPyExists: true,
            pythonExists: true,
            pythonPath: clean.replace(/[\\/]+$/, '') + '\\.venv\\Scripts\\python.exe',
            error: '',
          };
        },
        async ValidateModelDir(dir) {
          const clean = stripQuotes(dir);
          if (!clean) return { valid: false, modelPath: '', modelName: '', error: 'Local model path is empty.' };
          return {
            valid: true,
            modelPath: clean,
            modelName: extractModelNameJS(clean),
            hasConfigJson: true,
            safetensorCount: 4,
            error: '',
          };
        },
        async InspectRecipeFile(path) {
          const clean = stripQuotes(path);
          if (!clean) return { exists: false, path: '', targetBpw: '', headBits: '', error: '' };
          return { exists: true, path: clean, targetBpw: '3.75', headBits: '6', error: '' };
        },
        async LoadRepoConfig(exl3Dir, modelPath) {
          const name = extractModelNameJS(modelPath);
          const cfgPath = exl3Dir && name ? `${exl3Dir}\\quant_config\\${name}.json` : '';
          const saved = mockStorage.repoConfigs[name];
          if (saved) return { found: true, configPath: cfgPath, config: saved };
          return { found: false, configPath: cfgPath, config: defaultConfig() };
        },
        async SaveRepoConfig(exl3Dir, cfg) {
          const name = extractModelNameJS(cfg.modelPath);
          mockStorage.repoConfigs[name] = JSON.parse(JSON.stringify(cfg));
          return `${exl3Dir}\\quant_config\\${name}.json`;
        },
        async ScanTmpWork(exl3Dir, modelPath, currentWorkDir) {
          const name = extractModelNameJS(modelPath);
          if (!exl3Dir || !name) return [];
          const p = `${exl3Dir}\\tmp_work\\${name}-4.0`;
          return [
            {
              name: `${name}-4.0`,
              path: p,
              resumable: true,
              modifiedAt: '2026-12-08 05:20',
              argsSummary: 'bits: 4.0 · hb: 6 · cal: cal_trace.safetensors',
              matchesCurrent: currentWorkDir && p.toLowerCase() === currentWorkDir.toLowerCase(),
            },
          ];
        },
        async DeleteTmpWorkDir() {},
        async BuildCommandPlan(exl3Dir, cfg) {
          const cleanExl3 = stripQuotes(exl3Dir);
          const cleanModel = stripQuotes(cfg.modelPath);
          const name = extractModelNameJS(cleanModel);
          const recipeActive = cfg.recipe.enabled && stripQuotes(cfg.recipe.value) !== '';
          const ngfActive = cfg.ngramFile.enabled && stripQuotes(cfg.ngramFile.value) !== '';
          const calActive = cfg.calData.enabled && stripQuotes(cfg.calData.value) !== '';
          const tag = !recipeActive && cfg.bpw.enabled && cfg.bpw.value ? `${cfg.bpw.value}bpw` : 'recipe';
          const workTag = !recipeActive && cfg.bpw.enabled && cfg.bpw.value ? cfg.bpw.value : 'recipe';
          const outDir = cleanExl3 && name ? `${cleanExl3}\\quants\\${name}-exl3-${tag}` : '';
          const workDir = cleanExl3 && name ? `${cleanExl3}\\tmp_work\\${name}-${workTag}` : '';
          const py = cleanExl3 ? `${cleanExl3}\\.venv\\Scripts\\python.exe` : '.venv\\Scripts\\python.exe';
          const args = ['convert.py', '-i', cleanModel, '-o', outDir, '-w', workDir];
          if (!recipeActive && cfg.bpw.enabled && cfg.bpw.value) args.push('-b', cfg.bpw.value);
          if (cfg.shardSize.enabled && cfg.shardSize.value !== '') args.push('-ss', cfg.shardSize.value);
          if (!recipeActive && cfg.headBits.enabled && cfg.headBits.value) args.push('-hb', cfg.headBits.value);
          if (cfg.mtpBits.enabled && cfg.mtpBits.value) args.push('-mb', cfg.mtpBits.value);
          if (cfg.embedBits.enabled && cfg.embedBits.value) args.push('-eb', cfg.embedBits.value);
          if (cfg.visionBits.enabled && cfg.visionBits.value) args.push('-vb', cfg.visionBits.value);
          if (ngfActive) args.push('-ngf', stripQuotes(cfg.ngramFile.value));
          else if (cfg.ngramBits.enabled && cfg.ngramBits.value) args.push('-ngb', cfg.ngramBits.value);
          if (recipeActive) args.push('-rcp', stripQuotes(cfg.recipe.value));
          if (calActive) args.push('-cd', stripQuotes(cfg.calData.value));
          if (!recipeActive && cfg.hq.enabled) args.push('-hq');
          const valid = !!(cleanExl3 && cleanModel && (recipeActive || (cfg.bpw.enabled && Number(cfg.bpw.value) > 0)));
          return {
            valid,
            error: valid ? '' : 'Select ExLlamaV3 directory and local model path.',
            modelName: name,
            outDir,
            workDir,
            configPath: cleanExl3 && name ? `${cleanExl3}\\quant_config\\${name}.json` : '',
            pythonPath: py,
            resumable: false,
            args,
            displayCmd: `${py} ${args.map((a) => (/\s/.test(a) ? `"${a}"` : a)).join(' ')}`,
          };
        },
        async StartQuantization() {
          showToast('Preview mode: Wails desktop runtime not attached.');
        },
        async ResumeWorkDir() {
          showToast('Preview mode: Wails desktop runtime not attached.');
        },
        async StopQuantization() {},
        async OpenFolder() {},
      };

  function defaultConfig() {
    return {
      modelPath: '',
      modelName: '',
      updatedAt: '',
      recipe: { enabled: false, value: '' },
      bpw: { enabled: true, value: '4.0' },
      shardSize: { enabled: true, value: '8192' },
      headBits: { enabled: true, value: '6' },
      mtpBits: { enabled: true, value: '4' },
      visionBits: { enabled: false, value: '6' },
      ngramBits: { enabled: false, value: '4' },
      ngramFile: { enabled: false, value: '' },
      embedBits: { enabled: true, value: '16' },
      hq: { enabled: false, value: '' },
      calData: { enabled: false, value: '' },
    };
  }

  // DOM References
  const el = {
    exl3Dir: document.getElementById('exl3Dir'),
    modelPath: document.getElementById('modelPath'),
    btnBrowseExl3: document.getElementById('btnBrowseExl3'),
    btnBrowseModel: document.getElementById('btnBrowseModel'),
    exl3Validation: document.getElementById('exl3Validation'),
    modelValidation: document.getElementById('modelValidation'),
    configStatusBadge: document.getElementById('configStatusBadge'),

    tmpWorkBanner: document.getElementById('tmpWorkBanner'),
    tmpWorkHeadline: document.getElementById('tmpWorkHeadline'),
    tmpWorkList: document.getElementById('tmpWorkList'),
    btnRefreshWork: document.getElementById('btnRefreshWork'),

    recipeParsedNote: document.getElementById('recipeParsedNote'),
    hqStateLabel: document.getElementById('hqStateLabel'),

    btnBrowseRecipe: document.getElementById('btnBrowseRecipe'),
    btnBrowseNgram: document.getElementById('btnBrowseNgram'),
    btnBrowseCalData: document.getElementById('btnBrowseCalData'),

    btnSaveConfig: document.getElementById('btnSaveConfig'),
    btnResetDefaults: document.getElementById('btnResetDefaults'),

    resumeModeBadge: document.getElementById('resumeModeBadge'),
    previewOutDir: document.getElementById('previewOutDir'),
    previewWorkDir: document.getElementById('previewWorkDir'),
    previewConfigPath: document.getElementById('previewConfigPath'),
    btnOpenOutDir: document.getElementById('btnOpenOutDir'),
    btnCleanWorkDir: document.getElementById('btnCleanWorkDir'),
    commandPreview: document.getElementById('commandPreview'),
    btnCopyCmd: document.getElementById('btnCopyCmd'),
    validationWarning: document.getElementById('validationWarning'),

    btnStart: document.getElementById('btnStart'),
    btnStop: document.getElementById('btnStop'),

    runStateIndicator: document.getElementById('runStateIndicator'),
    runStateText: document.getElementById('runStateText'),
    elapsedTimer: document.getElementById('elapsedTimer'),

    consoleOutput: document.getElementById('consoleOutput'),
    chkAutoScroll: document.getElementById('chkAutoScroll'),
    btnCopyLog: document.getElementById('btnCopyLog'),
    btnClearLog: document.getElementById('btnClearLog'),
    toast: document.getElementById('toast'),
  };

  const flagKeys = [
    'recipe',
    'bpw',
    'shardSize',
    'headBits',
    'mtpBits',
    'visionBits',
    'ngramBits',
    'ngramFile',
    'embedBits',
    'hq',
    'calData',
  ];

  const flagEls = {};
  for (const key of flagKeys) {
    flagEls[key] = {
      row: document.querySelector(`.flag-row[data-flag="${key}"]`),
      toggle: document.getElementById(`toggle_${key}`),
      input: document.getElementById(`val_${key}`),
      overrideTag: document.getElementById(`override_${key}`),
    };
  }

  let state = {
    running: false,
    lastPlan: null,
    lastLoadedRepoKey: '',
    timerInterval: null,
    startedAt: 0,
    toastTimeout: null,
  };

  function showToast(msg) {
    el.toast.textContent = msg;
    el.toast.hidden = false;
    clearTimeout(state.toastTimeout);
    state.toastTimeout = setTimeout(() => {
      el.toast.hidden = true;
    }, 2800);
  }

  function readConfigFromUI() {
    const cfg = defaultConfig();
    cfg.modelPath = stripQuotes(el.modelPath.value);
    cfg.modelName = extractModelNameJS(cfg.modelPath);
    for (const key of flagKeys) {
      const fe = flagEls[key];
      cfg[key] = {
        enabled: !!fe.toggle.checked,
        value: fe.input ? stripQuotes(fe.input.value) : '',
      };
    }
    return cfg;
  }

  function applyConfigToUI(cfg, keepModelPath = true) {
    if (!keepModelPath && cfg.modelPath) {
      el.modelPath.value = cfg.modelPath;
    }
    for (const key of flagKeys) {
      const fe = flagEls[key];
      const item = cfg[key] || defaultConfig()[key];
      fe.toggle.checked = !!item.enabled;
      if (fe.input && item.value !== undefined) {
        fe.input.value = item.value;
      }
    }
    syncFlagVisualStates();
  }

  function isRecipeActive() {
    return flagEls.recipe.toggle.checked && stripQuotes(flagEls.recipe.input.value) !== '';
  }

  function isNgramFileActive() {
    return flagEls.ngramFile.toggle.checked && stripQuotes(flagEls.ngramFile.input.value) !== '';
  }

  function setRowOverridden(key, overridden) {
    const fe = flagEls[key];
    fe.row.classList.toggle('is-overridden', overridden);
    fe.toggle.disabled = overridden || state.running;
    if (fe.input) {
      fe.input.disabled = overridden || state.running || !fe.toggle.checked;
    }
    if (fe.overrideTag) {
      fe.overrideTag.hidden = !overridden;
    }
  }

  function syncFlagVisualStates() {
    const recipeActive = isRecipeActive();
    const ngfActive = isNgramFileActive();

    for (const key of flagKeys) {
      const fe = flagEls[key];
      const isOn = fe.toggle.checked;
      fe.row.classList.toggle('is-off', !isOn);
      fe.toggle.disabled = state.running;
      if (fe.input) {
        fe.input.disabled = state.running || !isOn;
      }
    }

    // Browse buttons inside file rows follow toggle + running state
    el.btnBrowseRecipe.disabled = state.running;
    el.btnBrowseNgram.disabled = state.running;
    el.btnBrowseCalData.disabled = state.running;

    // Grey out flags overridden by Recipe (-rcp): -b, -hb, -hq
    setRowOverridden('bpw', recipeActive);
    setRowOverridden('headBits', recipeActive);
    setRowOverridden('hq', recipeActive);

    // Grey out N-gram Bits (-ngb) when Pre-quantized N-gram File (-ngf) is active
    setRowOverridden('ngramBits', ngfActive);

    // Update HQ state text
    if (recipeActive) {
      el.hqStateLabel.textContent = 'Ignored by recipe';
    } else {
      el.hqStateLabel.textContent = flagEls.hq.toggle.checked ? 'Enabled (-hq)' : 'Disabled';
    }
  }

  function escapeHTML(str) {
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  function renderExl3Validation(v) {
    if (!v.exl3Dir) {
      el.exl3Validation.innerHTML =
        '<span class="check-item check-neutral">Select your ExLlamaV3 folder to validate environment</span>';
      return;
    }
    const chips = [];
    chips.push(
      v.convertPyExists
        ? '<span class="check-item check-ok">✓ convert.py</span>'
        : '<span class="check-item check-err">✕ convert.py missing</span>'
    );
    chips.push(
      v.pythonExists
        ? '<span class="check-item check-ok">✓ .venv python</span>'
        : '<span class="check-item check-err">✕ .venv\\Scripts\\python.exe missing</span>'
    );
    if (!v.valid && v.error) {
      chips.push(`<span class="check-item check-warn">${escapeHTML(v.error)}</span>`);
    }
    el.exl3Validation.innerHTML = chips.join('');
  }

  function renderModelValidation(v) {
    if (!v.modelPath) {
      el.modelValidation.innerHTML = '';
      return;
    }
    if (!v.valid) {
      el.modelValidation.innerHTML = `<span class="check-item check-err">✕ ${escapeHTML(v.error)}</span>`;
      return;
    }
    const chips = [`<span class="check-item check-ok">Model: <code>${escapeHTML(v.modelName)}</code></span>`];
    if (v.hasConfigJson) {
      chips.push('<span class="check-item check-ok">✓ config.json</span>');
    } else {
      chips.push('<span class="check-item check-warn">! config.json not found</span>');
    }
    if (v.safetensorCount > 0) {
      chips.push(`<span class="check-item check-ok">✓ ${v.safetensorCount} safetensors</span>`);
    } else {
      chips.push('<span class="check-item check-warn">! No .safetensors in root</span>');
    }
    el.modelValidation.innerHTML = chips.join('');
  }

  function renderTmpWorkRuns(runs) {
    if (!runs || runs.length === 0) {
      el.tmpWorkBanner.hidden = true;
      el.tmpWorkList.innerHTML = '';
      return;
    }
    el.tmpWorkBanner.hidden = false;
    const resumableCount = runs.filter((r) => r.resumable).length;
    el.tmpWorkHeadline.textContent =
      runs.length === 1
        ? `Previous run found in tmp_work (${resumableCount ? 'resumable' : 'incomplete'})`
        : `${runs.length} previous runs found in tmp_work (${resumableCount} resumable)`;

    el.tmpWorkList.innerHTML = '';
    for (const run of runs) {
      const item = document.createElement('div');
      item.className = 'work-item';

      const info = document.createElement('div');
      info.className = 'work-item-info';

      const nameRow = document.createElement('div');
      nameRow.className = 'work-item-name';
      nameRow.innerHTML =
        `<span>${escapeHTML(run.name)}</span>` +
        (run.resumable
          ? '<span class="tag-resumable">Resumable (args.json)</span>'
          : '<span class="tag-incomplete">No args.json</span>') +
        (run.matchesCurrent ? '<span class="tag-incomplete">Current target</span>' : '');

      const metaRow = document.createElement('div');
      metaRow.className = 'work-item-meta';
      metaRow.textContent = `${run.argsSummary} · Modified ${run.modifiedAt}`;

      info.appendChild(nameRow);
      info.appendChild(metaRow);

      const actions = document.createElement('div');
      actions.className = 'work-item-actions';

      if (run.resumable) {
        const btnResume = document.createElement('button');
        btnResume.type = 'button';
        btnResume.className = 'btn btn-xs btn-primary';
        btnResume.textContent = 'Resume (-r)';
        btnResume.disabled = state.running;
        btnResume.addEventListener('click', () => handleResumeSpecificWorkDir(run.path, run.name));
        actions.appendChild(btnResume);
      }

      const btnDel = document.createElement('button');
      btnDel.type = 'button';
      btnDel.className = 'btn btn-xs btn-danger-ghost';
      btnDel.textContent = 'Delete';
      btnDel.disabled = state.running;
      btnDel.addEventListener('click', () => handleDeleteWorkDir(run.path, run.name));
      actions.appendChild(btnDel);

      item.appendChild(info);
      item.appendChild(actions);
      el.tmpWorkList.appendChild(item);
    }
  }

  let recipeTimer = null;
  async function inspectRecipeIfNeeded() {
    clearTimeout(recipeTimer);
    recipeTimer = setTimeout(async () => {
      const path = stripQuotes(flagEls.recipe.input.value);
      if (!flagEls.recipe.toggle.checked || !path) {
        el.recipeParsedNote.hidden = true;
        return;
      }
      try {
        const info = await backend.InspectRecipeFile(path);
        if (!info.exists) {
          el.recipeParsedNote.textContent = info.error || 'Recipe file not found.';
          el.recipeParsedNote.style.color = 'var(--err)';
          el.recipeParsedNote.hidden = false;
          return;
        }
        const notes = [];
        if (info.targetBpw) notes.push(`target_bpw: ${info.targetBpw}`);
        if (info.headBits) notes.push(`head_bits: ${info.headBits}`);
        if (notes.length > 0) {
          el.recipeParsedNote.textContent = `Detected in YAML — ${notes.join(', ')}`;
          el.recipeParsedNote.style.color = 'var(--ok)';
        } else {
          el.recipeParsedNote.textContent = 'Valid YAML file found.';
          el.recipeParsedNote.style.color = 'var(--ok)';
        }
        el.recipeParsedNote.hidden = false;
      } catch (err) {
        el.recipeParsedNote.hidden = true;
      }
    }, 120);
  }

  let refreshSeq = 0;
  async function refreshPlanAndChecks(options = {}) {
    const seq = ++refreshSeq;
    const exl3Dir = stripQuotes(el.exl3Dir.value);
    const modelPath = stripQuotes(el.modelPath.value);

    syncFlagVisualStates();

    // Auto-load saved per-repo config when (exl3Dir, modelPath) pair changes.
    const repoKey = `${exl3Dir.toLowerCase()}|${extractModelNameJS(modelPath).toLowerCase()}`;
    if (options.loadRepoConfigIfChanged && exl3Dir && modelPath && repoKey !== state.lastLoadedRepoKey) {
      state.lastLoadedRepoKey = repoKey;
      try {
        const loaded = await backend.LoadRepoConfig(exl3Dir, modelPath);
        if (seq !== refreshSeq) return;
        if (loaded.found) {
          applyConfigToUI(loaded.config, true);
          el.configStatusBadge.textContent = `Loaded saved config (${loaded.config.updatedAt ? loaded.config.updatedAt.slice(0, 10) : 'saved'})`;
          el.configStatusBadge.className = 'inline-meta meta-ok';
          showToast(`Loaded saved config for ${extractModelNameJS(modelPath)}`);
        } else {
          el.configStatusBadge.textContent = 'No saved config yet (will auto-save on run)';
          el.configStatusBadge.className = 'inline-meta';
        }
      } catch (err) {
        el.configStatusBadge.textContent = 'Could not read saved config';
        el.configStatusBadge.className = 'inline-meta';
      }
    }

    const cfg = readConfigFromUI();

    try {
      const [exl3Val, modelVal, plan] = await Promise.all([
        backend.ValidateExl3Dir(exl3Dir),
        backend.ValidateModelDir(modelPath),
        backend.BuildCommandPlan(exl3Dir, cfg),
      ]);
      if (seq !== refreshSeq) return;

      renderExl3Validation(exl3Val);
      renderModelValidation(modelVal);

      state.lastPlan = plan;
      el.previewOutDir.textContent = plan.outDir || '—';
      el.previewOutDir.title = plan.outDir || '';
      el.previewWorkDir.textContent = plan.workDir || '—';
      el.previewWorkDir.title = plan.workDir || '';
      el.previewConfigPath.textContent = plan.configPath || '—';
      el.previewConfigPath.title = plan.configPath || '';
      el.btnOpenOutDir.disabled = !plan.outDir;

      el.commandPreview.textContent = plan.displayCmd || 'Select paths to preview command…';

      el.resumeModeBadge.hidden = !plan.resumable;
      el.btnCleanWorkDir.hidden = !plan.resumable || state.running;

      if (!plan.valid && (exl3Dir || modelPath)) {
        el.validationWarning.textContent = plan.error;
        el.validationWarning.hidden = false;
      } else {
        el.validationWarning.hidden = true;
      }

      if (!state.running) {
        el.btnStart.disabled = !plan.valid;
        el.btnStart.textContent = plan.resumable ? 'Resume Existing Run (-r)' : 'Start Quantization';
      }

      // Scan tmp_work for any previous runs of this repo.
      const runs = await backend.ScanTmpWork(exl3Dir, modelPath, plan.workDir);
      if (seq !== refreshSeq) return;
      renderTmpWorkRuns(runs);

      inspectRecipeIfNeeded();
    } catch (err) {
      appendLog('stderr', `UI refresh error: ${err}`);
    }
  }

  function appendLog(stream, text) {
    const line = document.createElement('div');
    line.className = 'log-line';
    if (stream === 'stderr') line.classList.add('log-stderr');
    else if (stream === 'sys') line.classList.add('log-sys');
    else if (stream === 'ok') line.classList.add('log-ok');
    line.textContent = text;
    el.consoleOutput.appendChild(line);

    // Cap DOM nodes at 4000 lines to keep the UI snappy on long MoE runs.
    while (el.consoleOutput.childElementCount > 4000) {
      el.consoleOutput.removeChild(el.consoleOutput.firstChild);
    }

    if (el.chkAutoScroll.checked) {
      el.consoleOutput.scrollTop = el.consoleOutput.scrollHeight;
    }
  }

  function setRunningUI(running, statusText, statusClass) {
    state.running = running;
    el.runStateIndicator.className = `state-chip ${statusClass}`;
    el.runStateText.textContent = statusText;

    el.exl3Dir.disabled = running;
    el.modelPath.disabled = running;
    el.btnBrowseExl3.disabled = running;
    el.btnBrowseModel.disabled = running;
    el.btnResetDefaults.disabled = running;
    el.btnStart.hidden = running;
    el.btnStop.hidden = !running;

    if (running) {
      state.startedAt = Date.now();
      el.elapsedTimer.hidden = false;
      el.elapsedTimer.textContent = '00:00';
      clearInterval(state.timerInterval);
      state.timerInterval = setInterval(() => {
        const sec = Math.floor((Date.now() - state.startedAt) / 1000);
        const mm = String(Math.floor(sec / 60)).padStart(2, '0');
        const ss = String(sec % 60).padStart(2, '0');
        el.elapsedTimer.textContent = `${mm}:${ss}`;
      }, 1000);
    } else {
      clearInterval(state.timerInterval);
    }

    syncFlagVisualStates();
    if (!running) {
      refreshPlanAndChecks({ loadRepoConfigIfChanged: false });
    }
  }

  async function handleStart() {
    if (state.running) return;
    const exl3Dir = stripQuotes(el.exl3Dir.value);
    const cfg = readConfigFromUI();

    el.consoleOutput.innerHTML = '';
    setRunningUI(true, 'Running', 'state-running');
    try {
      await backend.StartQuantization(exl3Dir, cfg);
      el.configStatusBadge.textContent = 'Config saved';
      el.configStatusBadge.className = 'inline-meta meta-ok';
    } catch (err) {
      appendLog('stderr', `Error: ${err}`);
      setRunningUI(false, 'Error', 'state-error');
    }
  }

  async function handleResumeSpecificWorkDir(workDir, name) {
    if (state.running) return;
    const exl3Dir = stripQuotes(el.exl3Dir.value);
    el.consoleOutput.innerHTML = '';
    appendLog('sys', `Resuming previous run from tmp_work\\${name}...`);
    setRunningUI(true, 'Resuming', 'state-running');
    try {
      await backend.ResumeWorkDir(exl3Dir, workDir);
    } catch (err) {
      appendLog('stderr', `Resume failed: ${err}`);
      setRunningUI(false, 'Error', 'state-error');
    }
  }

  async function handleDeleteWorkDir(workDir, name) {
    if (state.running) return;
    const confirmed = window.confirm(
      `Delete tmp_work folder "${name}"?\n\nThis removes saved checkpoints for that run so you can start fresh.`
    );
    if (!confirmed) return;
    try {
      await backend.DeleteTmpWorkDir(stripQuotes(el.exl3Dir.value), workDir);
      showToast(`Deleted tmp_work\\${name}`);
      await refreshPlanAndChecks({ loadRepoConfigIfChanged: false });
    } catch (err) {
      showToast(`Delete failed: ${err}`);
    }
  }

  async function handleSaveConfig() {
    const exl3Dir = stripQuotes(el.exl3Dir.value);
    const cfg = readConfigFromUI();
    try {
      const savedPath = await backend.SaveRepoConfig(exl3Dir, cfg);
      await backend.SaveAppSettings(exl3Dir, cfg.modelPath);
      el.configStatusBadge.textContent = 'Config saved';
      el.configStatusBadge.className = 'inline-meta meta-ok';
      showToast(`Saved config to ${savedPath}`);
    } catch (err) {
      showToast(`Save failed: ${err}`);
    }
  }

  // Event bindings
  let debounceTimer = null;
  function scheduleRefresh(loadRepoConfigIfChanged = false) {
    clearTimeout(debounceTimer);
    debounceTimer = setTimeout(() => {
      refreshPlanAndChecks({ loadRepoConfigIfChanged });
    }, 140);
  }

  el.exl3Dir.addEventListener('input', () => {
    scheduleRefresh(true);
    backend.SaveAppSettings(stripQuotes(el.exl3Dir.value), stripQuotes(el.modelPath.value)).catch(() => {});
  });

  el.modelPath.addEventListener('input', () => {
    scheduleRefresh(true);
    backend.SaveAppSettings(stripQuotes(el.exl3Dir.value), stripQuotes(el.modelPath.value)).catch(() => {});
  });

  el.btnBrowseExl3.addEventListener('click', async () => {
    const picked = await backend.BrowseDirectory('Select ExLlamaV3 Repository Folder', el.exl3Dir.value);
    if (picked) {
      el.exl3Dir.value = picked;
      await backend.SaveAppSettings(picked, stripQuotes(el.modelPath.value)).catch(() => {});
      await refreshPlanAndChecks({ loadRepoConfigIfChanged: true });
    }
  });

  el.btnBrowseModel.addEventListener('click', async () => {
    const picked = await backend.BrowseDirectory('Select Local Model Repository Folder', el.modelPath.value);
    if (picked) {
      el.modelPath.value = picked;
      await backend.SaveAppSettings(stripQuotes(el.exl3Dir.value), picked).catch(() => {});
      await refreshPlanAndChecks({ loadRepoConfigIfChanged: true });
    }
  });

  el.btnBrowseRecipe.addEventListener('click', async () => {
    const picked = await backend.BrowseFile(
      'Select Per-Tensor Bitrate Recipe (YAML)',
      flagEls.recipe.input.value || el.exl3Dir.value,
      'YAML Recipe (*.yaml;*.yml)',
      '*.yaml;*.yml'
    );
    if (picked) {
      flagEls.recipe.toggle.checked = true;
      flagEls.recipe.input.value = picked;
      await refreshPlanAndChecks({ loadRepoConfigIfChanged: false });
    }
  });

  el.btnBrowseNgram.addEventListener('click', async () => {
    const picked = await backend.BrowseFile(
      'Select Pre-Quantized N-gram Table',
      flagEls.ngramFile.input.value || el.exl3Dir.value,
      'Safetensors (*.safetensors)',
      '*.safetensors'
    );
    if (picked) {
      flagEls.ngramFile.toggle.checked = true;
      flagEls.ngramFile.input.value = picked;
      await refreshPlanAndChecks({ loadRepoConfigIfChanged: false });
    }
  });

  el.btnBrowseCalData.addEventListener('click', async () => {
    const picked = await backend.BrowseFile(
      'Select Calibration Data (.safetensors)',
      flagEls.calData.input.value || el.exl3Dir.value,
      'Safetensors (*.safetensors)',
      '*.safetensors'
    );
    if (picked) {
      flagEls.calData.toggle.checked = true;
      flagEls.calData.input.value = picked;
      await refreshPlanAndChecks({ loadRepoConfigIfChanged: false });
    }
  });

  for (const key of flagKeys) {
    const fe = flagEls[key];
    fe.toggle.addEventListener('change', () => {
      refreshPlanAndChecks({ loadRepoConfigIfChanged: false });
    });
    if (fe.input) {
      fe.input.addEventListener('input', () => {
        // Auto-enable file toggles when user pastes a file path directly.
        if ((key === 'recipe' || key === 'ngramFile' || key === 'calData') && stripQuotes(fe.input.value) !== '') {
          fe.toggle.checked = true;
        }
        syncFlagVisualStates();
        scheduleRefresh(false);
      });
      fe.input.addEventListener('change', () => {
        refreshPlanAndChecks({ loadRepoConfigIfChanged: false });
      });
    }
  }

  el.btnSaveConfig.addEventListener('click', handleSaveConfig);

  el.btnResetDefaults.addEventListener('click', () => {
    applyConfigToUI(defaultConfig(), true);
    el.recipeParsedNote.hidden = true;
    refreshPlanAndChecks({ loadRepoConfigIfChanged: false });
    showToast('Reset flags to defaults');
  });

  el.btnRefreshWork.addEventListener('click', () => {
    refreshPlanAndChecks({ loadRepoConfigIfChanged: false });
    showToast('Refreshed tmp_work');
  });

  el.btnStart.addEventListener('click', handleStart);

  el.btnStop.addEventListener('click', async () => {
    try {
      await backend.StopQuantization();
    } catch (err) {
      appendLog('stderr', `Failed to stop process: ${err}`);
    }
  });

  el.btnOpenOutDir.addEventListener('click', async () => {
    if (!state.lastPlan || !state.lastPlan.outDir) return;
    try {
      await backend.OpenFolder(state.lastPlan.outDir);
    } catch (err) {
      showToast('Output folder does not exist yet.');
    }
  });

  el.btnCleanWorkDir.addEventListener('click', () => {
    if (!state.lastPlan || !state.lastPlan.workDir) return;
    const name = extractModelNameJS(state.lastPlan.workDir);
    handleDeleteWorkDir(state.lastPlan.workDir, name);
  });

  el.btnCopyCmd.addEventListener('click', async () => {
    const cmd = el.commandPreview.textContent || '';
    if (!cmd) return;
    try {
      await navigator.clipboard.writeText(cmd);
      showToast('Command copied');
    } catch {
      showToast('Copy failed');
    }
  });

  el.btnCopyLog.addEventListener('click', async () => {
    const text = el.consoleOutput.innerText || '';
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      showToast('Log copied');
    } catch {
      showToast('Copy failed');
    }
  });

  el.btnClearLog.addEventListener('click', () => {
    el.consoleOutput.innerHTML = '';
  });

  // Subscribe to Wails runtime events for live stdout/stderr & job status
  if (window.runtime && typeof window.runtime.EventsOn === 'function') {
    window.runtime.EventsOn('quant:log', (ev) => {
      if (ev && typeof ev.text === 'string') {
        appendLog(ev.stream || 'stdout', ev.text);
      }
    });

    window.runtime.EventsOn('quant:status', (ev) => {
      if (!ev) return;
      if (ev.running) {
        setRunningUI(true, ev.message || 'Running', 'state-running');
      } else if (ev.exitCode === 0) {
        setRunningUI(false, 'Completed', 'state-success');
        showToast('Quantization completed!');
      } else if (ev.message === 'Stopped') {
        setRunningUI(false, 'Stopped', 'state-idle');
      } else {
        setRunningUI(false, ev.message || 'Failed', 'state-error');
      }
    });
  }

  // Initial load
  (async function init() {
    applyConfigToUI(defaultConfig(), true);
    try {
      const settings = await backend.GetAppSettings();
      if (settings.lastExl3Dir) el.exl3Dir.value = settings.lastExl3Dir;
      if (settings.lastModelPath) el.modelPath.value = settings.lastModelPath;
    } catch {
      // Ignore startup settings error
    }
    await refreshPlanAndChecks({ loadRepoConfigIfChanged: true });
  })();
})();
