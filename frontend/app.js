(() => {
  'use strict';

  const backend = window.go && window.go.main && window.go.main.App;

  const stripQuotes = (s) => (s || '').trim().replace(/^["']+|["']+$/g, '').trim();
  const extractModelName = (raw) => {
    const clean = stripQuotes(raw).replace(/[\\/]+$/, '');
    if (!clean) return '';
    const parts = clean.split(/[\\/]/);
    return parts[parts.length - 1] || '';
  };

  function defaultConfig() {
    return {
      modelPath: '',
      modelName: '',
      outputDir: '',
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

  const $ = (id) => document.getElementById(id);
  const el = {
    exl3Dir: $('exl3Dir'),
    modelPath: $('modelPath'),
    outputDir: $('outputDir'),
    btnBrowseExl3: $('btnBrowseExl3'),
    btnBrowseModel: $('btnBrowseModel'),
    btnBrowseOutput: $('btnBrowseOutput'),
    exl3Validation: $('exl3Validation'),
    modelValidation: $('modelValidation'),
    configStatusBadge: $('configStatusBadge'),
    tmpWorkBanner: $('tmpWorkBanner'),
    tmpWorkHeadline: $('tmpWorkHeadline'),
    tmpWorkList: $('tmpWorkList'),
    btnRefreshWork: $('btnRefreshWork'),
    recipeParsedNote: $('recipeParsedNote'),
    hqStateLabel: $('hqStateLabel'),
    btnBrowseRecipe: $('btnBrowseRecipe'),
    btnBrowseNgram: $('btnBrowseNgram'),
    btnBrowseCalData: $('btnBrowseCalData'),
    btnSaveConfig: $('btnSaveConfig'),
    btnResetDefaults: $('btnResetDefaults'),
    resumeModeBadge: $('resumeModeBadge'),
    previewOutDir: $('previewOutDir'),
    previewWorkDir: $('previewWorkDir'),
    previewConfigPath: $('previewConfigPath'),
    btnOpenOutDir: $('btnOpenOutDir'),
    btnCleanWorkDir: $('btnCleanWorkDir'),
    commandPreview: $('commandPreview'),
    btnCopyCmd: $('btnCopyCmd'),
    validationWarning: $('validationWarning'),
    btnStart: $('btnStart'),
    btnStop: $('btnStop'),
    runStateIndicator: $('runStateIndicator'),
    runStateText: $('runStateText'),
    elapsedTimer: $('elapsedTimer'),
    consoleOutput: $('consoleOutput'),
    chkAutoScroll: $('chkAutoScroll'),
    btnCopyLog: $('btnCopyLog'),
    btnClearLog: $('btnClearLog'),
    toast: $('toast'),
  };

  const flagKeys = [
    'recipe', 'bpw', 'shardSize', 'headBits', 'mtpBits',
    'visionBits', 'ngramBits', 'ngramFile', 'embedBits', 'hq', 'calData',
  ];
  const fileFlagKeys = new Set(['recipe', 'ngramFile', 'calData']);

  const flagEls = Object.fromEntries(
    flagKeys.map((key) => [
      key,
      {
        row: document.querySelector(`.flag-row[data-flag="${key}"]`),
        toggle: $(`toggle_${key}`),
        input: $(`val_${key}`),
        overrideTag: $(`override_${key}`),
      },
    ])
  );

  const state = {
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
    state.toastTimeout = setTimeout(() => { el.toast.hidden = true; }, 2800);
  }

  function readConfigFromUI() {
    const cfg = defaultConfig();
    cfg.modelPath = stripQuotes(el.modelPath.value);
    cfg.modelName = extractModelName(cfg.modelPath);
    cfg.outputDir = stripQuotes(el.outputDir.value);
    for (const key of flagKeys) {
      const fe = flagEls[key];
      cfg[key] = { enabled: !!fe.toggle.checked, value: fe.input ? stripQuotes(fe.input.value) : '' };
    }
    return cfg;
  }

  function applyConfigToUI(cfg) {
    const defs = defaultConfig();
    el.outputDir.value = cfg.outputDir || '';
    for (const key of flagKeys) {
      const fe = flagEls[key];
      const item = cfg[key] || defs[key];
      fe.toggle.checked = !!item.enabled;
      if (fe.input && item.value !== undefined) fe.input.value = item.value;
    }
    syncFlagVisualStates();
  }

  const isRecipeActive = () => flagEls.recipe.toggle.checked && stripQuotes(flagEls.recipe.input.value) !== '';
  const isNgramFileActive = () => flagEls.ngramFile.toggle.checked && stripQuotes(flagEls.ngramFile.input.value) !== '';

  function setRowOverridden(key, overridden) {
    const fe = flagEls[key];
    fe.row.classList.toggle('is-overridden', overridden);
    fe.toggle.disabled = overridden || state.running;
    if (fe.input) fe.input.disabled = overridden || state.running || !fe.toggle.checked;
    if (fe.overrideTag) fe.overrideTag.hidden = !overridden;
  }

  function syncFlagVisualStates() {
    const recipeActive = isRecipeActive();
    const ngfActive = isNgramFileActive();

    for (const key of flagKeys) {
      const fe = flagEls[key];
      const isOn = fe.toggle.checked;
      fe.row.classList.toggle('is-off', !isOn);
      fe.toggle.disabled = state.running;
      if (fe.input) fe.input.disabled = state.running || !isOn;
    }

    el.btnBrowseRecipe.disabled = state.running;
    el.btnBrowseNgram.disabled = state.running;
    el.btnBrowseCalData.disabled = state.running;

    setRowOverridden('bpw', recipeActive);
    setRowOverridden('headBits', recipeActive);
    setRowOverridden('hq', recipeActive);
    setRowOverridden('ngramBits', ngfActive);

    el.hqStateLabel.textContent = recipeActive
      ? 'Ignored by recipe'
      : flagEls.hq.toggle.checked
        ? 'Enabled (-hq)'
        : 'Disabled';
  }

  const escapeHTML = (s) =>
    String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

  function renderExl3Validation(v) {
    if (!v.exl3Dir) {
      el.exl3Validation.innerHTML =
        '<span class="check-item check-neutral">Select your ExLlamaV3 folder to validate environment</span>';
      return;
    }
    const chips = [
      v.convertPyExists
        ? '<span class="check-item check-ok">✓ convert.py</span>'
        : '<span class="check-item check-err">✕ convert.py missing</span>',
      v.pythonExists
        ? '<span class="check-item check-ok">✓ .venv python</span>'
        : '<span class="check-item check-err">✕ .venv\\Scripts\\python.exe missing</span>',
    ];
    if (!v.valid && v.error) chips.push(`<span class="check-item check-warn">${escapeHTML(v.error)}</span>`);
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
    el.modelValidation.innerHTML = [
      `<span class="check-item check-ok">Model: <code>${escapeHTML(v.modelName)}</code></span>`,
      v.hasConfigJson
        ? '<span class="check-item check-ok">✓ config.json</span>'
        : '<span class="check-item check-warn">! config.json not found</span>',
      v.safetensorCount > 0
        ? `<span class="check-item check-ok">✓ ${v.safetensorCount} safetensors</span>`
        : '<span class="check-item check-warn">! No .safetensors in root</span>',
    ].join('');
  }

  function renderRecipeInfo(info) {
    if (!isRecipeActive() || !info || !info.path) {
      el.recipeParsedNote.hidden = true;
      return;
    }
    if (!info.exists) {
      el.recipeParsedNote.textContent = info.error || 'Recipe file not found.';
      el.recipeParsedNote.style.color = 'var(--err)';
      el.recipeParsedNote.hidden = false;
      return;
    }
    const notes = [];
    if (info.targetBpw) notes.push(`target_bpw: ${info.targetBpw}`);
    if (info.headBits) notes.push(`head_bits: ${info.headBits}`);
    el.recipeParsedNote.textContent = notes.length ? `Detected in YAML — ${notes.join(', ')}` : 'Valid YAML file found.';
    el.recipeParsedNote.style.color = 'var(--ok)';
    el.recipeParsedNote.hidden = false;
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
      info.append(nameRow, metaRow);

      const actions = document.createElement('div');
      actions.className = 'work-item-actions';

      if (run.resumable) {
        const btnResume = document.createElement('button');
        btnResume.type = 'button';
        btnResume.className = 'btn btn-xs btn-primary';
        btnResume.textContent = 'Resume (-r)';
        btnResume.disabled = state.running;
        btnResume.addEventListener('click', () => handleResumeWorkDir(run.path, run.name));
        actions.appendChild(btnResume);
      }

      const btnDel = document.createElement('button');
      btnDel.type = 'button';
      btnDel.className = 'btn btn-xs btn-danger-ghost';
      btnDel.textContent = 'Delete';
      btnDel.disabled = state.running;
      btnDel.addEventListener('click', () => handleDeleteWorkDir(run.path, run.name));
      actions.appendChild(btnDel);

      item.append(info, actions);
      el.tmpWorkList.appendChild(item);
    }
  }

  let refreshSeq = 0;
  async function refreshState({ loadRepoConfig = false, saveSettings = false } = {}) {
    syncFlagVisualStates();
    if (!backend) return;

    const seq = ++refreshSeq;
    const exl3Dir = stripQuotes(el.exl3Dir.value);
    const modelPath = stripQuotes(el.modelPath.value);
    const cleanExl3 = exl3Dir.replace(/[\\/]+$/, '');
    el.outputDir.placeholder = cleanExl3 ? `Default: ${cleanExl3}\\quants` : 'Default: <exl3>\\quants';

    if (saveSettings) {
      backend.SaveAppSettings(exl3Dir, modelPath).catch(() => {});
    }

    const repoKey = `${exl3Dir.toLowerCase()}|${extractModelName(modelPath).toLowerCase()}`;
    if (loadRepoConfig && exl3Dir && modelPath && repoKey !== state.lastLoadedRepoKey) {
      state.lastLoadedRepoKey = repoKey;
      try {
        const loaded = await backend.LoadRepoConfig(exl3Dir, modelPath);
        if (seq !== refreshSeq) return;
        if (loaded.found) {
          applyConfigToUI(loaded.config);
          el.configStatusBadge.textContent = `Loaded saved config (${loaded.config.updatedAt ? loaded.config.updatedAt.slice(0, 10) : 'saved'})`;
          el.configStatusBadge.className = 'inline-meta meta-ok';
          showToast(`Loaded saved config for ${extractModelName(modelPath)}`);
        } else {
          el.configStatusBadge.textContent = 'No saved config yet (will auto-save on run)';
          el.configStatusBadge.className = 'inline-meta';
        }
      } catch {
        el.configStatusBadge.textContent = 'Could not read saved config';
        el.configStatusBadge.className = 'inline-meta';
      }
    }

    try {
      const res = await backend.Evaluate(exl3Dir, readConfigFromUI());
      if (seq !== refreshSeq) return;

      renderExl3Validation(res.exl3);
      renderModelValidation(res.model);
      renderRecipeInfo(res.recipe);
      renderTmpWorkRuns(res.tmpWork);

      const plan = res.plan;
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
    } catch (err) {
      appendLog('stderr', `UI refresh error: ${err}`, false);
    }
  }

  function appendLog(stream, text, replace) {
    const last = el.consoleOutput.lastElementChild;
    if (replace && last && last.dataset.stream === stream) {
      last.textContent = text;
    } else {
      const line = document.createElement('div');
      line.className = 'log-line' + (stream === 'stderr' ? ' log-stderr' : stream === 'sys' ? ' log-sys' : '');
      line.dataset.stream = stream;
      line.textContent = text;
      el.consoleOutput.appendChild(line);
      while (el.consoleOutput.childElementCount > 4000) {
        el.consoleOutput.removeChild(el.consoleOutput.firstChild);
      }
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
    el.outputDir.disabled = running;
    el.btnBrowseExl3.disabled = running;
    el.btnBrowseModel.disabled = running;
    el.btnBrowseOutput.disabled = running;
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
        el.elapsedTimer.textContent = `${String(Math.floor(sec / 60)).padStart(2, '0')}:${String(sec % 60).padStart(2, '0')}`;
      }, 1000);
    } else {
      clearInterval(state.timerInterval);
    }

    syncFlagVisualStates();
    if (!running) refreshState();
  }

  async function handleStart() {
    if (state.running || !backend) return;
    el.consoleOutput.innerHTML = '';
    setRunningUI(true, 'Running', 'state-running');
    try {
      await backend.StartQuantization(stripQuotes(el.exl3Dir.value), readConfigFromUI());
      el.configStatusBadge.textContent = 'Config saved';
      el.configStatusBadge.className = 'inline-meta meta-ok';
    } catch (err) {
      appendLog('stderr', `Error: ${err}`, false);
      setRunningUI(false, 'Error', 'state-error');
    }
  }

  async function handleResumeWorkDir(workDir, name) {
    if (state.running || !backend) return;
    el.consoleOutput.innerHTML = '';
    appendLog('sys', `Resuming previous run from tmp_work\\${name}...`, false);
    setRunningUI(true, 'Resuming', 'state-running');
    try {
      await backend.ResumeWorkDir(stripQuotes(el.exl3Dir.value), workDir);
    } catch (err) {
      appendLog('stderr', `Resume failed: ${err}`, false);
      setRunningUI(false, 'Error', 'state-error');
    }
  }

  async function handleDeleteWorkDir(workDir, name) {
    if (state.running || !backend) return;
    if (!window.confirm(`Delete tmp_work folder "${name}"?\n\nThis removes saved checkpoints for that run so you can start fresh.`)) {
      return;
    }
    try {
      await backend.DeleteTmpWorkDir(stripQuotes(el.exl3Dir.value), workDir);
      showToast(`Deleted tmp_work\\${name}`);
      await refreshState();
    } catch (err) {
      showToast(`Delete failed: ${err}`);
    }
  }

  // --- Event wiring ---
  let debounceTimer = null;
  function scheduleRefresh(opts = {}) {
    clearTimeout(debounceTimer);
    debounceTimer = setTimeout(() => refreshState(opts), 140);
  }

  const bindDirPicker = (btn, inputEl, title) => {
    btn.addEventListener('click', async () => {
      if (!backend) return;
      const picked = await backend.BrowseDirectory(title, inputEl.value);
      if (picked) {
        inputEl.value = picked;
        await refreshState({ loadRepoConfig: true, saveSettings: true });
      }
    });
  };

  const bindFilePicker = (btn, key, title, filterName, filterPattern) => {
    btn.addEventListener('click', async () => {
      if (!backend) return;
      const fe = flagEls[key];
      const picked = await backend.BrowseFile(title, fe.input.value || el.exl3Dir.value, filterName, filterPattern);
      if (picked) {
        fe.toggle.checked = true;
        fe.input.value = picked;
        await refreshState();
      }
    });
  };

  el.exl3Dir.addEventListener('input', () => {
    const clean = stripQuotes(el.exl3Dir.value).replace(/[\\/]+$/, '');
    el.outputDir.placeholder = clean ? `Default: ${clean}\\quants` : 'Default: <exl3>\\quants';
    scheduleRefresh({ loadRepoConfig: true, saveSettings: true });
  });
  el.modelPath.addEventListener('input', () => scheduleRefresh({ loadRepoConfig: true, saveSettings: true }));
  el.outputDir.addEventListener('input', () => scheduleRefresh());

  bindDirPicker(el.btnBrowseExl3, el.exl3Dir, 'Select ExLlamaV3 Repository Folder');
  bindDirPicker(el.btnBrowseModel, el.modelPath, 'Select Local Model Repository Folder');
  el.btnBrowseOutput.addEventListener('click', async () => {
    if (!backend) return;
    const picked = await backend.BrowseDirectory('Select Output Location', el.outputDir.value || el.exl3Dir.value);
    if (picked) {
      el.outputDir.value = picked;
      await refreshState();
    }
  });
  bindFilePicker(el.btnBrowseRecipe, 'recipe', 'Select Per-Tensor Bitrate Recipe (YAML)', 'YAML Recipe (*.yaml;*.yml)', '*.yaml;*.yml');
  bindFilePicker(el.btnBrowseNgram, 'ngramFile', 'Select Pre-Quantized N-gram Table', 'Safetensors (*.safetensors)', '*.safetensors');
  bindFilePicker(el.btnBrowseCalData, 'calData', 'Select Calibration Data (.safetensors)', 'Safetensors (*.safetensors)', '*.safetensors');

  for (const key of flagKeys) {
    const fe = flagEls[key];
    fe.toggle.addEventListener('change', () => refreshState());
    if (fe.input) {
      fe.input.addEventListener('input', () => {
        if (fileFlagKeys.has(key) && stripQuotes(fe.input.value) !== '') fe.toggle.checked = true;
        syncFlagVisualStates();
        scheduleRefresh();
      });
      fe.input.addEventListener('change', () => refreshState());
    }
  }

  el.btnSaveConfig.addEventListener('click', async () => {
    if (!backend) return;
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
  });

  el.btnResetDefaults.addEventListener('click', () => {
    applyConfigToUI(defaultConfig());
    el.recipeParsedNote.hidden = true;
    refreshState();
    showToast('Reset flags to defaults');
  });

  el.btnRefreshWork.addEventListener('click', () => {
    refreshState();
    showToast('Refreshed tmp_work');
  });

  el.btnStart.addEventListener('click', handleStart);
  el.btnStop.addEventListener('click', async () => {
    if (!backend) return;
    try { await backend.StopQuantization(); }
    catch (err) { appendLog('stderr', `Failed to stop process: ${err}`, false); }
  });

  el.btnOpenOutDir.addEventListener('click', async () => {
    if (!backend || !state.lastPlan?.outDir) return;
    try { await backend.OpenFolder(state.lastPlan.outDir); }
    catch { showToast('Output folder does not exist yet.'); }
  });

  el.btnCleanWorkDir.addEventListener('click', () => {
    if (!state.lastPlan?.workDir) return;
    handleDeleteWorkDir(state.lastPlan.workDir, extractModelName(state.lastPlan.workDir));
  });

  const copyText = async (text, okMsg) => {
    if (!text) return;
    try { await navigator.clipboard.writeText(text); showToast(okMsg); }
    catch { showToast('Copy failed'); }
  };
  el.btnCopyCmd.addEventListener('click', () => copyText(el.commandPreview.textContent, 'Command copied'));
  el.btnCopyLog.addEventListener('click', () => copyText(el.consoleOutput.innerText, 'Log copied'));
  el.btnClearLog.addEventListener('click', () => { el.consoleOutput.innerHTML = ''; });

  if (window.runtime && typeof window.runtime.EventsOn === 'function') {
    window.runtime.EventsOn('quant:log', (ev) => {
      if (ev && typeof ev.text === 'string') appendLog(ev.stream || 'stdout', ev.text, !!ev.replace);
    });
    window.runtime.EventsOn('quant:status', (ev) => {
      if (!ev) return;
      if (ev.running) setRunningUI(true, ev.message || 'Running', 'state-running');
      else if (ev.exitCode === 0) { setRunningUI(false, 'Completed', 'state-success'); showToast('Quantization completed!'); }
      else if (ev.message === 'Stopped') setRunningUI(false, 'Stopped', 'state-idle');
      else setRunningUI(false, ev.message || 'Failed', 'state-error');
    });
  }

  (async function init() {
    applyConfigToUI(defaultConfig());
    if (backend) {
      try {
        const s = await backend.GetAppSettings();
        if (s.lastExl3Dir) el.exl3Dir.value = s.lastExl3Dir;
        if (s.lastModelPath) el.modelPath.value = s.lastModelPath;
      } catch {}
    }
    await refreshState({ loadRepoConfig: true });
  })();
})();
