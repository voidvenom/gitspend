(function () {
  'use strict';

  const STORAGE_KEY = 'gitspend_lang';
  const DEFAULT_LANG = 'en';
  const SUPPORTED_LANGS = ['en', 'zh', 'tr', 'de', 'fr'];
  const LANG_SHORT = {
    en: 'EN',
    zh: '中文',
    tr: 'TR',
    de: 'DE',
    fr: 'FR'
  };
  const SAFE_ATTRS = new Set(['aria-label', 'title', 'placeholder', 'alt', 'content']);

  const announcer = document.getElementById('live-announcer');
  let announceTimer = null;
  function announce(message) {
    if (!announcer || !message) return;
    announcer.textContent = '';
    if (announceTimer) clearTimeout(announceTimer);
    announceTimer = setTimeout(() => {
      announcer.textContent = message;
      announceTimer = null;
    }, 20);
  }

  // Progressive Google Fonts stylesheet load (no inline onload for strict CSP).
  const fontPreload = document.getElementById('google-fonts-preload');
  if (fontPreload && fontPreload.href) {
    const fontLink = document.createElement('link');
    fontLink.rel = 'stylesheet';
    fontLink.href = fontPreload.href;
    document.head.appendChild(fontLink);
  }

  // --- i18n runtime (XSS-safe: textContent + saved DOM slot nodes only) ---
  function normalizeLang(raw) {
    if (!raw || typeof raw !== 'string') return '';
    const cleaned = raw.trim().toLowerCase().replace(/_/g, '-');
    if (SUPPORTED_LANGS.includes(cleaned)) return cleaned;
    const primary = cleaned.split('-')[0];
    return SUPPORTED_LANGS.includes(primary) ? primary : '';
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
      // Ignore storage failures in restricted contexts.
    }
  }

  function detectInitialLang() {
    const stored = readStoredLang();
    if (stored) return stored;
    const candidates = Array.isArray(navigator.languages) && navigator.languages.length > 0
      ? navigator.languages
      : [navigator.language];
    for (let i = 0; i < candidates.length; i += 1) {
      const matched = normalizeLang(candidates[i]);
      if (matched) return matched;
    }
    return DEFAULT_LANG;
  }

  function getDict(lang) {
    const store = window.GITSPEND_I18N;
    if (!store || typeof store !== 'object') return null;
    if (Object.prototype.hasOwnProperty.call(store, lang) && store[lang] && typeof store[lang] === 'object') {
      return store[lang];
    }
    if (store.messages && typeof store.messages === 'object' &&
        Object.prototype.hasOwnProperty.call(store.messages, lang) &&
        store.messages[lang] && typeof store.messages[lang] === 'object') {
      return store.messages[lang];
    }
    return null;
  }

  function interpolate(text, params) {
    if (!params) return text;
    return String(text).replace(/\{([a-zA-Z0-9_]+)\}/g, (match, name) => (
      Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match
    ));
  }

  const localized = document.querySelector('link[rel="alternate"][hreflang="x-default"]');
  let currentLang = localized ? document.documentElement.lang : detectInitialLang();

  function t(key, fallback, params) {
    let fb = fallback;
    let vars = params;
    if (fb && typeof fb === 'object') {
      vars = fb;
      fb = '';
    }
    const active = getDict(currentLang);
    const english = getDict(DEFAULT_LANG);
    let value;
    if (active && typeof active[key] === 'string' && active[key].length > 0) {
      value = active[key];
    } else if (english && typeof english[key] === 'string' && english[key].length > 0) {
      value = english[key];
    } else if (typeof fb === 'string') {
      value = fb;
    } else {
      value = '';
    }
    return interpolate(value, vars);
  }

  // Snapshot original English text/slots and attributes before mutating DOM.
  const i18nEntries = [];
  // Static locale pages already contain translated text and slots. Only the 404 switches in place.
  const allI18nNodes = localized ? [] : document.querySelectorAll('[data-i18n]');
  allI18nNodes.forEach((el) => {
    const key = (el.getAttribute('data-i18n') || '').trim();
    if (!key) return;
    const directSlots = Array.from(el.children).filter((child) => child.hasAttribute('data-i18n-slot'));
    if (directSlots.length > 0) {
      const slots = new Map();
      let template = '';
      Array.from(el.childNodes).forEach((node) => {
        if (node.nodeType === Node.ELEMENT_NODE && node.hasAttribute('data-i18n-slot')) {
          const slotName = (node.getAttribute('data-i18n-slot') || '').trim();
          if (slotName && !slots.has(slotName)) {
            slots.set(slotName, node);
            template += '{' + slotName + '}';
          }
        } else if (node.nodeType === Node.TEXT_NODE) {
          template += node.nodeValue || '';
        }
      });
      i18nEntries.push({ el, key, fallback: template, slots });
    } else {
      const fallback = el.tagName === 'TITLE' ? document.title : el.textContent;
      i18nEntries.push({ el, key, fallback, slots: null });
    }
  });

  // Sort deepest-first so nested slot elements (e.g. <a> inside <p>) update cleanly.
  i18nEntries.sort((a, b) => {
    if (a.el.contains(b.el)) return 1;
    if (b.el.contains(a.el)) return -1;
    return 0;
  });

  const attrEntries = [];
  const attrNodes = localized ? [] : document.querySelectorAll('[data-i18n-attr]');
  attrNodes.forEach((el) => {
    const raw = el.getAttribute('data-i18n-attr') || '';
    const pairs = [];
    raw.split(',').forEach((part) => {
      const idx = part.indexOf(':');
      if (idx <= 0) return;
      const attr = part.slice(0, idx).trim().toLowerCase();
      const key = part.slice(idx + 1).trim();
      if (!SAFE_ATTRS.has(attr) || !key) return;
      pairs.push({ attr, key, fallback: el.getAttribute(attr) || '' });
    });
    if (pairs.length > 0) {
      attrEntries.push({ el, pairs });
    }
  });

  const langListeners = [];
  function onLangChange(fn) {
    langListeners.push(fn);
  }

  function applySlotted(el, template, fallback, slots) {
    let safeTemplate = template;
    slots.forEach((_, name) => {
      if (!safeTemplate.includes('{' + name + '}')) {
        safeTemplate = fallback;
      }
    });
    const parts = safeTemplate.split(/(\{[a-zA-Z0-9_]+\})/g);
    const used = new Set();
    const frag = document.createDocumentFragment();
    for (let i = 0; i < parts.length; i += 1) {
      const part = parts[i];
      if (!part) continue;
      if (part.startsWith('{') && part.endsWith('}')) {
        const name = part.slice(1, -1);
        if (slots.has(name)) {
          const node = used.has(name) ? slots.get(name).cloneNode(true) : slots.get(name);
          used.add(name);
          frag.appendChild(node);
          continue;
        }
      }
      frag.appendChild(document.createTextNode(part));
    }
    el.replaceChildren(frag);
  }

  function effectiveLang() {
    if (localized || currentLang === DEFAULT_LANG || getDict(currentLang)) return currentLang;
    return DEFAULT_LANG;
  }

  function applyTranslations() {
    const activeLang = effectiveLang();
    document.documentElement.lang = activeLang;

    for (let i = 0; i < i18nEntries.length; i += 1) {
      const entry = i18nEntries[i];
      const text = t(entry.key, entry.fallback);
      if (entry.slots) {
        applySlotted(entry.el, text, entry.fallback, entry.slots);
      } else if (entry.el.tagName === 'TITLE') {
        document.title = text;
      } else {
        entry.el.textContent = text;
      }
    }

    for (let i = 0; i < attrEntries.length; i += 1) {
      const entry = attrEntries[i];
      for (let j = 0; j < entry.pairs.length; j += 1) {
        const pair = entry.pairs[j];
        entry.el.setAttribute(pair.attr, t(pair.key, pair.fallback));
      }
    }

    syncSwitchers();
    for (let i = 0; i < langListeners.length; i += 1) {
      langListeners[i](currentLang);
    }
    document.dispatchEvent(new CustomEvent('gitspend:langchange', { detail: { lang: currentLang } }));
  }

  function setLang(nextLang, persist) {
    const normalized = normalizeLang(nextLang) || DEFAULT_LANG;
    const changed = normalized !== currentLang;
    if (localized && changed) {
      const target = document.querySelector(`link[rel="alternate"][hreflang="${normalized}"]`);
      window.location.assign(new URL(target.href).pathname + location.search + location.hash);
      return;
    }
    currentLang = normalized;
    if (persist) writeStoredLang(currentLang);
    applyTranslations();
    if (changed && persist) {
      announce(t('lang.changed', 'Language set to {lang}', { lang: LANG_SHORT[currentLang] || currentLang }));
    }
  }

  // --- Language switcher dropdown(s) ---
  const switchers = Array.from(document.querySelectorAll('[data-lang-switcher]'));

  function syncSwitchers() {
    const shownLang = effectiveLang();
    switchers.forEach((root) => {
      const codeEl = root.querySelector('[data-lang-code]');
      if (codeEl) codeEl.textContent = LANG_SHORT[shownLang] || 'EN';
      root.querySelectorAll('[data-lang-option]').forEach((opt) => {
        const selected = opt.getAttribute('data-lang-option') === shownLang;
        opt.setAttribute('aria-selected', selected ? 'true' : 'false');
      });
    });
  }

  function closeAllSwitchers(exceptRoot) {
    switchers.forEach((root) => {
      if (root === exceptRoot) return;
      const trigger = root.querySelector('.lang-trigger');
      const menu = root.querySelector('.lang-menu');
      if (trigger) trigger.setAttribute('aria-expanded', 'false');
      if (menu) menu.hidden = true;
    });
  }

  switchers.forEach((root) => {
    const trigger = root.querySelector('.lang-trigger');
    const menu = root.querySelector('.lang-menu');
    const options = Array.from(root.querySelectorAll('[data-lang-option]'));
    if (!trigger || !menu || options.length === 0) return;

    function openMenu(focusIndex) {
      closeAllSwitchers(root);
      menu.hidden = false;
      trigger.setAttribute('aria-expanded', 'true');
      const idx = typeof focusIndex === 'number'
        ? focusIndex
        : Math.max(0, options.findIndex((o) => o.getAttribute('data-lang-option') === currentLang));
      options[idx].focus();
    }

    function closeMenu(returnFocus) {
      if (menu.hidden) return;
      menu.hidden = true;
      trigger.setAttribute('aria-expanded', 'false');
      if (returnFocus) trigger.focus();
    }

    trigger.addEventListener('click', (e) => {
      e.stopPropagation();
      if (menu.hidden) {
        openMenu();
      } else {
        closeMenu(false);
      }
    });

    trigger.addEventListener('keydown', (e) => {
      if (e.key === 'ArrowDown' || e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        openMenu();
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        openMenu(options.length - 1);
      } else if (e.key === 'Escape') {
        closeMenu(false);
      }
    });

    options.forEach((opt, idx) => {
      opt.addEventListener('click', (e) => {
        e.stopPropagation();
        const code = opt.getAttribute('data-lang-option');
        closeMenu(true);
        setLang(code, true);
      });

      opt.addEventListener('keydown', (e) => {
        if (e.key === 'ArrowDown') {
          e.preventDefault();
          options[(idx + 1) % options.length].focus();
        } else if (e.key === 'ArrowUp') {
          e.preventDefault();
          options[(idx - 1 + options.length) % options.length].focus();
        } else if (e.key === 'Home') {
          e.preventDefault();
          options[0].focus();
        } else if (e.key === 'End') {
          e.preventDefault();
          options[options.length - 1].focus();
        } else if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          const code = opt.getAttribute('data-lang-option');
          closeMenu(true);
          setLang(code, true);
        } else if (e.key === 'Escape') {
          e.preventDefault();
          closeMenu(true);
        } else if (e.key === 'Tab') {
          closeMenu(false);
        }
      });
    });
  });

  document.addEventListener('click', (e) => {
    const insideSwitcher = e.target instanceof Element && e.target.closest('[data-lang-switcher]');
    if (!insideSwitcher) closeAllSwitchers(null);
  });

  window.addEventListener('storage', (e) => {
    if (!localized && e.key === STORAGE_KEY) {
      const next = normalizeLang(e.newValue);
      if (next && next !== currentLang) {
        setLang(next, false);
      }
    }
  });

  window.gitspendI18n = {
    getLang: () => currentLang,
    setLang: (lang) => setLang(lang, true),
    t
  };

  // --- Skip link ---
  const skipLink = document.querySelector('.skip-link');
  const mainEl = document.getElementById('main');
  if (skipLink && mainEl) {
    skipLink.addEventListener('click', (e) => {
      e.preventDefault();
      mainEl.scrollIntoView({ block: 'start' });
      mainEl.focus({ preventScroll: true });
    });
  }

  // --- Mobile navigation drawer ---
  const menuBtn = document.getElementById('nav-menu-btn');
  const navDrawer = document.getElementById('nav-drawer');
  const siteHeader = document.querySelector('.site-header');
  if (menuBtn && navDrawer) {
    function setDrawerOpen(open, returnFocus) {
      menuBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
      navDrawer.hidden = !open;
      if (siteHeader) siteHeader.classList.toggle('is-drawer-open', open);
      if (!open && returnFocus) menuBtn.focus();
    }

    menuBtn.addEventListener('click', (e) => {
      e.stopPropagation();
      const willOpen = navDrawer.hidden;
      closeAllSwitchers(null);
      setDrawerOpen(willOpen, false);
    });

    navDrawer.querySelectorAll('a').forEach((link) => {
      link.addEventListener('click', () => setDrawerOpen(false, false));
    });

    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && !navDrawer.hidden) {
        setDrawerOpen(false, true);
      }
    });

    document.addEventListener('click', (e) => {
      if (navDrawer.hidden) return;
      if (e.target instanceof Element && siteHeader && siteHeader.contains(e.target)) return;
      setDrawerOpen(false, false);
    });

    const desktopMQ = window.matchMedia('(min-width: 1121px)');
    const handleMQ = (e) => {
      if (e.matches && !navDrawer.hidden) setDrawerOpen(false, false);
    };
    if (typeof desktopMQ.addEventListener === 'function') {
      desktopMQ.addEventListener('change', handleMQ);
    }
  }

  // --- Demo video showcase (30s silent) ---
  const demo = document.getElementById('product-demo');
  const videoFrame = document.querySelector('.video-frame');
  const playOverlay = document.getElementById('demo-play-overlay');
  const demoToggle = document.getElementById('demo-toggle');
  if (demo && demoToggle) {
    let playbackFailed = false;
    let downloadEl = null;

    if (videoFrame && playOverlay) {
      demo.controls = false;
      videoFrame.classList.add('is-idle');
      playOverlay.hidden = false;
    }

    function revealControls() {
      demo.controls = true;
      if (videoFrame) videoFrame.classList.remove('is-idle');
      if (playOverlay) playOverlay.hidden = true;
    }

    function syncDemo() {
      if (playbackFailed && downloadEl) {
        downloadEl.textContent = t('demo.download', 'Download 30s demo (MP4)');
        return;
      }
      if (demo.ended) {
        demoToggle.textContent = t('demo.replay', 'Replay demo');
      } else if (demo.paused) {
        demoToggle.textContent = t('demo.play', 'Play 30s demo');
      } else {
        demoToggle.textContent = t('demo.pause', 'Pause demo');
      }
    }

    async function toggleDemo() {
      if (playbackFailed) return;
      if (!demo.paused) {
        demo.pause();
        return;
      }
      revealControls();
      try {
        await demo.play();
      } catch (error) {
        if (error && error.name === 'AbortError') return;
        playbackFailed = true;
        downloadEl = document.createElement('a');
        downloadEl.className = 'demo-toggle';
        downloadEl.href = '/gitspend-demo.mp4';
        downloadEl.textContent = t('demo.download', 'Download 30s demo (MP4)');
        demoToggle.replaceWith(downloadEl);
      }
    }

    demoToggle.hidden = false;
    demo.addEventListener('play', () => {
      revealControls();
      syncDemo();
    });
    demo.addEventListener('pause', syncDemo);
    demo.addEventListener('ended', syncDemo);
    demoToggle.addEventListener('click', toggleDemo);
    if (playOverlay) playOverlay.addEventListener('click', toggleDemo);
    onLangChange(syncDemo);
    syncDemo();
  }

  // --- Sample PR markup calculator ($20 base) ---
  const markup = document.getElementById('example-markup');
  const total = document.getElementById('example-total');
  if (markup && total) {
    const renderExample = () => {
      const pct = Number(markup.value);
      const safePct = Number.isFinite(pct) && pct >= 0 ? pct : 0;
      const cents = Math.round(2000 + 20 * safePct);
      total.textContent = '$' + (cents / 100).toFixed(2);
    };
    markup.disabled = false;
    markup.addEventListener('input', renderExample);
    markup.addEventListener('change', renderExample);
    renderExample();
  }

  // --- CLI output tabs (WAI-ARIA Tabs: Arrows + Home/End) ---
  const tabs = Array.from(document.querySelectorAll('[role="tab"]'));
  const panels = Array.from(document.querySelectorAll('[role="tabpanel"]'));

  function activateTab(tab) {
    tabs.forEach((item) => {
      const selected = item === tab;
      item.setAttribute('aria-selected', selected ? 'true' : 'false');
      item.tabIndex = selected ? 0 : -1;
    });
    panels.forEach((panel) => {
      panel.hidden = panel.id !== tab.getAttribute('aria-controls');
    });
  }

  tabs.forEach((tab, idx) => {
    tab.tabIndex = idx === 0 ? 0 : -1;
    tab.addEventListener('click', () => activateTab(tab));
    tab.addEventListener('keydown', (e) => {
      let nextIdx = -1;
      if (e.key === 'ArrowRight') nextIdx = (idx + 1) % tabs.length;
      else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + tabs.length) % tabs.length;
      else if (e.key === 'Home') nextIdx = 0;
      else if (e.key === 'End') nextIdx = tabs.length - 1;
      if (nextIdx >= 0) {
        e.preventDefault();
        tabs[nextIdx].focus();
        activateTab(tabs[nextIdx]);
      }
    });
  });

  // --- PR Markdown rendered/raw toggle ---
  const prToggle = document.getElementById('pr-view-toggle');
  const prRendered = document.getElementById('pr-rendered');
  const prRaw = document.getElementById('pr-raw');
  if (prToggle && prRendered && prRaw) {
    function syncPrToggle() {
      const showingRaw = !prRaw.hidden;
      prToggle.setAttribute('aria-pressed', showingRaw ? 'true' : 'false');
      prToggle.textContent = showingRaw
        ? t('deck.pr.showRendered', 'Show rendered')
        : t('deck.pr.showRaw', 'Show Markdown');
    }
    prToggle.addEventListener('click', () => {
      const showRaw = prRaw.hidden;
      prRaw.hidden = !showRaw;
      prRendered.hidden = showRaw;
      syncPrToggle();
    });
    onLangChange(syncPrToggle);
    syncPrToggle();
  }

  // --- Copy buttons ---
  function selectNodeText(node) {
    if (!window.getSelection || !document.createRange) return;
    try {
      const range = document.createRange();
      range.selectNodeContents(node);
      const sel = window.getSelection();
      if (sel) {
        sel.removeAllRanges();
        sel.addRange(range);
      }
    } catch (_) {
      // Ignore selection failures.
    }
  }

  document.querySelectorAll('[data-copy]').forEach((btn) => {
    const labelKey = (btn.getAttribute('data-i18n') || 'btn.copy').trim();
    const fallbackLabel = btn.textContent.trim() || 'Copy';
    let copyState = 'idle';
    let resetTimer = null;

    function syncCopyBtn() {
      if (copyState === 'copied') {
        btn.textContent = t('btn.copied', 'Copied');
        btn.classList.add('is-copied');
      } else if (copyState === 'manual') {
        btn.textContent = t('btn.selectCopy', 'Press Ctrl+C');
        btn.classList.remove('is-copied');
      } else {
        btn.textContent = t(labelKey, fallbackLabel);
        btn.classList.remove('is-copied');
      }
    }

    onLangChange(syncCopyBtn);

    btn.addEventListener('click', async () => {
      const targetId = btn.getAttribute('data-copy');
      const target = targetId ? document.getElementById(targetId) : null;
      if (!target) return;
      const text = target.textContent.trim().replace(/^\$\s*/, '');
      if (resetTimer) {
        clearTimeout(resetTimer);
        resetTimer = null;
      }
      try {
        if (!navigator.clipboard || typeof navigator.clipboard.writeText !== 'function') {
          throw new Error('Clipboard API unavailable');
        }
        await navigator.clipboard.writeText(text);
        copyState = 'copied';
        syncCopyBtn();
        announce(t('btn.copiedAnnounce', 'Command copied to clipboard'));
      } catch (_) {
        selectNodeText(target);
        copyState = 'manual';
        syncCopyBtn();
      }
      resetTimer = setTimeout(() => {
        copyState = 'idle';
        syncCopyBtn();
        resetTimer = null;
      }, 1600);
    });
  });

  // --- Pro billing switch (safe textContent, no innerHTML) ---
  const monthlyLink = document.getElementById('pro-monthly-link');
  const renewal = document.getElementById('pro-renewal');
  const updates = document.getElementById('pro-updates');
  const btnOneTime = document.getElementById('bill-onetime');
  const btnMonthly = document.getElementById('bill-monthly');
  const proAmount = document.getElementById('pro-price-amount');
  const proSub = document.getElementById('pro-price-sub');
  const proCta = document.getElementById('pro-cta-btn');
  if (btnOneTime && btnMonthly && proAmount && proSub && proCta && monthlyLink && renewal && updates && getDict(currentLang)) {
    const onceURL = proCta.href;
    monthlyLink.hidden = true;
    btnOneTime.closest('.billing-switch').hidden = false;
    let proMode = 'onetime';
    function renderProMode() {
      const isOneTime = proMode === 'onetime';
      renewal.hidden = isOneTime;
      updates.hidden = !isOneTime;
      btnOneTime.setAttribute('aria-pressed', isOneTime ? 'true' : 'false');
      btnMonthly.setAttribute('aria-pressed', isOneTime ? 'false' : 'true');
      if (isOneTime) {
        proAmount.textContent = '$29';
        proSub.textContent = t('pricing.pro.onceUnit', 'one-time');
        proCta.textContent = t('pricing.pro.ctaOnce', 'Buy Pro · $29 once');
        proCta.href = onceURL;
      } else {
        proAmount.textContent = '$9';
        proSub.textContent = t('pricing.pro.monthUnit', '/ month');
        proCta.textContent = t('pricing.pro.ctaMonth', 'Start Pro · $9/mo');
        proCta.href = monthlyLink.href;
      }
    }
    btnOneTime.addEventListener('click', () => {
      proMode = 'onetime';
      renderProMode();
    });
    btnMonthly.addEventListener('click', () => {
      proMode = 'monthly';
      renderProMode();
    });
    onLangChange(renderProMode);
    renderProMode();
  }

  // --- Team Sync waitlist form ---
  const waitlistForm = document.getElementById('team-waitlist-form');
  const waitlistEmail = document.getElementById('waitlist-email');
  const waitlistSize = document.getElementById('waitlist-size');
  const waitlistWebsite = document.getElementById('waitlist-website');
  const waitlistStatus = document.getElementById('waitlist-status');
  const waitlistDisclosure = document.getElementById('waitlist-disclosure');
  const waitlistSubmit = document.getElementById('waitlist-submit');
  if (waitlistForm && waitlistEmail && waitlistSize && waitlistStatus) {
    const endpointConfigured = (waitlistForm.getAttribute('data-api-endpoint') || '').trim();
    if (waitlistDisclosure) {
      waitlistDisclosure.hidden = Boolean(endpointConfigured);
    }
    const privacyNote = waitlistForm.querySelector('[data-i18n="waitlist.privacy"]');
    if (privacyNote) privacyNote.hidden = !endpointConfigured;

    let inFlight = false;
    let lastStatus = null;

    function syncSubmitBtn() {
      if (!waitlistSubmit) return;
      waitlistSubmit.disabled = inFlight;
      waitlistSubmit.textContent = inFlight
        ? t('waitlist.sending', 'Sending...')
        : t('waitlist.submit', 'Join waitlist');
    }

    function renderWaitlistStatus() {
      if (!lastStatus) {
        waitlistStatus.hidden = true;
        waitlistStatus.replaceChildren();
        waitlistStatus.classList.remove('is-error');
        return;
      }
      waitlistStatus.classList.toggle('is-error', lastStatus.error === true);
      if (lastStatus.type === 'invalid') {
        waitlistStatus.textContent = t('waitlist.invalidEmail', 'Enter a valid work email.');
      } else if (lastStatus.type === 'ok') {
        waitlistStatus.textContent = t(
          'waitlist.success',
          'Added ({seats} seats). We will notify {email}.',
          { seats: lastStatus.teamSize, email: lastStatus.email }
        );
      } else if (lastStatus.type === 'error') {
        const support = document.createElement('a');
        support.href = 'mailto:support@gitspend.dev';
        support.textContent = 'support@gitspend.dev';
        waitlistStatus.replaceChildren(t('waitlist.networkError', 'Request failed. Retry or contact') + ' ', support);
      } else if (lastStatus.type === 'draft') {
        waitlistStatus.replaceChildren();
        const lead = document.createElement('span');
        lead.textContent = t(
          'waitlist.draftLead',
          'Waitlist API is offline. Open a public GitHub issue draft for {seats} seats (email omitted): ',
          { seats: lastStatus.teamSize }
        );
        const link = document.createElement('a');
        link.href = lastStatus.issueUrl;
        link.target = '_blank';
        link.rel = 'noopener noreferrer';
        link.textContent = t('waitlist.draftLink', 'open GitHub issue');
        waitlistStatus.append(lead, link);
      }
      waitlistStatus.hidden = false;
    }

    function clearWaitlistStatus() {
      lastStatus = null;
      renderWaitlistStatus();
    }

    onLangChange(() => {
      syncSubmitBtn();
      renderWaitlistStatus();
    });

    waitlistEmail.addEventListener('input', clearWaitlistStatus);
    waitlistEmail.addEventListener('change', clearWaitlistStatus);
    waitlistSize.addEventListener('input', clearWaitlistStatus);
    waitlistSize.addEventListener('change', clearWaitlistStatus);

    waitlistForm.addEventListener('submit', async (e) => {
      e.preventDefault();
      if (inFlight) return;
      const email = waitlistEmail.value.trim();
      const teamSize = waitlistSize.value;
      const website = waitlistWebsite ? waitlistWebsite.value.trim() : '';

      if (!email || !waitlistEmail.checkValidity()) {
        lastStatus = { type: 'invalid', error: true };
        renderWaitlistStatus();
        waitlistEmail.focus();
        return;
      }

      const endpoint = (waitlistForm.getAttribute('data-api-endpoint') || '').trim();
      if (endpoint) {
        inFlight = true;
        clearWaitlistStatus();
        syncSubmitBtn();
        const controller = typeof AbortController === 'function' ? new AbortController() : null;
        const timer = controller ? setTimeout(() => controller.abort(), 10000) : null;
        try {
          const res = await fetch(endpoint, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ email, team_size: teamSize, website }),
            signal: controller ? controller.signal : undefined
          });
          if (!res.ok) throw new Error('HTTP ' + res.status);
          lastStatus = { type: 'ok', error: false, teamSize, email };
          renderWaitlistStatus();
          announce(t('waitlist.submittedAnnounce', 'Waitlist request submitted'));
          waitlistForm.reset();
        } catch (_) {
          lastStatus = { type: 'error', error: true };
          renderWaitlistStatus();
        } finally {
          if (timer) clearTimeout(timer);
          inFlight = false;
          syncSubmitBtn();
        }
        return;
      }

      const bodyText = 'Team size: ' + teamSize + '\n\nInterested in Team Sync early access.';
      const issueUrl = 'https://github.com/voidvenom/gitspend/issues/new?title=' +
        encodeURIComponent('Team Sync Waitlist (' + teamSize + ' seats)') +
        '&body=' + encodeURIComponent(bodyText);

      lastStatus = { type: 'draft', error: false, teamSize, issueUrl };
      renderWaitlistStatus();
      announce(t('waitlist.draftAnnounce', 'GitHub issue draft ready'));
    });
  }

  // Initial language application (instant English fallback if i18n.js is absent).
  applyTranslations();
})();
