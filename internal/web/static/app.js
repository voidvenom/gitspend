(() => {
  'use strict';

  const SVG_NS = 'http://www.w3.org/2000/svg';

  const state = {
    summary: null,
    sessions: [],
    agent: '',
    repo: '',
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
  };

  const els = {
    windowPill: document.getElementById('window-pill'),
    metaUpdated: document.getElementById('meta-updated'),
    liveStatus: document.getElementById('live-status'),
    errorBanner: document.getElementById('error-banner'),
    errorText: document.getElementById('error-text'),
    retryBtn: document.getElementById('retry-btn'),
    exportBtn: document.getElementById('export-json-btn'),
    copyMdBtn: document.getElementById('copy-md-btn'),
    copyMdLabel: document.getElementById('copy-md-label'),
    agentPills: document.getElementById('agent-pills'),
    repoFilter: document.getElementById('repo-filter'),
    searchInput: document.getElementById('search-input'),
    wasteOnlyBtn: document.getElementById('waste-only-btn'),
    dateChipBtn: document.getElementById('date-chip-btn'),
    resetBtn: document.getElementById('reset-filters-btn'),
    scopeCount: document.getElementById('scope-count'),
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

  function fmtUSD(v) {
    if (!v || v <= 0) return '$0.00';
    return v < 0.01 ? '$' + v.toFixed(4) : '$' + v.toFixed(2);
  }

  function fmtTok(n) {
    if (!n) return '0';
    if (n >= 1e9) return (n / 1e9).toFixed(2) + 'B';
    if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M';
    if (n >= 1e3) return (n / 1e3).toFixed(1) + 'K';
    return String(n);
  }

  function fmtLOC(a, r) {
    return (a === 0 && r === 0) ? '-' : `+${a}/-${r}`;
  }

  function fmtDuration(ms) {
    if (!ms || ms <= 0) return '-';
    const sec = Math.floor(ms / 1000);
    if (sec < 60) return `${sec}s`;
    const min = Math.floor(sec / 60);
    if (min < 60) return `${min}m ${sec % 60}s`;
    const hr = Math.floor(min / 60);
    return `${hr}h ${min % 60}m`;
  }

  function sessionLocalDate(s) {
    const raw = s.end_time && !s.end_time.startsWith('0001-') ? s.end_time : s.start_time;
    if (!raw || raw.startsWith('0001-')) return '';
    const d = new Date(raw);
    if (Number.isNaN(d.getTime())) return '';
    const y = d.getFullYear();
    const m = String(d.getMonth() + 1).padStart(2, '0');
    const day = String(d.getDate()).padStart(2, '0');
    return `${y}-${m}-${day}`;
  }

  function sessionTimestamp(s) {
    const raw = s.end_time && !s.end_time.startsWith('0001-') ? s.end_time : s.start_time;
    if (!raw || raw.startsWith('0001-')) return 0;
    const t = Date.parse(raw);
    return Number.isNaN(t) ? 0 : t;
  }

  function sumTokens(t) {
    if (!t) return 0;
    return (t.input || 0) + (t.output || 0) + (t.cache_read || 0) + (t.cache_write || 0) + (t.reasoning || 0);
  }

  function topSeverity(s) {
    const order = { high: 3, medium: 2, low: 1 };
    let best = '';
    let rank = 0;
    for (const sig of (s.waste_signals || [])) {
      const sev = String(sig.severity || '').toLowerCase();
      if ((order[sev] || 0) > rank) {
        rank = order[sev];
        best = sev;
      }
    }
    return best || 'low';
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
    const pct = Math.max(0, Math.min(1, ratio || 0));
    const width = 68;
    const fillW = pct > 0 ? Math.max(2, Math.round(pct * width)) : 0;
    return svgEl('svg', {
      class: 'share-svg',
      viewBox: `0 0 ${width} 8`,
      'aria-hidden': 'true',
    }, [
      svgEl('rect', { x: 0, y: 1, width, height: 6, rx: 3, fill: '#262c36' }),
      fillW > 0 ? svgEl('rect', {
        x: 0,
        y: 1,
        width: fillW,
        height: 6,
        rx: 3,
        fill: isWaste ? '#f59e0b' : '#38bdf8',
      }) : null,
    ]);
  }

  function hasActiveFilter() {
    return Boolean(state.agent || state.repo || state.branch || state.date || state.wasteOnly || state.q || state.severity);
  }

  function sessionMatches(s) {
    if (state.agent && s.agent !== state.agent) return false;
    if (state.repo && (s.repo_name || 'unattributed') !== state.repo) return false;
    if (state.branch && (s.git_branch || '(unknown)') !== state.branch) return false;
    if (state.date && sessionLocalDate(s) !== state.date) return false;
    if (state.wasteOnly && !(s.waste_signals && s.waste_signals.length > 0)) return false;
    if (state.q) {
      const q = state.q.toLowerCase();
      const hay = [
        s.repo_name,
        s.git_branch,
        s.primary_model,
        s.title,
        s.agent,
        ...(s.waste_signals || []).map((sig) => `${sig.title} ${sig.severity} ${sig.detail}`),
      ].join(' ').toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  }

  function computeScopedMetrics(filteredSessions) {
    const base = state.summary || {};
    const usingSummaryDirect = !state.agent && !state.repo && !state.branch && !state.date && !state.wasteOnly && !state.q;
    if (usingSummaryDirect) {
      return {
        sessionsCount: base.session_count || 0,
        totalCost: base.total_cost_usd || 0,
        totalWaste: base.estimated_waste_usd || 0,
        wasteRatio: base.waste_ratio || 0,
        cacheHitRatio: base.cache_hit_ratio || 0,
        cacheRead: base.total_tokens?.cache_read || 0,
        linesAdded: base.total_lines_added || 0,
        linesRemoved: base.total_lines_removed || 0,
        costPer100LOC: base.cost_per_100_loc || 0,
        daily: base.daily || [],
        agents: base.agents || [],
        wasteSessions: base.top_waste_sessions || [],
        branches: base.branches || [],
      };
    }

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
    const wasteSessions = [];

    for (const s of filteredSessions) {
      const cost = s.cost_usd || 0;
      const waste = s.estimated_waste_usd || 0;
      const tok = s.tokens || {};
      totalCost += cost;
      totalWaste += waste;
      inTok += tok.input || 0;
      cacheRead += tok.cache_read || 0;
      cacheWrite += tok.cache_write || 0;
      linesAdded += s.lines_added || 0;
      linesRemoved += s.lines_removed || 0;

      const agKey = s.agent || 'unknown';
      if (!agentMap.has(agKey)) {
        agentMap.set(agKey, { agent: agKey, sessions: 0, cost_usd: 0, estimated_waste_usd: 0, tokens: 0 });
      }
      const ag = agentMap.get(agKey);
      ag.sessions += 1;
      ag.cost_usd += cost;
      ag.estimated_waste_usd += waste;
      ag.tokens += sumTokens(tok);

      const day = sessionLocalDate(s);
      if (day) {
        if (!dailyMap.has(day)) {
          dailyMap.set(day, { date: day, sessions: 0, cost_usd: 0, estimated_waste_usd: 0, lines_changed: 0 });
        }
        const dp = dailyMap.get(day);
        dp.sessions += 1;
        dp.cost_usd += cost;
        dp.estimated_waste_usd += waste;
        dp.lines_changed += (s.lines_added || 0) + (s.lines_removed || 0);
      }

      const rName = s.repo_name || 'unattributed';
      const bName = s.git_branch || '(unknown)';
      const bKey = `${rName}\u0000${bName}`;
      if (!branchMap.has(bKey)) {
        branchMap.set(bKey, {
          repo_name: rName,
          branch: bName,
          sessions: 0,
          cost_usd: 0,
          estimated_waste_usd: 0,
          lines_added: 0,
          lines_removed: 0,
          cost_per_100_loc: 0,
          top_agent: agKey,
          _agentSpend: new Map(),
        });
      }
      const br = branchMap.get(bKey);
      br.sessions += 1;
      br.cost_usd += cost;
      br.estimated_waste_usd += waste;
      br.lines_added += s.lines_added || 0;
      br.lines_removed += s.lines_removed || 0;
      br._agentSpend.set(agKey, (br._agentSpend.get(agKey) || 0) + cost);

      if (s.waste_signals && s.waste_signals.length > 0) {
        wasteSessions.push(s);
      }
    }

    const denom = inTok + cacheRead + cacheWrite;
    const cacheHitRatio = denom > 0 ? cacheRead / denom : 0;
    const loc = linesAdded + linesRemoved;
    const costPer100LOC = loc > 0 ? (totalCost / loc) * 100 : 0;

    const agents = Array.from(agentMap.values()).sort((a, b) => b.cost_usd - a.cost_usd);
    const daily = Array.from(dailyMap.values()).sort((a, b) => a.date.localeCompare(b.date));
    const branches = Array.from(branchMap.values()).map((br) => {
      const bLoc = br.lines_added + br.lines_removed;
      br.cost_per_100_loc = bLoc > 0 ? (br.cost_usd / bLoc) * 100 : 0;
      let topAg = br.top_agent;
      let bestVal = -1;
      for (const [k, val] of br._agentSpend.entries()) {
        if (val > bestVal) {
          bestVal = val;
          topAg = k;
        }
      }
      br.top_agent = topAg;
      return br;
    });
    wasteSessions.sort((a, b) => (b.estimated_waste_usd || 0) - (a.estimated_waste_usd || 0));

    return {
      sessionsCount: filteredSessions.length,
      totalCost,
      totalWaste,
      wasteRatio: totalCost > 0 ? totalWaste / totalCost : 0,
      cacheHitRatio,
      cacheRead,
      linesAdded,
      linesRemoved,
      costPer100LOC,
      daily,
      agents,
      wasteSessions,
      branches,
    };
  }

  function renderAll() {
    if (!state.summary) return;
    const filteredSessions = state.sessions.filter(sessionMatches);
    const scoped = computeScopedMetrics(filteredSessions);

    syncFilterControls(filteredSessions.length);
    renderKPIs(scoped);
    renderDailyChart(scoped.daily);
    renderAgentsTable(scoped.agents, scoped.totalCost);
    renderWasteInspector(scoped.wasteSessions);
    renderReposTable(scoped.branches, scoped.totalCost);
    renderSessionsTable(filteredSessions);
  }

  function syncFilterControls(shownCount) {
    const total = state.sessions.length;
    els.scopeCount.textContent = shownCount === total
      ? `${total} sessions`
      : `${shownCount} / ${total} sessions`;

    for (const btn of els.agentPills.querySelectorAll('.filter-pill')) {
      const active = (btn.dataset.agent || '') === state.agent;
      btn.classList.toggle('is-active', active);
      btn.setAttribute('aria-pressed', active ? 'true' : 'false');
    }

    for (const btn of els.severityTabs.querySelectorAll('.filter-pill')) {
      const active = (btn.dataset.sev || '') === state.severity;
      btn.classList.toggle('is-active', active);
      btn.setAttribute('aria-pressed', active ? 'true' : 'false');
    }

    els.wasteOnlyBtn.classList.toggle('is-active', state.wasteOnly);
    els.wasteOnlyBtn.setAttribute('aria-pressed', state.wasteOnly ? 'true' : 'false');

    if (state.date) {
      els.dateChipBtn.textContent = `Day: ${state.date} ×`;
      els.dateChipBtn.classList.remove('hidden');
    } else {
      els.dateChipBtn.classList.add('hidden');
    }

    if (els.repoFilter.value !== state.repo) {
      els.repoFilter.value = state.repo;
    }

    els.resetBtn.classList.toggle('hidden', !hasActiveFilter());
  }

  function renderKPIs(scoped) {
    const kpiVals = [els.kpiSpend, els.kpiWaste, els.kpiCache, els.kpiLoc, els.kpiAlerts];
    for (const node of kpiVals) node.classList.remove('metric-skeleton');

    els.kpiSpend.textContent = fmtUSD(scoped.totalCost);
    els.kpiSpendSub.textContent = `${scoped.sessionsCount} session${scoped.sessionsCount === 1 ? '' : 's'}`;

    els.kpiWaste.textContent = fmtUSD(scoped.totalWaste);
    els.kpiWasteSub.textContent = `${(scoped.wasteRatio * 100).toFixed(1)}% of total spend`;

    els.kpiCache.textContent = `${(scoped.cacheHitRatio * 100).toFixed(1)}%`;
    els.kpiCacheSub.textContent = `${fmtTok(scoped.cacheRead)} cached read`;

    const totalLoc = scoped.linesAdded + scoped.linesRemoved;
    els.kpiLoc.textContent = totalLoc > 0 ? fmtUSD(scoped.costPer100LOC) : '-';
    els.kpiLocSub.textContent = totalLoc > 0 ? `${fmtLOC(scoped.linesAdded, scoped.linesRemoved)} LOC` : 'No committed diff lines';

    const highCount = scoped.wasteSessions.filter((s) => topSeverity(s) === 'high').length;
    els.kpiAlerts.textContent = String(scoped.wasteSessions.length);
    els.kpiAlerts.classList.remove('val-red', 'val-amber', 'val-good');
    if (highCount > 0) els.kpiAlerts.classList.add('val-red');
    else if (scoped.wasteSessions.length > 0) els.kpiAlerts.classList.add('val-amber');
    else els.kpiAlerts.classList.add('val-good');

    els.kpiAlertsSub.textContent = scoped.wasteSessions.length === 0
      ? 'Clean run'
      : `${highCount} high severity`;
  }

  function renderDailyChart(daily) {
    const svg = els.dailySvg;
    svg.replaceChildren();
    hideTooltip();

    if (!daily || daily.length === 0) {
      svg.appendChild(svgEl('text', {
        x: 380,
        y: 112,
        'text-anchor': 'middle',
        class: 'chart-axis-text',
      }, [document.createTextNode('No daily activity in current scope')]));
      return;
    }

    const W = 760;
    const H = 220;
    const padL = 52;
    const padR = 16;
    const padT = 16;
    const padB = 28;
    const plotW = W - padL - padR;
    const plotH = H - padT - padB;

    const maxCost = Math.max(0.01, ...daily.map((d) => d.cost_usd || 0));
    const ticks = 4;

    for (let i = 0; i <= ticks; i++) {
      const val = (maxCost / ticks) * i;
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
      }, [document.createTextNode(fmtUSD(val))]));
    }

    const n = daily.length;
    const slotW = plotW / n;
    const barW = Math.max(6, Math.min(34, slotW * 0.66));
    const labelStep = Math.max(1, Math.ceil(n / 10));

    daily.forEach((d, idx) => {
      const cost = Math.max(0, d.cost_usd || 0);
      const waste = Math.min(cost, Math.max(0, d.estimated_waste_usd || 0));
      const base = Math.max(0, cost - waste);

      const totalH = cost > 0 ? Math.max(3, (cost / maxCost) * plotH) : 0;
      const wasteH = cost > 0 ? (waste / cost) * totalH : 0;
      const baseH = Math.max(0, totalH - wasteH);

      const x = padL + idx * slotW + (slotW - barW) / 2;
      const topY = padT + plotH - totalH;
      const baseY = padT + plotH - baseH;

      const isSelected = state.date === d.date;
      const g = svgEl('g', {
        class: `chart-bar-group${isSelected ? ' is-selected' : ''}`,
        tabindex: '0',
        role: 'button',
        'aria-label': `${d.date}: spend ${fmtUSD(cost)}, waste ${fmtUSD(waste)}, ${d.sessions} sessions`,
      });

      if (baseH > 0) {
        g.appendChild(svgEl('rect', {
          x: x.toFixed(1),
          y: baseY.toFixed(1),
          width: barW.toFixed(1),
          height: baseH.toFixed(1),
          rx: wasteH > 0 ? 0 : 3,
          class: 'chart-bar-base',
        }));
      }

      if (wasteH > 0) {
        g.appendChild(svgEl('rect', {
          x: x.toFixed(1),
          y: topY.toFixed(1),
          width: barW.toFixed(1),
          height: wasteH.toFixed(1),
          rx: 3,
          class: 'chart-bar-waste',
        }));
      }

      if (totalH > 0) {
        g.appendChild(svgEl('rect', {
          x: (x - 1).toFixed(1),
          y: (topY - 1).toFixed(1),
          width: (barW + 2).toFixed(1),
          height: (totalH + 2).toFixed(1),
          rx: 3,
          class: 'chart-bar-outline',
        }));
      }

      const hitRect = svgEl('rect', {
        x: (padL + idx * slotW).toFixed(1),
        y: padT,
        width: slotW.toFixed(1),
        height: plotH,
        class: 'chart-bar-hit',
      });
      g.appendChild(hitRect);

      const showTip = () => positionTooltip(d, x + barW / 2, topY, W);
      g.addEventListener('mouseenter', showTip);
      g.addEventListener('focus', showTip);
      g.addEventListener('mouseleave', hideTooltip);
      g.addEventListener('blur', hideTooltip);
      g.addEventListener('click', () => toggleDateFilter(d.date));
      g.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          toggleDateFilter(d.date);
        }
      });

      svg.appendChild(g);

      if (idx % labelStep === 0 || idx === n - 1) {
        svg.appendChild(svgEl('text', {
          x: (x + barW / 2).toFixed(1),
          y: H - 8,
          'text-anchor': 'middle',
          class: 'chart-axis-text',
        }, [document.createTextNode(d.date.slice(5))]));
      }
    });
  }

  function positionTooltip(d, svgX, svgY, svgW) {
    const tt = els.chartTooltip;
    tt.replaceChildren();
    const wastePct = d.cost_usd > 0 ? ((d.estimated_waste_usd / d.cost_usd) * 100).toFixed(1) : '0.0';

    tt.appendChild(el('div', { className: 'tooltip-date', textContent: d.date }));
    tt.appendChild(el('div', { className: 'tooltip-row' }, [
      el('span', { textContent: 'Spend' }),
      el('strong', { textContent: fmtUSD(d.cost_usd) }),
    ]));
    tt.appendChild(el('div', { className: 'tooltip-row' }, [
      el('span', { textContent: 'Est. waste' }),
      el('strong', { className: 'val-amber', textContent: `${fmtUSD(d.estimated_waste_usd)} (${wastePct}%)` }),
    ]));
    tt.appendChild(el('div', { className: 'tooltip-row' }, [
      el('span', { textContent: 'Sessions' }),
      el('strong', { textContent: String(d.sessions || 0) }),
    ]));
    tt.appendChild(el('div', { className: 'tooltip-row' }, [
      el('span', { textContent: 'Lines changed' }),
      el('strong', { textContent: String(d.lines_changed || 0) }),
    ]));

    tt.classList.remove('hidden');

    const stageRect = els.dailyChartStage.getBoundingClientRect();
    const px = (svgX / svgW) * stageRect.width;
    const py = (svgY / 220) * stageRect.height;
    const ttW = tt.offsetWidth || 200;
    const left = Math.max(8, Math.min(stageRect.width - ttW - 8, px - ttW / 2));
    const top = Math.max(4, py - (tt.offsetHeight || 96) - 10);

    tt.style.left = `${Math.round(left)}px`;
    tt.style.top = `${Math.round(top)}px`;
  }

  function hideTooltip() {
    els.chartTooltip.classList.add('hidden');
  }

  function toggleDateFilter(day) {
    state.date = state.date === day ? '' : day;
    renderAll();
  }

  function renderAgentsTable(agents, totalCost) {
    els.agentsBody.replaceChildren();
    if (!agents || agents.length === 0) {
      els.agentsBody.appendChild(el('tr', null, [
        el('td', { colspan: 5, className: 'panel-note', textContent: 'No agent activity in current scope.' }),
      ]));
      return;
    }

    const denom = totalCost > 0 ? totalCost : agents.reduce((acc, a) => acc + (a.cost_usd || 0), 0);
    for (const ag of agents) {
      const share = denom > 0 ? (ag.cost_usd || 0) / denom : 0;
      const isSelected = state.agent === ag.agent;
      const tr = el('tr', {
        className: `is-clickable${isSelected ? ' is-active' : ''}`,
        tabindex: '0',
        role: 'button',
        'aria-pressed': isSelected ? 'true' : 'false',
        onClick: () => {
          state.agent = state.agent === ag.agent ? '' : ag.agent;
          renderAll();
        },
        onKeydown: (e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            state.agent = state.agent === ag.agent ? '' : ag.agent;
            renderAll();
          }
        },
      }, [
        el('td', null, [
          el('span', { className: 'agent-badge' }, [
            el('span', { className: agentDotClass(ag.agent) }),
            ag.agent,
          ]),
        ]),
        el('td', { className: 'num', textContent: String(ag.sessions || 0) }),
        el('td', { className: 'num', textContent: fmtUSD(ag.cost_usd) }),
        el('td', null, [
          el('div', { className: 'share-cell' }, [
            makeShareSvg(share, false),
            el('span', { className: 'share-pct', textContent: `${Math.round(share * 100)}%` }),
          ]),
        ]),
        el('td', { className: `num${(ag.estimated_waste_usd || 0) > 0 ? ' val-amber' : ''}`, textContent: fmtUSD(ag.estimated_waste_usd) }),
      ]);
      els.agentsBody.appendChild(tr);
    }
  }

  function renderWasteInspector(wasteSessions) {
    els.wasteGrid.replaceChildren();
    const filtered = wasteSessions.filter((s) => {
      if (!state.severity) return true;
      return (s.waste_signals || []).some((sig) => String(sig.severity || '').toLowerCase() === state.severity);
    });

    const totalWaste = filtered.reduce((acc, s) => acc + (s.estimated_waste_usd || 0), 0);
    els.wasteSummaryNote.textContent = `${filtered.length} flagged session${filtered.length === 1 ? '' : 's'} · ${fmtUSD(totalWaste)} estimated recoverable waste`;

    if (filtered.length === 0) {
      els.wasteGrid.appendChild(el('div', {
        className: 'empty-state',
        textContent: hasActiveFilter()
          ? 'No runaway loops or waste alerts match the active filters.'
          : 'Clean run — no runaway loops or significant waste detected in this window.',
      }));
      return;
    }

    for (const sess of filtered.slice(0, state.wasteLimit)) {
      const repoName = sess.repo_name || 'unattributed';
      const branchName = sess.git_branch || '(unknown)';
      const wastePct = sess.cost_usd > 0 ? ((sess.estimated_waste_usd / sess.cost_usd) * 100).toFixed(0) : '0';

      const signals = (sess.waste_signals || []).filter((sig) => (
        !state.severity || String(sig.severity || '').toLowerCase() === state.severity
      ));

      const card = el('article', { className: 'waste-card' }, [
        el('div', { className: 'waste-card-head' }, [
          el('div', { className: 'waste-card-ident' }, [
            el('div', { className: 'waste-card-title', title: repoName, textContent: repoName }),
            el('div', {
              className: 'waste-card-meta',
              title: `${sess.agent} · ${branchName}${sess.primary_model ? ' · ' + sess.primary_model : ''}`,
              textContent: `${sess.agent} · ${branchName}${sess.primary_model ? ' · ' + sess.primary_model : ''}`,
            }),
          ]),
          el('div', { className: 'waste-card-cost' }, [
            el('div', { textContent: `Spend ${fmtUSD(sess.cost_usd)}` }),
            el('div', { className: 'val-amber', textContent: `Waste ${fmtUSD(sess.estimated_waste_usd)} (${wastePct}%)` }),
          ]),
        ]),
        ...signals.map((sig) => {
          const sev = String(sig.severity || 'low').toLowerCase();
          return el('div', { className: 'signal-item' }, [
            el('div', { className: 'signal-head' }, [
              el('div', { className: 'signal-title-wrap' }, [
                el('span', { className: `sev-pill sev-${sev}`, textContent: sev.toUpperCase() }),
                el('strong', { textContent: sig.title }),
              ]),
              el('span', { className: 'mono val-amber', textContent: `~${fmtUSD(sig.estimated_waste_usd)}` }),
            ]),
            el('div', { className: 'signal-detail', textContent: sig.detail }),
            sig.tip ? el('div', { className: 'signal-tip' }, [
              makeTipIcon(),
              el('span', { textContent: sig.tip }),
            ]) : null,
          ]);
        }),
        el('div', { className: 'waste-card-actions' }, [
          el('button', {
            type: 'button',
            className: 'btn btn-compact',
            textContent: state.repo === repoName ? 'Clear repo filter' : 'Filter repo',
            onClick: () => {
              state.repo = state.repo === repoName ? '' : repoName;
              renderAll();
            },
          }),
          el('button', {
            type: 'button',
            className: 'btn btn-primary btn-compact',
            textContent: 'Inspect session',
            onClick: () => openSessionDialog(sess),
          }),
        ]),
      ]);
      els.wasteGrid.appendChild(card);
    }

    if (filtered.length > state.wasteLimit) {
      els.wasteGrid.appendChild(el('div', { className: 'section-foot' }, [
        el('span', { className: 'panel-note', textContent: `Showing ${state.wasteLimit} of ${filtered.length} flagged sessions` }),
        el('button', {
          type: 'button',
          className: 'btn btn-secondary btn-compact',
          textContent: `Show all ${filtered.length} alerts`,
          onClick: () => {
            state.wasteLimit = filtered.length;
            renderAll();
          },
        }),
      ]));
    } else if (filtered.length > 6 && state.wasteLimit > 6) {
      els.wasteGrid.appendChild(el('div', { className: 'section-foot' }, [
        el('span', { className: 'panel-note', textContent: `Showing all ${filtered.length} flagged sessions` }),
        el('button', {
          type: 'button',
          className: 'btn btn-secondary btn-compact',
          textContent: 'Collapse to top 6',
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
      const valA = repoSortValue(a, col);
      const valB = repoSortValue(b, col);
      return (valA - valB) * dir;
    });

    updateSortHeaders('repos', col, dir);
    els.reposCount.textContent = `${sorted.length} branch${sorted.length === 1 ? '' : 'es'}`;

    if (sorted.length === 0) {
      els.reposBody.appendChild(el('tr', null, [
        el('td', { colspan: 10, className: 'panel-note', textContent: 'No repository branches match current filter.' }),
      ]));
      return;
    }

    const denom = totalCost > 0 ? totalCost : 1;
    const shownRepos = sorted.slice(0, state.reposLimit);
    els.reposCount.textContent = shownRepos.length < sorted.length
      ? `${shownRepos.length} of ${sorted.length} branches`
      : `${sorted.length} branch${sorted.length === 1 ? '' : 'es'}`;

    for (const br of shownRepos) {
      const share = (br.cost_usd || 0) / denom;
      const loc = (br.lines_added || 0) + (br.lines_removed || 0);
      const isSelected = state.repo === br.repo_name && state.branch === br.branch;

      const tr = el('tr', {
        className: `is-clickable${isSelected ? ' is-active' : ''}`,
        onClick: (e) => {
          if (e.target.closest('button')) return;
          if (isSelected) {
            state.repo = '';
            state.branch = '';
          } else {
            state.repo = br.repo_name;
            state.branch = br.branch;
          }
          renderAll();
        },
      }, [
        el('td', { className: 'cell-trunc-sm', title: br.repo_name }, [el('strong', { textContent: br.repo_name })]),
        el('td', { className: 'mono cell-trunc', title: br.branch, textContent: br.branch }),
        el('td', { className: 'num', textContent: String(br.sessions || 0) }),
        el('td', { className: 'num', textContent: fmtUSD(br.cost_usd) }),
        el('td', null, [
          el('div', { className: 'share-cell' }, [
            makeShareSvg(share, false),
            el('span', { className: 'share-pct', textContent: `${Math.round(share * 100)}%` }),
          ]),
        ]),
        el('td', { className: `num${(br.estimated_waste_usd || 0) > 0 ? ' val-amber' : ''}`, textContent: fmtUSD(br.estimated_waste_usd) }),
        el('td', { className: 'num', textContent: fmtLOC(br.lines_added || 0, br.lines_removed || 0) }),
        el('td', { className: 'num', textContent: loc > 0 ? fmtUSD(br.cost_per_100_loc) : '-' }),
        el('td', null, [
          el('span', { className: 'agent-badge' }, [
            el('span', { className: agentDotClass(br.top_agent) }),
            br.top_agent || '-',
          ]),
        ]),
        el('td', { className: 'num' }, [
          el('button', {
            type: 'button',
            className: 'btn btn-compact',
            textContent: 'Copy PR',
            onClick: (e) => {
              e.stopPropagation();
              const branchSessions = state.sessions.filter((s) => (
                (s.repo_name || 'unattributed') === br.repo_name &&
                (s.git_branch || '(unknown)') === br.branch
              ));
              const md = buildPRMarkdown(br.repo_name, br.branch, branchSessions, br);
              copyText(md, e.currentTarget, 'Copied', 'Copy PR');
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
      case 'sessions': return br.sessions || 0;
      case 'waste': return br.estimated_waste_usd || 0;
      case 'loc': return (br.lines_added || 0) + (br.lines_removed || 0);
      case 'costloc': return br.cost_per_100_loc || 0;
      default: return br.cost_usd || 0;
    }
  }

  function renderSessionsTable(sessions) {
    els.sessionsBody.replaceChildren();
    const sorted = [...sessions];
    const { col, dir } = state.sessSort;

    sorted.sort((a, b) => (sessSortValue(a, col) - sessSortValue(b, col)) * dir);
    updateSortHeaders('sessions', col, dir);
    els.sessionsCount.textContent = `${sorted.length} session${sorted.length === 1 ? '' : 's'}`;

    if (sorted.length === 0) {
      els.sessionsBody.appendChild(el('tr', null, [
        el('td', { colspan: 10, className: 'panel-note', textContent: 'No sessions match current filter.' }),
      ]));
      return;
    }

    const shownSess = sorted.slice(0, state.sessionsLimit);
    els.sessionsCount.textContent = shownSess.length < sorted.length
      ? `${shownSess.length} of ${sorted.length} sessions`
      : `${sorted.length} session${sorted.length === 1 ? '' : 's'}`;

    for (const s of shownSess) {
      const ts = sessionTimestamp(s);
      const dt = ts ? new Date(ts).toLocaleString() : '-';
      const sigCount = (s.waste_signals || []).length;
      const sev = sigCount > 0 ? topSeverity(s) : 'ok';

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
        el('td', { className: 'mono panel-note', textContent: dt }),
        el('td', null, [
          el('span', { className: 'agent-badge' }, [
            el('span', { className: agentDotClass(s.agent) }),
            s.agent,
          ]),
        ]),
        el('td', { className: 'cell-trunc-sm', title: s.repo_name || 'unattributed', textContent: s.repo_name || 'unattributed' }),
        el('td', { className: 'mono cell-trunc', title: s.git_branch || '(unknown)', textContent: s.git_branch || '(unknown)' }),
        el('td', { className: 'mono cell-trunc-sm', title: s.primary_model || '-', textContent: s.primary_model || '-' }),
        el('td', { className: 'num', textContent: fmtUSD(s.cost_usd) }),
        el('td', { className: `num${(s.estimated_waste_usd || 0) > 0 ? ' val-amber' : ''}`, textContent: fmtUSD(s.estimated_waste_usd) }),
        el('td', { className: 'num', textContent: fmtLOC(s.lines_added || 0, s.lines_removed || 0) }),
        el('td', { className: 'num', textContent: fmtTok(sumTokens(s.tokens)) }),
        el('td', null, [
          sigCount > 0
            ? el('span', { className: `sev-pill sev-${sev}`, textContent: `${sev.toUpperCase()} · ${sigCount}` })
            : el('span', { className: 'sev-pill sev-ok', textContent: 'CLEAN' }),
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
    let foot = document.getElementById(footId);
    if (foot) foot.remove();

    if (total <= baseLimit) return;

    foot = el('div', { id: footId, className: 'section-foot' });
    if (limit < total) {
      foot.appendChild(el('span', { className: 'panel-note', textContent: `Showing ${limit} of ${total}` }));
      const btns = el('div', { className: 'filter-inputs' }, [
        el('button', {
          type: 'button',
          className: 'btn btn-secondary btn-compact',
          textContent: `Show +25`,
          onClick: () => onChange(Math.min(total, limit + 25)),
        }),
        el('button', {
          type: 'button',
          className: 'btn btn-secondary btn-compact',
          textContent: `Show all ${total}`,
          onClick: () => onChange(total),
        }),
      ]);
      foot.appendChild(btns);
    } else {
      foot.appendChild(el('span', { className: 'panel-note', textContent: `Showing all ${total}` }));
      foot.appendChild(el('button', {
        type: 'button',
        className: 'btn btn-secondary btn-compact',
        textContent: `Show top ${baseLimit}`,
        onClick: () => onChange(baseLimit),
      }));
    }
    section.appendChild(foot);
  }

  function sessSortValue(s, col) {
    switch (col) {
      case 'spend': return s.cost_usd || 0;
      case 'waste': return s.estimated_waste_usd || 0;
      case 'loc': return (s.lines_added || 0) + (s.lines_removed || 0);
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
      const baseText = btn.dataset.label || btn.textContent.replace(/[▾▴]/g, '').trim();
      btn.dataset.label = baseText;
      btn.textContent = isSorted ? `${baseText} ${dir < 0 ? '▾' : '▴'}` : baseText;
    }
  }

  function openSessionDialog(s) {
    const repoName = s.repo_name || 'unattributed';
    const branch = s.git_branch || '(unknown)';
    els.dialogTitle.textContent = `${repoName} / ${branch}`;
    els.dialogSubtitle.textContent = [
      s.agent,
      s.primary_model || '-',
      sessionTimestamp(s) ? new Date(sessionTimestamp(s)).toLocaleString() : '-',
      fmtDuration(s.duration_ms),
    ].join(' · ');

    const body = els.dialogBody;
    body.replaceChildren();

    if (s.title) {
      body.appendChild(el('div', { className: 'panel-note', textContent: s.title }));
    }

    const t = s.tokens || {};
    const cacheDenom = (t.input || 0) + (t.cache_read || 0) + (t.cache_write || 0);
    const cachePct = cacheDenom > 0 ? ((t.cache_read || 0) / cacheDenom) * 100 : 0;

    body.appendChild(el('div', { className: 'inspector-grid' }, [
      statBox('Spend', `${fmtUSD(s.cost_usd)} (${s.cost_source || 'reported'})`, ''),
      statBox('Est. Waste', fmtUSD(s.estimated_waste_usd), (s.estimated_waste_usd || 0) > 0 ? 'val-amber' : 'val-good'),
      statBox('Cache Hit', `${cachePct.toFixed(1)}%`, 'val-accent'),
      statBox('Diff Lines', `${fmtLOC(s.lines_added || 0, s.lines_removed || 0)} (${s.files_changed || 0}f)`, ''),
      statBox('Turns / Errors', `${s.turn_count || 0} / ${s.tool_error_count || 0} (max ${s.max_error_streak || 0})`, ''),
      statBox('Compactions', `${s.compaction_count || 0} comp · ${s.aborted_count || 0} abort`, ''),
    ]));

    if ((s.waste_signals || []).length > 0) {
      body.appendChild(el('h3', { className: 'panel-note', textContent: 'Waste Signals & Recommendations' }));
      for (const sig of s.waste_signals) {
        const sev = String(sig.severity || 'low').toLowerCase();
        body.appendChild(el('div', { className: 'signal-item' }, [
          el('div', { className: 'signal-head' }, [
            el('div', { className: 'signal-title-wrap' }, [
              el('span', { className: `sev-pill sev-${sev}`, textContent: sev.toUpperCase() }),
              el('strong', { textContent: sig.title }),
            ]),
            el('span', { className: 'mono val-amber', textContent: `~${fmtUSD(sig.estimated_waste_usd)}` }),
          ]),
          el('div', { className: 'signal-detail', textContent: sig.detail }),
          sig.tip ? el('div', { className: 'signal-tip' }, [makeTipIcon(), el('span', { textContent: sig.tip })]) : null,
        ]));
      }
    }

    if ((s.models || []).length > 0) {
      body.appendChild(el('h3', { className: 'panel-note', textContent: 'Model Breakdown' }));
      const table = el('table', { className: 'data-table' }, [
        el('thead', null, [
          el('tr', null, [
            el('th', { textContent: 'Model' }),
            el('th', { className: 'num', textContent: 'Spend' }),
            el('th', { className: 'num', textContent: 'Input' }),
            el('th', { className: 'num', textContent: 'Cache Read' }),
            el('th', { className: 'num', textContent: 'Output' }),
          ]),
        ]),
        el('tbody', null, s.models.map((m) => el('tr', null, [
          el('td', { className: 'mono', textContent: m.model }),
          el('td', { className: 'num', textContent: fmtUSD(m.cost_usd) }),
          el('td', { className: 'num', textContent: fmtTok(m.tokens?.input) }),
          el('td', { className: 'num', textContent: fmtTok(m.tokens?.cache_read) }),
          el('td', { className: 'num', textContent: fmtTok(m.tokens?.output) }),
        ]))),
      ]);
      body.appendChild(el('div', { className: 'table-scroll' }, [table]));
    }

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

  function buildPRMarkdown(repoLabel, branchLabel, sessions, branchSummary) {
    const scoped = computeScopedMetrics(sessions);
    const totalLoc = branchSummary
      ? (branchSummary.lines_added || 0) + (branchSummary.lines_removed || 0)
      : scoped.linesAdded + scoped.linesRemoved;
    const added = branchSummary ? (branchSummary.lines_added || 0) : scoped.linesAdded;
    const removed = branchSummary ? (branchSummary.lines_removed || 0) : scoped.linesRemoved;
    const spend = branchSummary ? (branchSummary.cost_usd || 0) : scoped.totalCost;
    const waste = branchSummary ? (branchSummary.estimated_waste_usd || 0) : scoped.totalWaste;
    const sessCount = branchSummary ? (branchSummary.sessions || sessions.length) : scoped.sessionsCount;
    const costPer100 = totalLoc > 0 ? fmtUSD((spend / totalLoc) * 100) : '-';

    const lines = [
      `### \`gitspend\` AI Spend & Efficiency — \`${repoLabel}\`${branchLabel ? ` (\`${branchLabel}\`)` : ''}`,
      '',
      '| Metric | Value |',
      '| :--- | :--- |',
      `| **AI Spend** | **${fmtUSD(spend)}** (Est. waste: ${fmtUSD(waste)}) |`,
      `| **Matched Sessions** | ${sessCount} |`,
      `| **Lines Changed** | \`${fmtLOC(added, removed)}\` |`,
      `| **Cost / 100 LOC** | ${costPer100} |`,
      `| **Cache Hit Rate** | ${(scoped.cacheHitRatio * 100).toFixed(1)}% |`,
    ];

    const modelAgg = new Map();
    for (const s of sessions) {
      const mods = (s.models && s.models.length > 0)
        ? s.models
        : (s.primary_model ? [{ model: s.primary_model, cost_usd: s.cost_usd || 0, tokens: s.tokens }] : []);
      for (const m of mods) {
        if (!modelAgg.has(m.model)) modelAgg.set(m.model, { model: m.model, cost: 0, tokens: 0 });
        const cur = modelAgg.get(m.model);
        cur.cost += m.cost_usd || 0;
        cur.tokens += sumTokens(m.tokens);
      }
    }

    const models = Array.from(modelAgg.values()).sort((a, b) => b.cost - a.cost);
    if (models.length > 0) {
      lines.push('', '**Models Used:**');
      for (const m of models.slice(0, 6)) {
        lines.push(`- \`${m.model}\`: ${fmtUSD(m.cost)} (${fmtTok(m.tokens)} tokens)`);
      }
    }

    const signals = [];
    for (const s of sessions) {
      for (const sig of (s.waste_signals || [])) signals.push(sig);
    }
    if (signals.length > 0) {
      lines.push('', '> **Runaway / Waste Alerts:**');
      for (const sig of signals.slice(0, 6)) {
        lines.push(`> - **${sig.title}** (\`${sig.severity}\`, ~${fmtUSD(sig.estimated_waste_usd)}): ${sig.detail}`);
      }
    }

    return lines.join('\n') + '\n';
  }

  async function copyText(text, btn, doneText, defaultText) {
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
      const ta = el('textarea', { className: 'sr-only' });
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      try {
        copied = document.execCommand('copy');
      } catch (_) {
        copied = false;
      }
      document.body.removeChild(ta);
    }

    const targetLabel = btn === els.copyMdBtn ? els.copyMdLabel : btn;
    if (copied) {
      btn.classList.add('is-copied');
      targetLabel.textContent = doneText;
      els.liveStatus.textContent = `${doneText} to clipboard.`;
    } else {
      targetLabel.textContent = 'Copy failed';
    }

    window.setTimeout(() => {
      btn.classList.remove('is-copied');
      targetLabel.textContent = defaultText;
    }, 2000);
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
    URL.revokeObjectURL(url);
    els.liveStatus.textContent = 'Exported JSON snapshot.';
  }

  function populateRepoSelect(repos) {
    els.repoFilter.replaceChildren(el('option', { value: '', textContent: 'All repositories' }));
    const seen = new Set();
    for (const r of (repos || [])) {
      const name = r.repo_name || 'unattributed';
      if (seen.has(name)) continue;
      seen.add(name);
      els.repoFilter.appendChild(el('option', { value: name, textContent: `${name} (${fmtUSD(r.cost_usd)})` }));
    }
  }

  async function loadDashboard() {
    els.errorBanner.classList.add('hidden');
    try {
      const [sumRes, sessRes] = await Promise.all([
        fetch('/api/summary'),
        fetch('/api/sessions'),
      ]);
      if (!sumRes.ok || !sessRes.ok) {
        throw new Error(`HTTP ${sumRes.status}/${sessRes.status}`);
      }

      const [sumData, sessData] = await Promise.all([sumRes.json(), sessRes.json()]);
      state.summary = sumData;
      state.sessions = Array.isArray(sessData) ? sessData : [];

      els.windowPill.textContent = sumData.days > 0 ? `last ${sumData.days} days` : 'all history';
      const genDate = sumData.generated_at ? new Date(sumData.generated_at) : new Date();
      els.metaUpdated.textContent = `Updated ${genDate.toLocaleTimeString()}`;

      populateRepoSelect(sumData.repos);
      renderAll();
    } catch (err) {
      els.errorText.textContent = `Failed to load telemetry: ${err.message || 'server unreachable'}`;
      els.errorBanner.classList.remove('hidden');
    }
  }

  function wireEvents() {
    els.retryBtn.addEventListener('click', loadDashboard);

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
      state.repo = e.target.value;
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

    els.dateChipBtn.addEventListener('click', () => {
      state.date = '';
      renderAll();
    });

    els.resetBtn.addEventListener('click', () => {
      state.agent = '';
      state.repo = '';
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
      const filtered = state.sessions.filter(sessionMatches);
      const repoLbl = state.repo || 'all repositories';
      const branchLbl = state.branch || (state.agent ? `agent:${state.agent}` : '');
      const md = buildPRMarkdown(repoLbl, branchLbl, filtered, null);
      copyText(md, els.copyMdBtn, 'Copied Markdown', 'Copy PR Markdown');
    });

    els.exportBtn.addEventListener('click', exportFilteredJSON);

    els.dialogCloseBtn.addEventListener('click', () => {
      if (typeof els.dialog.close === 'function') els.dialog.close();
      else els.dialog.removeAttribute('open');
    });

    els.dialog.addEventListener('click', (e) => {
      if (e.target === els.dialog && typeof els.dialog.close === 'function') {
        els.dialog.close();
      }
    });
  }

  wireEvents();
  loadDashboard();
})();
