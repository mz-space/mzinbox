// popup.js — MZInbox Extension popup UI
(() => {
  const $ = (id) => document.getElementById(id);
  const send = (msg) => new Promise((resolve) => chrome.runtime.sendMessage(msg, (r) => resolve(r || { ok: false, error: 'No response' })));

  let cfg = null;
  let pollTimer = null;
  let curTab = 'temp';

  const setErr = (s) => { const e = $('global-err'); e.hidden = !s; e.textContent = s || ''; };
  const relTime = (unix) => {
    if (!unix) return '';
    const d = Math.max(0, Math.round(Date.now() / 1000 - unix));
    if (d < 60) return 'now';
    if (d < 3600) return `${Math.floor(d / 60)}m`;
    if (d < 86400) return `${Math.floor(d / 3600)}h`;
    return `${Math.floor(d / 86400)}d`;
  };
  const flashBtn = (btn, text) => {
    const old = btn.innerHTML;
    btn.textContent = text;
    setTimeout(() => { btn.innerHTML = old; }, 1200);
  };
  const copyText = async (txt) => {
    try { await navigator.clipboard.writeText(txt); return true; }
    catch { return false; }
  };

  const applyTheme = (theme) => {
    document.documentElement.dataset.theme = theme === 'light' ? 'light' : 'dark';
  };

  const switchTab = (tab) => {
    curTab = tab;
    document.querySelectorAll('.tab').forEach((b) => {
      const on = b.dataset.tab === tab;
      b.classList.toggle('active', on);
      b.setAttribute('aria-selected', String(on));
    });
    document.querySelectorAll('[data-panel]').forEach((p) => { p.hidden = p.dataset.panel !== tab; });
    if (tab === 'private') loadPrivateHub();
  };

  const renderTempList = (msgs) => {
    $('temp-detail').hidden = true;
    const list = $('temp-list');
    list.hidden = false;
    list.innerHTML = '';
    $('temp-count').textContent = msgs.length ? `Inbox (${msgs.length})` : 'Inbox';
    if (!msgs.length) {
      list.innerHTML = '<div class="empty"><p>Waiting for incoming mail… Copy or fill this address on any sign-up form.</p></div>';
      return;
    }
    for (const m of msgs) {
      const row = document.createElement('div');
      row.className = 'msg-row';
      row.innerHTML = `
        <div class="msg-top"><b></b><small>${relTime(m.received_at)}</small></div>
        <div class="msg-from"></div>
        <div class="msg-acts"></div>`;
      row.querySelector('.msg-top b').textContent = m.subject || '(no subject)';
      row.querySelector('.msg-from').textContent = m.from || 'Unknown sender';
      const acts = row.querySelector('.msg-acts');
      if (m.code) {
        const cp = document.createElement('button');
        cp.type = 'button'; cp.className = 'otp-chip'; cp.textContent = `OTP ${m.code} · Copy`;
        cp.onclick = async (e) => {
          e.stopPropagation();
          if (await copyText(m.code)) flashBtn(cp, 'Copied ✓');
        };
        acts.append(cp);
      }
      if (m.link) {
        const lnk = document.createElement('a');
        lnk.className = 'btn btn-glass btn-sm'; lnk.href = m.link; lnk.target = '_blank'; lnk.rel = 'noopener';
        lnk.textContent = 'Open link ↗';
        lnk.onclick = (e) => e.stopPropagation();
        acts.append(lnk);
      }
      row.onclick = () => openTempMessage(m.id);
      list.append(row);
    }
  };

  const openTempMessage = async (id) => {
    const res = await send({ type: 'GET_MSG', address: cfg.currentAddress, id });
    if (!res.ok) { setErr(res.error); return; }
    const m = res.message;
    $('temp-list').hidden = true;
    const det = $('temp-detail');
    det.hidden = false;
    det.innerHTML = `
      <div class="detail-head">
        <button type="button" class="btn btn-glass btn-sm" id="det-back">← Back</button>
        <b></b>
      </div>
      <div class="small muted" style="margin-bottom:8px" id="det-from"></div>
      <div class="msg-acts" style="margin-bottom:8px" id="det-acts"></div>
      <pre class="detail-body" id="det-text"></pre>`;
    det.querySelector('.detail-head b').textContent = m.subject || '(no subject)';
    det.querySelector('#det-from').textContent = m.from || '';
    det.querySelector('#det-text').textContent = m.text || m.snippet || '(empty message)';
    det.querySelector('#det-back').onclick = () => { det.hidden = true; $('temp-list').hidden = false; };
    const acts = det.querySelector('#det-acts');
    if (m.code) {
      const cp = document.createElement('button');
      cp.type = 'button'; cp.className = 'otp-chip'; cp.textContent = `Copy ${m.code}`;
      cp.onclick = async () => { if (await copyText(m.code)) flashBtn(cp, 'Copied ✓'); };
      acts.append(cp);
    }
    if (m.link) {
      const a = document.createElement('a');
      a.className = 'btn btn-glass btn-sm'; a.href = m.link; a.target = '_blank'; a.rel = 'noopener';
      a.textContent = 'Open link ↗';
      acts.append(a);
    }
  };

  const refreshTemp = async () => {
    if (!cfg?.currentAddress) return;
    $('temp-live-txt').textContent = 'Listening for OTP…';
    const res = await send({ type: 'GET_INBOX', address: cfg.currentAddress });
    if (!res.ok) { setErr(res.error); return; }
    setErr('');
    renderTempList(res.messages || []);
    clearTimeout(pollTimer);
    pollTimer = setTimeout(() => { if (curTab === 'temp') refreshTemp(); }, 4000);
  };

  const makeNewAddress = async () => {
    setErr('');
    $('temp-addr').textContent = 'Creating…';
    const dom = $('temp-domain').value || '';
    const res = await send({ type: 'NEW_ADDRESS', domain: dom });
    if (!res.ok) { setErr(res.error); return; }
    cfg.currentAddress = res.address;
    $('temp-addr').textContent = res.address;
    refreshTemp();
  };

  const loadPrivateHub = async () => {
    if (!cfg?.apiKey) {
      $('hub-locked').hidden = false;
      $('hub-wrap').hidden = true;
      return;
    }
    $('hub-locked').hidden = true;
    $('hub-wrap').hidden = false;
    const list = $('hub-list');
    list.innerHTML = '<div class="empty"><p>Loading private mailboxes…</p></div>';
    const res = await send({ type: 'GET_PRIVATE_HUB', group: $('hub-group').value, q: $('hub-q').value.trim() });
    if (!res.ok) { setErr(res.error); list.innerHTML = ''; return; }
    setErr('');
    const grpSel = $('hub-group');
    const prevG = grpSel.value;
    grpSel.innerHTML = '<option value="">All groups</option>';
    for (const g of res.mailboxes?.groups || []) {
      const opt = document.createElement('option');
      opt.value = g.name; opt.textContent = `${g.name} (${g.count})`;
      grpSel.append(opt);
    }
    grpSel.value = prevG;

    const msgs = res.inbox?.messages || [];
    list.innerHTML = '';
    if (!msgs.length) {
      list.innerHTML = '<div class="empty"><p>No messages match the current filter.</p></div>';
      return;
    }
    for (const m of msgs) {
      const row = document.createElement('div');
      row.className = 'msg-row';
      row.innerHTML = `
        <div class="msg-top"><b></b><small>${relTime(m.received_at)}</small></div>
        <div class="msg-from"></div>
        <div class="msg-acts"></div>`;
      row.querySelector('.msg-top b').textContent = m.subject || '(no subject)';
      row.querySelector('.msg-from').textContent = `${m.from || ''} → ${m.mailbox_email || m.to || ''}`;
      const acts = row.querySelector('.msg-acts');
      if (m.group) {
        const g = document.createElement('span');
        g.className = 'grp-chip'; g.textContent = m.group;
        acts.append(g);
      }
      if (m.code) {
        const cp = document.createElement('button');
        cp.type = 'button'; cp.className = 'otp-chip'; cp.textContent = `OTP ${m.code} · Copy`;
        cp.onclick = async (e) => { e.stopPropagation(); if (await copyText(m.code)) flashBtn(cp, 'Copied ✓'); };
        acts.append(cp);
      }
      if (m.link) {
        const a = document.createElement('a');
        a.className = 'btn btn-glass btn-sm'; a.href = m.link; a.target = '_blank'; a.rel = 'noopener';
        a.textContent = 'Open link ↗';
        a.onclick = (e) => e.stopPropagation();
        acts.append(a);
      }
      row.onclick = () => chrome.tabs.create({ url: `${cfg.serverUrl.replace(/\/+$/, '')}/private#${m.mailbox_id || ''}` });
      list.append(row);
    }
  };

  const boot = async () => {
    const r = await send({ type: 'GET_CFG' });
    cfg = r.cfg;
    applyTheme(cfg.theme);
    const host = (() => { try { return new URL(cfg.serverUrl).host; } catch { return cfg.serverUrl; } })();
    $('server-host').textContent = host || 'Not configured';
    $('brand-link').href = cfg.serverUrl || '#';
    $('set-url').value = cfg.serverUrl || '';
    $('set-key').value = cfg.apiKey || '';
    $('set-inline').checked = cfg.inlineAutofill !== false;
    $('set-notif').checked = cfg.otpNotify !== false;

    document.querySelectorAll('.tab').forEach((b) => { b.onclick = () => switchTab(b.dataset.tab); });
    $('btn-go-settings').onclick = () => switchTab('settings');
    $('btn-theme').onclick = async () => {
      cfg.theme = cfg.theme === 'light' ? 'dark' : 'light';
      applyTheme(cfg.theme);
      await chrome.storage.local.set({ theme: cfg.theme });
    };
    $('btn-open-web').onclick = () => {
      const base = (cfg.serverUrl || '').replace(/\/+$/, '');
      if (base) chrome.tabs.create({ url: curTab === 'private' ? `${base}/private` : base });
    };
    $('btn-copy').onclick = async () => {
      if (cfg.currentAddress && await copyText(cfg.currentAddress)) flashBtn($('btn-copy'), 'Copied ✓');
    };
    $('btn-new').onclick = makeNewAddress;
    $('btn-refresh').onclick = refreshTemp;
    $('btn-fill').onclick = async () => {
      if (!cfg.currentAddress) return;
      const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
      if (tab?.id) {
        chrome.tabs.sendMessage(tab.id, { type: 'MZINBOX_FILL_EMAIL', address: cfg.currentAddress }).catch(() => {});
        send({ type: 'START_WATCH', address: cfg.currentAddress, tabId: tab.id });
        flashBtn($('btn-fill'), 'Filled ✓');
      }
    };
    $('btn-hub-ref').onclick = loadPrivateHub;
    $('hub-group').onchange = loadPrivateHub;
    let qT = null;
    $('hub-q').oninput = () => { clearTimeout(qT); qT = setTimeout(loadPrivateHub, 250); };

    $('set-form').onsubmit = async (e) => {
      e.preventDefault();
      const st = $('set-msg');
      st.hidden = false; st.className = 'status'; st.textContent = 'Testing connection…';
      const res = await send({
        type: 'TEST_AND_SAVE',
        serverUrl: $('set-url').value,
        apiKey: $('set-key').value,
        inlineAutofill: $('set-inline').checked,
        otpNotify: $('set-notif').checked,
      });
      if (!res.ok) {
        st.className = 'status err'; st.textContent = res.error;
        return;
      }
      cfg = (await send({ type: 'GET_CFG' })).cfg;
      $('brand-name').textContent = res.config.brand || 'MZInbox';
      $('server-host').textContent = new URL(cfg.serverUrl).host;
      $('brand-link').href = cfg.serverUrl;
      st.className = 'status ok';
      st.textContent = `Connected to ${res.config.brand || 'MZInbox'} (${(res.config.domains || []).length} domains).`;
      fillDomains(res.config.domains || []);
    };

    const fillDomains = (doms) => {
      const sel = $('temp-domain');
      sel.innerHTML = '';
      for (const d of doms) {
        const opt = document.createElement('option');
        opt.value = d; opt.textContent = `@${d}`;
        sel.append(opt);
      }
      if (cfg.domain && doms.includes(cfg.domain)) sel.value = cfg.domain;
    };

    // Load server config + domains
    const cRes = await send({ type: 'GET_CONFIG' });
    if (cRes.ok) {
      $('brand-name').textContent = cRes.config.brand || 'MZInbox';
      fillDomains(cRes.config.domains || []);
      if (cfg.currentAddress) {
        $('temp-addr').textContent = cfg.currentAddress;
        send({ type: 'START_WATCH', address: cfg.currentAddress });
        refreshTemp();
      } else {
        makeNewAddress();
      }
    } else {
      setErr(cRes.error);
      switchTab('settings');
    }
  };

  boot();
})();
