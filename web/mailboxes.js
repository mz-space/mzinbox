// mailboxes.js — /account → Mailboxes: connect your own Gmail / Outlook /
// MZPanel / IMAP accounts (paste tokens, app password, Microsoft sign-in,
// MZPanel API token), pause, rename, remove, and open them in the reader.
// Everything is per user (/api/me/mailboxes); nobody else, the admin included,
// can read them.
(() => {
  const { h, icon, t } = MZ;
  const $ = (id) => document.getElementById(id);

  MZ.add({
    en: {
      'mb.h.gmail.t': 'Gmail app password',
      'mb.h.gmail.s': 'Use a 16-letter Google App Password (read-only IMAP).',
      'mb.h.outlook.t': 'Microsoft sign-in',
      'mb.h.outlook.s': 'Sign in with Microsoft, or paste a refresh token.',
      'mb.ol.need': 'Email, client ID and refresh token are all required.',
      'mb.h.imap.t': 'IMAP app password',
      'mb.h.imap.s': 'Connect Yahoo, iCloud, Zoho or any IMAP SSL/TLS server.',
      'mb.h.mzpanel.t': 'MZPanel API token',
      'mb.h.mzpanel.s': 'Use a mail:read token to pick mailboxes across your fleet.',
      'mb.h.bulk.t': 'Bulk import',
      'mb.h.bulk.s': 'Preview and connect multiple accounts at once, one per line.',
      'mb.bulk.importN': 'Import {n} valid',
      'mb.bulk.pick': 'Pick mailboxes',
      'mb.bulk.ready': 'Ready to connect',
      'mb.bulk.connected': 'Connected',
      'mb.bulk.empty': 'Paste at least one account line to preview.',
      'mb.bulk.none': 'No accounts found in input.',
      'mb.bulk.sum.dry': '{v} valid · {s} skipped',
      'mb.bulk.sum.dry0': '{v} valid',
      'mb.bulk.sum.done': '{n} of {total} connected.',
      'mb.bulk.mzp.token': 'MZPanel API token',
      'mb.bulk.mzp.ready': 'Pick mailboxes in the MZPanel tab',
      'mb.bulk.line': 'Line {n}',
      'mb.prov.gmail_oauth': 'Gmail OAuth',
      'mb.prov.gmail_app_password': 'Gmail',
      'mb.prov.outlook_oauth': 'Outlook OAuth',
      'mb.prov.imap': 'IMAP',
      'mb.prov.mzpanel': 'MZPanel',
    },
  });
  const api = async (path, opts = {}) => {
    const r = await fetch(`/api/me${path}`, { credentials: 'same-origin', headers: opts.body ? { 'Content-Type': 'application/json' } : {}, ...opts });
    const j = await r.json().catch(() => ({}));
    if (r.status === 401) { location.href = '/login?next=/account'; throw new Error('Sign in first'); }
    if (!r.ok) throw new Error(j?.error?.message || `Request failed (${r.status})`);
    return j;
  };
  const msg = (el, text) => { el.hidden = !text; el.className = 'error'; el.textContent = text || ''; };
  const when = (s) => (s ? new Date(s * 1000).toLocaleString('en-GB', { day: '2-digit', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' }) : 'Never');
  const iconBtn = (id, label, cls = '') => h('button', { type: 'button', class: `icon-btn sm ${cls}`, 'data-tip': label, 'aria-label': label, html: icon(id) });
  const pill = (cls, text) => { const p = h('span', { class: `status-pill ${cls}` }); p.append(h('span', { text })); p.dataset.tip = text; return p; };
  const parseTags = (s) => String(s || '').split(',').map((x) => x.trim().replace(/^#+/, '').toLowerCase()).filter(Boolean);
  let isAdmin = false, lastMb = null;
  let mbFilter = { q: '', group: '', tag: '', kind: '', status: '' };
  let selectedIds = new Set(), editingId = 0;

  const boot = async () => {
    const st = await MZ.me();
    if (!st.user || !$('mb-list')) return;
    isAdmin = st.user.role === 'admin';
    // ── mailboxes (connected Gmail / Outlook / MZPanel / IMAP accounts) ───
    let mbKind = 'gmail', mbOutlook = { configured: false, redirect_uri: '' };
    let mzpDiscovered = null; // { token, base_url, servers, room }
    let bulkPreview = null;   // last dry_run response for the current textarea text
    let bulkLastRes = null;   // { data, isDry } for re-rendering on lang change
    const mbIcon = (kind) => (
      kind === 'imap' ? icon('i-server')
        : kind === 'bulk' ? icon('i-upload')
        : document.querySelector(`#mb-kind [data-kind="${kind}"] .brand-ic`)?.outerHTML || icon('i-mail')
    );
    const paintTabHead = (k) => {
      $('mb-tab-thumb').innerHTML = mbIcon(k);
      $('mb-tab-title').textContent = t(`mb.h.${k}.t`);
      $('mb-tab-sub').textContent = t(`mb.h.${k}.s`);
    };
    const syncDrawerFooter = () => {
      const isMZP = mbKind === 'mzpanel';
      const isBulk = mbKind === 'bulk';
      const picking = isMZP && !!mzpDiscovered;
      $('mzp-form').hidden = picking;
      $('mzp-pick').hidden = !picking;
      $('mb-add').hidden = mbKind !== 'gmail' && mbKind !== 'imap';
      $('ol-add').hidden = mbKind !== 'outlook';
      $('mzp-connect').hidden = !isMZP || picking;
      $('mzp-add').hidden = !picking;
      const prevBtn = $('mb-bulk-preview');
      const impBtn = $('mb-bulk-import');
      prevBtn.hidden = !isBulk;
      const canImport = isBulk && !!bulkPreview && bulkPreview.valid > 0;
      impBtn.hidden = !canImport;
      prevBtn.className = canImport ? 'btn btn-glass' : 'btn btn-primary';
      if (canImport) $('mb-bulk-import-t').textContent = t('mb.bulk.importN', { n: bulkPreview.valid });
      $('ways-foot').classList.toggle('three', canImport);
    };
    const setMbKind = (k) => {
      mbKind = k;
      $('mb-kind').querySelectorAll('button').forEach((b) => { const on = b.dataset.kind === k; b.classList.toggle('on', on); b.setAttribute('aria-checked', String(on)); });
      $('mb-form').hidden = k !== 'gmail' && k !== 'imap';
      $('mb-outlook').hidden = k !== 'outlook';
      $('mb-mzpanel').hidden = k !== 'mzpanel';
      $('mb-bulk').hidden = k !== 'bulk';
      $('mb-form').classList.toggle('imap', k === 'imap');
      $('mb-pass-l').textContent = k === 'gmail' ? 'App password' : 'Password or app password';
      $('mb-email').placeholder = k === 'gmail' ? 'you@gmail.com' : 'you@example.com';
      $('ms-ready').hidden = !mbOutlook.configured; $('ms-setup').hidden = mbOutlook.configured || !isAdmin;
      $('ms-off').hidden = mbOutlook.configured || isAdmin;
      paintTabHead(k);
      syncDrawerFooter();
      msg($('mb-err'), '');
    };
    $('mb-kind').querySelectorAll('button').forEach((b) => (b.onclick = () => setMbKind(b.dataset.kind)));
    // the connect panels live in two drawers opened from the mailboxes header
    $('open-paste').onclick = () => { msg($('mb-import-err'), ''); MZ.openDialog($('paste-drawer')); $('mb-import').focus(); };
    $('open-ways').onclick = () => { msg($('mb-err'), ''); MZ.openDialog($('ways-drawer')); };

    const updateMZPPickSummary = () => {
      const boxes = [...$('mzp-groups').querySelectorAll('input[type="checkbox"]')];
      const checked = boxes.filter((c) => c.checked);
      const newCount = checked.filter((c) => c.dataset.connected !== '1').length;
      const room = mzpDiscovered?.room ?? -1;
      let sum = `${checked.length} of ${boxes.length} selected`;
      if (room >= 0) sum += ` · ${room} more allowed`;
      $('mzp-pick-sum').textContent = sum;
      $('mzp-toggle').textContent = checked.length === boxes.length ? 'Deselect all' : 'Select all';
      $('mzp-add').disabled = checked.length === 0;
      if (room >= 0 && newCount > room) {
        msg($('mb-err'), `Select at most ${room} new mailbox${room === 1 ? '' : 'es'} (limit reached).`);
      } else {
        msg($('mb-err'), '');
      }
    };
    const renderMZPDiscovered = (d) => {
      mzpDiscovered = d;
      const host = $('mzp-groups');
      host.innerHTML = '';
      let total = 0;
      for (const srv of d.servers || []) {
        const grp = h('div', { class: `mzp-srv${srv.is_online ? '' : ' offline'}` });
        const sh = h('div', { class: 'mzp-srv-h' });
        sh.append(h('b', { text: srv.server_name || srv.server_id }));
        if (!srv.is_online) sh.append(h('span', { class: 'mzp-tag off', text: 'Offline' }));
        const mbs = srv.mailboxes || [];
        sh.append(h('small', { class: 'muted', text: `${mbs.length} mailbox${mbs.length === 1 ? '' : 'es'}` }));
        grp.append(sh);
        if (!mbs.length) {
          grp.append(h('div', { class: 'mzp-empty small muted', text: 'No mailboxes on this server.' }));
        } else {
          const list = h('div', { class: 'mzp-mbs' });
          for (const mb of mbs) {
            total++;
            const cb = h('input', {
              type: 'checkbox',
              checked: true,
              'data-server-id': srv.server_id,
              'data-server-name': srv.server_name || srv.server_id,
              'data-address': mb.address,
              'data-name': mb.name || '',
              'data-kind': mb.kind || 'user',
              'data-connected': mb.connected ? '1' : '0',
            });
            cb.onchange = updateMZPPickSummary;
            const row = h('label', { class: 'mzp-mb' }, cb);
            const info = h('span', { class: 'mzp-mb-t' });
            info.append(h('b', { class: 'mono', text: mb.address }));
            if (mb.name && mb.name.toLowerCase() !== mb.address.toLowerCase()) {
              info.append(h('small', { class: 'muted', text: mb.name }));
            }
            row.append(info);
            const badges = h('span', { class: 'mzp-badges' });
            const kind = mb.kind === 'shared' ? 'shared' : 'user';
            badges.append(h('span', { class: `mzp-tag ${kind}`, text: kind }));
            if (mb.connected) badges.append(h('span', { class: 'mzp-tag conn', text: 'connected' }));
            row.append(badges);
            list.append(row);
          }
          grp.append(list);
        }
        host.append(grp);
      }
      if (!total) {
        host.append(h('div', { class: 'empty-note', text: 'No mailboxes found for this MZPanel token.' }));
      }
      syncDrawerFooter();
      updateMZPPickSummary();
    };
    $('mzp-toggle').onclick = () => {
      const boxes = [...$('mzp-groups').querySelectorAll('input[type="checkbox"]')];
      const allOn = boxes.every((c) => c.checked);
      boxes.forEach((c) => (c.checked = !allOn));
      updateMZPPickSummary();
    };
    $('mzp-back').onclick = () => {
      mzpDiscovered = null;
      syncDrawerFooter();
      msg($('mb-err'), '');
      $('mzp-token').focus();
    };
    const discoverMZPanel = async (token, base_url) => {
      msg($('mb-err'), '');
      if (!token) { $('mzp-token').focus(); msg($('mb-err'), 'Enter your MZPanel API token'); return; }
      const btn = $('mzp-connect'); btn.disabled = true; btn.classList.add('busy');
      try {
        const r = await api('/mailboxes/mzpanel/discover', { method: 'POST', body: JSON.stringify({ token, base_url }) });
        renderMZPDiscovered({ token, base_url: r.base_url, servers: r.servers, room: r.room });
      } catch (err) { msg($('mb-err'), err.message); }
      finally { btn.disabled = false; btn.classList.remove('busy'); }
    };
    $('mzp-form').onsubmit = async (e) => {
      e.preventDefault();
      await discoverMZPanel($('mzp-token').value.trim(), $('mzp-url').value.trim());
    };
    $('mzp-add').onclick = async () => {
      if (!mzpDiscovered) return;
      msg($('mb-err'), '');
      const mailboxes = [...$('mzp-groups').querySelectorAll('input[type="checkbox"]:checked')].map((c) => ({
        server_id: c.dataset.serverId,
        server_name: c.dataset.serverName,
        address: c.dataset.address,
        name: c.dataset.name,
        kind: c.dataset.kind,
      }));
      if (!mailboxes.length) { msg($('mb-err'), 'Select at least one mailbox'); return; }
      const btn = $('mzp-add'); btn.disabled = true; btn.classList.add('busy');
      try {
        const r = await api('/mailboxes/mzpanel', {
          method: 'POST',
          body: JSON.stringify({
            token: mzpDiscovered.token, base_url: mzpDiscovered.base_url, mailboxes,
            group: $('mzp-group')?.value.trim() || '', tags: parseTags($('mzp-tags')?.value),
          }),
        });
        mzpDiscovered = null;
        $('mzp-token').value = '';
        $('mzp-url').value = '';
        if ($('mzp-group')) $('mzp-group').value = '';
        if ($('mzp-tags')) $('mzp-tags').value = '';
        syncDrawerFooter();
        renderMailboxes(r);
        $('ways-drawer').close();
      } catch (err) { msg($('mb-err'), err.message); }
      finally { btn.disabled = false; btn.classList.remove('busy'); }
    };

    // ── Bulk import tab (preview dry_run + import via /api/me/mailboxes/bulk) ─
    const parseMZPanelLineText = (rawLine) => {
      const fields = String(rawLine || '').trim().split(/[\s|,;]+/).map((f) => f.replace(/^["']|["']$/g, '')).filter(Boolean);
      let token = '', base_url = '';
      for (let f of fields) {
        if (f.toLowerCase() === 'mzpanel') continue;
        if (f.toLowerCase().startsWith('mzpanel:')) f = f.slice(8).trim();
        if (!token && f.startsWith('mzp_')) { token = f; continue; }
        if (!base_url && /^https?:\/\//i.test(f)) base_url = f;
      }
      return { token, base_url };
    };
    const openMZPanelFromLine = async (lineNum) => {
      const lines = $('mb-bulk-in').value.split('\n');
      const { token, base_url } = parseMZPanelLineText(lines[lineNum - 1] || '');
      if (!token) return;
      mzpDiscovered = null;
      $('mzp-token').value = token;
      $('mzp-url').value = base_url;
      setMbKind('mzpanel');
      await discoverMZPanel(token, base_url);
    };
    const providerLabel = (p) => (p ? t(`mb.prov.${p}`) : '');
    const renderBulkResults = (r, isDry) => {
      bulkLastRes = { data: r, isDry };
      const box = $('mb-bulk-res');
      box.hidden = false;
      box.innerHTML = '';
      const list = r.results || [];
      if (!list.length) {
        box.append(h('div', { class: 'mb-import-sum', text: t('mb.bulk.none') }));
        return;
      }
      if (isDry) {
        const skipped = list.length - (r.valid || 0) - (r.mzpanel || 0);
        const sumText = skipped > 0
          ? t('mb.bulk.sum.dry', { v: (r.valid || 0) + (r.mzpanel || 0), s: skipped })
          : t('mb.bulk.sum.dry0', { v: (r.valid || 0) + (r.mzpanel || 0) });
        box.append(h('div', { class: 'mb-import-sum', text: sumText }));
      } else {
        box.append(h('div', { class: 'mb-import-sum', text: t('mb.bulk.sum.done', { n: r.added || 0, total: list.length }) }));
      }
      for (const x of list) {
        const cls = x.status === 'valid' || x.status === 'connected'
          ? 'ok'
          : x.status === 'mzpanel_pick'
            ? 'mzp'
            : x.status === 'duplicate' || x.status === 'limit_exceeded'
              ? 'warn'
              : 'bad';
        const ic = cls === 'ok' ? 'i-check' : cls === 'mzp' ? 'i-key' : 'i-alert';
        const row = h('div', { class: `mb-res-row ${cls}` });
        row.append(h('span', { class: 'mb-res-ic', html: icon(ic) }));
        const txt = h('div', { class: 'mb-res-t' });
        const top = h('div', { class: 'mb-res-top' });
        top.append(h('span', { class: 'mb-res-ln', text: `L${x.line}` }));
        top.append(h('b', { text: x.email || (x.kind === 'mzpanel' ? t('mb.bulk.mzp.token') : t('mb.bulk.line', { n: x.line })) }));
        if (x.provider) {
          top.append(h('span', { class: `mb-res-prov${x.kind === 'mzpanel' ? ' mzpanel' : ''}`, text: providerLabel(x.provider) }));
        }
        txt.append(top);
        let detail = '';
        if (x.status === 'valid') detail = x.host ? `${x.host} · ${t('mb.bulk.ready')}` : t('mb.bulk.ready');
        else if (x.status === 'connected') detail = x.host ? `${x.host} · ${t('mb.bulk.connected')}` : t('mb.bulk.connected');
        else if (x.status === 'mzpanel_pick') detail = x.host ? `${x.host} · ${t('mb.bulk.mzp.ready')}` : t('mb.bulk.mzp.ready');
        else detail = x.error || '';
        txt.append(h('small', { text: detail }));
        row.append(txt);
        if (x.action === 'pick_mzpanel') {
          const pickBtn = h('button', { type: 'button', class: 'btn btn-glass mb-res-act', text: t('mb.bulk.pick') });
          pickBtn.onclick = () => openMZPanelFromLine(x.line);
          row.append(pickBtn);
        }
        box.append(row);
      }
    };
    $('mb-bulk-in').addEventListener('input', () => {
      if (bulkPreview) {
        bulkPreview = null;
        syncDrawerFooter();
      }
    });
    $('mb-bulk-preview').onclick = async () => {
      msg($('mb-err'), '');
      const text = $('mb-bulk-in').value.trim();
      if (!text) { $('mb-bulk-in').focus(); msg($('mb-err'), t('mb.bulk.empty')); return; }
      const btn = $('mb-bulk-preview'); btn.disabled = true; btn.classList.add('busy');
      try {
        const r = await api('/mailboxes/bulk', { method: 'POST', body: JSON.stringify({ text, dry_run: true }) });
        bulkPreview = r;
        renderBulkResults(r, true);
        syncDrawerFooter();
      } catch (err) { msg($('mb-err'), err.message); }
      finally { btn.disabled = false; btn.classList.remove('busy'); }
    };
    $('mb-bulk-import').onclick = async () => {
      msg($('mb-err'), '');
      const text = $('mb-bulk-in').value.trim();
      if (!text) { $('mb-bulk-in').focus(); return; }
      const btn = $('mb-bulk-import'); btn.disabled = true; btn.classList.add('busy');
      $('mb-bulk-preview').disabled = true;
      try {
        const r = await api('/mailboxes/bulk', {
          method: 'POST',
          body: JSON.stringify({ text, dry_run: false, group: $('mb-bulk-group')?.value.trim() || '', tags: parseTags($('mb-bulk-tags')?.value) }),
        });
        bulkPreview = null;
        renderBulkResults(r, false);
        if (r.added > 0) renderMailboxes(r);
        if (r.added > 0 && r.added === (r.results || []).length) {
          $('mb-bulk-in').value = '';
          if ($('mb-bulk-group')) $('mb-bulk-group').value = '';
          if ($('mb-bulk-tags')) $('mb-bulk-tags').value = '';
        }
        syncDrawerFooter();
      } catch (err) { msg($('mb-err'), err.message); }
      finally { btn.disabled = false; btn.classList.remove('busy'); $('mb-bulk-preview').disabled = false; }
    };
    MZ.onLang(() => {
      paintTabHead(mbKind);
      syncDrawerFooter();
      if (bulkLastRes) renderBulkResults(bulkLastRes.data, bulkLastRes.isDry);
    });

    // bulk import: paste accounts, each line recognised by the shapes of its fields
    $('mb-import-go').onclick = async () => {
      msg($('mb-import-err'), '');
      const text = $('mb-import').value.trim();
      if (!text) { $('mb-import').focus(); return; }
      const btn = $('mb-import-go'); btn.disabled = true; btn.classList.add('busy');
      try {
        const r = await api('/mailboxes/import', {
          method: 'POST',
          body: JSON.stringify({ text, group: $('mb-import-group')?.value.trim() || '', tags: parseTags($('mb-import-tags')?.value) }),
        });
        const box = $('mb-import-res'); box.hidden = false; box.innerHTML = '';
        const ok = r.results.filter((x) => x.ok).length;
        box.append(h('div', { class: 'mb-import-sum', text: `${ok} of ${r.results.length} line${r.results.length === 1 ? '' : 's'} connected.` }));
        for (const x of r.results) {
          const row = h('div', { class: `mb-res-row ${x.ok ? 'ok' : 'bad'}` });
          row.append(h('span', { class: 'mb-res-ic', html: icon(x.ok ? 'i-check' : 'i-alert') }));
          const txt = h('div', { class: 'mb-res-t' });
          txt.append(h('b', { text: x.email || `Line ${x.line}` }));
          txt.append(h('small', { text: x.ok ? `${x.kind} · connected` : x.error }));
          row.append(txt);
          box.append(row);
        }
        if (ok) renderMailboxes(r);
        if (ok && ok === r.results.length) {
          $('mb-import').value = '';
          if ($('mb-import-group')) $('mb-import-group').value = '';
          if ($('mb-import-tags')) $('mb-import-tags').value = '';
          $('paste-drawer').close();
        }
      } catch (err) { msg($('mb-import-err'), err.message); }
      finally { btn.disabled = false; btn.classList.remove('busy'); }
    };

    const copyVal = (text) => {
      const d = h('span', { class: 'dns-val' }); d.append(h('code', { text }));
      const b = h('button', { type: 'button', class: 'cp', 'data-tip': 'Copy', 'aria-label': `Copy ${text}`, html: icon('i-copy') });
      b.onclick = async () => { if (await MZ.copy(text)) MZ.flash(b, icon('i-check')); };
      d.append(b); return d;
    };
    // Outlook with a refresh token: same parser as bulk import, one line
    $('ol-form').onsubmit = async (e) => {
      e.preventDefault(); msg($('mb-err'), '');
      const email = $('ol-email').value.trim(), cid = $('ol-cid').value.trim(), rt = $('ol-rt').value.trim();
      if (!email || !cid || !rt) { msg($('mb-err'), t('mb.ol.need')); return; }
      const btn = $('ol-add'); btn.disabled = true; btn.classList.add('busy');
      try {
        const r = await api('/mailboxes/import', {
          method: 'POST',
          body: JSON.stringify({ text: `${email}|${cid}|${rt}`, group: $('ol-group')?.value.trim() || '', tags: parseTags($('ol-tags')?.value) }),
        });
        const x = r.results && r.results[0];
        if (!x || !x.ok) throw new Error((x && x.error) || 'Could not connect');
        renderMailboxes(r); $('ol-form').reset(); $('ways-drawer').close();
      } catch (err) { msg($('mb-err'), err.message); }
      finally { btn.disabled = false; btn.classList.remove('busy'); }
    };
    $('mb-form').onsubmit = async (e) => {
      e.preventDefault(); msg($('mb-err'), '');
      const btn = $('mb-add'); btn.disabled = true; btn.classList.add('busy');
      try {
        const r = await api('/mailboxes', { method: 'POST', body: JSON.stringify({ kind: mbKind, email: $('mb-email').value, password: $('mb-pass').value,
          host: $('mb-host').value, port: Number($('mb-port').value) || 993, username: $('mb-user').value, label: $('mb-label').value,
          group: $('mb-group')?.value.trim() || '', tags: parseTags($('mb-tags')?.value) }) });
        ['mb-email', 'mb-pass', 'mb-host', 'mb-user', 'mb-label', 'mb-group', 'mb-tags'].forEach((id) => { if ($(id)) $(id).value = ''; });
        renderMailboxes(r); $('ways-drawer').close();
      } catch (err) { msg($('mb-err'), err.message); }
      finally { btn.disabled = false; btn.classList.remove('busy'); }
    };
    $('ms-go').onclick = async () => {
      msg($('mb-err'), '');
      try { location.href = (await api('/oauth/microsoft/start')).url; } catch (err) { msg($('mb-err'), err.message); }
    };
    const ago = (t) => {
      if (!t) return 'never';
      const d = Date.now() / 1000 - t;
      return d < 60 ? 'just now' : d < 3600 ? `${Math.round(d / 60)} min ago` : d < 86400 ? `${Math.round(d / 3600)} h ago` : when(t);
    };
    const filteredMailboxes = (list) => {
      const q = mbFilter.q.trim().toLowerCase();
      return list.filter((m) => {
        if (mbFilter.group === '__ungrouped__' && m.group) return false;
        if (mbFilter.group && mbFilter.group !== '__ungrouped__' && m.group !== mbFilter.group) return false;
        if (mbFilter.tag && !(m.tags || []).includes(mbFilter.tag)) return false;
        if (mbFilter.kind && m.kind !== mbFilter.kind) return false;
        if (mbFilter.status === 'ok' && (!m.active || m.status !== 'ok')) return false;
        if (mbFilter.status === 'error' && (!m.active || (m.status !== 'error' && m.status !== 'needs_attention'))) return false;
        if (mbFilter.status === 'paused' && m.active) return false;
        if (q) {
          const hay = [m.email, m.label, m.group, m.server_name, ...(m.tags || [])].join(' ').toLowerCase();
          if (!hay.includes(q)) return false;
        }
        return true;
      });
    };
    const runBulkAction = async (payload) => {
      msg($('mb-list-err'), '');
      try {
        const r = await api('/mailboxes/bulk-action', { method: 'POST', body: JSON.stringify({ ids: [...selectedIds], ...payload }) });
        if (payload.action === 'delete') selectedIds.clear();
        renderMailboxes(r);
      } catch (e) { msg($('mb-list-err'), e.message); }
    };
    const renderBulkBar = () => {
      const bar = $('mb-bulkbar');
      if (!bar) return;
      if (!selectedIds.size) { bar.hidden = true; bar.innerHTML = ''; return; }
      bar.hidden = false;
      bar.innerHTML = '';
      bar.append(h('span', { class: 'mb-bulk-n', text: `${selectedIds.size} selected` }));
      const acts = h('div', { class: 'mb-bulk-acts' });
      const grpIn = h('input', { class: 'field mb-bulk-in', list: 'mb-groups-dl', placeholder: 'Group name (empty=clear)' });
      const grpBtn = h('button', { type: 'button', class: 'btn btn-head btn-sm', text: 'Set group' });
      grpBtn.onclick = () => runBulkAction({ action: 'group', group: grpIn.value.trim() });
      const tagIn = h('input', { class: 'field mono mb-bulk-in', placeholder: 'tags: vip, 2fa' });
      const addTagBtn = h('button', { type: 'button', class: 'btn btn-head btn-sm', text: '+ Tag' });
      addTagBtn.onclick = () => { const ts = parseTags(tagIn.value); if (ts.length) runBulkAction({ action: 'add_tags', tags: ts }); };
      const rmTagBtn = h('button', { type: 'button', class: 'btn btn-glass btn-sm', text: '- Tag' });
      rmTagBtn.onclick = () => { const ts = parseTags(tagIn.value); if (ts.length) runBulkAction({ action: 'remove_tags', tags: ts }); };
      const pauseBtn = h('button', { type: 'button', class: 'btn btn-glass btn-sm', text: 'Pause' });
      pauseBtn.onclick = () => runBulkAction({ action: 'pause' });
      const resBtn = h('button', { type: 'button', class: 'btn btn-glass btn-sm', text: 'Resume' });
      resBtn.onclick = () => runBulkAction({ action: 'resume' });
      const syncBtn = h('button', { type: 'button', class: 'btn btn-glass btn-sm', text: 'Sync' });
      syncBtn.onclick = () => runBulkAction({ action: 'sync' });
      const delBtn = h('button', { type: 'button', class: 'btn btn-glass btn-sm danger', text: 'Remove' });
      delBtn.onclick = async () => {
        const ok = await MZ.confirm({ title: `Remove ${selectedIds.size} mailboxes?`, body: 'Stored mail for these mailboxes will be deleted. Nothing changes in the external accounts.', ok: 'Remove', danger: true });
        if (ok) runBulkAction({ action: 'delete' });
      };
      const clrBtn = h('button', { type: 'button', class: 'link-btn', text: 'Clear' });
      clrBtn.onclick = () => { selectedIds.clear(); renderMailboxes(lastMb); };
      acts.append(grpIn, grpBtn, tagIn, addTagBtn, rmTagBtn, pauseBtn, resBtn, syncBtn, delBtn, clrBtn);
      bar.append(acts);
    };
    const renderToolbar = (r, visible) => {
      const tb = $('mb-toolbar');
      if (!tb) return;
      if (!r.mailboxes.length) { tb.hidden = true; tb.innerHTML = ''; return; }
      tb.hidden = false;
      const groups = r.groups || [];
      const tags = r.tags || [];
      // Populate datalist for group autocomplete across all forms
      const dl = $('mb-groups-dl');
      if (dl) { dl.innerHTML = ''; for (const g of groups) dl.append(h('option', { value: g.name })); }
      const hadFocus = document.activeElement?.id === 'mb-q';
      const curPos = hadFocus ? document.activeElement.selectionStart : null;
      tb.innerHTML = '';
      // Select-all visible checkbox
      const allVisChecked = visible.length > 0 && visible.every((m) => selectedIds.has(m.id));
      const selAll = h('label', { class: 'mb-sel-all' });
      const chkAll = h('input', { type: 'checkbox' });
      chkAll.checked = allVisChecked;
      chkAll.onchange = () => {
        if (chkAll.checked) visible.forEach((m) => selectedIds.add(m.id));
        else visible.forEach((m) => selectedIds.delete(m.id));
        renderMailboxes(lastMb);
      };
      selAll.append(chkAll, h('span', { text: `${visible.length}/${r.mailboxes.length}` }));
      const sw = h('div', { class: 'mb-search' });
      sw.innerHTML = icon('i-search');
      const qIn = h('input', { id: 'mb-q', type: 'search', class: 'field', placeholder: 'Search email, label, group, tag…', value: mbFilter.q });
      qIn.oninput = () => { mbFilter.q = qIn.value; renderMailboxes(lastMb); };
      sw.append(qIn);
      // Group filter
      const gSel = h('select', { class: 'field mb-sel', 'aria-label': 'Group' });
      gSel.append(h('option', { value: '', text: 'All groups' }));
      for (const g of groups) gSel.append(h('option', { value: g.name, text: `${g.name} (${g.count})` }));
      const ung = r.mailboxes.filter((m) => !m.group).length;
      if (groups.length && ung) gSel.append(h('option', { value: '__ungrouped__', text: `Ungrouped (${ung})` }));
      gSel.value = mbFilter.group;
      gSel.onchange = () => { mbFilter.group = gSel.value; renderMailboxes(lastMb); };
      // Tag filter
      const tSel = h('select', { class: 'field mb-sel', 'aria-label': 'Tag' });
      tSel.append(h('option', { value: '', text: 'All tags' }));
      for (const tg of tags) tSel.append(h('option', { value: tg.name, text: `#${tg.name} (${tg.count})` }));
      tSel.value = mbFilter.tag;
      tSel.onchange = () => { mbFilter.tag = tSel.value; renderMailboxes(lastMb); };
      // Provider filter
      const kSel = h('select', { class: 'field mb-sel', 'aria-label': 'Provider' });
      kSel.append(h('option', { value: '', text: 'All providers' }), h('option', { value: 'gmail', text: 'Gmail' }), h('option', { value: 'outlook', text: 'Outlook' }), h('option', { value: 'mzpanel', text: 'MZPanel' }), h('option', { value: 'imap', text: 'IMAP' }));
      kSel.value = mbFilter.kind;
      kSel.onchange = () => { mbFilter.kind = kSel.value; renderMailboxes(lastMb); };
      // Status filter
      const sSel = h('select', { class: 'field mb-sel', 'aria-label': 'Status' });
      sSel.append(h('option', { value: '', text: 'All status' }), h('option', { value: 'ok', text: 'Synced' }), h('option', { value: 'error', text: 'Errors' }), h('option', { value: 'paused', text: 'Paused' }));
      sSel.value = mbFilter.status;
      sSel.onchange = () => { mbFilter.status = sSel.value; renderMailboxes(lastMb); };
      tb.append(selAll, sw, gSel, tSel, kSel, sSel);
      // If a real group is selected, offer a quick Rename/Dissolve group button + Open in reader
      if (mbFilter.group && mbFilter.group !== '__ungrouped__') {
        const openGrp = h('a', { class: 'btn btn-head btn-sm', href: `/private#group:${encodeURIComponent(mbFilter.group)}`, target: '_blank', rel: 'noopener', html: `${icon('i-inbox')}<span>Read group</span>` });
        const renGrp = h('button', { type: 'button', class: 'btn btn-glass btn-sm', text: 'Rename group' });
        renGrp.onclick = async () => {
          const next = window.prompt(`Rename group "${mbFilter.group}" (leave empty to ungroup):`, mbFilter.group);
          if (next === null || next.trim() === mbFilter.group) return;
          try {
            const res = await api('/mailboxes/groups', { method: 'PATCH', body: JSON.stringify({ from: mbFilter.group, to: next.trim() }) });
            mbFilter.group = next.trim();
            renderMailboxes(res);
          } catch (e) { msg($('mb-list-err'), e.message); }
        };
        tb.append(openGrp, renGrp);
      }
      if (hadFocus) { const el = $('mb-q'); el?.focus(); if (curPos !== null) el?.setSelectionRange(curPos, curPos); }
    };
    const renderMailboxes = (r) => {
      lastMb = r;
      // Drop any selected IDs that no longer exist
      const validIds = new Set(r.mailboxes.map((m) => m.id));
      for (const id of [...selectedIds]) if (!validIds.has(id)) selectedIds.delete(id);
      window.dispatchEvent(new CustomEvent('mzinbox:mailboxes', { detail: r }));
      mbOutlook = r.outlook; setMbKind(mbKind);
      const room = r.room < 0 ? '' : ` · ${r.room} more allowed`;
      const gCount = (r.groups || []).length;
      const gNote = gCount ? ` · ${gCount} group${gCount === 1 ? '' : 's'}` : '';
      $('mb-sum').textContent = r.mailboxes.length
        ? `${r.mailboxes.length} connected${gNote}${room} · only you can read them.`
        : 'Your own Gmail, Outlook, MZPanel or IMAP accounts, read privately. Only you can read them.';
      $('ms-redirect').replaceChildren(copyVal(r.outlook.redirect_uri));
      const visible = filteredMailboxes(r.mailboxes);
      renderToolbar(r, visible);
      renderBulkBar();
      const box = $('mb-list'); box.innerHTML = '';
      if (!r.mailboxes.length) { box.append(h('div', { class: 'empty-note', text: 'No mailboxes yet. Paste your accounts to connect the first one.' })); return; }
      if (!visible.length) { box.append(h('div', { class: 'empty-note', text: 'No mailboxes match the current search or filter.' })); return; }
      for (const m of visible) {
        const card = h('div', { class: 'panel mb-card' });
        const head = h('div', { class: 'mb-head' });
        const chk = h('input', { type: 'checkbox', class: 'mb-chk', 'aria-label': `Select ${m.email}` });
        chk.checked = selectedIds.has(m.id);
        chk.onchange = () => { if (chk.checked) selectedIds.add(m.id); else selectedIds.delete(m.id); renderToolbar(lastMb, visible); renderBulkBar(); };
        head.append(chk);
        head.append(h('span', { class: `mb-ic ${m.kind}`, html: mbIcon(m.kind) }));
        const title = h('div', { class: 'mb-title' });
        const emailRow = h('b', { class: 'mono', text: m.email });
        if (m.kind === 'mzpanel') emailRow.append(h('span', { class: 'mb-badge mzpanel', text: 'MZPanel' }));
        title.append(emailRow);
        const ren = h('button', { type: 'button', class: 'mb-ren', 'data-tip': 'Edit name, group & tags', 'aria-label': `Edit ${m.email}`, html: icon('i-edit') });
        ren.onclick = () => { editingId = editingId === m.id ? 0 : m.id; renderMailboxes(lastMb); };
        emailRow.append(ren);
        const srcText = m.kind === 'mzpanel'
          ? (m.server_name || 'MZPanel')
          : m.kind === 'imap'
            ? `${m.host}:${m.port}`
            : m.kind === 'gmail'
              ? 'Gmail · app password'
              : 'Outlook · Microsoft sign-in';
        const sub = h('small', { text: `${m.label ? `${m.label} · ` : ''}${srcText} · ${m.messages} stored` });
        title.append(sub);
        if (m.group || (m.tags && m.tags.length)) {
          const chips = h('div', { class: 'mb-chips' });
          if (m.group) {
            const gBtn = h('button', { type: 'button', class: 'mb-grp', text: m.group });
            gBtn.onclick = () => { mbFilter.group = mbFilter.group === m.group ? '' : m.group; renderMailboxes(lastMb); };
            chips.append(gBtn);
          }
          for (const tg of (m.tags || [])) {
            const tBtn = h('button', { type: 'button', class: 'mb-tg', text: `#${tg}` });
            tBtn.onclick = () => { mbFilter.tag = mbFilter.tag === tg ? '' : tg; renderMailboxes(lastMb); };
            chips.append(tBtn);
          }
          title.append(chips);
        }
        head.append(title);
        const st = !m.active
          ? pill('off', 'Paused')
          : m.status === 'ok'
            ? pill('good', `Synced ${ago(m.last_sync)}`)
            : m.status === 'needs_attention'
              ? pill('bad', m.last_error ? `Needs attention · ${m.last_error}` : 'Needs attention')
              : m.status === 'error'
                ? pill('bad', m.last_error)
                : pill('busy', 'Connecting…');
        head.append(h('div', { class: 'mb-st' }, st));
        const sync = iconBtn('i-refresh', 'Check now');
        sync.onclick = async () => { await api(`/mailboxes/${m.id}/sync`, { method: 'POST' }).catch(() => {}); MZ.flash(sync, icon('i-check')); setTimeout(load, 2500); };
        const pause = MZ.switchEl(m.active, `Active: ${m.email}`, async (v) => {
          try { renderMailboxes(await api(`/mailboxes/${m.id}`, { method: 'PATCH', body: JSON.stringify({ active: v }) })); } catch (e) { msg($('mb-list-err'), e.message); }
        });
        pause.dataset.tip = m.active ? 'Pause syncing' : 'Resume syncing';
        const del = iconBtn('i-trash', 'Remove mailbox', 'danger');
        del.onclick = async () => {
          const ok = await MZ.confirm({ title: `Remove ${m.email}?`, body: 'The mail stored here is deleted. Nothing changes in the account itself.', ok: 'Remove mailbox', danger: true });
          if (!ok) return;
          try { renderMailboxes(await api(`/mailboxes/${m.id}`, { method: 'DELETE' })); } catch (e) { msg($('mb-list-err'), e.message); }
        };
        const view = iconBtn('i-inbox', 'Open inbox (reader)');
        view.onclick = () => window.open(`/private#${m.id}`, '_blank', 'noopener');
        const acts = h('div', { class: 'mb-acts' }); acts.append(view, pause, sync, del); head.append(acts);
        card.append(head);

        if (editingId === m.id) {
          const ed = h('form', { class: 'mb-edit-box' });
          const grid = h('div', { class: 'mb-edit-grid' });
          const lIn = h('input', { class: 'field', value: m.label || '', placeholder: 'e.g. Signups #1' });
          const gIn = h('input', { class: 'field', list: 'mb-groups-dl', value: m.group || '', placeholder: 'e.g. Work, Ads' });
          const tIn = h('input', { class: 'field mono', value: (m.tags || []).join(', '), placeholder: 'vip, 2fa, us' });
          const mkF = (lbl, inp) => { const f = h('label', { class: 'fld' }); f.append(h('span', { text: lbl }), inp); return f; };
          grid.append(mkF('Name / label', lIn), mkF('Group', gIn), mkF('Tags (comma-separated)', tIn));
          const foot = h('div', { class: 'mb-edit-foot' });
          const cBtn = h('button', { type: 'button', class: 'btn btn-glass btn-sm', text: 'Cancel' });
          cBtn.onclick = () => { editingId = 0; renderMailboxes(lastMb); };
          const sBtn = h('button', { type: 'submit', class: 'btn btn-primary btn-sm', text: 'Save' });
          foot.append(cBtn, sBtn);
          ed.append(grid, foot);
          ed.onsubmit = async (e) => {
            e.preventDefault(); msg($('mb-list-err'), '');
            try {
              const res = await api(`/mailboxes/${m.id}`, { method: 'PATCH', body: JSON.stringify({ label: lIn.value, group: gIn.value.trim(), tags: parseTags(tIn.value) }) });
              editingId = 0;
              renderMailboxes(res);
            } catch (err) { msg($('mb-list-err'), err.message); }
          };
          card.append(ed);
        }

        card.append(h('div', { class: 'mb-foot' }, h('button', { type: 'button', class: 'btn btn-glass btn-sm', html: `${icon('i-external')}Open inbox`, onclick: () => window.open(`/private#${m.id}`, '_blank', 'noopener') })));
        box.append(card);
      }
    };
    const load = async () => {
      const q = new URLSearchParams(location.search);
      if (q.get('oauth_error')) msg($('mb-list-err'), `Microsoft sign-in: ${q.get('oauth_error')}`);
      if (q.has('oauth_error') || q.has('connected')) history.replaceState(null, '', `/account${location.hash}`);
      try { renderMailboxes(await api('/mailboxes')); } catch (e) { msg($('mb-list-err'), e.message); }
    };
    setMbKind('gmail');
    // first load: the request already started in <head> (ui.js data-prefetch)
    (async () => {
      const q = new URLSearchParams(location.search);
      if (q.get('oauth_error')) msg($('mb-list-err'), `Microsoft sign-in: ${q.get('oauth_error')}`);
      if (q.has('oauth_error') || q.has('connected')) history.replaceState(null, '', `/account${location.hash}`);
      try { renderMailboxes(await MZ.get('/api/me/mailboxes')); } catch (e) { msg($('mb-list-err'), e.message); }
    })();

  };
  document.addEventListener('DOMContentLoaded', boot);
})();
