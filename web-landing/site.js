(function () {
  const fontPreload = document.getElementById('google-fonts-preload');
  if (fontPreload) {
    const fontLink = document.createElement('link');
    fontLink.rel = 'stylesheet';
    fontLink.href = fontPreload.href;
    document.head.appendChild(fontLink);
  }

  const skipLink = document.querySelector('.skip-link');
  const mainEl = document.getElementById('main');
  if (skipLink && mainEl) {
    skipLink.addEventListener('click', (e) => {
      e.preventDefault();
      mainEl.scrollIntoView({ block: 'start' });
      mainEl.focus({ preventScroll: true });
    });
  }

  const tabs = Array.from(document.querySelectorAll('[role="tab"]'));
  const panels = Array.from(document.querySelectorAll('[role="tabpanel"]'));
  const announcer = document.getElementById('live-announcer');

  function activateTab(tab) {
    tabs.forEach((t) => {
      const selected = t === tab;
      t.setAttribute('aria-selected', selected ? 'true' : 'false');
      t.tabIndex = selected ? 0 : -1;
    });
    panels.forEach((p) => {
      p.hidden = p.id !== tab.getAttribute('aria-controls');
    });
  }

  tabs.forEach((tab, idx) => {
    tab.tabIndex = idx === 0 ? 0 : -1;
    tab.addEventListener('click', () => activateTab(tab));
    tab.addEventListener('keydown', (e) => {
      let nextIdx = -1;
      if (e.key === 'ArrowRight') nextIdx = (idx + 1) % tabs.length;
      if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + tabs.length) % tabs.length;
      if (nextIdx >= 0) {
        e.preventDefault();
        tabs[nextIdx].focus();
        activateTab(tabs[nextIdx]);
      }
    });
  });

  const prToggle = document.getElementById('pr-view-toggle');
  const prRendered = document.getElementById('pr-rendered');
  const prRaw = document.getElementById('pr-raw');
  if (prToggle && prRendered && prRaw) {
    prToggle.addEventListener('click', () => {
      const showRaw = prRaw.hidden;
      prRaw.hidden = !showRaw;
      prRendered.hidden = showRaw;
      prToggle.setAttribute('aria-pressed', showRaw ? 'true' : 'false');
      prToggle.textContent = showRaw ? 'Show rendered card' : 'Show raw Markdown';
    });
  }

  document.querySelectorAll('[data-copy]').forEach((btn) => {
    const origLabel = btn.textContent.trim();
    let resetTimer = null;
    btn.addEventListener('click', async () => {
      const target = document.getElementById(btn.getAttribute('data-copy'));
      if (!target) return;
      const text = target.textContent.trim();
      if (resetTimer) {
        clearTimeout(resetTimer);
        resetTimer = null;
      }
      try {
        await navigator.clipboard.writeText(text);
        btn.textContent = 'Copied';
        announcer.textContent = 'Copied command to clipboard';
        resetTimer = setTimeout(() => {
          btn.textContent = origLabel;
          resetTimer = null;
        }, 1600);
      } catch (_) {
        btn.textContent = 'Select & copy';
        resetTimer = setTimeout(() => {
          btn.textContent = origLabel;
          resetTimer = null;
        }, 1600);
      }
    });
  });

  const POLAR_ONETIME_URL = 'https://buy.polar.sh/polar_cl_loBOe0jA5p0WKVvJAb2B9kO05VNxizkWzHuTD0TwkuX';
  const POLAR_MONTHLY_URL = 'https://buy.polar.sh/polar_cl_pWlwtFMljhXp2zMaIP3uxV96C0rRCalQzcZkU0DiY0p';
  const btnOneTime = document.getElementById('bill-onetime');
  const btnMonthly = document.getElementById('bill-monthly');
  const proPrice = document.getElementById('pro-price-display');
  const proCta = document.getElementById('pro-cta-btn');
  if (btnOneTime && btnMonthly && proPrice && proCta) {
    function setProMode(mode) {
      const isOneTime = mode === 'onetime';
      btnOneTime.setAttribute('aria-pressed', isOneTime ? 'true' : 'false');
      btnMonthly.setAttribute('aria-pressed', isOneTime ? 'false' : 'true');
      if (isOneTime) {
        proPrice.innerHTML = '$29 <small id="pro-price-sub">one-time (or $9/mo)</small>';
        proCta.textContent = 'Buy Pro · $29 one-time';
        proCta.href = POLAR_ONETIME_URL;
      } else {
        proPrice.innerHTML = '$9 <small id="pro-price-sub">/ month (or $29 one-time)</small>';
        proCta.textContent = 'Start Pro · $9/month';
        proCta.href = POLAR_MONTHLY_URL;
      }
    }
    btnOneTime.addEventListener('click', () => setProMode('onetime'));
    btnMonthly.addEventListener('click', () => setProMode('monthly'));
  }

  const waitlistForm = document.getElementById('team-waitlist-form');
  const waitlistEmail = document.getElementById('waitlist-email');
  const waitlistSize = document.getElementById('waitlist-size');
  const waitlistWebsite = document.getElementById('waitlist-website');
  const waitlistStatus = document.getElementById('waitlist-status');
  const waitlistDisclosure = document.getElementById('waitlist-disclosure');
  if (waitlistForm && waitlistEmail && waitlistSize && waitlistStatus) {
    const endpointConfigured = (waitlistForm.getAttribute('data-api-endpoint') || '').trim();
    if (waitlistDisclosure) {
      waitlistDisclosure.hidden = Boolean(endpointConfigured);
    }

    function clearWaitlistStatus() {
      waitlistStatus.hidden = true;
      waitlistStatus.replaceChildren();
      waitlistStatus.classList.remove('is-error');
    }

    waitlistEmail.addEventListener('input', clearWaitlistStatus);
    waitlistEmail.addEventListener('change', clearWaitlistStatus);
    waitlistSize.addEventListener('input', clearWaitlistStatus);
    waitlistSize.addEventListener('change', clearWaitlistStatus);

    waitlistForm.addEventListener('submit', async (e) => {
      e.preventDefault();
      const email = waitlistEmail.value.trim();
      const teamSize = waitlistSize.value;
      const website = waitlistWebsite ? waitlistWebsite.value.trim() : '';
      if (!email || !waitlistEmail.checkValidity()) {
        waitlistStatus.classList.add('is-error');
        waitlistStatus.textContent = 'Please enter a valid work email address.';
        waitlistStatus.hidden = false;
        waitlistEmail.focus();
        return;
      }

      waitlistStatus.classList.remove('is-error');
      const endpoint = (waitlistForm.getAttribute('data-api-endpoint') || '').trim();
      if (endpoint) {
        try {
          const res = await fetch(endpoint, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ email, team_size: teamSize, website })
          });
          if (!res.ok) throw new Error('HTTP ' + res.status);
          waitlistStatus.textContent = 'Added to the Team Sync early access list (' + teamSize + ' seats). We will notify ' + email + '.';
          waitlistStatus.hidden = false;
          announcer.textContent = 'Team Sync waitlist request submitted';
          waitlistForm.reset();
          return;
        } catch (_) {
          waitlistStatus.classList.add('is-error');
          waitlistStatus.textContent = 'Could not reach the waitlist endpoint right now. Please try again or open a GitHub issue.';
          waitlistStatus.hidden = false;
          return;
        }
      }

      const bodyText = 'Team size: ' + teamSize + '\n\nInterested in Team Sync early access.';
      const issueUrl = 'https://github.com/voidvenom/gitspend/issues/new?title=' +
        encodeURIComponent('Team Sync Waitlist (' + teamSize + ' seats)') +
        '&body=' + encodeURIComponent(bodyText);

      waitlistStatus.replaceChildren();
      const msg = document.createElement('span');
      msg.textContent = 'Private waitlist API is coming online soon. Prepared a public GitHub issue draft for ' + teamSize + ' seats (your email stayed local and was excluded from the link): ';
      const link = document.createElement('a');
      link.href = issueUrl;
      link.target = '_blank';
      link.rel = 'noopener noreferrer';
      link.textContent = 'open a pre-filled GitHub issue';
      const tail = document.createElement('span');
      tail.textContent = ' to reserve a slot now.';
      waitlistStatus.append(msg, link, tail);
      waitlistStatus.hidden = false;
      announcer.textContent = 'Team Sync waitlist draft ready';
    });
  }
})();
