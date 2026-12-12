(() => {
  'use strict';

  const state = {
    activeTab: 'overview',
    licenseStatus: 'active_all',
    licenseFilterStatus: 'all',
    licenseQuery: '',
    expandedLicenseID: '',
    actionMode: '',
    actionLicenseID: '',
    pubKey: '',
    eventsLimit: '100',
  };

  const els = {
    tunnelPill: document.getElementById('tunnel-pill'),
    lastUpdated: document.getElementById('last-updated'),
    liveStatus: document.getElementById('live-status'),
    errorBanner: document.getElementById('error-banner'),
    errorText: document.getElementById('error-text'),
    retryBtn: document.getElementById('retry-btn'),
    refreshBtn: document.getElementById('refresh-btn'),
    tabButtons: Array.from(document.querySelectorAll('.tab-btn')),
    tabPanels: Array.from(document.querySelectorAll('.tab-panel')),
    kpiRevenue: document.getElementById('kpi-revenue'),
    kpiRevenueSub: document.getElementById('kpi-revenue-sub'),
    kpiActive: document.getElementById('kpi-active'),
    kpiTotalSub: document.getElementById('kpi-total-sub'),
    kpiRevoked: document.getElementById('kpi-revoked'),
    kpiActivations: document.getElementById('kpi-activations'),
    kpiWaitlist: document.getElementById('kpi-waitlist'),
    kpiDb: document.getElementById('kpi-db'),
    kpiUptime: document.getElementById('kpi-uptime'),
    polarStatusBadge: document.getElementById('polar-status-badge'),
    polarFallbackVal: document.getElementById('polar-fallback-val'),
    apiVersionVal: document.getElementById('api-version-val'),
    pubkeyVal: document.getElementById('pubkey-val'),
    copyPubkeyBtn: document.getElementById('copy-pubkey-btn'),
    overviewEventsCount: document.getElementById('overview-events-count'),
    overviewEventsBody: document.getElementById('overview-events-body'),
    licenseSearch: document.getElementById('license-search'),
    licenseStatusGroup: document.getElementById('license-status-group'),
    toggleIssueBtn: document.getElementById('toggle-issue-btn'),
    closeIssueBtn: document.getElementById('close-issue-btn'),
    issuePanel: document.getElementById('issue-panel'),
    issueForm: document.getElementById('issue-form'),
    issueHolder: document.getElementById('issue-holder'),
    issueTier: document.getElementById('issue-tier'),
    issueBilling: document.getElementById('issue-billing'),
    issueMaxAct: document.getElementById('issue-max-act'),
    issueExpires: document.getElementById('issue-expires'),
    issueUnbound: document.getElementById('issue-unbound'),
    issuedResult: document.getElementById('issued-result'),
    issuedKeyVal: document.getElementById('issued-key-val'),
    issuedCmdVal: document.getElementById('issued-cmd-val'),
    issuedActivationNote: document.getElementById('issued-activation-note'),
    issuedTokenRow: document.getElementById('issued-token-row'),
    issuedTokenVal: document.getElementById('issued-token-val'),
    copyIssuedKeyBtn: document.getElementById('copy-issued-key-btn'),
    copyIssuedCmdBtn: document.getElementById('copy-issued-cmd-btn'),
    copyIssuedTokenBtn: document.getElementById('copy-issued-token-btn'),
    licensesCount: document.getElementById('licenses-count'),
    licensesBody: document.getElementById('licenses-body'),
    eventsLimit: document.getElementById('events-limit'),
    webhooksCount: document.getElementById('webhooks-count'),
    webhooksBody: document.getElementById('webhooks-body'),
    waitlistCount: document.getElementById('waitlist-count'),
    waitlistBody: document.getElementById('waitlist-body'),
    waitlistCsvBtn: document.getElementById('btn-waitlist-csv'),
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

  async function apiFetch(path, opts) {
    const options = opts ? { ...opts } : {};
    const headers = { ...(options.headers || {}), 'X-Gitspend-Admin': '1' };
    if (options.body && !headers['Content-Type']) {
      headers['Content-Type'] = 'application/json';
    }
    options.headers = headers;
    const res = await fetch(path, options);
    const text = await res.text();
    let data = null;
    try {
      data = text ? JSON.parse(text) : null;
    } catch (_) {
      data = null;
    }
    if (!res.ok) {
      const msg = (data && data.error) ? data.error : `HTTP ${res.status}`;
      throw new Error(msg);
    }
    return data;
  }

  function showError(msg) {
    els.errorText.textContent = msg;
    els.errorBanner.classList.remove('hidden');
  }

  function clearError() {
    els.errorBanner.classList.add('hidden');
  }

  function fmtBytes(b) {
    const n = Number(b || 0);
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
    return `${(n / (1024 * 1024)).toFixed(2)} MiB`;
  }

  function fmtUptime(sec) {
    const s = Math.max(0, Math.floor(Number(sec || 0)));
    if (s < 60) return `${s}s`;
    const m = Math.floor(s / 60);
    if (m < 60) return `${m}m ${s % 60}s`;
    const h = Math.floor(m / 60);
    if (h < 24) return `${h}h ${m % 60}m`;
    const d = Math.floor(h / 24);
    return `${d}d ${h % 24}h`;
  }

  function fmtTime(raw) {
    if (!raw) return '-';
    const ms = Date.parse(raw);
    if (Number.isNaN(ms)) return String(raw);
    return new Date(ms).toLocaleString();
  }

  function fmtRevenue(revData) {
    let entries = [];
    if (Array.isArray(revData)) {
      entries = revData.map((r) => [String(r.currency || 'USD'), Number(r.amount_cents || 0)]);
    } else if (revData && typeof revData === 'object') {
      entries = Object.entries(revData).map(([cur, cents]) => [cur, Number(cents || 0)]);
    }
    if (entries.length === 0) return { main: '$0.00', sub: 'No paid orders' };
    const parts = entries.map(([cur, cents]) => {
      const amt = (cents / 100).toFixed(2);
      return cur.toUpperCase() === 'USD' ? `$${amt}` : `${amt} ${cur.toUpperCase()}`;
    });
    return {
      main: parts[0],
      sub: parts.length > 1 ? parts.join(' · ') : 'Verified paid orders',
    };
  }

  async function copyValue(text, btn, defaultLabel) {
    if (!text) return;
    let ok = false;
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      try {
        await navigator.clipboard.writeText(text);
        ok = true;
      } catch (_) {
        ok = false;
      }
    }
    if (!ok) {
      const ta = el('textarea', { className: 'sr-only' });
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      try {
        ok = document.execCommand('copy');
      } catch (_) {
        ok = false;
      }
      document.body.removeChild(ta);
    }
    btn.textContent = ok ? 'Copied' : 'Copy failed';
    els.liveStatus.textContent = ok ? 'Copied value to clipboard.' : 'Copy failed.';
    window.setTimeout(() => {
      btn.textContent = defaultLabel;
    }, 1500);
  }

  function renderEventRows(tbody, events) {
    tbody.replaceChildren();
    if (!events || events.length === 0) {
      tbody.appendChild(el('tr', null, [
        el('td', { colspan: 5, className: 'empty-cell', textContent: 'No webhook or admin events recorded yet.' }),
      ]));
      return;
    }

    for (const ev of events) {
      const st = String(ev.status || '').toLowerCase();
      let badgeCls = 'badge';
      if (st === 'processed' || st === 'ok' || st === 'valid') badgeCls = 'badge badge-ok';
      else if (st === 'duplicate' || st === 'ignored') badgeCls = 'badge badge-warn';
      else if (st === 'error' || st === 'rejected' || st === 'failed') badgeCls = 'badge badge-err';

      tbody.appendChild(el('tr', null, [
        el('td', { className: 'mono', textContent: fmtTime(ev.received_at) }),
        el('td', { className: 'mono', textContent: ev.event_type || '-' }),
        el('td', null, [el('span', { className: badgeCls, textContent: ev.status || '-' })]),
        el('td', { className: 'mono', textContent: ev.event_id || '-' }),
        el('td', { textContent: ev.summary || '-' }),
      ]));
    }
  }

  async function refreshTunnelStatus() {
    try {
      const data = await apiFetch('/api/tunnel-status');
      const modeLabel = data.mode === 'ssh_tunnel' ? 'SSH Tunnel' : 'Direct';
      els.tunnelPill.classList.remove('pill-ok', 'pill-err', 'pill-warn');
      if (data.connected) {
        els.tunnelPill.textContent = `${modeLabel} · Connected`;
        els.tunnelPill.classList.add('pill-ok');
      } else {
        els.tunnelPill.textContent = `${modeLabel} · Disconnected`;
        els.tunnelPill.classList.add('pill-err');
      }
    } catch (_) {
      els.tunnelPill.textContent = 'Tunnel Check Error';
      els.tunnelPill.classList.add('pill-err');
    }
  }

  async function loadOverview() {
    const data = await apiFetch('/api/overview');
    const rev = fmtRevenue(data.revenue_by_currency);
    els.kpiRevenue.textContent = rev.main;
    els.kpiRevenueSub.textContent = rev.sub;
    els.kpiActive.textContent = String(data.active_licenses ?? 0);
    els.kpiTotalSub.textContent = `${data.total_licenses ?? 0} total issued`;
    els.kpiRevoked.textContent = String(data.revoked_licenses ?? 0);
    els.kpiActivations.textContent = String(data.total_activations ?? 0);
    els.kpiWaitlist.textContent = String(data.waitlist_count ?? 0);
    els.kpiDb.textContent = fmtBytes(data.db_size_bytes);
    els.kpiUptime.textContent = `Uptime ${fmtUptime(data.uptime_sec)}`;

    els.polarStatusBadge.classList.remove('badge-ok', 'badge-warn');
    if (data.polar_webhook_configured) {
      els.polarStatusBadge.textContent = 'Configured';
      els.polarStatusBadge.classList.add('badge-ok');
    } else {
      els.polarStatusBadge.textContent = 'Not Configured — Action Needed';
      els.polarStatusBadge.classList.add('badge-warn');
    }

    els.polarFallbackVal.textContent = data.polar_fallback_configured ? 'Enabled' : 'Disabled';
    els.apiVersionVal.textContent = data.version || '-';
    state.pubKey = data.pubkey_b64 || '';
    els.pubkeyVal.textContent = state.pubKey || '-';

    const events = Array.isArray(data.recent_events) ? data.recent_events : [];
    els.overviewEventsCount.textContent = `${events.length} event${events.length === 1 ? '' : 's'}`;
    renderEventRows(els.overviewEventsBody, events);
  }

  const REVOKE_REASONS = [
    { value: 'test_key', label: 'Test / Demo Key' },
    { value: 'refund', label: 'Refund' },
    { value: 'chargeback', label: 'Chargeback / Fraud' },
    { value: 'key_leaked', label: 'Key Leaked / Abuse' },
    { value: 'subscription_canceled', label: 'Subscription Canceled' },
    { value: 'manual_revoke', label: 'Manual Revoke' },
    { value: 'custom', label: 'Other (Custom reason...)' },
  ];

  function toggleRowAction(mode, licID) {
    if (state.actionMode === mode && state.actionLicenseID === licID) {
      state.actionMode = '';
      state.actionLicenseID = '';
    } else {
      state.actionMode = mode;
      state.actionLicenseID = licID;
      state.expandedLicenseID = licID;
    }
    loadLicenses().catch((e) => showError(e.message));
  }

  function showIssuedKeyBanner(lic, offlineToken, customNote) {
    const key = (lic && lic.license_key) || '-';
    const maxSlots = (lic && lic.max_activations) || 5;
    els.issuedKeyVal.textContent = key;
    els.issuedCmdVal.textContent = key !== '-' ? `printf '%s\\n' '${key}' | gitspend license activate --key-stdin` : '-';
    if (offlineToken) {
      els.issuedTokenVal.textContent = offlineToken;
      els.issuedTokenRow.classList.remove('hidden');
      els.issuedActivationNote.textContent = customNote || 'Portable CI token minted. Treat as secret — skips machine-ID binding and device slot limits.';
    } else {
      els.issuedTokenVal.textContent = '';
      els.issuedTokenRow.classList.add('hidden');
      els.issuedActivationNote.textContent = customNote || `Device-bound mode: run the command above on up to ${maxSlots} machines (without angle brackets).`;
    }
    els.issuePanel.classList.remove('hidden');
    els.issuedResult.classList.remove('hidden');
  }

  function renderRevokeBar(lic) {
    const select = el('select', { className: 'input' }, REVOKE_REASONS.map((r) => el('option', { value: r.value, textContent: r.label })));
    const customInput = el('input', {
      type: 'text',
      className: 'input hidden',
      placeholder: 'Enter custom revoke reason...',
    });

    select.addEventListener('change', () => {
      const isCustom = select.value === 'custom';
      customInput.classList.toggle('hidden', !isCustom);
      if (isCustom) customInput.focus();
    });

    return el('div', { className: 'revoke-bar' }, [
      el('strong', { textContent: `Revoke ${lic.license_key}:` }),
      select,
      customInput,
      el('button', {
        type: 'button',
        className: 'btn btn-danger btn-sm',
        textContent: 'Confirm Revoke',
        onClick: async () => {
          const reason = select.value === 'custom'
            ? (customInput.value.trim() || 'manual_revoke')
            : select.value;
          try {
            clearError();
            await apiFetch(`/api/licenses/${encodeURIComponent(lic.id)}/revoke`, {
              method: 'POST',
              body: JSON.stringify({ reason }),
            });
            state.actionMode = '';
            state.actionLicenseID = '';
            await refreshActiveAndOverview();
          } catch (e) {
            showError(e.message);
          }
        },
      }),
      el('button', {
        type: 'button',
        className: 'btn btn-secondary btn-sm',
        textContent: 'Cancel',
        onClick: () => {
          state.actionMode = '';
          state.actionLicenseID = '';
          loadLicenses().catch((e) => showError(e.message));
        },
      }),
    ]);
  }

  function renderRotateBar(lic) {
    const resetCheck = el('input', { type: 'checkbox' });
    resetCheck.checked = true;

    const isRevoked = Boolean(lic.revoked_at);
    const unrevokeCheck = el('input', { type: 'checkbox' });
    unrevokeCheck.checked = true;

    const controls = [
      el('strong', { textContent: `Regenerate key for ${lic.license_key}:` }),
      el('span', { className: 'action-note', textContent: 'Old key stops activating new machines immediately.' }),
      el('label', { className: 'action-check' }, [resetCheck, 'Clear bound devices (0 slots)']),
    ];

    if (isRevoked) {
      controls.push(el('label', { className: 'action-check' }, [unrevokeCheck, 'Reactivate license']));
    }

    controls.push(
      el('button', {
        type: 'button',
        className: 'btn btn-primary btn-sm',
        textContent: 'Confirm Regenerate',
        onClick: async () => {
          try {
            clearError();
            const res = await apiFetch(`/api/licenses/${encodeURIComponent(lic.id)}/rotate`, {
              method: 'POST',
              body: JSON.stringify({
                reset_activations: resetCheck.checked,
                unrevoke: isRevoked ? unrevokeCheck.checked : false,
              }),
            });
            state.actionMode = '';
            state.actionLicenseID = '';
            const updated = res && res.license ? res.license : lic;
            const prevKey = (res && res.previous_key) || lic.license_key;
            showIssuedKeyBanner(updated, '', `Rotated from ${prevKey}. Run the new activation command above on up to ${updated.max_activations || 5} machines.`);
            await refreshActiveAndOverview();
          } catch (e) {
            showError(e.message);
          }
        },
      }),
      el('button', {
        type: 'button',
        className: 'btn btn-secondary btn-sm',
        textContent: 'Cancel',
        onClick: () => {
          state.actionMode = '';
          state.actionLicenseID = '';
          loadLicenses().catch((e) => showError(e.message));
        },
      }),
    );

    return el('div', { className: 'rotate-bar' }, controls);
  }

  function renderDeleteBar(lic, activationsCount) {
    const polarNote = lic.polar_order_id
      ? ' Removes local DB record only (does not cancel Polar order).'
      : '';

    return el('div', { className: 'delete-bar' }, [
      el('strong', { textContent: `Delete ${lic.license_key} permanently?` }),
      el('span', { className: 'action-note', textContent: `Removes license and ${activationsCount} bound device(s). Cannot be undone.${polarNote}` }),
      el('button', {
        type: 'button',
        className: 'btn btn-danger btn-sm',
        textContent: 'Confirm Delete',
        onClick: async () => {
          try {
            clearError();
            await apiFetch(`/api/licenses/${encodeURIComponent(lic.id)}`, {
              method: 'DELETE',
            });
            state.actionMode = '';
            state.actionLicenseID = '';
            if (state.expandedLicenseID === lic.id) {
              state.expandedLicenseID = '';
            }
            await refreshActiveAndOverview();
          } catch (e) {
            showError(e.message);
          }
        },
      }),
      el('button', {
        type: 'button',
        className: 'btn btn-secondary btn-sm',
        textContent: 'Cancel',
        onClick: () => {
          state.actionMode = '';
          state.actionLicenseID = '';
          loadLicenses().catch((e) => showError(e.message));
        },
      }),
    ]);
  }

  async function loadLicenses() {
    const params = new URLSearchParams();
    if (state.licenseQuery) params.set('q', state.licenseQuery);
    if (state.licenseFilterStatus && state.licenseFilterStatus !== 'all') {
      params.set('status', state.licenseFilterStatus);
    }
    const qs = params.toString();
    const raw = await apiFetch(`/api/licenses${qs ? '?' + qs : ''}`);
    const list = Array.isArray(raw) ? raw : (raw && Array.isArray(raw.licenses) ? raw.licenses : []);

    els.licensesCount.textContent = `${list.length} license${list.length === 1 ? '' : 's'}`;
    els.licensesBody.replaceChildren();

    if (list.length === 0) {
      els.licensesBody.appendChild(el('tr', null, [
        el('td', { colspan: 7, className: 'empty-cell', textContent: 'No licenses match the active filter.' }),
      ]));
      return;
    }

    for (const lic of list) {
      const isRevoked = Boolean(lic.revoked_at);
      const activations = Array.isArray(lic.activations) ? lic.activations : [];
      const slotsText = `${activations.length}/${lic.max_activations ?? 5}`;
      const expText = lic.expires_at ? fmtTime(lic.expires_at) : 'Never';
      const isExpanded = state.expandedLicenseID === lic.id;
      const activeMode = state.actionLicenseID === lic.id ? state.actionMode : '';
      const isRevoking = activeMode === 'revoke';
      const isRotating = activeMode === 'rotate';
      const isDeleting = activeMode === 'delete';

      const copyKeyBtn = el('button', {
        type: 'button',
        className: 'btn btn-secondary btn-xs',
        textContent: 'Copy',
        onClick: () => {
          copyValue(lic.license_key || '', copyKeyBtn, 'Copy');
        },
      });

      const tr = el('tr', null, [
        el('td', null, [
          el('div', { className: 'key-cell' }, [
            el('span', { className: 'mono', textContent: lic.license_key || '-' }),
            lic.license_key ? copyKeyBtn : null,
          ]),
        ]),
        el('td', null, [
          el('div', { textContent: lic.holder_label || '-' }),
          lic.polar_order_id ? el('div', { className: 'meta-time', textContent: `Order ${lic.polar_order_id}` }) : null,
        ]),
        el('td', { className: 'mono', textContent: `${lic.tier || '-'} / ${lic.billing || '-'}` }),
        el('td', { className: 'num', textContent: slotsText }),
        el('td', { className: 'mono', textContent: expText }),
        el('td', null, [
          isRevoked
            ? el('span', { className: 'badge badge-err', textContent: lic.revoke_reason ? `REVOKED (${lic.revoke_reason})` : 'REVOKED' })
            : el('span', { className: 'badge badge-ok', textContent: 'ACTIVE' }),
        ]),
        el('td', { className: 'num' }, [
          el('div', { className: 'row-actions' }, [
            el('button', {
              type: 'button',
              className: 'btn btn-secondary btn-sm',
              textContent: isExpanded ? 'Hide Devices' : `Devices (${activations.length})`,
              onClick: () => {
                if (isExpanded) {
                  state.expandedLicenseID = '';
                  if (state.actionLicenseID === lic.id) {
                    state.actionMode = '';
                    state.actionLicenseID = '';
                  }
                } else {
                  state.expandedLicenseID = lic.id;
                }
                loadLicenses().catch((e) => showError(e.message));
              },
            }),
            el('button', {
              type: 'button',
              className: 'btn btn-secondary btn-sm',
              textContent: isRotating ? 'Cancel' : 'Regenerate',
              onClick: () => toggleRowAction('rotate', lic.id),
            }),
            isRevoked
              ? el('button', {
                type: 'button',
                className: 'btn btn-primary btn-sm',
                textContent: 'Unrevoke',
                onClick: async () => {
                  try {
                    clearError();
                    await apiFetch(`/api/licenses/${encodeURIComponent(lic.id)}/unrevoke`, { method: 'POST', body: '{}' });
                    await refreshActiveAndOverview();
                  } catch (e) {
                    showError(e.message);
                  }
                },
              })
              : el('button', {
                type: 'button',
                className: 'btn btn-danger btn-sm',
                textContent: isRevoking ? 'Cancel' : 'Revoke',
                onClick: () => toggleRowAction('revoke', lic.id),
              }),
            el('button', {
              type: 'button',
              className: 'btn btn-danger btn-sm',
              textContent: isDeleting ? 'Cancel' : 'Delete',
              onClick: () => toggleRowAction('delete', lic.id),
            }),
          ]),
        ]),
      ]);
      els.licensesBody.appendChild(tr);

      if (isExpanded || activeMode !== '') {
        const drawerParts = [];
        if (isRevoking) drawerParts.push(renderRevokeBar(lic));
        if (isRotating) drawerParts.push(renderRotateBar(lic));
        if (isDeleting) drawerParts.push(renderDeleteBar(lic, activations.length));

        if (activations.length === 0) {
          drawerParts.push(el('div', { className: 'meta-time', textContent: 'No activated machines bound to this license.' }));
        } else {
          drawerParts.push(el('div', { className: 'machines-list' }, activations.map((act) => el('div', { className: 'machine-item' }, [
            el('div', null, [
              el('div', { className: 'mono', textContent: `${act.machine_label || 'device'} (${act.machine_id})` }),
              el('div', { className: 'machine-meta', textContent: `CLI ${act.cli_version || '-'} · Activated ${fmtTime(act.activated_at)} · Last seen ${fmtTime(act.last_seen_at)}` }),
            ]),
            el('button', {
              type: 'button',
              className: 'btn btn-danger btn-sm',
              textContent: 'Remove Device',
              onClick: async () => {
                try {
                  clearError();
                  await apiFetch(`/api/licenses/${encodeURIComponent(lic.id)}/activations/${encodeURIComponent(act.machine_id)}`, {
                    method: 'DELETE',
                  });
                  await refreshActiveAndOverview();
                } catch (e) {
                  showError(e.message);
                }
              },
            }),
          ]))));
        }

        els.licensesBody.appendChild(el('tr', { className: 'drawer-row' }, [
          el('td', { colspan: 7 }, drawerParts),
        ]));
      }
    }
  }

  async function loadWebhooks() {
    const raw = await apiFetch(`/api/events?limit=${encodeURIComponent(state.eventsLimit)}`);
    const events = Array.isArray(raw) ? raw : (raw && Array.isArray(raw.events) ? raw.events : []);
    els.webhooksCount.textContent = `${events.length} event${events.length === 1 ? '' : 's'}`;
    renderEventRows(els.webhooksBody, events);
  }

  async function loadWaitlist() {
    const raw = await apiFetch('/api/waitlist');
    const items = Array.isArray(raw) ? raw : (raw && Array.isArray(raw.waitlist) ? raw.waitlist : []);
    els.waitlistCount.textContent = `${items.length} signup${items.length === 1 ? '' : 's'}`;
    els.waitlistBody.replaceChildren();

    if (items.length === 0) {
      els.waitlistBody.appendChild(el('tr', null, [
        el('td', { colspan: 4, className: 'empty-cell', textContent: 'No Team Sync waitlist signups yet.' }),
      ]));
      return;
    }

    for (const item of items) {
      els.waitlistBody.appendChild(el('tr', null, [
        el('td', { className: 'mono', textContent: item.email || '-' }),
        el('td', { className: 'mono', textContent: item.team_size || '-' }),
        el('td', { className: 'mono', textContent: item.source || '-' }),
        el('td', { className: 'mono', textContent: fmtTime(item.created_at) }),
      ]));
    }
  }

  async function downloadWaitlistCSV() {
    clearError();
    const res = await fetch('/api/waitlist.csv', {
      headers: { 'X-Gitspend-Admin': '1' },
    });
    if (!res.ok) {
      let msg = `HTTP ${res.status}`;
      try {
        const data = await res.json();
        if (data && data.error) msg = data.error;
      } catch (_) {}
      throw new Error(msg);
    }
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = 'gitspend-waitlist.csv';
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  async function refreshActiveTab() {
    clearError();
    await refreshTunnelStatus();
    if (state.activeTab === 'overview') await loadOverview();
    else if (state.activeTab === 'licenses') await loadLicenses();
    else if (state.activeTab === 'webhooks') await loadWebhooks();
    else if (state.activeTab === 'waitlist') await loadWaitlist();
    els.lastUpdated.textContent = `Updated ${new Date().toLocaleTimeString()}`;
  }

  async function refreshActiveAndOverview() {
    await Promise.all([loadOverview(), loadLicenses()]);
    els.lastUpdated.textContent = `Updated ${new Date().toLocaleTimeString()}`;
  }

  function switchTab(tabKey) {
    state.activeTab = tabKey;
    els.tabButtons.forEach((btn) => {
      const active = btn.dataset.tab === tabKey;
      btn.classList.toggle('is-active', active);
      btn.setAttribute('aria-selected', active ? 'true' : 'false');
    });
    els.tabPanels.forEach((panel) => {
      panel.classList.toggle('hidden', panel.id !== `tab-${tabKey}`);
    });
    refreshActiveTab().catch((e) => showError(e.message));
  }

  function wireEvents() {
    els.refreshBtn.addEventListener('click', () => refreshActiveTab().catch((e) => showError(e.message)));
    els.retryBtn.addEventListener('click', () => refreshActiveTab().catch((e) => showError(e.message)));

    els.tabButtons.forEach((btn, idx) => {
      btn.addEventListener('click', () => switchTab(btn.dataset.tab));
      btn.addEventListener('keydown', (e) => {
        if (e.key === 'ArrowRight') {
          e.preventDefault();
          const next = els.tabButtons[(idx + 1) % els.tabButtons.length];
          next.focus();
          switchTab(next.dataset.tab);
        } else if (e.key === 'ArrowLeft') {
          e.preventDefault();
          const prev = els.tabButtons[(idx - 1 + els.tabButtons.length) % els.tabButtons.length];
          prev.focus();
          switchTab(prev.dataset.tab);
        }
      });
    });

    els.copyPubkeyBtn.addEventListener('click', () => copyValue(state.pubKey, els.copyPubkeyBtn, 'Copy PubKey'));

    let searchTimer = null;
    els.licenseSearch.addEventListener('input', (e) => {
      state.licenseQuery = e.target.value.trim();
      if (searchTimer) clearTimeout(searchTimer);
      searchTimer = window.setTimeout(() => {
        loadLicenses().catch((err) => showError(err.message));
      }, 180);
    });

    els.licenseStatusGroup.addEventListener('click', (e) => {
      const btn = e.target.closest('.seg-btn');
      if (!btn) return;
      state.licenseFilterStatus = btn.dataset.status || 'all';
      for (const b of els.licenseStatusGroup.querySelectorAll('.seg-btn')) {
        b.classList.toggle('is-active', b === btn);
      }
      loadLicenses().catch((err) => showError(err.message));
    });

    els.toggleIssueBtn.addEventListener('click', () => {
      els.issuePanel.classList.toggle('hidden');
    });

    els.closeIssueBtn.addEventListener('click', () => {
      els.issuePanel.classList.add('hidden');
    });

    els.issueForm.addEventListener('submit', async (e) => {
      e.preventDefault();
      clearError();
      try {
        const res = await apiFetch('/api/licenses', {
          method: 'POST',
          body: JSON.stringify({
            holder_label: els.issueHolder.value.trim(),
            tier: els.issueTier.value,
            billing: els.issueBilling.value,
            max_activations: Number(els.issueMaxAct.value || 5),
            expires_days: Number(els.issueExpires.value || 0),
            include_unbound_token: Boolean(els.issueUnbound && els.issueUnbound.checked),
          }),
        });
        const lic = res && res.license ? res.license : {};
        showIssuedKeyBanner(lic, res && res.offline_token ? res.offline_token : '', '');
        els.issueForm.reset();
        els.issueMaxAct.value = '5';
        els.issueExpires.value = '0';
        if (els.issueUnbound) {
          els.issueUnbound.checked = false;
        }
        await refreshActiveAndOverview();
      } catch (err) {
        showError(err.message);
      }
    });

    els.copyIssuedKeyBtn.addEventListener('click', () => {
      copyValue(els.issuedKeyVal.textContent, els.copyIssuedKeyBtn, 'Copy Key');
    });

    els.copyIssuedCmdBtn.addEventListener('click', () => {
      copyValue(els.issuedCmdVal.textContent, els.copyIssuedCmdBtn, 'Copy Command');
    });

    els.copyIssuedTokenBtn.addEventListener('click', () => {
      copyValue(els.issuedTokenVal.textContent, els.copyIssuedTokenBtn, 'Copy Token');
    });

    els.eventsLimit.addEventListener('change', (e) => {
      state.eventsLimit = e.target.value;
      loadWebhooks().catch((err) => showError(err.message));
    });

    if (els.waitlistCsvBtn) {
      els.waitlistCsvBtn.addEventListener('click', () => {
        downloadWaitlistCSV().catch((err) => showError(err.message));
      });
    }
  }

  wireEvents();
  refreshActiveTab().catch((e) => showError(e.message));
})();
