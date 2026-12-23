(() => {
  'use strict';

  const SVG_NS = 'http://www.w3.org/2000/svg';
  const STORAGE_KEY = 'gitspend_lang';
  const LANGS = ['en', 'zh', 'tr', 'de', 'fr'];
  const LANG_LOCALES = {
    en: 'en-US',
    zh: 'zh-CN',
    tr: 'tr-TR',
    de: 'de-DE',
    fr: 'fr-FR',
  };
  const LANG_NAMES = {
    en: 'English',
    zh: '简体中文',
    tr: 'Türkçe',
    de: 'Deutsch',
    fr: 'Français',
  };
  const SAFE_I18N_ATTRS = new Set(['aria-label', 'title', 'placeholder', 'alt', 'content']);
  const UNATTRIBUTED = 'unattributed';
  const UNKNOWN_BRANCH = '(unknown)';

  const EN_FALLBACK = {
    'page.title': 'gitspend — Local AI Spend',
    'page.title_demo': 'AI Coding Cost Dashboard Demo | gitspend',
    'a11y.language': 'Language',
    'a11y.filters': 'Dashboard filters',
    'a11y.agent_filter': 'Filter by agent',
    'a11y.repo_filter': 'Filter by repository',
    'a11y.search': 'Search sessions and signals',
    'a11y.summary': 'Summary metrics',
    'a11y.daily_chart': 'Daily spend and waste chart',
    'a11y.severity_filter': 'Filter waste by severity',
    'a11y.close_inspector': 'Close inspector',
    'a11y.demo_controls': 'Demo controls',
    'a11y.demo_nav': 'Demo links',
    'a11y.clear_date': 'Clear date filter',
    'a11y.clear_branch': 'Clear branch filter',
    'a11y.export_json': 'Download filtered JSON snapshot',
    'a11y.copy_md': 'Copy PR Markdown for current view',
    'chip.loading': 'Loading',
    'chip.local': 'Local · metadata-only',
    'chip.demo': 'Demo data',
    'chip.pro': 'Pro',
    'chip.free': 'Free',
    'chip.window_days': 'Last {days}d',
    'chip.window_all': 'All history',
    'meta.loading': 'Loading sessions…',
    'meta.snapshot': 'Snapshot {time}',
    'btn.export_json': 'Export JSON',
    'btn.copy_md': 'Copy PR Markdown',
    'btn.copied': 'Copied',
    'btn.copied_md': 'Copied Markdown',
    'btn.copy_failed': 'Copy failed',
    'btn.copy_pr': 'Copy PR',
    'btn.retry': 'Retry',
    'btn.reset': 'Reset',
    'btn.close': 'Close',
    'btn.filter_repo': 'Filter repo',
    'btn.clear_repo': 'Clear repo',
    'btn.inspect': 'Inspect',
    'btn.show_preview': 'Show preview',
    'btn.hide_preview': 'Hide preview',
    'btn.show_more': 'Show +{count}',
    'btn.show_all': 'Show all {count}',
    'btn.show_top': 'Show top {count}',
    'error.load_default': 'Unable to load local sessions.',
    'error.load': 'Failed to load sessions: {reason}',
    'error.unreachable': 'server unreachable',
    'error.invalid_demo': 'invalid demo payload',
    'empty.title': 'No sessions found in this window.',
    'empty.hint': 'Run {cmd} to include older logs. Scanned: ~/.claude, ~/.codex, ~/.local/share/opencode, ~/.gemini.',
    'filter.all': 'All',
    'filter.all_repos': 'All repositories',
    'filter.search_placeholder': 'Search repo, branch, model…',
    'filter.waste_only': 'Waste only',
    'filter.day_chip': 'Day: {date} ×',
    'filter.branch_chip': 'Branch: {branch} ×',
    'scope.one': '{count} session',
    'scope.other': '{count} sessions',
    'scope.filtered': '{shown} / {total}',
    'kpi.spend': 'Total spend',
    'kpi.waste': 'Est. waste',
    'kpi.waste_sub': '{pct} of spend',
    'kpi.cache': 'Cache hit',
    'kpi.cache_sub': '{tokens} cached read',
    'kpi.cost_loc': '$/100 LOC',
    'kpi.loc_sub': '{loc} LOC',
    'kpi.no_loc': 'No diff lines',
    'kpi.flagged': 'Flagged',
    'kpi.flagged_none': 'None',
    'kpi.flagged_high': '{count} high',
    'kpi.flagged_zero_high': '0 high',
    'kpi.loading': 'Loading…',
    'kpi.unavailable': 'Unavailable',
    'chart.title': 'Daily spend',
    'chart.note': 'Click a bar to filter by day.',
    'chart.legend_base': 'Base',
    'chart.legend_waste': 'Waste',
    'chart.empty': 'No daily activity in this scope.',
    'chart.bar_aria': '{date}: {spend} spend, {waste} waste, {sessions}',
    'chart.tip_spend': 'Spend',
    'chart.tip_waste': 'Est. waste',
    'chart.tip_sessions': 'Sessions',
    'chart.tip_lines': 'Lines',
    'agents.title': 'By agent',
    'agents.note': 'Click a row to filter.',
    'agents.empty': 'No agent activity in this scope.',
    'col.agent': 'Agent',
    'col.sess': 'Sess',
    'col.spend': 'Spend',
    'col.share': 'Share',
    'col.waste': 'Waste',
    'col.repo': 'Repo',
    'col.branch': 'Branch',
    'col.lines': 'Lines +/-',
    'col.cost_loc': '$/100 LOC',
    'col.pr': 'PR',
    'col.time': 'Time',
    'col.model': 'Model',
    'col.tokens': 'Tokens',
    'col.status': 'Status',
    'col.input': 'Input',
    'col.cache_read': 'Cache read',
    'col.output': 'Output',
    'review.title': 'Branch review',
    'review.title_pr': 'PR review',
    'review.scope': 'Select a branch, or run {cmd} for a PR.',
    'review.scope_pr': '{repo} · {head} → {base} · {lines} lines changed. Spend reflects active filters.',
    'review.select_label': 'Repo and branch',
    'review.loading_opt': 'Loading…',
    'review.loading_empty': 'Loading branch totals…',
    'review.none_opt': 'No branches',
    'review.none_empty': 'No named branches match active filters.',
    'review.unavail_opt': 'Unavailable',
    'review.unavail_empty': 'Branch totals unavailable. Retry loading.',
    'review.spend': 'Spend',
    'review.sessions': 'Sessions',
    'review.waste': 'Est. waste',
    'review.preview_title': 'Statement preview',
    'review.preview_note': 'Watermarked draft. Final exports require Pro.',
    'review.export_pro': 'Draft only. Use the CLI to export a final statement.',
    'review.budget_pro': 'Simulation only. Use the CLI to enforce a daily limit.',
    'review.commands': 'CLI examples',
    'review.command_scope': 'All local repositories, last 30 days. These examples ignore dashboard filters and use a separate $25 daily limit.',
    'btn.copy_export': 'Copy export',
    'btn.copy_guard': 'Copy guard',
    'review.preview_mark': 'PREVIEW · NOT FOR CLIENT USE',
    'review.preview_heading': 'AI spend statement',
    'review.preview_spend': 'Total spend',
    'review.preview_waste': 'Est. waste included',
    'review.preview_sessions': 'Sessions',
    'review.preview_markup': 'Optional markup (10%)',
    'review.preview_total': 'Sample total',
    'review.budget_title': 'Budget check',
    'review.budget_note': 'Simulated only. Enforce limits in CLI with Pro.',
    'review.budget_label': 'Limit (USD)',
    'review.budget_placeholder': '25',
    'review.budget_invalid': 'Enter at least $0.01.',
    'review.budget_prompt': 'Enter a limit to compare against spend.',
    'review.budget_exact': 'At limit.',
    'review.budget_under': '{amount} under limit.',
    'review.budget_over': '{amount} over limit.',
    'review.budget_tiny': 'less than $0.0001',
    'review.note_empty': 'No matching sessions in this selection.',
    'review.note_zero': '$0.00 recorded spend. Check pricing for unpriced models.',
    'review.note_clean': '$0.00 flagged waste out of {spend}.',
    'review.note_waste': '{waste} of {spend} ({pct}) flagged as waste.',
    'waste.title': 'Waste',
    'waste.note_default': 'Error loops, zero-diff spins, cache misses, compaction churn.',
    'waste.note_summary': '{count} flagged · {amount} est. waste',
    'waste.empty_filtered': 'No waste signals match active filters.',
    'waste.empty_clean': 'No waste signals in this window.',
    'waste.empty_none': 'No sessions scanned.',
    'waste.card_spend': 'Spend {amount}',
    'waste.card_waste': 'Waste {amount} ({pct})',
    'waste.showing': 'Showing {shown} of {total}',
    'waste.showing_all': 'Showing all {total}',
    'sev.high': 'High',
    'sev.medium': 'Medium',
    'sev.low': 'Low',
    'sev.clean': 'Clean',
    'sev.pill_count': '{label} ({count})',
    'sig.error_loop.title': 'Tool error loop',
    'sig.error_loop.detail': '{errors} tool errors ({streak} max consecutive)',
    'sig.error_loop.tip': 'Stop after 3 failed retries, inspect output manually, or pass a narrower repro command.',
    'sig.zero_diff_burn.title': 'Zero-diff spin',
    'sig.zero_diff_burn.detail': '{spend} spent across {turns} turns, 0 lines changed',
    'sig.zero_diff_burn.tip': 'Point to exact files or symbols, or start a fresh session.',
    'sig.low_cache_hit.title': 'Cache tax',
    'sig.low_cache_hit.detail': '{pct} cache hit across {tokens} input tokens',
    'sig.low_cache_hit.tip': 'Keep system and tool definitions steady and avoid long idle gaps past cache TTL.',
    'sig.compaction_churn.title': 'Compaction churn',
    'sig.compaction_churn.detail': '{compactions} compactions, {aborts} aborted turns',
    'sig.compaction_churn.tip': 'Split large tasks into scoped sessions per milestone.',
    'branches.title': 'Branches',
    'branches.note': 'Click a row to filter.',
    'branches.empty': 'No branches match active filters.',
    'branches.count_one': '{count} branch',
    'branches.count_other': '{count} branches',
    'branches.count_partial': '{shown} of {total}',
    'sessions.title': 'Sessions',
    'sessions.note': 'Select a row for details.',
    'sessions.empty': 'No sessions match active filters.',
    'sessions.count_partial': '{shown} of {total}',
    'dialog.title': 'Session',
    'dialog.spend': 'Spend',
    'dialog.waste': 'Est. waste',
    'dialog.cache': 'Cache hit',
    'dialog.diff': 'Diff',
    'dialog.diff_files': '{loc} ({files}f)',
    'dialog.turns_errors': 'Turns / errors',
    'dialog.turns_val': '{turns} / {errors} (max {streak})',
    'dialog.compactions': 'Compactions',
    'dialog.comp_val': '{compactions} comp · {aborts} abort',
    'dialog.signals': 'Waste signals',
    'dialog.models': 'Models',
    'source.reported': 'reported',
    'source.estimated': 'estimated',
    'source.free': 'free',
    'source.unknown': 'unknown',
    'label.unattributed': 'unattributed',
    'label.unknown_branch': '(unknown)',
    'unit.dur_s': '{s}s',
    'unit.dur_ms': '{m}m {s}s',
    'unit.dur_hm': '{h}h {m}m',
    'live.copied': '{label}.',
    'live.exported': 'Exported JSON snapshot.',
    'live.lang_changed': 'Language: {lang}',
    'demo.title': 'Demo',
    'demo.link_budget': 'Branch budget',
    'demo.link_daily': 'Daily spend',
    'demo.link_back': '← gitspend',
    'demo.plan_label': 'Plan',
    'demo.plan_free_opt': 'Free · Core',
    'demo.plan_monthly_opt': 'Pro · $9/mo',
    'demo.plan_once_opt': 'Pro · $29 once',
    'demo.plan_free_desc': 'Synthetic 30-day dataset. Core includes scanning, attribution, waste, and dashboard.',
    'demo.plan_monthly_desc': 'Simulated Pro ($9/mo). Adds final exports, CI guard, and Claude Code hook.',
    'demo.plan_once_desc': 'Simulated Pro ($29 once). Adds final exports, CI guard, and Claude Code hook.',
  };

  const DEMO_PLAN_KEYS = {
    free: ['chip.free', 'demo.plan_free_desc', false],
    monthly: ['demo.plan_monthly_opt', 'demo.plan_monthly_desc', true],
    once: ['demo.plan_once_opt', 'demo.plan_once_desc', true],
  };

  const demoData = document.getElementById('dashboard-demo-data');
  const demoPlan = document.getElementById('demo-plan-mode');
  const demoPlanDetails = document.getElementById('demo-plan-details');
  const copyTimers = new WeakMap();
  const activeCopyButtons = new Set();

  const state = {
    lang: 'en',
    summary: null,
    sessions: [],
    filteredSessions: [],
    demoDaily: null,
    proActive: false,
    loadSeq: 0,
    loadController: null,
    loadErrorKey: null,
    loadErrorReason: '',
    demoInitialized: false,
    agent: '',
    repo: '',
    repoKey: '',
    branch: '',
    date: '',
    severity: '',
    wasteOnly: false,
    q: '',
    repoSort: { col: 'spend', dir: -1 },
    sessSort: { col: 'time', dir: -1 },
    wasteLimit: 6,
    reposLimit: 12,
    sessionsLimit: 15,
    reviewBranches: [],
    reviewBranch: null,
    reviewPreference: null,
    activeSession: null,
  };

  const els = {
    shell: document.querySelector('.app-shell'),
    windowPill: document.getElementById('window-pill'),
    planBadge: document.getElementById('plan-badge'),
    metaUpdated: document.getElementById('meta-updated'),
    langSelect: document.getElementById('lang-select'),
    liveStatus: document.getElementById('live-status'),
    errorBanner: document.getElementById('error-banner'),
    errorText: document.getElementById('error-text'),
    retryBtn: document.getElementById('retry-btn'),
    emptyBanner: document.getElementById('empty-banner'),
    emptyHint: document.getElementById('empty-hint'),
    exportBtn: document.getElementById('export-json-btn'),
    copyMdBtn: document.getElementById('copy-md-btn'),
    copyMdLabel: document.getElementById('copy-md-label'),
    agentPills: document.getElementById('agent-pills'),
    repoFilter: document.getElementById('repo-filter'),
    searchInput: document.getElementById('search-input'),
    wasteOnlyBtn: document.getElementById('waste-only-btn'),
    branchChipBtn: document.getElementById('branch-chip-btn'),
    dateChipBtn: document.getElementById('date-chip-btn'),
    resetBtn: document.getElementById('reset-filters-btn'),
    scopeCount: document.getElementById('scope-count'),
    telemetryStrip: document.getElementById('telemetry-strip'),
    branchReview: document.getElementById('branch-review'),
    reviewTitle: document.getElementById('branch-review-title'),
    reviewScope: document.getElementById('review-scope'),
    reviewSelect: document.getElementById('review-branch'),
    reviewEmpty: document.getElementById('review-empty'),
    reviewContent: document.getElementById('review-content'),
    reviewSpend: document.getElementById('review-spend'),
    reviewSessions: document.getElementById('review-sessions'),
    reviewWaste: document.getElementById('review-waste'),
    reviewExportHelp: document.getElementById('review-export-help'),
    reviewBudgetHelp: document.getElementById('review-budget-help'),
    exampleExport: document.getElementById('example-export'),
    exampleGuard: document.getElementById('example-guard'),
    reviewBudget: document.getElementById('review-budget'),
    reviewBudgetResult: document.getElementById('review-budget-result'),
    reviewPreviewToggle: document.getElementById('review-preview-toggle'),
    reviewPreview: document.getElementById('review-preview'),
    reviewPreviewContext: document.getElementById('review-preview-context'),
    reviewPreviewSpend: document.getElementById('review-preview-spend'),
    reviewPreviewWaste: document.getElementById('review-preview-waste'),
    reviewPreviewSessions: document.getElementById('review-preview-sessions'),
    reviewPreviewMarkup: document.getElementById('review-preview-markup'),
    reviewPreviewTotal: document.getElementById('review-preview-total'),
    reviewInsight: document.getElementById('review-insight'),
    kpiSpend: document.getElementById('kpi-spend'),
    kpiSpendSub: document.getElementById('kpi-spend-sub'),
    kpiWaste: document.getElementById('kpi-waste'),
    kpiWasteSub: document.getElementById('kpi-waste-sub'),
    kpiCache: document.getElementById('kpi-cache'),
    kpiCacheSub: document.getElementById('kpi-cache-sub'),
    kpiLoc: document.getElementById('kpi-loc'),
    kpiLocSub: document.getElementById('kpi-loc-sub'),
    kpiAlerts: document.getElementById('kpi-alerts'),
    kpiAlertsSub: document.getElementById('kpi-alerts-sub'),
    dailyChartStage: document.getElementById('daily-chart-stage'),
    dailySvg: document.getElementById('daily-svg'),
    chartTooltip: document.getElementById('chart-tooltip'),
    agentsBody: document.getElementById('agents-body'),
    severityTabs: document.getElementById('severity-tabs'),
    wasteSummaryNote: document.getElementById('waste-summary-note'),
    wasteGrid: document.getElementById('waste-grid'),
    reposCount: document.getElementById('repos-count'),
    reposBody: document.getElementById('repos-body'),
    sessionsCount: document.getElementById('sessions-count'),
    sessionsBody: document.getElementById('sessions-body'),
    dialog: document.getElementById('session-dialog'),
    dialogTitle: document.getElementById('dialog-title'),
    dialogSubtitle: document.getElementById('dialog-subtitle'),
    dialogBody: document.getElementById('dialog-body'),
    dialogCloseBtn: document.getElementById('dialog-close-btn'),
  };

  function hasOwn(obj, key) {
    return Object.prototype.hasOwnProperty.call(obj, key);
  }

  function normalizeLang(raw) {
    if (!raw || typeof raw !== 'string') return '';
    const sub = raw.trim().toLowerCase().split(/[-_]/)[0];
    return LANGS.includes(sub) ? sub : '';
  }

  function readStoredLang() {
    try {
      return normalizeLang(window.localStorage.getItem(STORAGE_KEY));
    } catch (_) {
      return '';
    }
  }

  function writeStoredLang(lang) {
    try {
      window.localStorage.setItem(STORAGE_KEY, lang);
    } catch (_) {
      // Ignore storage errors in private or sandboxed contexts.
    }
  }

  function detectInitialLang() {
    if (demoData && document.querySelector('link[hreflang="x-default"]')) return document.documentElement.lang;
    const stored = readStoredLang();
    if (stored) return stored;
    const list = Array.isArray(navigator.languages) && navigator.languages.length > 0
      ? navigator.languages
      : (navigator.language ? [navigator.language] : []);
    for (const entry of list) {
      const match = normalizeLang(entry);
      if (match) return match;
    }
    return 'en';
  }

  function getDict(lang) {
    const store = window.GITSPEND_I18N;
    if (!store || typeof store !== 'object') return null;
    const root = store.messages && typeof store.messages === 'object' ? store.messages : store;
    return hasOwn(root, lang) && root[lang] && typeof root[lang] === 'object' ? root[lang] : null;
  }

  function t(key, params) {
    const active = getDict(state.lang);
    const en = getDict('en');
    let template = key;
    if (active && hasOwn(active, key) && typeof active[key] === 'string' && active[key] !== '') {
      template = active[key];
    } else if (en && hasOwn(en, key) && typeof en[key] === 'string' && en[key] !== '') {
      template = en[key];
    } else if (hasOwn(EN_FALLBACK, key)) {
      template = EN_FALLBACK[key];
    }
    if (!params) return template;
    return template.replace(/\{(\w+)\}/g, (match, name) => (
      hasOwn(params, name) && params[name] !== undefined && params[name] !== null
        ? String(params[name])
        : match
    ));
  }

  function currentLocale() {
    return LANG_LOCALES[state.lang] || 'en-US';
  }

  function applyStaticI18n() {
    document.documentElement.lang = state.lang;
    document.title = t(demoData ? 'page.title_demo' : 'page.title');
    if (els.langSelect && els.langSelect.value !== state.lang) {
      els.langSelect.value = state.lang;
    }
    for (const node of document.querySelectorAll('[data-i18n]')) {
      const key = node.getAttribute('data-i18n');
      if (key) node.textContent = t(key);
    }
    for (const node of document.querySelectorAll('[data-i18n-attr]')) {
      const spec = node.getAttribute('data-i18n-attr');
      if (!spec) continue;
      for (const pair of spec.split(',')) {
        const idx = pair.indexOf(':');
        if (idx <= 0) continue;
        const attr = pair.slice(0, idx).trim().toLowerCase();
        const key = pair.slice(idx + 1).trim();
        if (SAFE_I18N_ATTRS.has(attr) && key) {
          node.setAttribute(attr, t(key));
        }
      }
    }
  }

  function renderWithCode(node, template, codeText) {
    const parts = template.split('{cmd}');
    const frag = document.createDocumentFragment();
    parts.forEach((part, idx) => {
      if (part) frag.appendChild(document.createTextNode(part));
      if (idx < parts.length - 1) frag.appendChild(el('code', { textContent: codeText }));
    });
    node.replaceChildren(frag);
  }

  function setLang(rawLang, persist, announce) {
    const next = normalizeLang(rawLang) || 'en';
    const changed = next !== state.lang;
    const target = demoData && document.querySelector(`link[rel="alternate"][hreflang="${next}"]`);
    if (target && changed) {
      if (persist) window.location.assign(new URL(target.href).pathname + location.search + location.hash);
      return;
    }
    state.lang = next;
    if (persist) writeStoredLang(next);
    for (const btn of Array.from(activeCopyButtons)) {
      resetCopyButton(btn);
    }
    applyStaticI18n();
    updatePreviewToggleLabel();
    updateHeaderMeta();
    updateDemoPlan();
    renderWithCode(els.emptyHint, t('empty.hint'), 'gitspend serve --days 0');
    if (state.loadErrorKey) {
      renderLoadError();
    }
    if (state.summary) {
      populateRepoSelect(state.summary.repos);
      renderAll();
    } else {
      updateReviewScopeHeader(null);
      if (state.loadErrorKey) renderUnavailableReview();
    }
    if (els.dialog.hasAttribute('open') && state.activeSession) {
      renderSessionDialogContent(state.activeSession);
    }
    if (announce && changed) {
      els.liveStatus.textContent = t('live.lang_changed', { lang: LANG_NAMES[next] || next });
    }
  }

  function el(tag, props, children) {
    const node = document.createElement(tag);
    if (props) {
      for (const [k, v] of Object.entries(props)) {
        if (v === undefined || v === null) continue;
        if (k === 'className') node.className = v;
        else if (k === 'textContent') node.textContent = v;
        else if (k.startsWith('on') && typeof v === 'function') {
          node.addEventListener(k.slice(2).toLowerCase(), v);
        } else {
          node.setAttribute(k, String(v));
        }
      }
    }
    if (children !== undefined && children !== null) {
      const arr = Array.isArray(children) ? children : [children];
      for (const c of arr) {
        if (c === undefined || c === null) continue;
        node.appendChild(typeof c === 'string' || typeof c === 'number' ? document.createTextNode(String(c)) : c);
      }
    }
    return node;
  }

  function svgEl(tag, attrs, children) {
    const node = document.createElementNS(SVG_NS, tag);
    if (attrs) {
      for (const [k, v] of Object.entries(attrs)) {
        if (v !== undefined && v !== null) node.setAttribute(k, String(v));
      }
    }
    if (children) {
      for (const c of children) {
        if (c) node.appendChild(c);
      }
    }
    return node;
  }

  function num(v) {
    const n = Number(v);
    return Number.isFinite(n) ? n : 0;
  }

  function clamp01(v) {
    const n = num(v);
    return n < 0 ? 0 : (n > 1 ? 1 : n);
  }

  function fmtPercent(value) {
    const digits = String(value);
    return state.lang === 'tr' ? '%' + digits.replace('.', ',') : digits + '%';
  }

  function fmtUSD(v) {
    const n = num(v);
    if (n <= 0) return '$0.00';
    if (n < 0.01) return '$' + n.toFixed(4);
    return '$' + n.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  }

  function fmtAxisUSD(v, maxCost) {
    const n = num(v);
    if (n <= 0) return '$0';
    if (maxCost < 2) return '$' + n.toFixed(2);
    if (n >= 1000) return '$' + (n / 1000).toFixed(n % 1000 === 0 ? 0 : 1) + 'K';
    return Math.abs(n - Math.round(n)) < 1e-6 ? '$' + Math.round(n) : '$' + n.toFixed(1);
  }

  function niceCeil(maxVal, ticks) {
    const safe = Math.max(0.04, num(maxVal));
    const rawStep = safe / ticks;
    const exp = Math.pow(10, Math.floor(Math.log10(rawStep)));
    const frac = rawStep / exp;
    let niceFrac = 10;
    for (const candidate of [1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10]) {
      if (frac <= candidate) {
        niceFrac = candidate;
        break;
      }
    }
    return niceFrac * exp * ticks;
  }

  function fmtTok(n) {
    const v = num(n);
    if (v <= 0) return '0';
    if (v >= 1e9) return (v / 1e9).toFixed(2) + 'B';
    if (v >= 1e6) return (v / 1e6).toFixed(1) + 'M';
    if (v >= 1e3) return (v / 1e3).toFixed(1) + 'K';
    return String(Math.round(v));
  }

  function fmtInt(n) {
    const v = Math.round(num(n));
    try {
      return v.toLocaleString(currentLocale());
    } catch (_) {
      return String(v);
    }
  }

  function fmtLOC(a, r) {
    const add = Math.max(0, Math.round(num(a)));
    const rem = Math.max(0, Math.round(num(r)));
    return add === 0 && rem === 0 ? '—' : `+${add}/-${rem}`;
  }

  function fmtDuration(ms) {
    const v = num(ms);
    if (v <= 0) return '—';
    const sec = Math.floor(v / 1000);
    if (sec < 60) return t('unit.dur_s', { s: sec });
    const min = Math.floor(sec / 60);
    if (min < 60) return t('unit.dur_ms', { m: min, s: sec % 60 });
    const hr = Math.floor(min / 60);
    return t('unit.dur_hm', { h: hr, m: min % 60 });
  }

  function fmtDateTime(ts) {
    if (!ts) return '—';
    const d = new Date(ts);
    if (Number.isNaN(d.getTime())) return '—';
    try {
      return new Intl.DateTimeFormat(currentLocale(), {
        month: 'short',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit',
      }).format(d);
    } catch (_) {
      return d.toISOString().slice(5, 16).replace('T', ' ');
    }
  }

  function fmtTime(date) {
    if (!date || Number.isNaN(date.getTime())) return '';
    try {
      return new Intl.DateTimeFormat(currentLocale(), {
        hour: '2-digit',
        minute: '2-digit',
      }).format(date);
    } catch (_) {
      return date.toTimeString().slice(0, 5);
    }
  }

  function fmtSessionCount(count) {
    return t(count === 1 ? 'scope.one' : 'scope.other', { count: fmtInt(count) });
  }

  function rawRepo(name) {
    return name || UNATTRIBUTED;
  }

  function repoKey(name) {
    return rawRepo(name).toLowerCase();
  }

  function rawBranch(name) {
    return name || UNKNOWN_BRANCH;
  }

  function displayRepo(name) {
    return !name || name === UNATTRIBUTED ? t('label.unattributed') : name;
  }

  function displayBranch(name) {
    return !name || name === UNKNOWN_BRANCH ? t('label.unknown_branch') : name;
  }

  function safeSeverity(raw) {
    const s = String(raw || '').toLowerCase();
    if (s === 'high' || s === 'medium' || s === 'low') return s;
    return 'low';
  }

  function sevLabel(sev) {
    const s = safeSeverity(sev);
    return t(`sev.${s}`);
  }

  function sourceLabel(src) {
    const s = String(src || 'reported').toLowerCase();
    if (s === 'reported' || s === 'estimated' || s === 'free' || s === 'unknown') {
      return t(`source.${s}`);
    }
    return s;
  }

  function sessionLocalDate(s) {
    const raw = s && s.end_time && !s.end_time.startsWith('0001-') ? s.end_time : (s && s.start_time);
    if (!raw || raw.startsWith('0001-')) return '';
    const d = new Date(raw);
    if (Number.isNaN(d.getTime())) return '';
    const y = d.getFullYear();
    const m = String(d.getMonth() + 1).padStart(2, '0');
    const day = String(d.getDate()).padStart(2, '0');
    return `${y}-${m}-${day}`;
  }

  function sessionTimestamp(s) {
    const raw = s && s.end_time && !s.end_time.startsWith('0001-') ? s.end_time : (s && s.start_time);
    if (!raw || raw.startsWith('0001-')) return 0;
    const ts = Date.parse(raw);
    return Number.isNaN(ts) ? 0 : ts;
  }

  function sumTokens(tok) {
    if (!tok) return 0;
    return Math.max(0, num(tok.input))
      + Math.max(0, num(tok.output))
      + Math.max(0, num(tok.cache_read))
      + Math.max(0, num(tok.cache_write))
      + Math.max(0, num(tok.reasoning));
  }

  function cacheHitRatioOf(inTok, cacheRead, cacheWrite) {
    const cr = num(cacheRead);
    if (cr <= 0) return 0;
    const denom = Math.max(0, num(inTok)) + cr + Math.max(0, num(cacheWrite));
    return denom > 0 ? clamp01(cr / denom) : 0;
  }

  function topSeverity(s) {
    const order = { high: 3, medium: 2, low: 1 };
    let best = 'low';
    let rank = 0;
    for (const sig of (s.waste_signals || [])) {
      const sev = safeSeverity(sig.severity);
      if (order[sev] > rank) {
        rank = order[sev];
        best = sev;
      }
    }
    return best;
  }

  function localizeSignal(sig, sess) {
    const kind = String(sig.kind || '');
    const tok = (sess && sess.tokens) || {};
    if (kind === 'error_loop') {
      const errors = Math.round(num(sess && sess.tool_error_count));
      const streak = Math.round(num(sess && sess.max_error_streak));
      return {
        title: t('sig.error_loop.title'),
        detail: errors > 0 || streak > 0
          ? t('sig.error_loop.detail', { errors: fmtInt(errors), streak: fmtInt(streak) })
          : (sig.detail || ''),
        tip: t('sig.error_loop.tip'),
      };
    }
    if (kind === 'zero_diff_burn') {
      const turns = Math.round(num(sess && sess.turn_count));
      return {
        title: t('sig.zero_diff_burn.title'),
        detail: turns > 0
          ? t('sig.zero_diff_burn.detail', { spend: fmtUSD(sess.cost_usd), turns: fmtInt(turns) })
          : (sig.detail || ''),
        tip: t('sig.zero_diff_burn.tip'),
      };
    }
    if (kind === 'low_cache_hit') {
      const totalIn = Math.max(0, num(tok.input)) + Math.max(0, num(tok.cache_read));
      const hitPct = (cacheHitRatioOf(tok.input, tok.cache_read, tok.cache_write) * 100).toFixed(1);
      return {
        title: t('sig.low_cache_hit.title'),
        detail: totalIn > 0
          ? t('sig.low_cache_hit.detail', { pct: fmtPercent(hitPct), tokens: fmtTok(totalIn) })
          : (sig.detail || ''),
        tip: t('sig.low_cache_hit.tip'),
      };
    }
    if (kind === 'compaction_churn') {
      const compactions = Math.round(num(sess && sess.compaction_count));
      const aborts = Math.round(num(sess && sess.aborted_count));
      return {
        title: t('sig.compaction_churn.title'),
        detail: compactions > 0 || aborts > 0
          ? t('sig.compaction_churn.detail', { compactions: fmtInt(compactions), aborts: fmtInt(aborts) })
          : (sig.detail || ''),
        tip: t('sig.compaction_churn.tip'),
      };
    }
    return {
      title: sig.title || kind,
      detail: sig.detail || '',
      tip: sig.tip || '',
    };
  }

  function agentDotClass(ag) {
    if (ag === 'claude' || ag === 'codex' || ag === 'opencode' || ag === 'gemini') {
      return `dot dot-${ag}`;
    }
    return 'dot dot-default';
  }

  function makeTipIcon() {
    return svgEl('svg', {
      class: 'tip-icon',
      viewBox: '0 0 24 24',
      fill: 'none',
      stroke: 'currentColor',
      'stroke-width': '1.75',
      'stroke-linecap': 'round',
      'stroke-linejoin': 'round',
      'aria-hidden': 'true',
    }, [
      svgEl('path', { d: 'M9 18h6' }),
      svgEl('path', { d: 'M10 22h4' }),
      svgEl('path', { d: 'M12 2a7 7 0 0 0-4 12.7c.7.6 1 1.3 1 2.3h6c0-1 .3-1.7 1-2.3A7 7 0 0 0 12 2z' }),
    ]);
  }

  function makeShareSvg(ratio, isWaste) {
    const pct = clamp01(ratio);
    const width = 64;
    const fillW = pct > 0 ? Math.max(2, Math.round(pct * width)) : 0;
    return svgEl('svg', {
      class: 'share-svg',
      viewBox: `0 0 ${width} 7`,
      'aria-hidden': 'true',
    }, [
      svgEl('rect', { x: 0, y: 0.5, width, height: 6, rx: 3, class: 'share-track' }),
      fillW > 0 ? svgEl('rect', {
        x: 0,
        y: 0.5,
        width: fillW,
        height: 6,
        rx: 3,
        class: isWaste ? 'share-fill-waste' : 'share-fill',
      }) : null,
    ]);
  }

  function roundedTopRectPath(x, y, w, h, r) {
    const rad = Math.min(r, w / 2, h);
    const x2 = x + w;
    const y2 = y + h;
    return `M${x.toFixed(1)},${y2.toFixed(1)} V${(y + rad).toFixed(1)} Q${x.toFixed(1)},${y.toFixed(1)} ${(x + rad).toFixed(1)},${y.toFixed(1)} H${(x2 - rad).toFixed(1)} Q${x2.toFixed(1)},${y.toFixed(1)} ${x2.toFixed(1)},${(y + rad).toFixed(1)} V${y2.toFixed(1)} Z`;
  }

  function hasActiveFilter() {
    return Boolean(state.agent || state.repoKey || state.branch || state.date || state.wasteOnly || state.q || state.severity);
  }

  function sessionMatches(s) {
    if (state.agent && s.agent !== state.agent) return false;
    if (state.repoKey && repoKey(s.repo_name) !== state.repoKey) return false;
    if (state.branch && rawBranch(s.git_branch) !== state.branch) return false;
    if (state.date && sessionLocalDate(s) !== state.date) return false;
    if (state.wasteOnly && !(s.waste_signals && s.waste_signals.length > 0)) return false;
    if (state.q) {
      const q = state.q.toLowerCase();
      const parts = [
        s.repo_name,
        displayRepo(s.repo_name),
        s.git_branch,
        displayBranch(s.git_branch),
        s.primary_model,
        s.agent,
      ];
      for (const sig of (s.waste_signals || [])) {
        const loc = localizeSignal(sig, s);
        parts.push(sig.kind, sig.severity, sevLabel(sig.severity), sig.title, sig.detail, loc.title, loc.detail);
      }
      if (!parts.join(' ').toLowerCase().includes(q)) return false;
    }
    return true;
  }

  function compareSpendDesc(costA, costB, sessA, sessB, nameA, nameB) {
    if (costA !== costB) return costB - costA;
    if (sessA !== sessB) return sessB - sessA;
    return String(nameA).localeCompare(String(nameB));
  }

  function aggregateSessions(sessions) {
    let totalCost = 0;
    let totalWaste = 0;
    let inTok = 0;
    let cacheRead = 0;
    let cacheWrite = 0;
    let linesAdded = 0;
    let linesRemoved = 0;

    const agentMap = new Map();
    const dailyMap = new Map();
    const branchMap = new Map();
    const branchAgentSpend = new Map();
    const wasteSessions = [];

    for (const s of sessions) {
      const cost = Math.max(0, num(s.cost_usd));
      const waste = Math.max(0, num(s.estimated_waste_usd));
      const tok = s.tokens || {};
      const added = Math.max(0, num(s.lines_added));
      const removed = Math.max(0, num(s.lines_removed));

      totalCost += cost;
      totalWaste += waste;
      inTok += Math.max(0, num(tok.input));
      cacheRead += Math.max(0, num(tok.cache_read));
      cacheWrite += Math.max(0, num(tok.cache_write));
      linesAdded += added;
      linesRemoved += removed;

      const agKey = s.agent || 'unknown';
      let ag = agentMap.get(agKey);
      if (!ag) {
        ag = { agent: agKey, sessions: 0, cost_usd: 0, estimated_waste_usd: 0, tokens: 0 };
        agentMap.set(agKey, ag);
      }
      ag.sessions += 1;
      ag.cost_usd += cost;
      ag.estimated_waste_usd += waste;
      ag.tokens += sumTokens(tok);

      const day = sessionLocalDate(s);
      if (day) {
        let dp = dailyMap.get(day);
        if (!dp) {
          dp = { date: day, sessions: 0, cost_usd: 0, estimated_waste_usd: 0, lines_changed: 0 };
          dailyMap.set(day, dp);
        }
        dp.sessions += 1;
        dp.cost_usd += cost;
        dp.estimated_waste_usd += waste;
        dp.lines_changed += added + removed;
      }

      const rName = rawRepo(s.repo_name);
      const bName = rawBranch(s.git_branch);
      const bKey = `${rName.toLowerCase()}\u0000${bName}`;
      let br = branchMap.get(bKey);
      if (!br) {
        br = {
          repo_name: rName,
          branch: bName,
          sessions: 0,
          cost_usd: 0,
          estimated_waste_usd: 0,
          lines_added: 0,
          lines_removed: 0,
          cost_per_100_loc: 0,
          top_agent: agKey,
        };
        branchMap.set(bKey, br);
        branchAgentSpend.set(bKey, new Map());
      }
      br.sessions += 1;
      br.cost_usd += cost;
      br.estimated_waste_usd += waste;
      br.lines_added += added;
      br.lines_removed += removed;
      const spendByAgent = branchAgentSpend.get(bKey);
      spendByAgent.set(agKey, (spendByAgent.get(agKey) || 0) + cost);

      if (s.waste_signals && s.waste_signals.length > 0) {
        wasteSessions.push(s);
      }
    }

    const loc = linesAdded + linesRemoved;
    const agents = Array.from(agentMap.values()).sort((a, b) => (
      compareSpendDesc(a.cost_usd, b.cost_usd, a.sessions, b.sessions, a.agent, b.agent)
    ));
    const daily = Array.from(dailyMap.values()).sort((a, b) => a.date.localeCompare(b.date));
    const branches = [];
    for (const [bKey, br] of branchMap.entries()) {
      const bLoc = br.lines_added + br.lines_removed;
      br.cost_per_100_loc = bLoc > 0 ? (br.cost_usd / bLoc) * 100 : 0;
      let topAg = br.top_agent;
      let bestVal = -1;
      for (const [k, val] of branchAgentSpend.get(bKey).entries()) {
        if (val > bestVal || (val === bestVal && k < topAg)) {
          bestVal = val;
          topAg = k;
        }
      }
      br.top_agent = topAg;
      branches.push(br);
    }
    branches.sort((a, b) => (
      compareSpendDesc(a.cost_usd, b.cost_usd, a.sessions, b.sessions, a.branch, b.branch)
    ));
    wasteSessions.sort((a, b) => (
      compareSpendDesc(num(a.estimated_waste_usd), num(b.estimated_waste_usd), num(a.cost_usd), num(b.cost_usd), a.id || '', b.id || '')
    ));

    return {
      sessionsCount: sessions.length,
      totalCost,
      totalWaste,
      wasteRatio: totalCost > 0 ? clamp01(totalWaste / totalCost) : 0,
      cacheHitRatio: cacheHitRatioOf(inTok, cacheRead, cacheWrite),
      cacheRead,
      linesAdded,
      linesRemoved,
      costPer100LOC: loc > 0 ? (totalCost / loc) * 100 : 0,
      daily,
      agents,
      wasteSessions,
      branches,
    };
  }

  function computeScopedMetrics(filteredSessions) {
    const base = state.summary || {};
    const unfiltered = !state.agent && !state.repoKey && !state.branch && !state.date && !state.wasteOnly && !state.q;
    if (unfiltered) {
      return {
        sessionsCount: num(base.session_count),
        totalCost: num(base.total_cost_usd),
        totalWaste: num(base.estimated_waste_usd),
        wasteRatio: clamp01(base.waste_ratio),
        cacheHitRatio: clamp01(base.cache_hit_ratio),
        cacheRead: num(base.total_tokens && base.total_tokens.cache_read),
        linesAdded: Math.max(0, num(base.total_lines_added)),
        linesRemoved: Math.max(0, num(base.total_lines_removed)),
        costPer100LOC: num(base.cost_per_100_loc),
        daily: demoData && state.demoDaily ? state.demoDaily : (base.daily || []),
        agents: base.agents || [],
        wasteSessions: base.top_waste_sessions || [],
        branches: base.branches || [],
      };
    }

    const agg = aggregateSessions(filteredSessions);
    if (base.pr) {
      // Filtering sessions narrows spend, while the PR diff stays fixed to base..head.
      agg.linesAdded = Math.max(0, num(base.total_lines_added));
      agg.linesRemoved = Math.max(0, num(base.total_lines_removed));
      const loc = agg.linesAdded + agg.linesRemoved;
      agg.costPer100LOC = loc > 0 ? (agg.totalCost / loc) * 100 : 0;
    }
    return agg;
  }

  function updateHeaderMeta() {
    const sumData = state.summary;
    if (!sumData) {
      if (!demoData) els.planBadge.classList.add('hidden');
      els.windowPill.textContent = t('chip.loading');
      els.metaUpdated.textContent = demoData ? '' : t('meta.loading');
      return;
    }
    if (!demoData) {
      setPlanBadge(t(state.proActive ? 'chip.pro' : 'chip.free'), state.proActive);
    }
    els.windowPill.textContent = num(sumData.days) > 0
      ? t('chip.window_days', { days: Math.round(num(sumData.days)) })
      : t('chip.window_all');
    const genDate = sumData.generated_at ? new Date(sumData.generated_at) : null;
    els.metaUpdated.textContent = demoData || !genDate || Number.isNaN(genDate.getTime())
      ? ''
      : t('meta.snapshot', { time: fmtTime(genDate) });
  }

  function updateReviewScopeHeader(pr) {
    const selectWrap = els.reviewSelect.closest('label');
    if (pr) {
      if (els.branchReview.previousElementSibling !== els.telemetryStrip) {
        els.telemetryStrip.after(els.branchReview);
      }
      els.reviewTitle.textContent = t('review.title_pr');
      els.reviewScope.textContent = t('review.scope_pr', {
        repo: displayRepo(pr.repo_name),
        head: pr.head_branch || '',
        base: pr.base_branch || '',
        lines: fmtInt(pr.lines_changed),
      });
      if (selectWrap) selectWrap.classList.add('hidden');
    } else {
      if (els.shell && els.shell.lastElementChild !== els.branchReview) {
        els.shell.appendChild(els.branchReview);
      }
      els.reviewTitle.textContent = t('review.title');
      renderWithCode(els.reviewScope, t('review.scope'), 'gitspend serve --base main');
      if (selectWrap) selectWrap.classList.remove('hidden');
    }
  }

  function renderAll() {
    if (!state.summary) return;
    const filteredSessions = state.sessions.filter(sessionMatches);
    state.filteredSessions = filteredSessions;
    const scoped = computeScopedMetrics(filteredSessions);

    els.emptyBanner.classList.toggle('hidden', state.sessions.length > 0);
    syncFilterControls(filteredSessions.length, scoped.wasteSessions);

    const pr = state.summary.pr;
    updateReviewScopeHeader(pr);
    if (pr) {
      renderBranchReview([{
        repo_name: pr.repo_name || '',
        branch: pr.head_branch || '',
        sessions: scoped.sessionsCount,
        cost_usd: scoped.totalCost,
        estimated_waste_usd: scoped.totalWaste,
      }]);
    } else {
      renderBranchReview(scoped.branches);
    }

    renderKPIs(scoped);
    renderDailyChart(scoped.daily);
    renderAgentsTable(scoped.agents, scoped.totalCost);
    renderWasteInspector(scoped.wasteSessions);
    renderReposTable(scoped.branches, scoped.totalCost);
    renderSessionsTable(filteredSessions);
  }

  function sameBranch(a, b) {
    return Boolean(a && b && repoKey(a.repo_name) === repoKey(b.repo_name) && a.branch === b.branch);
  }

  function branchLabel(branch) {
    return `${displayRepo(branch.repo_name)} / ${displayBranch(branch.branch)}`;
  }

  function renderUnavailableReview() {
    els.reviewSelect.disabled = true;
    els.reviewSelect.replaceChildren(el('option', { textContent: t('review.unavail_opt') }));
    els.reviewEmpty.textContent = t('review.unavail_empty');
    els.reviewEmpty.classList.remove('hidden');
    els.reviewContent.classList.add('hidden');
  }

  function renderBranchReview(branches) {
    state.reviewBranches = (branches || [])
      .filter((branch) => branch.branch && branch.branch !== UNKNOWN_BRANCH)
      .sort((a, b) => num(b.cost_usd) - num(a.cost_usd) || branchLabel(a).localeCompare(branchLabel(b)));

    const hasBranches = state.reviewBranches.length > 0;
    els.reviewSelect.disabled = !hasBranches;
    els.reviewEmpty.classList.toggle('hidden', hasBranches);
    els.reviewContent.classList.toggle('hidden', !hasBranches);
    if (!hasBranches) {
      els.reviewSelect.replaceChildren(el('option', { textContent: t('review.none_opt') }));
      els.reviewEmpty.textContent = state.sessions.length === 0 ? t('empty.title') : t('review.none_empty');
      state.reviewBranch = null;
      return;
    }

    const preferredIndex = state.reviewBranches.findIndex((branch) => sameBranch(branch, state.reviewPreference));
    const options = document.createDocumentFragment();
    state.reviewBranches.forEach((branch, idx) => options.appendChild(el('option', {
      value: String(idx),
      textContent: branchLabel(branch),
    })));
    els.reviewSelect.replaceChildren(options);
    els.reviewSelect.value = String(Math.max(0, preferredIndex));
    renderSelectedBranch();
  }

  function renderSelectedBranch() {
    const branch = state.reviewBranches[Number(els.reviewSelect.value)];
    if (!branch) return;
    state.reviewBranch = branch;
    const cost = Math.max(0, num(branch.cost_usd));
    const wasteVal = Math.max(0, num(branch.estimated_waste_usd));
    const spend = fmtUSD(cost);
    const waste = fmtUSD(wasteVal);
    const sessions = fmtInt(branch.sessions);

    els.reviewSpend.textContent = spend;
    els.reviewWaste.textContent = waste;
    els.reviewWaste.classList.toggle('val-amber', wasteVal > 0);
    els.reviewWaste.classList.toggle('val-muted', wasteVal <= 0);
    els.reviewSessions.textContent = sessions;
    els.reviewPreviewContext.textContent = branchLabel(branch);
    els.reviewPreviewSpend.textContent = spend;
    els.reviewPreviewWaste.textContent = waste;
    els.reviewPreviewSessions.textContent = sessions;

    const baseCents = Math.round(cost * 100);
    const markupCents = Math.round((baseCents * 10) / 100);
    els.reviewPreviewMarkup.textContent = fmtUSD(markupCents / 100);
    els.reviewPreviewTotal.textContent = fmtUSD((baseCents + markupCents) / 100);
    els.reviewInsight.textContent = branchRecommendation(branch, cost, wasteVal, spend, waste);
    renderReviewBudget();
  }

  function branchRecommendation(branch, cost, wasteVal, spend, waste) {
    if (!num(branch.sessions)) return t('review.note_empty');
    if (cost <= 0) return t('review.note_zero');
    if (wasteVal <= 0) return t('review.note_clean', { spend });
    const ratio = (clamp01(wasteVal / cost) * 100).toFixed(1);
    return t('review.note_waste', { waste, spend, pct: fmtPercent(ratio) });
  }

  function renderReviewBudget() {
    const branch = state.reviewBranch;
    if (!branch) return;
    const input = els.reviewBudget;
    const result = els.reviewBudgetResult;
    delete result.dataset.state;
    input.removeAttribute('aria-invalid');
    if (!input.validity.valid) {
      input.setAttribute('aria-invalid', 'true');
      result.dataset.state = 'error';
      result.textContent = t('review.budget_invalid');
      return;
    }
    if (!input.value.trim()) {
      result.textContent = t('review.budget_prompt');
      return;
    }

    const budget = input.valueAsNumber;
    if (!Number.isFinite(budget) || budget < 0.01) {
      input.setAttribute('aria-invalid', 'true');
      result.dataset.state = 'error';
      result.textContent = t('review.budget_invalid');
      return;
    }

    const cost = Math.max(0, num(branch.cost_usd));
    const difference = budget - cost;
    const delta = Math.abs(difference);
    if (delta <= 1e-9 * Math.max(1, budget, cost)) {
      result.dataset.state = 'under';
      result.textContent = t('review.budget_exact');
      return;
    }
    const amount = delta < 0.0001 ? t('review.budget_tiny') : fmtUSD(delta);
    const isOver = difference < 0;
    result.dataset.state = isOver ? 'over' : 'under';
    result.textContent = t(isOver ? 'review.budget_over' : 'review.budget_under', { amount });
  }

  function updatePreviewToggleLabel() {
    const opened = els.reviewPreviewToggle.getAttribute('aria-expanded') === 'true';
    els.reviewPreviewToggle.textContent = t(opened ? 'btn.hide_preview' : 'btn.show_preview');
  }

  function syncFilterControls(shownCount, wasteSessions) {
    const total = state.sessions.length;
    els.scopeCount.textContent = shownCount === total
      ? fmtSessionCount(total)
      : t('scope.filtered', { shown: fmtInt(shownCount), total: fmtInt(total) });

    for (const btn of els.agentPills.querySelectorAll('.filter-pill')) {
      const active = (btn.dataset.agent || '') === state.agent;
      btn.classList.toggle('is-active', active);
      btn.setAttribute('aria-pressed', String(active));
    }

    const sevCounts = { all: wasteSessions.length, high: 0, medium: 0, low: 0 };
    for (const s of wasteSessions) {
      const seen = new Set();
      for (const sig of (s.waste_signals || [])) {
        seen.add(safeSeverity(sig.severity));
      }
      for (const sev of seen) sevCounts[sev] += 1;
    }
    if (state.severity === 'low' && sevCounts.low === 0) {
      state.severity = '';
    }
    for (const btn of els.severityTabs.querySelectorAll('.filter-pill')) {
      const sev = btn.dataset.sev || '';
      if (sev === 'low') {
        btn.classList.toggle('hidden', sevCounts.low === 0);
      }
      const baseLabel = sev ? t(`sev.${sev}`) : t('filter.all');
      const count = sev ? sevCounts[sev] : sevCounts.all;
      btn.textContent = count > 0 ? t('sev.pill_count', { label: baseLabel, count: fmtInt(count) }) : baseLabel;
      const active = sev === state.severity;
      btn.classList.toggle('is-active', active);
      btn.setAttribute('aria-pressed', String(active));
    }

    els.wasteOnlyBtn.classList.toggle('is-active', state.wasteOnly);
    els.wasteOnlyBtn.setAttribute('aria-pressed', String(state.wasteOnly));

    if (state.branch) {
      const lbl = t('filter.branch_chip', { branch: displayBranch(state.branch) });
      els.branchChipBtn.textContent = lbl;
      els.branchChipBtn.title = `${displayRepo(state.repo)} / ${displayBranch(state.branch)}`;
      els.branchChipBtn.classList.remove('hidden');
    } else {
      els.branchChipBtn.classList.add('hidden');
    }

    if (state.date) {
      els.dateChipBtn.textContent = t('filter.day_chip', { date: state.date });
      els.dateChipBtn.classList.remove('hidden');
    } else {
      els.dateChipBtn.classList.add('hidden');
    }

    if (els.repoFilter.value !== state.repoKey) {
      els.repoFilter.value = state.repoKey;
    }

    els.resetBtn.classList.toggle('hidden', !hasActiveFilter());
  }

  function renderKPIs(scoped) {
    for (const node of [els.kpiSpend, els.kpiWaste, els.kpiCache, els.kpiLoc, els.kpiAlerts]) {
      node.classList.remove('metric-skeleton');
    }

    els.kpiSpend.textContent = fmtUSD(scoped.totalCost);
    els.kpiSpendSub.textContent = fmtSessionCount(scoped.sessionsCount);

    els.kpiWaste.textContent = fmtUSD(scoped.totalWaste);
    els.kpiWaste.classList.remove('val-amber', 'val-muted', 'val-good');
    els.kpiWaste.classList.add(scoped.totalWaste > 0 ? 'val-amber' : 'val-muted');
    els.kpiWasteSub.textContent = t('kpi.waste_sub', { pct: fmtPercent((scoped.wasteRatio * 100).toFixed(1)) });

    els.kpiCache.classList.remove('val-good', 'val-muted');
    if (scoped.sessionsCount === 0) {
      els.kpiCache.textContent = '—';
      els.kpiCache.classList.add('val-muted');
    } else {
      els.kpiCache.textContent = fmtPercent((scoped.cacheHitRatio * 100).toFixed(1));
      els.kpiCache.classList.add('val-good');
    }
    els.kpiCacheSub.textContent = t('kpi.cache_sub', { tokens: fmtTok(scoped.cacheRead) });

    const totalLoc = scoped.linesAdded + scoped.linesRemoved;
    els.kpiLoc.classList.remove('val-accent', 'val-muted');
    els.kpiLoc.classList.add(totalLoc > 0 ? 'val-accent' : 'val-muted');
    els.kpiLoc.textContent = totalLoc > 0 ? fmtUSD(scoped.costPer100LOC) : '—';
    els.kpiLocSub.textContent = totalLoc > 0
      ? t('kpi.loc_sub', { loc: fmtLOC(scoped.linesAdded, scoped.linesRemoved) })
      : t('kpi.no_loc');

    const flagged = scoped.wasteSessions.length;
    const highCount = scoped.wasteSessions.filter((s) => topSeverity(s) === 'high').length;
    els.kpiAlerts.textContent = fmtInt(flagged);
    els.kpiAlerts.classList.remove('val-red', 'val-amber', 'val-good', 'val-muted');
    if (highCount > 0) els.kpiAlerts.classList.add('val-red');
    else if (flagged > 0) els.kpiAlerts.classList.add('val-amber');
    else if (scoped.sessionsCount === 0) els.kpiAlerts.classList.add('val-muted');
    else els.kpiAlerts.classList.add('val-good');

    if (flagged === 0) els.kpiAlertsSub.textContent = t('kpi.flagged_none');
    else if (highCount > 0) els.kpiAlertsSub.textContent = t('kpi.flagged_high', { count: fmtInt(highCount) });
    else els.kpiAlertsSub.textContent = t('kpi.flagged_zero_high');
  }

  function renderUnavailableKPIs() {
    for (const node of [els.kpiSpend, els.kpiWaste, els.kpiCache, els.kpiLoc, els.kpiAlerts]) {
      node.classList.remove('metric-skeleton');
      node.textContent = '—';
    }
    const label = t('kpi.unavailable');
    for (const sub of [els.kpiSpendSub, els.kpiWasteSub, els.kpiCacheSub, els.kpiLocSub, els.kpiAlertsSub]) {
      sub.textContent = label;
    }
  }

  let chartDays;

  function renderDailyChart(daily) {
    chartDays = daily;
    const svg = els.dailySvg;
    const W = svg.clientWidth || 760;
    const H = svg.clientHeight || 216;
    svg.setAttribute('viewBox', `0 0 ${W} ${H}`);
    svg.replaceChildren();
    svg.classList.toggle('has-selection', Boolean(state.date));
    hideTooltip();

    if (!daily || daily.length === 0) {
      svg.appendChild(svgEl('text', {
        x: W / 2,
        y: H / 2,
        'text-anchor': 'middle',
        class: 'chart-axis-text',
      }, [document.createTextNode(t('chart.empty'))]));
      return;
    }

    let rawMax = 0;
    for (const d of daily) {
      const c = Math.max(0, num(d.cost_usd));
      if (c > rawMax) rawMax = c;
    }

    const ticks = 4;
    const maxCost = niceCeil(rawMax, ticks);
    const tickLabels = [];
    let maxLabelChars = 2;
    for (let i = 0; i <= ticks; i++) {
      const lbl = fmtAxisUSD((maxCost / ticks) * i, maxCost);
      tickLabels.push(lbl);
      if (lbl.length > maxLabelChars) maxLabelChars = lbl.length;
    }

    const padL = Math.max(42, maxLabelChars * 8 + 12);
    const padR = 22;
    const padT = 14;
    const padB = 28;
    const plotW = W - padL - padR;
    const plotH = H - padT - padB;

    for (let i = 0; i <= ticks; i++) {
      const y = padT + plotH - (plotH * i) / ticks;
      svg.appendChild(svgEl('line', {
        x1: padL,
        y1: y.toFixed(1),
        x2: W - padR,
        y2: y.toFixed(1),
        class: 'chart-gridline',
      }));
      svg.appendChild(svgEl('text', {
        x: padL - 8,
        y: (y + 4).toFixed(1),
        'text-anchor': 'end',
        class: 'chart-axis-text',
      }, [document.createTextNode(tickLabels[i])]));
    }

    const n = daily.length;
    const slotW = plotW / n;
    const barW = Math.min(34, slotW * 0.66);
    const labelCount = Math.min(n, 10, Math.max(2, Math.floor(plotW / 56)));
    const labelSet = new Set([0]);
    for (let i = 1; i < labelCount; i++) {
      labelSet.add(Math.round(i * (n - 1) / (labelCount - 1)));
    }

    daily.forEach((d, idx) => {
      const dateStr = String(d.date || '');
      const cost = Math.max(0, num(d.cost_usd));
      const waste = Math.min(cost, Math.max(0, num(d.estimated_waste_usd)));

      const totalH = cost > 0 ? Math.max(3, (cost / maxCost) * plotH) : 0;
      const wasteH = cost > 0 && waste > 0 ? Math.max(2, (waste / cost) * totalH) : 0;
      const clampedWasteH = Math.min(totalH, wasteH);
      const baseH = Math.max(0, totalH - clampedWasteH);

      const x = padL + idx * slotW + (slotW - barW) / 2;
      const topY = padT + plotH - totalH;
      const baseY = padT + plotH - baseH;

      const isSelected = state.date === dateStr;
      const g = svgEl('g', {
        class: `chart-bar-group${isSelected ? ' is-selected' : ''}`,
        tabindex: '0',
        role: 'button',
        'aria-pressed': String(isSelected),
        'aria-label': t('chart.bar_aria', {
          date: dateStr,
          spend: fmtUSD(cost),
          waste: fmtUSD(waste),
          sessions: fmtSessionCount(num(d.sessions)),
        }),
      });

      if (baseH > 0) {
        if (clampedWasteH > 0) {
          g.appendChild(svgEl('rect', {
            x: x.toFixed(1),
            y: baseY.toFixed(1),
            width: barW.toFixed(1),
            height: baseH.toFixed(1),
            class: 'chart-bar-base',
          }));
        } else {
          g.appendChild(svgEl('path', {
            d: roundedTopRectPath(x, baseY, barW, baseH, 3),
            class: 'chart-bar-base',
          }));
        }
      }

      if (clampedWasteH > 0) {
        g.appendChild(svgEl('path', {
          d: roundedTopRectPath(x, topY, barW, clampedWasteH, 3),
          class: 'chart-bar-waste',
        }));
      }

      let anchorEl = null;
      if (totalH > 0) {
        anchorEl = svgEl('path', {
          d: roundedTopRectPath(x - 1, topY - 1, barW + 2, totalH + 2, 3),
          class: 'chart-bar-outline',
        });
        g.appendChild(anchorEl);
      }

      const hitRect = svgEl('rect', {
        x: (padL + idx * slotW).toFixed(1),
        y: padT,
        width: slotW.toFixed(1),
        height: plotH,
        class: 'chart-bar-hit',
      });
      g.appendChild(hitRect);
      if (!anchorEl) anchorEl = hitRect;

      const showTip = () => positionTooltip(d, anchorEl);
      g.addEventListener('mouseenter', showTip);
      g.addEventListener('focus', showTip);
      g.addEventListener('mouseleave', hideTooltip);
      g.addEventListener('blur', hideTooltip);
      g.addEventListener('click', () => toggleDateFilter(dateStr));
      g.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          toggleDateFilter(dateStr);
        }
      });

      svg.appendChild(g);

      if (labelSet.has(idx)) {
        svg.appendChild(svgEl('text', {
          x: (x + barW / 2).toFixed(1),
          y: H - 8,
          'text-anchor': 'middle',
          class: 'chart-axis-text',
        }, [document.createTextNode(dateStr.slice(5))]));
      }
    });
  }

  function positionTooltip(d, anchorEl) {
    const tt = els.chartTooltip;
    tt.replaceChildren();
    const cost = Math.max(0, num(d.cost_usd));
    const waste = Math.max(0, num(d.estimated_waste_usd));
    const wastePct = cost > 0 ? (clamp01(waste / cost) * 100).toFixed(1) : '0.0';

    tt.appendChild(el('div', { className: 'tooltip-date', textContent: String(d.date || '') }));
    tt.appendChild(el('div', { className: 'tooltip-row' }, [
      el('span', { textContent: t('chart.tip_spend') }),
      el('strong', { textContent: fmtUSD(cost) }),
    ]));
    tt.appendChild(el('div', { className: 'tooltip-row' }, [
      el('span', { textContent: t('chart.tip_waste') }),
      el('strong', { className: waste > 0 ? 'val-amber' : '', textContent: `${fmtUSD(waste)} (${fmtPercent(wastePct)})` }),
    ]));
    tt.appendChild(el('div', { className: 'tooltip-row' }, [
      el('span', { textContent: t('chart.tip_sessions') }),
      el('strong', { textContent: fmtInt(d.sessions) }),
    ]));
    tt.appendChild(el('div', { className: 'tooltip-row' }, [
      el('span', { textContent: t('chart.tip_lines') }),
      el('strong', { textContent: fmtInt(d.lines_changed) }),
    ]));

    tt.classList.remove('hidden');

    const stageRect = els.dailyChartStage.getBoundingClientRect();
    const barRect = anchorEl.getBoundingClientRect();
    const ttW = tt.offsetWidth || 190;
    const ttH = tt.offsetHeight || 96;
    const barLeft = barRect.left - stageRect.left;
    const barRight = barRect.right - stageRect.left;
    const centerX = barLeft + barRect.width / 2;
    const barTop = barRect.top - stageRect.top;
    const above = barTop - ttH - 10;
    let left;
    let top;
    if (above >= 4) {
      left = Math.max(6, Math.min(stageRect.width - ttW - 6, centerX - ttW / 2));
      top = above;
    } else if (barRight + 12 + ttW <= stageRect.width - 6) {
      left = barRight + 12;
      top = Math.max(4, Math.min(stageRect.height - ttH - 4, barTop));
    } else if (barLeft - 12 - ttW >= 6) {
      left = barLeft - 12 - ttW;
      top = Math.max(4, Math.min(stageRect.height - ttH - 4, barTop));
    } else {
      left = Math.max(6, Math.min(stageRect.width - ttW - 6, centerX - ttW / 2));
      top = Math.max(4, Math.min(stageRect.height - ttH - 4, barTop + 10));
    }

    tt.style.left = `${Math.round(left)}px`;
    tt.style.top = `${Math.round(Math.max(4, top))}px`;
  }

  function hideTooltip() {
    els.chartTooltip.classList.add('hidden');
  }

  function toggleDateFilter(day) {
    if (!day) return;
    state.date = state.date === day ? '' : day;
    renderAll();
  }

  function renderAgentsTable(agents, totalCost) {
    els.agentsBody.replaceChildren();
    if (!agents || agents.length === 0) {
      els.agentsBody.appendChild(el('tr', null, [
        el('td', { colspan: 5, className: 'cell-empty', textContent: t('agents.empty') }),
      ]));
      return;
    }

    const denom = totalCost > 0 ? totalCost : agents.reduce((acc, a) => acc + Math.max(0, num(a.cost_usd)), 0);
    for (const ag of agents) {
      const share = denom > 0 ? clamp01(num(ag.cost_usd) / denom) : 0;
      const isSelected = state.agent === ag.agent;
      const toggle = () => {
        state.agent = state.agent === ag.agent ? '' : ag.agent;
        renderAll();
      };
      const tr = el('tr', {
        className: `is-clickable${isSelected ? ' is-active' : ''}`,
        tabindex: '0',
        'aria-selected': String(isSelected),
        onClick: toggle,
        onKeydown: (e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            toggle();
          }
        },
      }, [
        el('td', null, [
          el('span', { className: 'agent-badge' }, [
            el('span', { className: agentDotClass(ag.agent) }),
            ag.agent,
          ]),
        ]),
        el('td', { className: 'num', textContent: fmtInt(ag.sessions) }),
        el('td', { className: 'num', textContent: fmtUSD(ag.cost_usd) }),
        el('td', null, [
          el('div', { className: 'share-cell' }, [
            makeShareSvg(share, false),
            el('span', { className: 'share-pct', textContent: fmtPercent(Math.round(share * 100)) }),
          ]),
        ]),
        el('td', { className: `num${num(ag.estimated_waste_usd) > 0 ? ' val-amber' : ''}`, textContent: fmtUSD(ag.estimated_waste_usd) }),
      ]);
      els.agentsBody.appendChild(tr);
    }
  }

  function buildSignalNode(sig, sess) {
    const sev = safeSeverity(sig.severity);
    const loc = localizeSignal(sig, sess);
    return el('div', { className: 'signal-item' }, [
      el('div', { className: 'signal-head' }, [
        el('div', { className: 'signal-title-wrap' }, [
          el('span', { className: `sev-pill sev-${sev}`, textContent: sevLabel(sev) }),
          el('strong', { textContent: loc.title }),
        ]),
        el('span', { className: 'mono val-amber', textContent: `~${fmtUSD(sig.estimated_waste_usd)}` }),
      ]),
      loc.detail ? el('div', { className: 'signal-detail', textContent: loc.detail }) : null,
      loc.tip ? el('div', { className: 'signal-tip' }, [
        makeTipIcon(),
        el('span', { textContent: loc.tip }),
      ]) : null,
    ]);
  }

  function renderWasteInspector(wasteSessions) {
    els.wasteGrid.replaceChildren();
    const filtered = wasteSessions.filter((s) => {
      if (!state.severity) return true;
      return (s.waste_signals || []).some((sig) => safeSeverity(sig.severity) === state.severity);
    });

    const totalWaste = filtered.reduce((acc, s) => acc + Math.max(0, num(s.estimated_waste_usd)), 0);
    els.wasteSummaryNote.textContent = t('waste.note_summary', {
      count: fmtInt(filtered.length),
      amount: fmtUSD(totalWaste),
    });

    if (filtered.length === 0) {
      let emptyKey = 'waste.empty_clean';
      if (state.sessions.length === 0) emptyKey = 'waste.empty_none';
      else if (hasActiveFilter()) emptyKey = 'waste.empty_filtered';
      els.wasteGrid.appendChild(el('div', { className: 'empty-state', textContent: t(emptyKey) }));
      return;
    }

    for (const sess of filtered.slice(0, state.wasteLimit)) {
      const rKey = repoKey(sess.repo_name);
      const rRaw = rawRepo(sess.repo_name);
      const rDisp = displayRepo(sess.repo_name);
      const bDisp = displayBranch(sess.git_branch);
      const cost = Math.max(0, num(sess.cost_usd));
      const waste = Math.max(0, num(sess.estimated_waste_usd));
      const wastePct = cost > 0 ? Math.round(clamp01(waste / cost) * 100) : 0;
      const meta = `${sess.agent} · ${bDisp}${sess.primary_model ? ' · ' + sess.primary_model : ''}`;

      const signals = (sess.waste_signals || []).filter((sig) => (
        !state.severity || safeSeverity(sig.severity) === state.severity
      ));

      const card = el('article', { className: 'waste-card' }, [
        el('div', { className: 'waste-card-head' }, [
          el('div', { className: 'waste-card-ident' }, [
            el('div', { className: 'waste-card-title', title: rDisp, textContent: rDisp }),
            el('div', { className: 'waste-card-meta', title: meta, textContent: meta }),
          ]),
          el('div', { className: 'waste-card-cost' }, [
            el('div', { textContent: t('waste.card_spend', { amount: fmtUSD(cost) }) }),
            el('div', { className: 'val-amber', textContent: t('waste.card_waste', { amount: fmtUSD(waste), pct: fmtPercent(wastePct) }) }),
          ]),
        ]),
        ...signals.map((sig) => buildSignalNode(sig, sess)),
        el('div', { className: 'waste-card-actions' }, [
          el('button', {
            type: 'button',
            className: 'btn btn-compact',
            textContent: t(state.repoKey === rKey ? 'btn.clear_repo' : 'btn.filter_repo'),
            onClick: () => {
              if (state.repoKey === rKey) {
                state.repo = '';
                state.repoKey = '';
                state.branch = '';
              } else {
                state.repo = rRaw;
                state.repoKey = rKey;
                state.branch = '';
              }
              renderAll();
            },
          }),
          el('button', {
            type: 'button',
            className: 'btn btn-primary btn-compact',
            textContent: t('btn.inspect'),
            onClick: () => openSessionDialog(sess),
          }),
        ]),
      ]);
      els.wasteGrid.appendChild(card);
    }

    if (filtered.length > state.wasteLimit) {
      els.wasteGrid.appendChild(el('div', { className: 'section-foot' }, [
        el('span', { className: 'panel-note', textContent: t('waste.showing', { shown: fmtInt(state.wasteLimit), total: fmtInt(filtered.length) }) }),
        el('button', {
          type: 'button',
          className: 'btn btn-secondary btn-compact',
          textContent: t('btn.show_all', { count: fmtInt(filtered.length) }),
          onClick: () => {
            state.wasteLimit = filtered.length;
            renderAll();
          },
        }),
      ]));
    } else if (filtered.length > 6 && state.wasteLimit > 6) {
      els.wasteGrid.appendChild(el('div', { className: 'section-foot' }, [
        el('span', { className: 'panel-note', textContent: t('waste.showing_all', { total: fmtInt(filtered.length) }) }),
        el('button', {
          type: 'button',
          className: 'btn btn-secondary btn-compact',
          textContent: t('btn.show_top', { count: 6 }),
          onClick: () => {
            state.wasteLimit = 6;
            renderAll();
          },
        }),
      ]));
    }
  }

  function renderReposTable(branches, totalCost) {
    els.reposBody.replaceChildren();
    const sorted = [...(branches || [])];
    const { col, dir } = state.repoSort;

    sorted.sort((a, b) => {
      const diff = (repoSortValue(a, col) - repoSortValue(b, col)) * dir;
      if (diff !== 0) return diff;
      return branchLabel(a).localeCompare(branchLabel(b));
    });

    updateSortHeaders('repos', col, dir);

    if (sorted.length === 0) {
      els.reposCount.textContent = t('branches.count_other', { count: fmtInt(0) });
      els.reposBody.appendChild(el('tr', null, [
        el('td', { colspan: 10, className: 'cell-empty', textContent: t('branches.empty') }),
      ]));
      syncTableFooter('repos-table', 0, state.reposLimit, 12, null);
      return;
    }

    const denom = totalCost > 0 ? totalCost : sorted.reduce((acc, b) => acc + Math.max(0, num(b.cost_usd)), 0);
    const shownRepos = sorted.slice(0, state.reposLimit);
    els.reposCount.textContent = shownRepos.length < sorted.length
      ? t('branches.count_partial', { shown: fmtInt(shownRepos.length), total: fmtInt(sorted.length) })
      : t(sorted.length === 1 ? 'branches.count_one' : 'branches.count_other', { count: fmtInt(sorted.length) });

    for (const br of shownRepos) {
      const rKey = repoKey(br.repo_name);
      const rRaw = rawRepo(br.repo_name);
      const bRaw = rawBranch(br.branch);
      const rDisp = displayRepo(br.repo_name);
      const bDisp = displayBranch(br.branch);
      const share = denom > 0 ? clamp01(num(br.cost_usd) / denom) : 0;
      const loc = Math.max(0, num(br.lines_added)) + Math.max(0, num(br.lines_removed));
      const isSelected = state.repoKey === rKey && state.branch === bRaw;
      const toggle = () => {
        if (isSelected) {
          state.repo = '';
          state.repoKey = '';
          state.branch = '';
        } else {
          state.repo = rRaw;
          state.repoKey = rKey;
          state.branch = bRaw;
        }
        renderAll();
      };

      const tr = el('tr', {
        className: `is-clickable${isSelected ? ' is-active' : ''}`,
        tabindex: '0',
        'aria-selected': String(isSelected),
        onClick: (e) => {
          if (e.target.closest('button')) return;
          toggle();
        },
        onKeydown: (e) => {
          if (e.target !== e.currentTarget) return;
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            toggle();
          }
        },
      }, [
        el('td', { className: 'cell-trunc-sm', title: rDisp }, [el('strong', { textContent: rDisp })]),
        el('td', { className: 'mono cell-trunc', title: bDisp, textContent: bDisp }),
        el('td', { className: 'num', textContent: fmtInt(br.sessions) }),
        el('td', { className: 'num', textContent: fmtUSD(br.cost_usd) }),
        el('td', null, [
          el('div', { className: 'share-cell' }, [
            makeShareSvg(share, false),
            el('span', { className: 'share-pct', textContent: fmtPercent(Math.round(share * 100)) }),
          ]),
        ]),
        el('td', { className: `num${num(br.estimated_waste_usd) > 0 ? ' val-amber' : ''}`, textContent: fmtUSD(br.estimated_waste_usd) }),
        el('td', { className: 'num', textContent: fmtLOC(br.lines_added, br.lines_removed) }),
        el('td', { className: 'num', textContent: loc > 0 ? fmtUSD(br.cost_per_100_loc) : '—' }),
        el('td', null, [
          el('span', { className: 'agent-badge' }, [
            el('span', { className: agentDotClass(br.top_agent) }),
            br.top_agent || '—',
          ]),
        ]),
        el('td', { className: 'num' }, [
          el('button', {
            type: 'button',
            className: 'btn btn-compact',
            textContent: t('btn.copy_pr'),
            onClick: (e) => {
              e.stopPropagation();
              const branchSessions = state.filteredSessions.filter((s) => (
                repoKey(s.repo_name) === rKey && rawBranch(s.git_branch) === bRaw
              ));
              const md = buildPRMarkdown(rRaw, bRaw, branchSessions, br);
              copyText(md, e.currentTarget, 'btn.copied', 'btn.copy_pr');
            },
          }),
        ]),
      ]);
      els.reposBody.appendChild(tr);
    }

    syncTableFooter('repos-table', sorted.length, state.reposLimit, 12, (nextLim) => {
      state.reposLimit = nextLim;
      renderAll();
    });
  }

  function repoSortValue(br, col) {
    switch (col) {
      case 'sessions': return num(br.sessions);
      case 'waste': return num(br.estimated_waste_usd);
      case 'loc': return Math.max(0, num(br.lines_added)) + Math.max(0, num(br.lines_removed));
      case 'costloc': return num(br.cost_per_100_loc);
      default: return num(br.cost_usd);
    }
  }

  function renderSessionsTable(sessions) {
    els.sessionsBody.replaceChildren();
    const sorted = [...sessions];
    const { col, dir } = state.sessSort;

    sorted.sort((a, b) => {
      const diff = (sessSortValue(a, col) - sessSortValue(b, col)) * dir;
      if (diff !== 0) return diff;
      return String(a.id || '').localeCompare(String(b.id || ''));
    });
    updateSortHeaders('sessions', col, dir);

    if (sorted.length === 0) {
      els.sessionsCount.textContent = fmtSessionCount(0);
      els.sessionsBody.appendChild(el('tr', null, [
        el('td', { colspan: 10, className: 'cell-empty', textContent: t('sessions.empty') }),
      ]));
      syncTableFooter('sessions-table', 0, state.sessionsLimit, 15, null);
      return;
    }

    const shownSess = sorted.slice(0, state.sessionsLimit);
    els.sessionsCount.textContent = shownSess.length < sorted.length
      ? t('sessions.count_partial', { shown: fmtInt(shownSess.length), total: fmtInt(sorted.length) })
      : fmtSessionCount(sorted.length);

    for (const s of shownSess) {
      const ts = sessionTimestamp(s);
      const dt = fmtDateTime(ts);
      const sigCount = (s.waste_signals || []).length;
      const sev = sigCount > 0 ? topSeverity(s) : 'ok';
      const rDisp = displayRepo(s.repo_name);
      const bDisp = displayBranch(s.git_branch);

      const tr = el('tr', {
        className: 'is-clickable',
        tabindex: '0',
        onClick: () => openSessionDialog(s),
        onKeydown: (e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            openSessionDialog(s);
          }
        },
      }, [
        el('td', { className: 'mono cell-muted', textContent: dt }),
        el('td', null, [
          el('span', { className: 'agent-badge' }, [
            el('span', { className: agentDotClass(s.agent) }),
            s.agent,
          ]),
        ]),
        el('td', { className: 'cell-trunc-sm', title: rDisp, textContent: rDisp }),
        el('td', { className: 'mono cell-trunc', title: bDisp, textContent: bDisp }),
        el('td', { className: 'mono cell-trunc-sm', title: s.primary_model || '—', textContent: s.primary_model || '—' }),
        el('td', { className: 'num', textContent: fmtUSD(s.cost_usd) }),
        el('td', { className: `num${num(s.estimated_waste_usd) > 0 ? ' val-amber' : ''}`, textContent: fmtUSD(s.estimated_waste_usd) }),
        el('td', { className: 'num', textContent: fmtLOC(s.lines_added, s.lines_removed) }),
        el('td', { className: 'num', textContent: fmtTok(sumTokens(s.tokens)) }),
        el('td', null, [
          sigCount > 0
            ? el('span', { className: `sev-pill sev-${sev}`, textContent: `${sevLabel(sev)} · ${sigCount}` })
            : el('span', { className: 'sev-pill sev-ok', textContent: t('sev.clean') }),
        ]),
      ]);
      els.sessionsBody.appendChild(tr);
    }

    syncTableFooter('sessions-table', sorted.length, state.sessionsLimit, 15, (nextLim) => {
      state.sessionsLimit = nextLim;
      renderAll();
    });
  }

  function syncTableFooter(tableId, total, limit, baseLimit, onChange) {
    const table = document.getElementById(tableId);
    if (!table || !table.parentElement) return;
    const section = table.parentElement.parentElement;
    const footId = `${tableId}-foot`;
    const existing = document.getElementById(footId);
    if (existing) existing.remove();

    if (total <= baseLimit || typeof onChange !== 'function') return;

    const foot = el('div', { id: footId, className: 'section-foot' });
    if (limit < total) {
      foot.appendChild(el('span', { className: 'panel-note', textContent: t('waste.showing', { shown: fmtInt(limit), total: fmtInt(total) }) }));
      foot.appendChild(el('div', { className: 'section-foot-actions' }, [
        el('button', {
          type: 'button',
          className: 'btn btn-secondary btn-compact',
          textContent: t('btn.show_more', { count: Math.min(25, total - limit) }),
          onClick: () => onChange(Math.min(total, limit + 25)),
        }),
        el('button', {
          type: 'button',
          className: 'btn btn-secondary btn-compact',
          textContent: t('btn.show_all', { count: fmtInt(total) }),
          onClick: () => onChange(total),
        }),
      ]));
    } else {
      foot.appendChild(el('span', { className: 'panel-note', textContent: t('waste.showing_all', { total: fmtInt(total) }) }));
      foot.appendChild(el('button', {
        type: 'button',
        className: 'btn btn-secondary btn-compact',
        textContent: t('btn.show_top', { count: baseLimit }),
        onClick: () => onChange(baseLimit),
      }));
    }
    section.appendChild(foot);
  }

  function sessSortValue(s, col) {
    switch (col) {
      case 'spend': return num(s.cost_usd);
      case 'waste': return num(s.estimated_waste_usd);
      case 'loc': return Math.max(0, num(s.lines_added)) + Math.max(0, num(s.lines_removed));
      case 'tokens': return sumTokens(s.tokens);
      default: return sessionTimestamp(s);
    }
  }

  function updateSortHeaders(tableKey, activeCol, dir) {
    const table = document.getElementById(`${tableKey}-table`);
    if (!table) return;
    for (const btn of table.querySelectorAll('.sort-btn')) {
      const isSorted = btn.dataset.col === activeCol;
      btn.classList.toggle('is-sorted', isSorted);
      const th = btn.closest('th');
      if (th) th.setAttribute('aria-sort', isSorted ? (dir < 0 ? 'descending' : 'ascending') : 'none');
      const ind = btn.querySelector('.sort-ind');
      if (ind) ind.textContent = isSorted ? (dir < 0 ? '▾' : '▴') : '';
    }
  }

  function renderSessionDialogContent(s) {
    const rDisp = displayRepo(s.repo_name);
    const bDisp = displayBranch(s.git_branch);
    els.dialogTitle.textContent = `${rDisp} / ${bDisp}`;
    els.dialogSubtitle.textContent = [
      s.agent,
      s.primary_model || '—',
      fmtDateTime(sessionTimestamp(s)),
      fmtDuration(s.duration_ms),
    ].join(' · ');

    const body = els.dialogBody;
    body.replaceChildren();

    const tok = s.tokens || {};
    const cachePct = cacheHitRatioOf(tok.input, tok.cache_read, tok.cache_write) * 100;
    const wasteVal = num(s.estimated_waste_usd);

    body.appendChild(el('div', { className: 'inspector-grid' }, [
      statBox(t('dialog.spend'), `${fmtUSD(s.cost_usd)} (${sourceLabel(s.cost_source)})`, ''),
      statBox(t('dialog.waste'), fmtUSD(wasteVal), wasteVal > 0 ? 'val-amber' : 'val-good'),
      statBox(t('dialog.cache'), fmtPercent(cachePct.toFixed(1)), 'val-accent'),
      statBox(t('dialog.diff'), t('dialog.diff_files', { loc: fmtLOC(s.lines_added, s.lines_removed), files: fmtInt(s.files_changed) }), ''),
      statBox(t('dialog.turns_errors'), t('dialog.turns_val', {
        turns: fmtInt(s.turn_count),
        errors: fmtInt(s.tool_error_count),
        streak: fmtInt(s.max_error_streak),
      }), ''),
      statBox(t('dialog.compactions'), t('dialog.comp_val', {
        compactions: fmtInt(s.compaction_count),
        aborts: fmtInt(s.aborted_count),
      }), ''),
    ]));

    if ((s.waste_signals || []).length > 0) {
      body.appendChild(el('h3', { className: 'dialog-section-title', textContent: t('dialog.signals') }));
      body.appendChild(el('div', { className: 'dialog-signals' }, s.waste_signals.map((sig) => buildSignalNode(sig, s))));
    }

    if ((s.models || []).length > 0) {
      body.appendChild(el('h3', { className: 'dialog-section-title', textContent: t('dialog.models') }));
      const table = el('table', { className: 'data-table' }, [
        el('thead', null, [
          el('tr', null, [
            el('th', { textContent: t('col.model') }),
            el('th', { className: 'num', textContent: t('col.spend') }),
            el('th', { className: 'num', textContent: t('col.input') }),
            el('th', { className: 'num', textContent: t('col.cache_read') }),
            el('th', { className: 'num', textContent: t('col.output') }),
          ]),
        ]),
        el('tbody', null, s.models.map((m) => el('tr', null, [
          el('td', { className: 'mono', textContent: m.model }),
          el('td', { className: 'num', textContent: fmtUSD(m.cost_usd) }),
          el('td', { className: 'num', textContent: fmtTok(m.tokens && m.tokens.input) }),
          el('td', { className: 'num', textContent: fmtTok(m.tokens && m.tokens.cache_read) }),
          el('td', { className: 'num', textContent: fmtTok(m.tokens && m.tokens.output) }),
        ]))),
      ]);
      body.appendChild(el('div', { className: 'table-scroll' }, [table]));
    }
  }

  function openSessionDialog(s) {
    state.activeSession = s;
    renderSessionDialogContent(s);
    if (typeof els.dialog.showModal === 'function') {
      els.dialog.showModal();
    } else {
      els.dialog.setAttribute('open', 'true');
    }
  }

  function statBox(label, value, valCls) {
    return el('div', { className: 'inspector-stat' }, [
      el('div', { className: 'inspector-stat-label', textContent: label }),
      el('div', { className: `inspector-stat-val ${valCls || ''}`, textContent: value }),
    ]);
  }

  function stripControl(val) {
    return String(val || '').replace(/[\u0000-\u001f\u007f]+/g, ' ').replace(/`/g, "'").trim();
  }

  function mdCode(val) {
    return stripControl(val).replace(/\|/g, '\\|');
  }

  function mdText(val) {
    return stripControl(val).replace(/([\\|<>\[\]()])/g, '\\$1');
  }

  function buildPRMarkdown(repoLbl, branchLbl, sessions, branchSummary, fixedPR) {
    const agg = aggregateSessions(sessions || []);
    const usePRDiff = Boolean(fixedPR && !branchSummary);
    const added = branchSummary ? Math.max(0, num(branchSummary.lines_added)) : (usePRDiff ? Math.max(0, num(fixedPR.linesAdded)) : agg.linesAdded);
    const removed = branchSummary ? Math.max(0, num(branchSummary.lines_removed)) : (usePRDiff ? Math.max(0, num(fixedPR.linesRemoved)) : agg.linesRemoved);
    const totalLoc = added + removed;
    const spend = branchSummary ? Math.max(0, num(branchSummary.cost_usd)) : agg.totalCost;
    const waste = branchSummary ? Math.max(0, num(branchSummary.estimated_waste_usd)) : agg.totalWaste;
    const sessCount = branchSummary ? Math.round(num(branchSummary.sessions)) : agg.sessionsCount;
    const costPer100 = totalLoc > 0 ? fmtUSD((spend / totalLoc) * 100) : '-';
    const locStr = totalLoc > 0 ? `+${added}/-${removed}` : '-';

    const lines = [
      `### \`gitspend\` AI Spend — \`${mdCode(repoLbl)}\`${branchLbl ? ` (\`${mdCode(branchLbl)}\`)` : ''}`,
      '',
      '| Metric | Value |',
      '| :--- | :--- |',
      `| **Spend** | **${fmtUSD(spend)}** (Est. waste: ${fmtUSD(waste)}) |`,
      `| **Sessions** | ${sessCount} |`,
      `| **Lines changed** | \`${locStr}\` |`,
      `| **$/100 LOC** | ${costPer100} |`,
      `| **Cache hit** | ${fmtPercent((agg.cacheHitRatio * 100).toFixed(1))} |`,
    ];

    const modelAgg = new Map();
    for (const s of (sessions || [])) {
      const mods = (s.models && s.models.length > 0)
        ? s.models
        : (s.primary_model ? [{ model: s.primary_model, cost_usd: num(s.cost_usd), tokens: s.tokens }] : []);
      for (const m of mods) {
        if (!m.model) continue;
        let cur = modelAgg.get(m.model);
        if (!cur) {
          cur = { model: m.model, cost: 0, tokens: 0 };
          modelAgg.set(m.model, cur);
        }
        cur.cost += Math.max(0, num(m.cost_usd));
        cur.tokens += sumTokens(m.tokens);
      }
    }

    const models = Array.from(modelAgg.values()).sort((a, b) => b.cost - a.cost);
    if (models.length > 0) {
      lines.push('', '**Models:**');
      for (const m of models.slice(0, 6)) {
        lines.push(`- \`${mdCode(m.model)}\`: ${fmtUSD(m.cost)} (${fmtTok(m.tokens)} tokens)`);
      }
    }

    const signals = [];
    for (const s of (sessions || [])) {
      for (const sig of (s.waste_signals || [])) signals.push(sig);
    }
    if (signals.length > 0) {
      lines.push('', '> **Waste signals:**');
      for (const sig of signals.slice(0, 6)) {
        lines.push(`> - **${mdText(sig.title || sig.kind)}** (\`${mdCode(safeSeverity(sig.severity))}\`, ~${fmtUSD(sig.estimated_waste_usd)}): ${mdText(sig.detail)}`);
      }
    }

    return lines.join('\n') + '\n';
  }

  function resetCopyButton(btn) {
    const entry = copyTimers.get(btn);
    if (!entry) return;
    window.clearTimeout(entry.id);
    copyTimers.delete(btn);
    activeCopyButtons.delete(btn);
    btn.classList.remove('is-copied');
    entry.label.textContent = t(entry.defaultKey);
  }

  async function copyText(text, btn, doneKey, defaultKey) {
    let copied = false;
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      try {
        await navigator.clipboard.writeText(text);
        copied = true;
      } catch (_) {
        copied = false;
      }
    }

    if (!copied) {
      const prevFocus = document.activeElement;
      const ta = el('textarea', { className: 'sr-only', readonly: '' });
      ta.value = text;
      document.body.appendChild(ta);
      ta.focus({ preventScroll: true });
      ta.select();
      try {
        copied = document.execCommand('copy');
      } catch (_) {
        copied = false;
      }
      document.body.removeChild(ta);
      if (prevFocus && typeof prevFocus.focus === 'function') {
        prevFocus.focus({ preventScroll: true });
      }
    }

    const prev = copyTimers.get(btn);
    if (prev) window.clearTimeout(prev.id);

    const targetLabel = btn === els.copyMdBtn ? els.copyMdLabel : btn;
    if (copied) {
      const doneText = t(doneKey);
      btn.classList.add('is-copied');
      targetLabel.textContent = doneText;
      els.liveStatus.textContent = t('live.copied', { label: doneText });
    } else {
      btn.classList.remove('is-copied');
      targetLabel.textContent = t('btn.copy_failed');
    }

    const id = window.setTimeout(() => resetCopyButton(btn), 2000);
    copyTimers.set(btn, { id, label: targetLabel, defaultKey });
    activeCopyButtons.add(btn);
  }

  function exportFilteredJSON() {
    if (!state.summary) return;
    const filteredSessions = state.sessions.filter(sessionMatches);
    const payload = {
      exported_at: new Date().toISOString(),
      filters: {
        agent: state.agent || null,
        repo: state.repo || null,
        branch: state.branch || null,
        date: state.date || null,
        waste_only: state.wasteOnly,
        severity: state.severity || null,
        query: state.q || null,
      },
      metrics: computeScopedMetrics(filteredSessions),
      sessions: filteredSessions,
    };

    const blob = new Blob([JSON.stringify(payload, null, 2)], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const stamp = new Date().toISOString().slice(0, 10);
    const a = el('a', { href: url, download: `gitspend-export-${stamp}.json` });
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    els.liveStatus.textContent = t('live.exported');
  }

  function populateRepoSelect(repos) {
    els.repoFilter.replaceChildren(el('option', { value: '', textContent: t('filter.all_repos') }));
    const seen = new Set();
    for (const r of (repos || [])) {
      const key = repoKey(r.repo_name);
      if (seen.has(key)) continue;
      seen.add(key);
      els.repoFilter.appendChild(el('option', {
        value: key,
        textContent: `${displayRepo(r.repo_name)} (${fmtUSD(r.cost_usd)})`,
        'data-raw': rawRepo(r.repo_name),
      }));
    }
    els.repoFilter.value = state.repoKey;
  }

  function setActionsDisabled(disabled) {
    els.exportBtn.disabled = disabled;
    els.copyMdBtn.disabled = disabled;
  }

  function renderLoadError() {
    const reason = state.loadErrorKey === 'unreachable'
      ? t('error.unreachable')
      : (state.loadErrorKey === 'invalid_demo' ? t('error.invalid_demo') : state.loadErrorReason);
    els.errorText.textContent = t('error.load', { reason });
    els.errorBanner.classList.remove('hidden');
  }

  async function loadDashboard() {
    const seq = ++state.loadSeq;
    if (state.loadController) {
      state.loadController.abort();
      state.loadController = null;
    }
    state.loadErrorKey = null;
    state.loadErrorReason = '';
    els.errorBanner.classList.add('hidden');
    if (!state.summary) setActionsDisabled(true);

    try {
      if (demoData) {
        let sample;
        try {
          sample = JSON.parse(demoData.textContent || '');
        } catch (_) {
          const err = new Error('invalid_demo');
          err.code = 'invalid_demo';
          throw err;
        }
        if (!sample || !sample.summary || !Array.isArray(sample.sessions)) {
          const err = new Error('invalid_demo');
          err.code = 'invalid_demo';
          throw err;
        }
        state.summary = sample.summary;
        state.sessions = sample.sessions;
        // Bucket demo bars in the viewer's local timezone so bar clicks always match.
        state.demoDaily = aggregateSessions(sample.sessions).daily;
        if (!state.demoInitialized) {
          state.demoInitialized = true;
          state.reviewPreference = { repo_name: 'checkout', branch: 'feat/express-pay' };
          els.reviewBudget.value = '15';
        }
        updateDemoPlan();
      } else {
        const controller = new AbortController();
        state.loadController = controller;
        const [sumRes, sessRes, planRes] = await Promise.all([
          fetch('/api/summary', { signal: controller.signal }),
          fetch('/api/sessions', { signal: controller.signal }),
          fetch('/api/plan', { signal: controller.signal }),
        ]);
        if (seq !== state.loadSeq) return;
        if (!sumRes.ok || !sessRes.ok || !planRes.ok) {
          throw new Error(`HTTP ${sumRes.status}/${sessRes.status}/${planRes.status}`);
        }
        const [sumData, sessData, plan] = await Promise.all([sumRes.json(), sessRes.json(), planRes.json()]);
        if (seq !== state.loadSeq) return;
        state.loadController = null;
        state.summary = sumData || {};
        state.sessions = Array.isArray(sessData) ? sessData : [];
        state.proActive = Boolean(plan && plan.pro_active === true);
      }

      setActionsDisabled(false);
      updateHeaderMeta();
      populateRepoSelect(state.summary.repos);
      renderAll();
    } catch (err) {
      if (seq !== state.loadSeq || (err && err.name === 'AbortError')) return;
      state.loadController = null;
      if (err && err.code === 'invalid_demo') {
        state.loadErrorKey = 'invalid_demo';
      } else if (err && err.message) {
        state.loadErrorKey = 'custom';
        state.loadErrorReason = err.message;
      } else {
        state.loadErrorKey = 'unreachable';
      }
      renderLoadError();
      if (!state.summary) {
        renderUnavailableKPIs();
        renderUnavailableReview();
        els.metaUpdated.textContent = '';
      }
    }
  }

  function setPlanBadge(label, proActive) {
    els.planBadge.textContent = label;
    els.planBadge.dataset.plan = proActive ? 'pro' : 'free';
    els.planBadge.classList.remove('hidden');
    els.reviewExportHelp.textContent = t(proActive ? 'review.export_pro' : 'review.preview_note');
    els.reviewBudgetHelp.textContent = t(proActive ? 'review.budget_pro' : 'review.budget_note');
    els.exampleExport.textContent = 'gitspend export --days 30 --format html' + (proActive ? '' : ' --preview');
    els.exampleGuard.textContent = 'gitspend guard --days 30 --max-daily 25' + (proActive ? '' : ' --dry-run');
  }

  function updateDemoPlan() {
    if (!demoPlan) return;
    const [badgeKey, descKey, isPro] = DEMO_PLAN_KEYS[demoPlan.value] || DEMO_PLAN_KEYS.free;
    setPlanBadge(t(badgeKey), isPro);
    if (demoPlanDetails) demoPlanDetails.textContent = t(descKey);
  }

  function wireEvents() {
    new ResizeObserver(() => {
      const svg = els.dailySvg;
      const box = svg.viewBox.baseVal;
      if (chartDays && svg.clientWidth && (box.width !== svg.clientWidth || box.height !== svg.clientHeight)) {
        renderDailyChart(chartDays);
      }
    }).observe(els.dailyChartStage);

    if (els.langSelect) {
      els.langSelect.addEventListener('change', (e) => {
        setLang(e.target.value, true, true);
      });
    }

    window.addEventListener('storage', (e) => {
      if (e.key === STORAGE_KEY && e.newValue) {
        const next = normalizeLang(e.newValue);
        if (next && next !== state.lang) setLang(next, false, false);
      }
    });

    els.retryBtn.addEventListener('click', loadDashboard);
    if (demoPlan) demoPlan.addEventListener('change', () => {
      for (const btn of commandButtons) resetCopyButton(btn);
      updateDemoPlan();
    });
    const commandButtons = document.querySelectorAll('[data-copy-command]');
    for (const btn of commandButtons) {
      const command = document.getElementById(btn.dataset.copyCommand);
      btn.addEventListener('click', () => copyText(command.textContent, btn, 'btn.copied', btn.dataset.i18n));
    }

    els.reviewSelect.addEventListener('change', () => {
      state.reviewPreference = state.reviewBranches[Number(els.reviewSelect.value)] || null;
      renderSelectedBranch();
    });

    els.reviewBudget.addEventListener('input', renderReviewBudget);

    els.reviewPreviewToggle.addEventListener('click', () => {
      const opened = els.reviewPreviewToggle.getAttribute('aria-expanded') !== 'true';
      els.reviewPreviewToggle.setAttribute('aria-expanded', String(opened));
      updatePreviewToggleLabel();
      els.reviewPreview.classList.toggle('hidden', !opened);
    });

    els.agentPills.addEventListener('click', (e) => {
      const btn = e.target.closest('.filter-pill');
      if (!btn) return;
      state.agent = btn.dataset.agent || '';
      renderAll();
    });

    els.severityTabs.addEventListener('click', (e) => {
      const btn = e.target.closest('.filter-pill');
      if (!btn) return;
      state.severity = btn.dataset.sev || '';
      renderAll();
    });

    els.repoFilter.addEventListener('change', (e) => {
      const opt = e.target.selectedOptions && e.target.selectedOptions[0];
      state.repoKey = e.target.value;
      state.repo = state.repoKey ? ((opt && opt.getAttribute('data-raw')) || state.repoKey) : '';
      state.branch = '';
      renderAll();
    });

    els.searchInput.addEventListener('input', (e) => {
      state.q = e.target.value.trim();
      renderAll();
    });

    els.wasteOnlyBtn.addEventListener('click', () => {
      state.wasteOnly = !state.wasteOnly;
      renderAll();
    });

    els.branchChipBtn.addEventListener('click', () => {
      state.branch = '';
      renderAll();
    });

    els.dateChipBtn.addEventListener('click', () => {
      state.date = '';
      renderAll();
    });

    els.resetBtn.addEventListener('click', () => {
      state.agent = '';
      state.repo = '';
      state.repoKey = '';
      state.branch = '';
      state.date = '';
      state.severity = '';
      state.wasteOnly = false;
      state.q = '';
      els.searchInput.value = '';
      renderAll();
    });

    document.querySelectorAll('.sort-btn').forEach((btn) => {
      btn.addEventListener('click', () => {
        const tbl = btn.dataset.table;
        const col = btn.dataset.col;
        const target = tbl === 'repos' ? state.repoSort : state.sessSort;
        if (target.col === col) target.dir *= -1;
        else {
          target.col = col;
          target.dir = -1;
        }
        renderAll();
      });
    });

    els.copyMdBtn.addEventListener('click', () => {
      if (!state.summary) return;
      const filtered = state.sessions.filter(sessionMatches);
      const pr = state.summary.pr;
      const repoLbl = state.repo || (pr && pr.repo_name) || 'all repositories';
      const branchLbl = state.branch || (pr && pr.head_branch) || (state.agent ? `agent:${state.agent}` : '');
      const fixedPR = pr ? { linesAdded: state.summary.total_lines_added, linesRemoved: state.summary.total_lines_removed } : null;
      const md = buildPRMarkdown(repoLbl, branchLbl, filtered, null, fixedPR);
      copyText(md, els.copyMdBtn, 'btn.copied_md', 'btn.copy_md');
    });

    els.exportBtn.addEventListener('click', exportFilteredJSON);

    els.dialogCloseBtn.addEventListener('click', () => {
      if (typeof els.dialog.close === 'function') els.dialog.close();
      else {
        els.dialog.removeAttribute('open');
        state.activeSession = null;
      }
    });

    els.dialog.addEventListener('close', () => {
      state.activeSession = null;
    });

    els.dialog.addEventListener('click', (e) => {
      if (e.target === els.dialog && typeof els.dialog.close === 'function') {
        els.dialog.close();
      }
    });
  }

  state.lang = detectInitialLang();
  applyStaticI18n();
  renderWithCode(els.reviewScope, t('review.scope'), 'gitspend serve --base main');
  renderWithCode(els.emptyHint, t('empty.hint'), 'gitspend serve --days 0');
  wireEvents();
  loadDashboard();
})();
