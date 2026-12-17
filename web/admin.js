// admin.js — MZInbox back office: sign-in / first-run setup, overview chart,
// domains with MX checks, settings (incl. accent colour + logo), sender
// lists, mail search, private-site lock, API keys, password and JSON backup.
// Staff-only, so English-only; every control is a custom one from ui.js.
(() => {
  const { h, icon } = MZ;
  const $ = (id) => document.getElementById(id);
  const api = async (path, opts = {}) => {
    const r = await fetch(`/admin/api${path}`, { credentials: 'same-origin', headers: opts.body ? { 'Content-Type': 'application/json' } : {}, ...opts });
    const j = await r.json().catch(() => ({}));
    if (r.status === 401 && path !== '/session') { showGate(false); throw new Error('Sign in first'); }
    if (!r.ok) throw new Error(j?.error?.message || `Request failed (${r.status})`);
    return j;
  };
  // msg shows an inline error (or success, ok=true) under the action area.
  const msg = (el, text, ok) => {
    el.hidden = !text;
    el.className = ok ? 'ok-note' : 'error';
    el.innerHTML = ok && text ? `${icon('i-check', 'sm')}<span></span>` : '<span></span>';
    el.querySelector('span').textContent = text || '';
  };
  const fmt = (n) => Number(n || 0).toLocaleString('en-US');
  const bytes = (b) => (b > 1 << 30 ? `${(b / (1 << 30)).toFixed(1)} GB` : b > 1 << 20 ? `${(b / (1 << 20)).toFixed(1)} MB` : `${Math.max(1, Math.round(b / 1024))} KB`);
  const when = (s) => (s ? new Date(s * 1000).toLocaleString('en-GB', { day: '2-digit', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' }) : 'Never');
  const flashOk = (el) => { el.hidden = false; clearTimeout(el._t); el._t = setTimeout(() => (el.hidden = true), 2200); };
  const iconBtn = (id, label, cls = '') => h('button', { type: 'button', class: `icon-btn sm ${cls}`, 'data-tip': label, 'aria-label': label, html: icon(id) });

  // ── gate ───────────────────────────────────────────────────────────────
  let setupMode = false;
  const showGate = (setup) => {
    setupMode = setup;
    document.querySelectorAll('.tab').forEach((t) => (t.hidden = true));
    $('tabs').hidden = true; $('menu-wrap').hidden = true; $('logout').hidden = true; $('gate').hidden = false;
    $('gate-title').textContent = setup ? 'Set up the admin' : 'Sign in';
    $('gate-lead').textContent = setup ? 'Paste the one-time setup token printed in the server log, then choose the admin email and a password (10+ characters).' : 'Sign in with an admin account.';
    $('token-row').hidden = !setup;
    $('gate-btn').textContent = setup ? 'Create password' : 'Sign in';
    $('gate-pass').autocomplete = setup ? 'new-password' : 'current-password';
    (setup ? $('gate-token') : $('gate-pass')).focus();
  };
  $('gate-form').onsubmit = async (e) => {
    e.preventDefault(); msg($('gate-err'), '');
    $('gate-btn').disabled = true;
    try {
      if (setupMode) await api('/setup', { method: 'POST', body: JSON.stringify({ token: $('gate-token').value.trim(), email: $('gate-email').value.trim(), password: $('gate-pass').value }) });
      else await api('/login', { method: 'POST', body: JSON.stringify({ email: $('gate-email').value.trim(), password: $('gate-pass').value }) });
      $('gate-pass').value = ''; start();
    } catch (err) { msg($('gate-err'), err.message); }
    finally { $('gate-btn').disabled = false; }
  };
  $('logout-m').onclick = () => $('logout').click();
  $('logout').onclick = async () => { await api('/logout', { method: 'POST', body: '{}' }).catch(() => {}); showGate(false); };

  // ── tabs ───────────────────────────────────────────────────────────────
  // ── page heroes: wash + a faint pattern per page (MZPanel hero patterns) ─
  const S = 'fill="none" stroke="currentColor" stroke-width="1"';
  const A = 'var(--accent)';
  const PATS = {
    signal: { w: 96, h: 44, body: [6, 14, 9, 22, 30, 18, 11, 26, 34, 16, 8, 20].map((v, i) => `<rect x="${i * 8 + 2}" y="${42 - v}" width="3" height="${v}" rx="1" fill="currentColor"/>`).join('') },
    circuit: { w: 160, h: 160, body: `<g ${S} stroke-linecap="round" stroke-linejoin="round"><path d="M8 0V24H40"/><path d="M68 24H96L112 8V0"/><path d="M0 72H24L36 84H72"/><path d="M72 84V112H104"/><path d="M120 40V72L136 88H160"/><path d="M88 160V146L100 134H140"/><path d="M20 160V124H52"/><path d="M148 104V120"/><path d="M128 0V14"/><rect x="40" y="14" width="28" height="20" rx="3"/><rect x="52" y="116" width="24" height="16" rx="3"/></g><g fill="currentColor"><circle cx="72" cy="84" r="2.5"/><circle cx="104" cy="112" r="2.5"/><circle cx="120" cy="40" r="2.5"/><circle cx="148" cy="104" r="2"/><circle cx="128" cy="14" r="2"/></g><g fill="${A}"><circle cx="96" cy="24" r="2.5"/><circle cx="140" cy="134" r="2.5"/></g>` },
    hex: { w: 28, h: 48, body: `<path d="M14 0L28 8V24L14 32L0 24V8Z M14 32V48" ${S}/>` },
    mail: { w: 60, h: 44, body: `<g ${S} stroke-linejoin="round"><rect x="10" y="10" width="38" height="24" rx="2"/><path d="M10 12L29 24L48 12"/></g>` },
    terminal: { w: 230, h: 66, body: `<g ${S} stroke-linecap="round" stroke-linejoin="round"><path d="M6 7L10 11L6 15"/><path d="M6 29L10 33L6 37"/><path d="M6 51L10 55L6 59"/></g><g fill="currentColor"><rect x="16" y="10" width="44" height="2" rx="1"/><rect x="66" y="10" width="22" height="2" rx="1"/><rect x="94" y="10" width="70" height="2" rx="1"/><rect x="16" y="32" width="28" height="2" rx="1"/><rect x="50" y="32" width="90" height="2" rx="1"/><rect x="16" y="54" width="60" height="2" rx="1"/><rect x="82" y="54" width="34" height="2" rx="1"/></g><rect x="122" y="50" width="6" height="10" fill="${A}"/>` },
    mesh: { w: 120, h: 80, body: (() => { const p = [[10, 12], [58, 26], [100, 10], [30, 58], [84, 62], [112, 44]]; const l = [[0, 1], [1, 2], [0, 3], [1, 3], [1, 4], [2, 5], [4, 5], [3, 4]]; return `<g ${S}>${l.map(([a, b]) => `<line x1="${p[a][0]}" y1="${p[a][1]}" x2="${p[b][0]}" y2="${p[b][1]}"/>`).join('')}</g>` + p.map(([x, y], i) => `<circle cx="${x}" cy="${y}" r="${i === 1 ? 2.6 : 2}" fill="${i === 1 ? A : 'currentColor'}"/>`).join(''); })() },
    globe: { scene: (W, H) => { const R = Math.max(H * 0.95, 90), cx = W - R * 0.75, cy = H * 0.55; let o = `<g ${S}><circle cx="${cx}" cy="${cy}" r="${R}"/>`; for (const k of [0.25, 0.5, 0.75]) o += `<ellipse cx="${cx}" cy="${cy}" rx="${R * k}" ry="${R}"/>`; for (const f of [-0.66, -0.33, 0, 0.33, 0.66]) { const dy = R * f, hw = Math.sqrt(R * R - dy * dy); o += `<path d="M${cx - hw} ${cy + dy}H${cx + hw}"/>`; } return `${o}</g>`; } },
  };
  let patN = 0;
  const drawHeroes = () => document.querySelectorAll('.row-head[data-pat]').forEach((el) => {
    if (el.offsetParent === null) return; // hidden tab: draw when shown (scenes need a size)
    const c = PATS[el.dataset.pat]; if (!c) return;
    let pat = el.querySelector('.hero-pat');
    if (!pat) { el.prepend(h('div', { class: 'hero-wash' }), pat = h('div', { class: 'hero-pat', 'aria-hidden': 'true' })); }
    const W = Math.max(pat.clientWidth, 200), H = Math.max(pat.clientHeight, 100);
    if (c.scene) { pat.innerHTML = `<svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none">${c.scene(W, H)}</svg>`; return; }
    if (pat.firstChild) return;
    const id = `hp${patN++}`;
    pat.innerHTML = `<svg><defs><pattern id="${id}" width="${c.w}" height="${c.h}" patternUnits="userSpaceOnUse">${c.body}</pattern></defs><rect width="100%" height="100%" fill="url(#${id})"/></svg>`;
  });
  addEventListener('resize', () => { clearTimeout(drawHeroes.t); drawHeroes.t = setTimeout(drawHeroes, 150); });

  const TABS = ['overview', 'domains', 'users', 'settings', 'senders', 'messages', 'access', 'account'];
  const loaders = {};
  const show = (name) => {
    document.querySelectorAll('[data-tab]').forEach((b) => { const on = b.dataset.tab === name; b.classList.toggle('on', on); if (b.getAttribute('role') === 'tab') b.setAttribute('aria-selected', String(on)); });
    $('menu-cur').textContent = document.querySelector(`#tabs [data-tab="${name}"]`)?.textContent || '';
    menu.close(false);
    document.querySelectorAll('.tab').forEach((t) => (t.hidden = t.id !== `tab-${name}`));
    document.body.dataset.tab = name;
    drawHeroes();
    history.replaceState(null, '', `#${name}`);
    loaders[name]?.();
  };
  const menu = MZ.popover($('menu-btn'), $('menu'));
  let leaveOK = async () => true; // replaced once the settings forms exist
  document.querySelectorAll('[data-tab]').forEach((b) => (b.onclick = async () => {
    if (b.dataset.tab === document.body.dataset.tab || !(await leaveOK())) return;
    show(b.dataset.tab); scrollTo({ top: 0 }); $('page').scrollTo({ top: 0 });
  }));

  // ── overview ───────────────────────────────────────────────────────────
  let days = 30;
  document.querySelectorAll('#range button').forEach((b) => (b.onclick = () => {
    days = Number(b.dataset.days);
    document.querySelectorAll('#range button').forEach((x) => x.classList.toggle('on', x === b));
    loaders.overview();
  }));
  const chart = (series) => {
    const W = 1000, H = 260, P = { l: 36, r: 6, t: 10, b: 28 };
    const max = Math.max(4, ...series.map((d) => Math.max(d.received, d.created)));
    const step = (W - P.l - P.r) / series.length;
    const bw = Math.max(1.5, Math.min(14, step * 0.34));
    const y = (v) => H - P.b - (v / max) * (H - P.t - P.b);
    let s = `<svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" role="img" aria-label="Daily activity">`;
    for (let i = 0; i <= 4; i++) {
      const v = Math.round((max / 4) * i), yy = y(v);
      s += `<line class="grid" x1="${P.l}" x2="${W - P.r}" y1="${yy}" y2="${yy}" stroke-dasharray="${i ? '3 4' : ''}"/><text class="axis" x="${P.l - 8}" y="${yy + 4}" text-anchor="end">${v}</text>`;
    }
    const every = Math.ceil(series.length / 10);
    series.forEach((d, i) => {
      const x0 = P.l + i * step, x = x0 + (step - bw * 2 - 2) / 2;
      const r = Math.min(3, bw / 2);
      s += `<rect class="bar-rec" x="${x}" y="${y(d.received)}" width="${bw}" height="${Math.max(0, H - P.b - y(d.received))}" rx="${r}"/>`;
      s += `<rect class="bar-cre" x="${x + bw + 2}" y="${y(d.created)}" width="${bw}" height="${Math.max(0, H - P.b - y(d.created))}" rx="${r}"/>`;
      s += `<rect class="hit" x="${x0}" y="${P.t}" width="${step}" height="${H - P.t - P.b}" data-tip="${d.day} · ${fmt(d.received)} received · ${fmt(d.created)} created${d.rejected ? ` · ${fmt(d.rejected)} refused` : ''}"/>`;
      if (i % every === 0) s += `<text class="axis" x="${x0 + step / 2}" y="${H - 8}" text-anchor="middle">${d.day.slice(5)}</text>`;
    });
    $('chart').innerHTML = `${s}</svg>`;
  };
  loaders.overview = async () => {
    try {
      const o = await api(`/overview?days=${days}`);
      $('k-created').textContent = fmt(o.totals.created); $('k-received').textContent = fmt(o.totals.received);
      $('k-rejected').textContent = fmt(o.totals.rejected); $('k-stored').textContent = fmt(o.stored_messages);
      $('k-db').textContent = `${fmt(o.active_inboxes)} inboxes · ${bytes(o.db_bytes)}`;
      $('ver').textContent = `MZInbox ${o.version}`;
      chart(o.series);
    } catch { /* gate shown */ }
  };

  // ── domains ────────────────────────────────────────────────────────────
  const domPublic = MZ.bindSwitch($('dom-public'));
  const pill = (cls, text) => { const p = h('span', { class: `status-pill ${cls}` }); p.append(h('span', { text })); p.dataset.tip = text; return p; };
  const renderDomains = (list) => {
    dnsInfo.domains = list; renderDNS();
    const tb = $('dom-table').querySelector('tbody'); tb.innerHTML = '';
    if (!list.length) { tb.innerHTML = '<tr class="empty-row"><td colspan="5">No domains yet. Add the first one above.</td></tr>'; return; }
    for (const d of list) {
      const tr = h('tr');
      tr.innerHTML = '<td class="mono"><div class="dn"><span></span></div></td><td></td><td></td><td class="mx"></td><td class="actions"></td>';
      tr.querySelector('.dn span').textContent = d.name;
      // the star marks the default domain (pre-selected for new addresses)
      const star = h('button', { type: 'button', class: `star-btn${d.default ? ' on' : ''}`, 'aria-pressed': String(d.default), 'aria-label': `Default: ${d.name}`, 'data-tip': d.default ? 'Default domain' : 'Make default', html: icon('i-star') });
      tr.querySelector('.dn').append(star);
      const patch = (body) => async () => {
        msg($('dom-err'), '');
        try { renderDomains((await api(`/domains/${encodeURIComponent(d.name)}`, { method: 'PATCH', body: JSON.stringify(body) })).domains); }
        catch (e) { msg($('dom-err'), e.message); loaders.domains(); }
      };
      tr.children[1].append(MZ.switchEl(d.active, `Active: ${d.name}`, patch({ active: !d.active })));
      tr.children[2].append(MZ.switchEl(d.public, `Public: ${d.name}`, patch({ public: !d.public })));
      star.onclick = patch({ default: !d.default });
      const check = iconBtn('i-refresh', 'Check MX again');
      const run = async () => {
        const cell = tr.children[3]; cell.replaceChildren(pill('busy', 'Checking…'));
        try {
          const r = await api(`/domains/${encodeURIComponent(d.name)}/check`);
          const hosts = r.mx.map((m) => m.host).join(', ');
          if (r.via === 'cloudflare') cell.replaceChildren(r.ok ? pill('good', 'Cloudflare routing') : pill('bad', r.error));
          else cell.replaceChildren(r.ok ? pill('good', hosts || 'OK') : pill('bad', `${r.error}${hosts ? ` (now: ${hosts})` : ''}`));
        } catch (e) { cell.replaceChildren(pill('bad', e.message)); }
      };
      check.onclick = run;
      const del = iconBtn('i-trash', 'Remove domain', 'danger');
      del.onclick = async () => {
        const ok = await MZ.confirm({ title: `Remove ${d.name}?`, body: 'It stops receiving mail right away. Messages already stored expire on their own.', ok: 'Remove domain', danger: true });
        if (!ok) return;
        try { renderDomains((await api(`/domains/${encodeURIComponent(d.name)}`, { method: 'DELETE' })).domains); } catch (e) { msg($('dom-err'), e.message); }
      };
      const toCF = d.via !== 'cloudflare';
      const sw = iconBtn(toCF ? 'i-cloud' : 'i-server', toCF ? 'Receive through Cloudflare' : 'Switch to direct MX');
      sw.onclick = async () => {
        const ok = await MZ.confirm(toCF
          ? { title: `Move ${d.name} to Cloudflare?`, body: 'MZInbox removes its current MX records, turns on Cloudflare Email Routing with a catch-all to the Worker. Mail keeps flowing; DNS can take a few minutes.', ok: 'Move to Cloudflare', icon: 'i-cloud' }
          : { title: `Switch ${d.name} to direct MX?`, body: 'Cloudflare Email Routing is turned off for it and an MX record to this server is added. This server\'s IP becomes visible in DNS again.', ok: 'Switch to MX', icon: 'i-server' });
        if (!ok) return;
        msg($('dom-err'), ''); sw.disabled = true;
        try { renderDomains((await api(`/domains/${encodeURIComponent(d.name)}/via`, { method: 'PUT', body: JSON.stringify({ via: toCF ? 'cloudflare' : 'mx' }) })).domains); }
        catch (e) { msg($('dom-err'), e.message); sw.disabled = false; }
      };
      if (d.via === 'cloudflare') {
        // which token manages it; opens the picker to hand it to another
        const tk = h('button', { type: 'button', class: 'icon-btn sm tok-act', 'data-token': d.cf_token, 'aria-label': `Cloudflare token for ${d.name}`, html: CF_LOGO });
        tk.onclick = () => pickToken(d);
        tr.children[4].append(tk);
        chipText(tk);
      }
      tr.children[4].append(sw, check, del);
      tb.append(tr);
      run();
    }
  };
  // renderDNS adapts the DNS setup panel to the current domain routing modes,
  // port 25 reachability, and whether the configured hostname is proxied.
  let dnsInfo = { domains: [], hostname: '', ips: [], hostname_proxied: false, smtp_addr: '', smtp_port25: false, loaded: false };
  const suggestMXHost = (host) => {
    const clean = (host || '').replace(/\.$/, '');
    const parts = clean.split('.').filter(Boolean);
    if (parts.length < 2) return 'mx.example.com';
    const base = parts.length >= 3 ? parts.slice(1).join('.') : parts.join('.');
    const cand = `mx.${base}`;
    return cand.toLowerCase() === clean.toLowerCase() ? `smtp.${base}` : cand;
  };
  const calloutWarn = (...nodes) => {
    const box = h('div', { class: 'callout warn' });
    box.innerHTML = icon('i-alert');
    const span = h('span');
    span.append(...nodes);
    box.append(span);
    return box;
  };
  const buildDirectMX = (directDoms, cfCount) => {
    const frag = document.createDocumentFragment();
    const host = (dnsInfo.hostname || '').trim();
    const proxied = Boolean(dnsInfo.hostname_proxied);
    const mxSuggest = suggestMXHost(host);

    if (!dnsInfo.smtp_port25) {
      const smtpAddr = dnsInfo.smtp_addr || ':2525';
      frag.append(calloutWarn(
        'Direct MX cannot work on this host: MZInbox listens on ',
        h('code', { text: smtpAddr }),
        ' internally, and the host\'s port 25 is not listening for MZInbox. Use Cloudflare Email Routing, or expose/forward host port 25 to ',
        h('code', { text: smtpAddr }),
        ' first.'
      ));
      if (proxied && host) {
        frag.append(calloutWarn(
          h('code', { text: host }),
          ' currently resolves to Cloudflare proxy IPs. For direct MX it must be a separate DNS-only name (e.g. ',
          h('code', { text: mxSuggest }),
          ') because the web hostname can stay proxied.'
        ));
      }
      return frag;
    }

    if (proxied && host) {
      frag.append(calloutWarn(
        h('code', { text: host }),
        ' currently resolves to Cloudflare proxy IPs. Cloudflare\'s proxy only carries web traffic, not mail on port 25 — use a separate DNS-only name for direct MX (e.g. ',
        h('code', { text: mxSuggest }),
        ') and set ',
        h('code', { text: 'MZINBOX_HOSTNAME' }),
        ' to it. The web hostname can stay proxied.'
      ));
    }

    const mailHost = proxied ? mxSuggest : (host || '(set MZINBOX_HOSTNAME)');
    const mailHostPH = proxied || !host;

    const steps = h('ol', { class: 'dns-steps' });
    if (cfCount > 0) {
      const li = h('li');
      li.append(h('b', { text: 'Cloudflare domains need nothing here:' }), ' MZInbox sets their MX records, the catch-all rule and the Worker itself.');
      steps.append(li);
    }
    const liMx = h('li');
    liMx.append(h('b', { text: 'Each direct-MX domain.' }), ' Add one ', h('b', { text: 'MX' }), ' record on the domain (name ', h('code', { text: '@' }), ', or the subdomain) pointing at ', h('code', { text: mailHost }), ', priority 10, and remove its other MX records. That is all a new domain needs.');
    steps.append(liMx);

    const liHost = h('li');
    liHost.append(h('b', { text: 'Mail host (once per server).' }), ' ', h('code', { text: mailHost }), ' itself needs an ', h('b', { text: 'A' }), ' (or ', h('b', { text: 'AAAA' }), ') record to this server\'s public IP, ', h('b', { text: 'DNS only' }), ' (grey cloud). It can\'t be proxied: Cloudflare\'s proxy only carries web traffic, not mail on port 25. The site\'s web address can stay proxied.');
    steps.append(liHost);

    const liChk = h('li');
    liChk.append(h('b', { text: 'Check.' }), ' Press ', h('span', { html: icon('i-refresh', 'xs') }), ' on the domain in the list above. DNS changes usually show within a few minutes.');
    steps.append(liChk);
    frag.append(steps);

    const val = (text, isPH) => {
      const d = h('div', { class: 'dns-val' });
      d.append(h('code', { class: isPH ? 'ph' : '', text }));
      if (!isPH) {
        const b = h('button', { type: 'button', class: 'cp', 'data-tip': 'Copy', 'aria-label': `Copy ${text}`, html: icon('i-copy') });
        b.onclick = async () => { if (await MZ.copy(text)) MZ.flash(b, icon('i-check')); };
        d.append(b);
      }
      return d;
    };
    const row = (type, name, value, extra, namePH, valPH) => {
      const r2 = h('div', { class: 'dns-row' });
      r2.append(h('span', { class: 'dns-type', text: type }), val(name, namePH), val(value, valPH), h('span', { class: 'dim', text: extra }));
      return r2;
    };
    const box = h('div', { class: 'dns-recs', id: 'dns-recs' });
    const head = h('div', { class: 'dns-row head' });
    ['Type', 'Name', 'Value', ''].forEach((t) => head.append(h('span', { text: t })));
    box.append(head);

    const hasDirect = directDoms.length > 0;
    (hasDirect ? directDoms : ['your-domain.com']).forEach((d) => box.append(row('MX', d, mailHost, 'priority 10', !hasDirect, mailHostPH)));
    if (dnsInfo.ips?.length) {
      dnsInfo.ips.forEach((ip) => box.append(row(ip.includes(':') ? 'AAAA' : 'A', mailHost, ip, 'once · DNS only', mailHostPH, false)));
    } else {
      box.append(row('A', mailHost, '<this server\'s public IP>', 'once · DNS only', mailHostPH, true));
    }
    frag.append(box);
    return frag;
  };
  const renderDNS = (r) => {
    if (r) dnsInfo = { ...dnsInfo, ...r, loaded: true };
    $('via-hint').textContent = viaHintText(via);
    const body = $('dns-body');
    if (!body) return;
    body.innerHTML = '';
    const domains = dnsInfo.domains || [];
    const directDoms = domains.filter((d) => d.via !== 'cloudflare').map((d) => d.name);
    const cfCount = domains.length - directDoms.length;
    const allCF = domains.length > 0 && directDoms.length === 0;

    if (allCF) {
      const note = h('p', { class: 'dns-cf-ok' });
      note.innerHTML = icon('i-check', 'sm');
      note.append(h('span', { text: 'All your domains use Cloudflare Email Routing — no DNS changes are needed here.' }));
      const det = h('details', { class: 'dns-more' });
      const sum = h('summary');
      sum.innerHTML = `${icon('i-server', 'sm')}<span>Using direct MX instead?</span>${icon('i-arrow', 'sm chev')}`;
      const more = h('div', { class: 'dns-more-body' });
      more.append(buildDirectMX(directDoms, cfCount));
      det.append(sum, more);
      body.append(note, det);
    } else {
      body.append(buildDirectMX(directDoms, cfCount));
    }
  };
  loaders.domains = async () => {
    loadCF();
    try { const r = await api('/domains'); dnsInfo = { ...r, loaded: true }; renderDomains(r.domains); } catch (e) { msg($('dom-err'), e.message); }
  };
  // receive mode for new domains: Cloudflare (once a token is saved) or direct MX
  let via = 'mx', cfTokens = [], tokSel = 0, editing = 0;
  const CF_LOGO = document.querySelector('#dom-via .cf-logo').outerHTML; // tokSel: a saved token id, or 'new'
  const viaHintText = (v) => {
    if (v === 'cloudflare') return 'MX points at Cloudflare, so this server\'s IP stays out of DNS. MZInbox sets up Email Routing, the catch-all and the Worker.';
    if (dnsInfo.loaded && !dnsInfo.smtp_port25) return `Direct MX cannot work on this host: MZInbox listens on ${dnsInfo.smtp_addr || ':2525'} internally and port 25 is not listening for it. Use Cloudflare Email Routing instead.`;
    return 'Mail comes straight to this server on port 25. Add one MX record (see DNS setup below).';
  };
  // zoneOf: the zone (of a token) that holds domain, if any
  const zoneOf = (t, domain) => t.zones.find((z) => domain === z || domain.endsWith(`.${z}`));
  const setVia = (v) => {
    via = v;
    $('dom-via').querySelectorAll('button').forEach((b) => { const on = b.dataset.via === v; b.classList.toggle('on', on); b.setAttribute('aria-checked', String(on)); });
    $('via-hint').textContent = viaHintText(v);
    $('tok-pick').hidden = v !== 'cloudflare';
    renderPick();
  };
  $('dom-via').querySelectorAll('button').forEach((b) => (b.onclick = () => setVia(b.dataset.via)));
  const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;

  // renderPick is both the token picker of the add form and the token pool:
  // each saved token is a card (select, rename/replace, remove); the last card
  // adds a new one. Cards that see the typed domain are marked and the first
  // is pre-selected.
  const renderPick = (auto) => {
    const dom = $('dom-name').value.trim().toLowerCase().replace(/\.$/, '');
    const looks = /\.[a-z]{2,}$/.test(dom);
    const matches = cfTokens.filter((t) => looks && zoneOf(t, dom));
    if (auto || (!cfTokens.some((t) => t.id === tokSel) && tokSel !== 'new')) tokSel = matches[0]?.id ?? (cfTokens.length && !looks ? cfTokens[0].id : 'new');
    const box = $('tok-opts'); box.innerHTML = '';
    const card = (key) => {
      const on = tokSel === key;
      const c = h('div', { class: `tok-opt${on ? ' on' : ''}`, role: 'radio', tabindex: '0', 'aria-checked': String(on) });
      c.append(h('span', { class: 'radio' }));
      const tx = h('div', { class: 'tok-opt-t' }); c.append(tx);
      const pick = () => { tokSel = key; renderPick(); if (key === 'new') $('new-tok').focus(); };
      c.onclick = (e) => { if (!e.target.closest('button, input, form')) pick(); };
      c.onkeydown = (e) => { if ((e.key === 'Enter' || e.key === ' ') && e.target === c) { e.preventDefault(); pick(); } };
      return { c, tx };
    };
    for (const t of cfTokens) {
      const { c, tx } = card(t.id);
      const title = h('div', { class: 'tok-title' }); title.append(h('b', { text: t.label }), h('code', { class: 'tok-hint', text: t.hint }));
      tx.append(title);
      if (t.error) tx.append(h('small', { class: 'bad-txt', text: `Cloudflare says: ${t.error}` }));
      else tx.append(h('small', { text: `${plural(t.zones.length, 'zone')} · ${t.accounts.join(', ') || 'no account'}`, title: t.zones.join(', ') }));
      tx.append(h('small', { class: 'tok-used', text: t.domains.length ? `Manages ${t.domains.join(', ')}` : 'Not managing a domain yet' }));
      if (looks) tx.append(zoneOf(t, dom) ? h('span', { class: 'tok-badge good', html: `${icon('i-check')}sees ${zoneOf(t, dom)}` }) : h('span', { class: 'tok-badge', text: 'doesn\'t see this domain' }));
      const ed = iconBtn('i-edit', 'Rename, or replace after rolling it');
      const del = iconBtn('i-trash', 'Remove token', 'danger');
      const acts = h('div', { class: 'tok-acts' }); acts.append(ed, del); c.append(acts);
      ed.onclick = () => { editing = editing === t.id ? 0 : t.id; renderPick(); };
      del.onclick = async () => {
        const ok = await MZ.confirm({ title: `Remove "${t.label}"?`, body: t.domains.length ? `Its domains (${t.domains.join(', ')}) move to another saved token that sees their zone. If none can, nothing is removed.` : 'It isn\'t managing any domain.', ok: 'Remove token', danger: true });
        if (!ok) return;
        msg($('dom-err'), '');
        try { applyCF(await api(`/cloudflare/tokens/${t.id}`, { method: 'DELETE' })); loaders.domains(); } catch (err) { msg($('dom-err'), err.message); }
      };
      if (editing === t.id) {
        const f = h('form', { class: 'tok-edit' });
        f.innerHTML = '<input class="field nm" autocomplete="off" data-lpignore="true" data-1p-ignore aria-label="Name" /><input class="field mono secret-in" type="text" autocomplete="off" data-lpignore="true" data-1p-ignore spellcheck="false" placeholder="New token (only after rolling it)" aria-label="New token" /><div class="tok-edit-b"><button class="btn btn-ghost btn-sm" type="button">Cancel</button><button class="btn btn-glass btn-sm" type="submit">Save</button></div>';
        const [nm, inp] = f.querySelectorAll('input');
        nm.value = t.label;
        f.querySelector('button[type=button]').onclick = () => { editing = 0; renderPick(); };
        f.onsubmit = async (e) => {
          e.preventDefault(); msg($('dom-err'), '');
          const body = { label: nm.value };
          if (inp.value.trim()) body.token = inp.value;
          try { editing = 0; applyCF(await api(`/cloudflare/tokens/${t.id}`, { method: 'PATCH', body: JSON.stringify(body) })); loaders.domains(); }
          catch (err) { editing = t.id; msg($('dom-err'), err.message); }
        };
        c.append(f);
        setTimeout(() => nm.focus());
      }
      box.append(c);
    }
    const { c, tx } = card('new');
    c.classList.add('add');
    tx.append(h('b', { html: `${icon('i-plus', 'xs')}New token` }), h('small', { text: 'Another Cloudflare account, or zones not covered yet' }));
    box.append(c);
    $('tok-new').hidden = $('tok-new-more').hidden = tokSel !== 'new';
    $('tok-match').textContent = !looks ? (cfTokens.length ? plural(cfTokens.length, 'saved token') : '') : matches.length ? `${plural(matches.length, 'saved token')} can manage ${dom}` : `No saved token sees ${dom} yet`;
    $('tok-match').className = `small ${looks ? (matches.length ? 'ok-txt' : 'warn-txt') : ''}`;
  };
  $('dom-name').addEventListener('input', () => { if (via === 'cloudflare') renderPick(true); });
  $('tok-why').textContent = 'Saved tokens are reused: one token covers every domain in the zones it can see. Add a new one only for another Cloudflare account, or zones the saved ones don\'t cover. Tokens stay on this server and are never shown again.';

  // chipText names a CF domain's token in its row's token button tooltip
  const chipText = (el) => {
    const t = cfTokens.find((x) => String(x.id) === el.dataset.token);
    el.dataset.tip = `Token: ${t ? t.label : 'none'} · change`;
  };
  const tagTips = () => document.querySelectorAll('.tok-act').forEach(chipText);
  // pickToken: dialog to hand a Cloudflare domain to another saved token
  const pickToken = (d) => {
    const dlg = $('tok-dlg'), list = $('tok-dlg-list');
    $('tok-dlg-t').textContent = `Token for ${d.name}`;
    msg($('tok-dlg-err'), '');
    let sel = d.cf_token;
    const draw = () => {
      list.innerHTML = '';
      for (const t of cfTokens) {
        const z = zoneOf(t, d.name), on = sel === t.id;
        const c = h('button', { type: 'button', role: 'radio', 'aria-checked': String(on), class: `tok-opt${on ? ' on' : ''}${z ? '' : ' dim'}`, disabled: !z });
        c.innerHTML = '<span class="radio"></span><span class="tok-opt-t"><span class="tok-title"><b></b><code class="tok-hint"></code></span><small></small></span>';
        c.querySelector('b').textContent = t.label; c.querySelector('code').textContent = t.hint;
        c.querySelector('small').textContent = z ? `sees ${z}${t.id === d.cf_token ? ' · current' : ''}` : 'can\'t see this domain';
        c.onclick = () => { sel = t.id; draw(); };
        list.append(c);
      }
      if (!cfTokens.length) list.append(h('p', { class: 'small', text: 'No saved tokens yet.' }));
    };
    draw();
    $('tok-dlg-ok').onclick = async () => {
      if (sel === d.cf_token) { dlg.close(); return; }
      try {
        renderDomains((await api(`/domains/${encodeURIComponent(d.name)}/token`, { method: 'PUT', body: JSON.stringify({ token_id: sel }) })).domains);
        dlg.close(); loadCF();
      } catch (e) { msg($('tok-dlg-err'), e.message); }
    };
    MZ.openDialog(dlg);
  };

  $('dom-form').onsubmit = async (e) => {
    e.preventDefault(); msg($('dom-err'), '');
    const body = { name: $('dom-name').value, public: domPublic.on, via };
    if (via === 'cloudflare') {
      if (tokSel === 'new') {
        body.token = $('new-tok').value.trim(); body.label = $('new-tok-label').value.trim();
        if (!body.token) { msg($('dom-err'), 'Paste a Cloudflare API token for this domain, or pick a saved one.'); $('new-tok').focus(); return; }
      } else body.token_id = tokSel;
    }
    const btn = $('dom-add'); btn.disabled = true;
    try {
      const r = await api('/domains', { method: 'POST', body: JSON.stringify(body) });
      $('dom-name').value = ''; $('new-tok').value = ''; $('new-tok-label').value = '';
      renderDomains(r.domains);
      if (body.token) { tokSel = 0; loadCF(); }
    } catch (err) { msg($('dom-err'), err.message); }
    finally { btn.disabled = false; }
  };
  // save a token on its own (no domain yet)
  $('tok-new').onsubmit = async (e) => {
    e.preventDefault(); msg($('dom-err'), '');
    const btn = $('tok-save'); btn.disabled = true;
    try {
      const r = await api('/cloudflare/tokens', { method: 'POST', body: JSON.stringify({ token: $('new-tok').value, label: $('new-tok-label').value }) });
      $('new-tok').value = ''; $('new-tok-label').value = ''; tokSel = 0;
      applyCF(r); renderPick(true);
    } catch (err) { msg($('dom-err'), err.message); }
    finally { btn.disabled = false; }
  };

  // ── permissions guide (Cloudflare-style table)
  const PERMS = [
    ['Account', 'Workers Scripts', 'edit', 'Uploads the mzinbox-ingest Email Worker that hands mail to this server.'],
    ['Account', 'Email Routing Addresses', 'edit', 'Cloudflare checks the account\'s routing addresses when Email Routing is turned on.'],
    ['Zone', 'Zone', 'read', 'Finds which zone a domain belongs to.'],
    ['Zone', 'Zone Settings', 'edit', 'Turns Email Routing on and off for the domain.'],
    ['Zone', 'DNS', 'edit', 'Removes old MX records, and adds one back when switching to direct MX.'],
    ['Zone', 'Email Routing Rules', 'edit', 'Points the catch-all rule at the Worker.'],
  ];
  const renderPerms = () => {
    const box = $('perm-tbl'); box.innerHTML = '';
    const head = h('div', { class: 'perm-row head' }); ['Scope', 'Permission', 'Access', 'Why'].forEach((t) => head.append(h('span', { text: t }))); box.append(head);
    const tick = (label, on) => `<span class="tick${on ? ' on' : ''}" role="img" aria-label="${label}${on ? ': tick' : ': leave empty'}"><span class="box">${on ? icon('i-check') : ''}</span>${label}</span>`;
    for (const [scope, name, acc, why] of PERMS) {
      const r = h('div', { class: 'perm-row' });
      const sc = h('span', { class: `scope ${scope.toLowerCase()}`, text: scope });
      const nm = h('div', { class: 'dns-val' }); nm.append(h('code', { text: name }));
      const cp = h('button', { type: 'button', class: 'cp', 'data-tip': 'Copy', 'aria-label': `Copy ${name}`, html: icon('i-copy') });
      cp.onclick = async () => { if (await MZ.copy(name)) MZ.flash(cp, icon('i-check')); };
      nm.append(cp);
      r.append(sc, nm, h('span', { class: 'ticks', html: tick('Read', acc === 'read') + tick('Edit', acc === 'edit') }), h('span', { class: 'why', text: why }));
      box.append(r);
    }
  };
  renderPerms();

  // ── token pool (secrets never come back; only a ••••last4 hint)
  const applyCF = (r) => {
    cfTokens = r.tokens;
    if (!applyCF.done) tokSel = 0;
    renderPick(); tagTips();
    if (!applyCF.done) { applyCF.done = true; setVia(cfTokens.length ? 'cloudflare' : 'mx'); }
  };
  const loadCF = async () => {
    try { applyCF(await api('/cloudflare')); } catch (e) { msg($('dom-err'), e.message); }
  };
  setVia('mx');

  // ── section form helpers (disabled Save until dirty + inline Saved) ────
  const SECTIONS = {};
  const registerSection = (name, cfg) => {
    const s = { ready: false, snap: '', ...cfg };
    SECTIONS[name] = s;
    const sync = () => { s.btn.disabled = !s.ready || JSON.stringify(s.collect()) === s.snap; };
    s.sync = sync;
    s.snapshot = () => { s.ready = true; s.snap = JSON.stringify(s.collect()); sync(); };
    s.dirty = () => s.ready && JSON.stringify(s.collect()) !== s.snap;
    if (s.form) {
      s.form.addEventListener('input', sync);
      s.form.addEventListener('change', sync);
      s.form.onsubmit = async (e) => {
        e.preventDefault();
        if (!s.dirty()) return;
        s.btn.disabled = true;
        try { await s.submit(); }
        finally { sync(); }
      };
    }
    return s;
  };
  const dirtyInTab = (tab) => Object.values(SECTIONS).filter((s) => s.tab === tab && s.dirty());

  // ── users ───────────────────────────────────────────────────────────────
  let usLast = { users: [], me: 0, signups_open: true, mailboxes_per_user: 5 };
  const usOpen = MZ.bindSwitch($('us-open'), () => SECTIONS.usSet?.sync());
  const showReset = (u, link) => { $('reset-who').textContent = u.email; $('reset-link').textContent = link; MZ.openDialog($('reset-dlg')); };
  $('reset-copy').onclick = async () => { if (await MZ.copy($('reset-link').textContent)) MZ.flash($('reset-copy'), `${icon('i-check')}Copied`); };
  const updateUsersSummary = () => {
    const admins = usLast.users.filter((u) => u.role === 'admin').length;
    $('us-sum').textContent = `${usLast.users.length} account${usLast.users.length === 1 ? '' : 's'} · ${admins} admin${admins === 1 ? '' : 's'} · sign-ups ${usLast.signups_open ? 'open' : 'closed'}`;
  };
  const usSetSec = registerSection('usSet', {
    tab: 'users',
    form: $('us-set-form'),
    btn: $('us-set-save'),
    collect: () => ({ signups_open: usOpen.on, mailboxes_per_user: Number($('us-mbmax').value) || 0 }),
    reset: () => {
      usOpen.set(usLast.signups_open);
      $('us-mbmax').value = usLast.mailboxes_per_user;
      msg($('us-set-err'), '');
      usSetSec.snapshot();
    },
    submit: async () => {
      msg($('us-set-err'), '');
      const mb = Math.round(Number($('us-mbmax').value));
      if (!Number.isFinite(mb) || mb < 1 || mb > 1000) {
        msg($('us-set-err'), 'Mailboxes per user must be between 1 and 1000.');
        $('us-mbmax').focus();
        return false;
      }
      try {
        const base = settings.brand !== undefined ? settings : await api('/settings');
        settings = await api('/settings', { method: 'PUT', body: JSON.stringify({ ...base, signups_closed: !usOpen.on, mailboxes_per_user: mb }) });
        usLast.signups_open = !settings.signups_closed;
        usLast.mailboxes_per_user = settings.mailboxes_per_user;
        usSetSec.reset();
        updateUsersSummary();
        if (SECTIONS.lim && !SECTIONS.lim.dirty()) SECTIONS.lim.reset();
        flashOk($('us-set-ok'));
        return true;
      } catch (e) { msg($('us-set-err'), e.message); return false; }
    },
  });
  const renderUsers = (r) => {
    usLast = { users: r.users, me: r.me, signups_open: r.signups_open, mailboxes_per_user: r.mailboxes_per_user };
    usSetSec.reset();
    updateUsersSummary();
    const tb = $('us-table').querySelector('tbody'); tb.innerHTML = '';
    for (const u of r.users) {
      const self = u.id === r.me;
      const tr = h('tr');
      tr.innerHTML = '<td><div class="us-who"><span class="us-av"></span><span class="us-t"><b></b><small></small></span></div></td><td></td><td></td><td class="num"></td><td class="dim"></td><td class="dim"></td><td class="actions"></td>';
      tr.querySelector('.us-av').textContent = (u.name || u.email).charAt(0).toUpperCase();
      tr.querySelector('.us-t b').textContent = u.name || u.email.split('@')[0];
      tr.querySelector('.us-t small').textContent = u.email + (self ? ' · you' : '');
      tr.children[1].append(h('span', { class: `us-role ${u.role}`, text: u.role === 'admin' ? 'Admin' : 'User' }));
      tr.children[2].append(u.status === 'active' ? pill('good', 'Active') : pill('off', 'Disabled'));
      tr.children[3].textContent = String((r.mailboxes || {})[u.id] || 0);
      tr.children[4].textContent = when(u.created_at);
      tr.children[5].textContent = u.last_login_at ? when(u.last_login_at) : 'Never';
      const patch = async (body) => {
        msg($('us-err'), '');
        try { renderUsers(await api(`/users/${u.id}`, { method: 'PATCH', body: JSON.stringify(body) })); } catch (e) { msg($('us-err'), e.message); }
      };
      const role = iconBtn(u.role === 'admin' ? 'i-user' : 'i-shield', u.role === 'admin' ? 'Make a regular user' : 'Make admin');
      role.onclick = async () => {
        const toAdmin = u.role !== 'admin';
        if (!(await MZ.confirm(toAdmin
          ? { title: `Make ${u.email} an admin?`, body: 'Admins manage domains, settings and every user.', ok: 'Make admin', icon: 'i-shield' }
          : { title: `Remove admin from ${u.email}?`, body: 'They keep their own account and resources.', ok: 'Make user', icon: 'i-user' }))) return;
        patch({ role: toAdmin ? 'admin' : 'user' });
      };
      const dis = iconBtn(u.status === 'active' ? 'i-ban' : 'i-check', u.status === 'active' ? 'Disable (signs them out)' : 'Enable');
      dis.onclick = () => patch({ status: u.status === 'active' ? 'disabled' : 'active' });
      const rst = iconBtn('i-key', 'Password reset link');
      rst.onclick = async () => { try { showReset(u, (await api(`/users/${u.id}/reset`, { method: 'POST', body: '{}' })).link); } catch (e) { msg($('us-err'), e.message); } };
      const del = iconBtn('i-trash', 'Delete account', 'danger');
      del.onclick = async () => {
        if (!(await MZ.confirm({ title: `Delete ${u.email}?`, body: 'The account is removed and signed out everywhere. This can\'t be undone.', ok: 'Delete account', danger: true }))) return;
        msg($('us-err'), '');
        try { renderUsers(await api(`/users/${u.id}`, { method: 'DELETE' })); } catch (e) { msg($('us-err'), e.message); }
      };
      if (self) { role.disabled = dis.disabled = del.disabled = true; }
      tr.children[6].append(role, dis, rst, del);
      tb.append(tr);
    }
  };
  // password reset by email: provider config (secrets are never shown back)
  let moProv = '', moCfg = {}, moReady = false;
  const moTLS = MZ.dropdown($('mo-tls'), { label: 'Security', options: [{ value: 'starttls', label: 'STARTTLS', hint: 'port 587' }, { value: 'tls', label: 'TLS', hint: 'port 465' }, { value: 'none', label: 'None', hint: 'port 25, local relays only' }], value: 'starttls', onChange: () => SECTIONS.mo?.sync() });
  const setMoProv = (p) => {
    moProv = p; $('mo-form').dataset.p = p;
    $('mo-prov').querySelectorAll('button').forEach((b) => { const on = b.dataset.p === p; b.classList.toggle('on', on); b.setAttribute('aria-checked', String(on)); });
    SECTIONS.mo?.sync();
  };
  $('mo-prov').querySelectorAll('button').forEach((b) => (b.onclick = () => setMoProv(b.dataset.p)));
  const renderMO = (r) => {
    moCfg = r.mail_out; moReady = !!r.ready;
    setMoProv(moCfg.provider || '');
    $('mo-from').value = moCfg.from || ''; $('mo-host').value = moCfg.smtp_host || ''; $('mo-port').value = moCfg.smtp_port || '';
    $('mo-user').value = moCfg.smtp_user || ''; $('mo-acc').value = moCfg.cf_account || '';
    moTLS.set(moCfg.smtp_tls || 'starttls');
    $('mo-pass').value = ''; $('mo-rkey').value = ''; $('mo-cft').value = '';
    $('mo-pass').placeholder = moCfg.has_smtp_pass ? '•••••••• (saved, leave blank to keep)' : '';
    $('mo-rkey').placeholder = moCfg.has_resend_key ? '•••••••• (saved, leave blank to keep)' : 're_…';
    $('mo-cft').placeholder = moCfg.has_cf_token ? '•••••••• (saved, leave blank to keep)' : '';
    $('mo-ic').classList.toggle('off', !moReady);
    const names = { smtp: 'SMTP', resend: 'Resend', cloudflare: 'Cloudflare' };
    $('mo-state').textContent = moReady
      ? `On via ${names[moCfg.provider]} (${moCfg.from}). Reset links expire in 1 hour.`
      : moCfg.provider ? 'Not complete yet: fill in the fields below and save.' : 'Off. Users reset with recovery codes or an admin reset link.';
    msg($('mo-err'), '');
    moSec.snapshot();
  };
  const moSec = registerSection('mo', {
    tab: 'users',
    form: $('mo-form'),
    btn: $('mo-save'),
    collect: () => ({
      provider: moProv, from: $('mo-from').value, smtp_host: $('mo-host').value,
      smtp_port: Number($('mo-port').value) || 0, smtp_tls: moTLS.value, smtp_user: $('mo-user').value,
      smtp_pass: $('mo-pass').value, resend_key: $('mo-rkey').value, cf_account: $('mo-acc').value, cf_token: $('mo-cft').value,
    }),
    reset: () => renderMO({ mail_out: moCfg, ready: moReady }),
    submit: async () => {
      msg($('mo-err'), '');
      try {
        renderMO(await api('/mail-out', { method: 'PUT', body: JSON.stringify(moSec.collect()) }));
        flashOk($('mo-ok'));
        return true;
      } catch (err) { msg($('mo-err'), err.message); return false; }
    },
  });
  $('mo-test').onclick = async () => {
    msg($('mo-err'), '');
    const btn = $('mo-test'); btn.disabled = true;
    try { const r = await api('/mail-out/test', { method: 'POST', body: JSON.stringify({ to: $('mo-to').value }) }); msg($('mo-err'), `Test sent to ${r.to}.`, true); }
    catch (err) { msg($('mo-err'), err.message); }
    finally { btn.disabled = false; }
  };
  $('mo-to').addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); $('mo-test').click(); } });
  loaders.users = async () => {
    const [u, mo] = await Promise.allSettled([api('/users'), api('/mail-out')]);
    if (u.status === 'fulfilled') renderUsers(u.value); else msg($('us-err'), u.reason.message);
    if (mo.status === 'fulfilled') renderMO(mo.value); else msg($('mo-err'), mo.reason.message);
  };

  // ── settings ───────────────────────────────────────────────────────────
  let settings = {};
  const ttlUnit = MZ.dropdown($('ttl-unit'), { label: 'Unit', options: [{ value: '1', label: 'minutes' }, { value: '60', label: 'hours' }, { value: '1440', label: 'days' }], value: '60', onChange: () => { retSummary(); SECTIONS.ret?.sync(); } });
  const randStyle = MZ.dropdown($('rand-style'), { label: 'Random name style', options: [{ value: 'human', label: 'Like a person', hint: 'linh.tran92' }, { value: 'word', label: 'Easy to read', hint: 'bovaki42' }, { value: 'chars', label: 'Random characters', hint: 'x7k2q9mf' }], value: 'human', onChange: () => SECTIONS.addr?.sync() });
  const builtinSw = MZ.bindSwitch($('builtin-on'), () => SECTIONS.addr?.sync());
  // name tester: shows the verdict for a name and a few samples of the current style
  const REASONS = { length: 'is outside the allowed length', chars: 'uses characters that aren\'t allowed', reserved: 'is reserved' };
  const testName = async () => {
    const name = $('nt-name').value.trim();
    try {
      const r = await api('/check-name', { method: 'POST', body: JSON.stringify({ name: name || 'x' }) });
      const v = r.verdict;
      if (name) {
        $('nt-result').hidden = false;
        $('nt-result').className = `nt-result ${v.ok ? 'ok' : 'bad'}`;
        $('nt-result').textContent = v.ok ? `✓ "${r.name}" can be used.` : `✕ "${r.name}" ${REASONS[v.reason] || 'is refused'}${v.source ? ` (${v.source.replace('_', ' ')})` : ''}.`;
      }
      const box = $('nt-samples'); box.hidden = false; box.innerHTML = '';
      box.append(h('span', { class: 'muted' }, 'Samples now: '));
      r.samples.forEach((n) => box.append(h('code', {}, n)));
    } catch (e) { $('nt-result').hidden = false; $('nt-result').className = 'nt-result bad'; $('nt-result').textContent = e.message; }
  };
  $('nt-go').onclick = testName;
  $('nt-name').addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); testName(); } });

  // accent: a few swatches + a hex field, previewed live on this page
  const SWATCHES = ['', '#34e39b', '#22d3ee', '#3b82f6', '#7c5cff', '#ec4899', '#f97316', '#eab308'];
  const hexRe = /^#[0-9a-f]{6}$/i;
  const setAccentUI = (v) => {
    v = (v || '').toLowerCase();
    $('accent').value = v;
    $('swatches').querySelectorAll('.sw').forEach((b) => b.setAttribute('aria-checked', String(b.dataset.v === v)));
    MZ.setAccent(hexRe.test(v) ? v : '');
    SECTIONS.brand?.sync();
  };
  SWATCHES.forEach((c) => {
    const b = h('button', { type: 'button', class: `sw${c ? '' : ' none'}`, role: 'radio', 'aria-checked': 'false', 'data-tip': c || 'Default', 'aria-label': c || 'Default' });
    b.dataset.v = c; if (c) b.style.background = c;
    b.onclick = () => setAccentUI(c);
    $('swatches').append(b);
  });
  $('accent').addEventListener('input', () => {
    let v = $('accent').value.trim(); if (v && !v.startsWith('#')) v = `#${v}`;
    $('swatches').querySelectorAll('.sw').forEach((b) => b.setAttribute('aria-checked', String(b.dataset.v === v.toLowerCase())));
    if (!v || hexRe.test(v)) MZ.setAccent(v);
  });

  const fillFields = (form) => {
    form.querySelectorAll('[data-k]').forEach((el) => {
      const v = settings[el.dataset.k];
      el.value = el.hasAttribute('data-list') ? (v || []).join(el.tagName === 'TEXTAREA' ? '\n' : ', ') : v ?? '';
    });
  };
  const collectFields = (form) => {
    const patch = {};
    form.querySelectorAll('[data-k]').forEach((el) => {
      const k = el.dataset.k;
      if (el.hasAttribute('data-list')) patch[k] = el.value.split(/[\n,]+/).map((x) => x.trim()).filter(Boolean);
      else if (el.type === 'number') patch[k] = Number(el.value);
      else patch[k] = el.value;
    });
    return patch;
  };
  const listLines = (id) => $(id).value.split('\n').map((x) => x.trim()).filter(Boolean);
  // retSummary spells out the retention rules as typed, in one sentence.
  const retSummary = () => {
    const n = (k) => Number(document.querySelector(`#set-ret-form [data-k="${k}"]`)?.value) || 0;
    const ttl = Number($('ttl-val').value) || 0, unit = { 1: 'minute', 60: 'hour', 1440: 'day' }[ttlUnit.value] || 'hour';
    const pl = (v, w) => `${v} ${w}${v === 1 ? '' : 's'}`;
    let t = `Mail is deleted ${pl(ttl, unit)} after it arrives`;
    if (n('keep_latest') > 0) t += `, except the newest ${n('keep_latest')} of each address, kept up to ${pl(n('keep_days'), 'day')}`;
    t += '. ';
    t += n('pin_max') > 0 ? `Visitors can pin ${pl(n('pin_max'), 'message')} per address for ${pl(n('pin_days'), 'day')}. ` : 'Pinning is off. ';
    t += `Never more than ${pl(n('per_inbox'), 'message')} per address.`;
    $('ret-sum').textContent = t;
  };
  $('set-ret-form').addEventListener('input', retSummary);

  const saveSettings = async (key, patch, okEl, errEl) => {
    msg(errEl, '');
    try {
      settings = await api('/settings', { method: 'PUT', body: JSON.stringify({ ...settings, ...patch }) });
      document.querySelectorAll('[data-brand]').forEach((el) => (el.textContent = settings.brand));
      SECTIONS[key].reset();
      if (key === 'lim' && usSetSec.ready) {
        usLast.mailboxes_per_user = settings.mailboxes_per_user;
        if (!usSetSec.dirty()) usSetSec.reset();
      }
      flashOk(okEl);
      return true;
    } catch (e) { msg(errEl, e.message); return false; }
  };

  registerSection('brand', {
    tab: 'settings', form: $('set-brand-form'), btn: $('set-brand-save'),
    collect: () => {
      let accent = $('accent').value.trim().toLowerCase(); if (accent && !accent.startsWith('#')) accent = `#${accent}`;
      return { ...collectFields($('set-brand-form')), accent };
    },
    reset: () => {
      fillFields($('set-brand-form'));
      setAccentUI(settings.accent || '');
      msg($('set-brand-err'), '');
      SECTIONS.brand.snapshot();
    },
    submit: async () => {
      const p = SECTIONS.brand.collect();
      if (p.accent && !hexRe.test(p.accent)) { msg($('set-brand-err'), 'Accent colour must look like #34e39b, or be empty.'); $('accent').focus(); return false; }
      return saveSettings('brand', p, $('set-brand-ok'), $('set-brand-err'));
    },
  });
  registerSection('ret', {
    tab: 'settings', form: $('set-ret-form'), btn: $('set-ret-save'),
    collect: () => ({ ...collectFields($('set-ret-form')), ttl_minutes: Math.round(Number($('ttl-val').value) * Number(ttlUnit.value)) }),
    reset: () => {
      fillFields($('set-ret-form'));
      const t = settings.ttl_minutes || 60;
      const unit = t % 1440 === 0 ? 1440 : t % 60 === 0 ? 60 : 1;
      ttlUnit.set(String(unit)); $('ttl-val').value = t / unit;
      retSummary();
      msg($('set-ret-err'), '');
      SECTIONS.ret.snapshot();
    },
    submit: () => saveSettings('ret', SECTIONS.ret.collect(), $('set-ret-ok'), $('set-ret-err')),
  });
  registerSection('addr', {
    tab: 'settings', form: $('set-addr-form'), btn: $('set-addr-save'),
    collect: () => ({ ...collectFields($('set-addr-form')), random_style: randStyle.value, builtin_off: !builtinSw.on }),
    reset: () => {
      fillFields($('set-addr-form'));
      randStyle.set(settings.random_style || 'human');
      builtinSw.set(!settings.builtin_off);
      msg($('set-addr-err'), '');
      SECTIONS.addr.snapshot();
    },
    submit: () => saveSettings('addr', SECTIONS.addr.collect(), $('set-addr-ok'), $('set-addr-err')),
  });
  registerSection('lim', {
    tab: 'settings', form: $('set-lim-form'), btn: $('set-lim-save'),
    collect: () => collectFields($('set-lim-form')),
    reset: () => {
      fillFields($('set-lim-form'));
      msg($('set-lim-err'), '');
      SECTIONS.lim.snapshot();
    },
    submit: () => saveSettings('lim', SECTIONS.lim.collect(), $('set-lim-ok'), $('set-lim-err')),
  });
  registerSection('sndBlock', {
    tab: 'senders', form: $('snd-block-form'), btn: $('snd-block-save'),
    collect: () => ({ block_senders: listLines('snd-block') }),
    reset: () => {
      $('snd-block').value = (settings.block_senders || []).join('\n');
      msg($('snd-block-err'), '');
      SECTIONS.sndBlock.snapshot();
    },
    submit: () => saveSettings('sndBlock', SECTIONS.sndBlock.collect(), $('snd-block-ok'), $('snd-block-err')),
  });
  registerSection('sndAllow', {
    tab: 'senders', form: $('snd-allow-form'), btn: $('snd-allow-save'),
    collect: () => ({ allow_senders: listLines('snd-allow') }),
    reset: () => {
      $('snd-allow').value = (settings.allow_senders || []).join('\n');
      msg($('snd-allow-err'), '');
      SECTIONS.sndAllow.snapshot();
    },
    submit: () => saveSettings('sndAllow', SECTIONS.sndAllow.collect(), $('snd-allow-ok'), $('snd-allow-err')),
  });

  const SETTING_KEYS = ['brand', 'ret', 'addr', 'lim', 'sndBlock', 'sndAllow'];
  const fill = () => {
    if (settings.brand === undefined) return;
    document.querySelectorAll('[data-brand]').forEach((el) => (el.textContent = settings.brand));
    SETTING_KEYS.forEach((k) => SECTIONS[k].reset());
  };
  // Fetched once at sign-in and replaced by each save, so switching tabs never
  // overwrites what is being typed.
  const loadSettings = async () => { try { settings = await api('/settings'); fill(); } catch { /* gate */ } };
  loaders.settings = loaders.senders = () => { if (settings.brand !== undefined) SETTING_KEYS.forEach((k) => { if (!SECTIONS[k].dirty()) SECTIONS[k].reset(); }); };

  // Leaving a tab with unsaved changes asks: Save, Discard or stay.
  leaveOK = async () => {
    const list = dirtyInTab(document.body.dataset.tab);
    if (!list.length) return true;
    const v = await MZ.confirm({ title: 'Unsaved changes', body: 'You have unsaved changes on this page.', ok: 'Save', alt: 'Discard', cancel: 'Stay', icon: 'i-alert' });
    if (v === true) {
      for (const s of list) { if (!(await s.submit())) return false; }
      return true;
    }
    if (v === 'alt') { list.forEach((s) => s.reset()); return true; }
    return false;
  };
  addEventListener('beforeunload', (e) => { if (dirtyInTab(document.body.dataset.tab).length) e.preventDefault(); });

  // logo: uploaded on its own (not part of Save)
  const refreshLogo = (has) => {
    const src = has ? `/brand/logo?t=${Date.now()}` : '/favicon.svg';
    $('logo-prev').src = src;
    document.querySelectorAll('img[data-logo]').forEach((i) => (i.src = src));
    $('logo-del').hidden = !has;
  };
  $('logo-up').onclick = () => $('logo-file').click();
  $('logo-file').onchange = async () => {
    const f = $('logo-file').files[0]; $('logo-file').value = '';
    if (!f) return;
    msg($('logo-err'), '');
    if (!['image/png', 'image/jpeg', 'image/webp', 'image/svg+xml'].includes(f.type)) return msg($('logo-err'), 'Use a PNG, JPEG, WebP or SVG image.');
    if (f.size > 256 * 1024) return msg($('logo-err'), `That image is ${Math.round(f.size / 1024)} KB; the limit is 256 KB.`);
    const data = await new Promise((res, rej) => { const r = new FileReader(); r.onload = () => res(String(r.result).split(',')[1] || ''); r.onerror = rej; r.readAsDataURL(f); });
    $('logo-up').disabled = true;
    try { await api('/logo', { method: 'PUT', body: JSON.stringify({ type: f.type, data }) }); refreshLogo(true); }
    catch (e) { msg($('logo-err'), e.message); }
    finally { $('logo-up').disabled = false; }
  };
  $('logo-del').onclick = async () => {
    const ok = await MZ.confirm({ title: 'Remove the logo?', body: 'The site goes back to the default icon.', ok: 'Remove logo', danger: true, icon: 'i-image' });
    if (!ok) return;
    try { await api('/logo', { method: 'DELETE' }); refreshLogo(false); } catch (e) { msg($('logo-err'), e.message); }
  };

  // ── messages ───────────────────────────────────────────────────────────
  let qTimer = null;
  loaders.messages = async () => {
    msg($('msg-err'), '');
    try {
      const r = await api(`/messages?q=${encodeURIComponent($('msg-q').value.trim())}&limit=200`);
      $('msg-total').textContent = `${fmt(r.total)} stored`;
      const tb = $('msg-table').querySelector('tbody'); tb.innerHTML = '';
      if (!r.messages.length) { tb.innerHTML = '<tr class="empty-row"><td colspan="4">No messages match.</td></tr>'; return; }
      for (const m of r.messages) {
        const tr = h('tr');
        tr.innerHTML = '<td><div class="msg-cell"><span class="s"></span><span class="f"></span></div></td><td class="mono to"><a target="_blank" rel="noopener"></a></td><td class="dim"></td><td class="actions"></td>';
        const a = tr.querySelector('a'); a.href = `/#${m.to}`; a.textContent = m.to; a.dataset.tip = m.to;
        const subj = tr.querySelector('.s');
        if (m.code) subj.append(h('span', { class: 'code-tag', text: m.code }));
        subj.append(m.subject || '(no subject)'); subj.dataset.tip = m.subject || '';
        tr.querySelector('.f').textContent = m.from;
        tr.children[2].textContent = when(m.received_at);
        const del = iconBtn('i-trash', 'Delete message', 'danger');
        del.onclick = async () => {
          msg($('msg-err'), '');
          try { await api(`/messages/${m.id}`, { method: 'DELETE' }); tr.remove(); } catch (e) { msg($('msg-err'), e.message); }
        };
        tr.children[3].append(del);
        tb.append(tr);
      }
    } catch (e) { msg($('msg-err'), e.message); }
  };
  $('msg-q').oninput = () => { clearTimeout(qTimer); qTimer = setTimeout(loaders.messages, 300); };

  // ── access: private site + API keys ────────────────────────────────────
  let lock = { site_lock: false, has_password: false };
  const lockSw = MZ.bindSwitch($('lock-on'), () => SECTIONS.lock?.sync());
  const renderLock = () => {
    lockSw.set(lock.site_lock);
    $('lock-pass').value = '';
    $('lock-ic').classList.toggle('off', !lock.site_lock);
    $('lock-ic').innerHTML = icon(lock.site_lock ? 'i-lock' : 'i-unlock');
    $('lock-state').textContent = lock.site_lock
      ? 'Private: visitors need the site password. API keys still work.'
      : `Public: anyone can use the site.${lock.has_password ? ' A password is set and ready.' : ''}`;
    $('lock-pass').placeholder = lock.has_password ? 'Leave blank to keep current' : '6+ characters';
    $('lock-pass-hint').textContent = lock.has_password
      ? 'At least 6 characters. Leave blank to keep the current password.'
      : 'At least 6 characters. Required before turning the lock on.';
    msg($('lock-err'), '');
    lockSec.snapshot();
  };
  const lockSec = registerSection('lock', {
    tab: 'access', form: $('lock-form'), btn: $('lock-save'),
    collect: () => ({ enabled: lockSw.on, password: $('lock-pass').value }),
    reset: () => renderLock(),
    submit: async () => {
      msg($('lock-err'), '');
      const on = lockSw.on, pw = $('lock-pass').value;
      if (on && !lock.has_password && !pw) {
        msg($('lock-err'), 'Set a site password first, then turn the lock on.');
        $('lock-pass').focus();
        return false;
      }
      try {
        lock = await api('/lock', { method: 'PUT', body: JSON.stringify({ enabled: on, password: pw }) });
        renderLock();
        flashOk($('lock-ok'));
        return true;
      } catch (e) { msg($('lock-err'), e.message); return false; }
    },
  });

  const showSecret = (secret) => {
    $('key-secret').textContent = secret;
    $('key-copy').onclick = async () => { if (await MZ.copy(secret)) MZ.flash($('key-copy'), `${icon('i-check')}Copied`); };
    MZ.openDialog($('key-dlg'));
    $('key-dlg').addEventListener('close', () => { $('key-secret').textContent = ''; }, { once: true });
  };
  const renderKeys = (keys) => {
    const tb = $('key-table').querySelector('tbody'); tb.innerHTML = '';
    if (!keys.length) { tb.innerHTML = '<tr class="empty-row"><td colspan="7">No API keys yet.</td></tr>'; return; }
    for (const k of keys) {
      const tr = h('tr');
      tr.innerHTML = '<td class="trunc"></td><td><span class="key-prefix"></span></td><td class="num"></td><td class="dim"></td><td class="dim"></td><td class="num"></td><td class="actions"></td>';
      tr.children[0].textContent = k.name;
      tr.querySelector('.key-prefix').textContent = `${k.prefix}…`;
      tr.children[2].textContent = `${fmt(k.per_min)} / min`;
      tr.children[3].textContent = when(k.created_at);
      tr.children[4].textContent = when(k.last_used_at);
      tr.children[5].textContent = fmt(k.uses);
      const del = iconBtn('i-trash', 'Revoke key', 'danger');
      del.onclick = async () => {
        const ok = await MZ.confirm({ title: `Revoke "${k.name}"?`, body: 'Scripts using this key stop working immediately. This cannot be undone.', ok: 'Revoke key', danger: true, icon: 'i-key' });
        if (!ok) return;
        try { await api(`/keys/${encodeURIComponent(k.id)}`, { method: 'DELETE' }); loaders.access(); } catch (e) { msg($('key-err'), e.message); }
      };
      tr.children[6].append(del);
      tb.append(tr);
    }
  };
  loaders.access = async () => {
    try {
      const [l, k] = await Promise.all([api('/lock'), api('/keys')]);
      lock = l; renderLock(); renderKeys(k.keys || []);
    } catch (e) { msg($('key-err'), e.message); }
  };
  $('key-form').onsubmit = async (e) => {
    e.preventDefault(); msg($('key-err'), '');
    const name = $('key-name').value.trim();
    if (!name) { msg($('key-err'), 'Give the key a name so you can recognise it later.'); $('key-name').focus(); return; }
    try {
      const r = await api('/keys', { method: 'POST', body: JSON.stringify({ name, per_min: Number($('key-per').value) || 300 }) });
      $('key-name').value = ''; showSecret(r.secret); loaders.access();
    } catch (err) { msg($('key-err'), err.message); }
  };

  // ── account ────────────────────────────────────────────────────────────
  const pwSec = registerSection('pw', {
    tab: 'account', form: $('pw-form'), btn: $('pw-save'),
    collect: () => ({ cur: $('pw-cur').value, next: $('pw-new').value }),
    reset: () => { $('pw-cur').value = ''; $('pw-new').value = ''; msg($('pw-msg'), ''); pwSec.snapshot(); },
    submit: async () => {
      msg($('pw-msg'), '');
      try {
        await api('/password', { method: 'POST', body: JSON.stringify({ current: $('pw-cur').value, new: $('pw-new').value }) });
        pwSec.reset();
        flashOk($('pw-ok'));
        return true;
      } catch (err) { msg($('pw-msg'), err.message); return false; }
    },
  });
  pwSec.snapshot();

  // ── encrypted S3 backups & restore ─────────────────────────────────────
  let bakStatus = null;
  const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
  const HOURS = Array.from({ length: 24 }, (_, i) => ({ value: String(i), label: `${String(i).padStart(2, '0')}:00` }));

  const syncBakProvider = (p) => {
    $('bak-form').dataset.prov = p;
    document.querySelectorAll('#bak-form .bak-r2-only').forEach((el) => (el.hidden = p !== 'r2'));
    document.querySelectorAll('#bak-form .bak-region-only').forEach((el) => (el.hidden = p === 'r2'));
    document.querySelectorAll('#bak-form .bak-ep-only').forEach((el) => (el.hidden = p !== 'custom' && p !== 'b2'));
    document.querySelectorAll('#bak-form .bak-ps-only').forEach((el) => (el.hidden = p !== 'custom' && p !== 's3'));
    if (p === 'r2') {
      $('bak-ep-hint').innerHTML = 'Cloudflare R2 uses region <code>auto</code> and path-style URLs.';
    } else if (p === 'b2') {
      $('bak-ep-hint').innerHTML = 'Backblaze B2 derives <code>https://s3.&lt;region&gt;.backblazeb2.com</code> automatically.';
      $('bak-region').placeholder = 'us-west-004';
      $('bak-ep').placeholder = 'Optional custom endpoint override';
      $('bak-ep-desc').textContent = 'Leave blank to use the standard Backblaze B2 endpoint for the region above.';
    } else if (p === 's3') {
      $('bak-ep-hint').textContent = 'Uses standard AWS S3 regional endpoints.';
      $('bak-region').placeholder = 'us-east-1';
    } else {
      $('bak-ep-hint').textContent = 'Works with MinIO, Garage, Wasabi, DigitalOcean Spaces, and other S3 endpoints.';
      $('bak-region').placeholder = 'us-east-1';
      $('bak-ep').placeholder = 'https://minio.example.com:9000';
      $('bak-ep-desc').innerHTML = 'Full <code>https://</code> or <code>http://</code> endpoint for MinIO or custom S3.';
    }
    updateBakPreviews();
  };

  const updateBakPreviews = () => {
    const acc = $('bak-acc').value.trim();
    $('bak-r2-preview').textContent = acc ? `https://${acc}.r2.cloudflarestorage.com` : 'https://<account-id>.r2.cloudflarestorage.com';
    if (bakProv.value === 'b2') {
      const reg = $('bak-region').value.trim() || 'us-west-004';
      $('bak-region-hint').innerHTML = `Endpoint: <code>https://s3.${reg.replace(/[^a-z0-9-]/gi, '')}.backblazeb2.com</code>`;
    } else if (bakProv.value === 's3') {
      $('bak-region-hint').innerHTML = 'AWS region, e.g. <code>us-east-1</code> or <code>eu-central-1</code>.';
    } else {
      $('bak-region-hint').innerHTML = 'Signing region, usually <code>us-east-1</code>.';
    }
  };

  const syncBakSchedule = (sc) => {
    $('bak-time-row').hidden = sc === 'off';
    $('bak-weekday').hidden = sc !== 'weekly';
    const tz = bakStatus?.server_tz ? ` (${bakStatus.server_tz})` : '';
    $('bak-time-desc').textContent = sc === 'weekly'
      ? `Day and hour to run each week, server local time${tz}.`
      : `Hour of day to run, server local time${tz}.`;
  };

  const bakProv = MZ.dropdown($('bak-prov'), {
    label: 'Provider',
    options: [
      { value: 'r2', label: 'Cloudflare R2', hint: 'region auto' },
      { value: 'b2', label: 'Backblaze B2', hint: 's3.<region>.backblazeb2.com' },
      { value: 's3', label: 'AWS S3', hint: 'Amazon S3' },
      { value: 'custom', label: 'Custom / MinIO', hint: 'custom endpoint' },
    ],
    value: 'r2',
    onChange: (v) => { syncBakProvider(v); SECTIONS.backup?.sync(); },
  });
  const bakPS = MZ.bindSwitch($('bak-ps'), () => SECTIONS.backup?.sync());
  const bakSched = MZ.dropdown($('bak-sched'), {
    label: 'Schedule',
    options: [
      { value: 'off', label: 'Off', hint: 'manual only' },
      { value: 'daily', label: 'Daily', hint: 'every day' },
      { value: 'weekly', label: 'Weekly', hint: 'once a week' },
    ],
    value: 'off',
    onChange: (v) => { syncBakSchedule(v); SECTIONS.backup?.sync(); },
  });
  const bakWeekday = MZ.dropdown($('bak-weekday'), {
    label: 'Weekday',
    options: DAYS.map((d, i) => ({ value: String(i), label: d })),
    value: '0',
    onChange: () => SECTIONS.backup?.sync(),
  });
  const bakHour = MZ.dropdown($('bak-hour'), {
    label: 'Hour',
    options: HOURS,
    value: '3',
    onChange: () => SECTIONS.backup?.sync(),
  });
  $('bak-acc').addEventListener('input', updateBakPreviews);
  $('bak-region').addEventListener('input', updateBakPreviews);

  const collectBak = () => ({
    provider: bakProv.value,
    account_id: $('bak-acc').value.trim(),
    region: bakProv.value === 'r2' ? 'auto' : $('bak-region').value.trim(),
    endpoint: bakProv.value === 'custom' || bakProv.value === 'b2' ? $('bak-ep').value.trim() : '',
    bucket: $('bak-bucket').value.trim(),
    access_key_id: $('bak-ak').value.trim(),
    secret_access_key: $('bak-sk').value,
    prefix: $('bak-prefix').value.trim(),
    path_style: bakProv.value === 'r2' || bakProv.value === 'b2' ? true : bakPS.on,
    passphrase: $('bak-pass').value,
    schedule: bakSched.value,
    hour: Number(bakHour.value) || 0,
    weekday: Number(bakWeekday.value) || 0,
    keep: Number($('bak-keep').value) || 14,
  });

  const renderBackupStats = (st) => {
    const s = st.state || {};
    const lastEl = $('bak-last');
    lastEl.innerHTML = '';
    if (!s.last_run_at) {
      lastEl.textContent = 'Never';
    } else if (s.last_status === 'ok') {
      lastEl.append(pill('good', 'OK'), h('span', { text: when(s.last_run_at) }));
      if (s.last_size) lastEl.append(h('small', { text: `${bytes(s.last_size)} · ${s.last_key?.split('/').pop() || ''}` }));
    } else {
      lastEl.append(pill('bad', 'Failed'), h('span', { text: when(s.last_run_at) }));
      if (s.last_error) lastEl.append(h('small', { text: s.last_error }));
    }
    const tz = st.server_tz ? ` (${st.server_tz})` : '';
    $('bak-next').textContent = st.next_run_at ? `${when(st.next_run_at)}${tz}` : 'Off';
    $('bak-tz-hint').textContent = `Runs in-process using server local time${tz}; never overlaps active runs.`;
    $('bak-now').disabled = !st.ready || !!st.running;
  };

  const renderBackupStatus = (st) => {
    bakStatus = st;
    const c = st.config || {};
    const prov = c.provider || 'r2';
    bakProv.set(prov);
    syncBakProvider(prov);
    $('bak-acc').value = c.account_id || '';
    $('bak-region').value = prov === 'r2' ? '' : (c.region || '');
    $('bak-ep').value = c.endpoint || '';
    bakPS.set(c.path_style !== false);
    $('bak-bucket').value = c.bucket || '';
    $('bak-ak').value = c.access_key_id || '';
    $('bak-sk').value = '';
    $('bak-sk').placeholder = c.has_secret
      ? (c.secret_last4 ? `Saved (••••${c.secret_last4}) — leave blank to keep` : 'Saved — leave blank to keep')
      : 'Secret access key';
    $('bak-sk-hint').textContent = c.has_secret
      ? (c.secret_last4 ? `Saved ending in ••••${c.secret_last4}. Leave blank to keep current secret.` : 'Saved encrypted at rest. Leave blank to keep current secret.')
      : 'Stored encrypted at rest and never shown again.';
    $('bak-prefix').value = c.prefix || '';
    $('bak-pass').value = '';
    $('bak-pass').placeholder = c.has_passphrase ? 'Saved — leave blank to keep' : '8+ characters';
    $('bak-pass-hint').textContent = c.has_passphrase
      ? 'A passphrase is saved (encrypted). Leave blank to keep it, or type a new one to rotate.'
      : 'At least 8 characters. Stored encrypted so scheduled runs work unattended.';
    bakSched.set(c.schedule || 'off');
    bakWeekday.set(String(c.weekday ?? 0));
    bakHour.set(String(c.hour ?? 3));
    $('bak-keep').value = c.keep || 14;
    syncBakSchedule(c.schedule || 'off');
    updateBakPreviews();

    $('bak-ic').classList.toggle('off', !st.ready);
    const provNames = { r2: 'Cloudflare R2', b2: 'Backblaze B2', s3: 'AWS S3', custom: 'Custom S3' };
    if (st.ready) {
      const schedTxt = c.schedule === 'daily'
        ? `daily at ${String(c.hour).padStart(2, '0')}:00`
        : c.schedule === 'weekly'
          ? `weekly (${DAYS[c.weekday || 0]} ${String(c.hour).padStart(2, '0')}:00)`
          : 'manual only';
      $('bak-state').textContent = `Ready on ${provNames[prov] || prov} (${c.bucket}${c.prefix ? `/${c.prefix}` : ''}) · ${schedTxt}.`;
    } else if (c.bucket) {
      $('bak-state').textContent = 'Almost ready: complete destination credentials and encryption passphrase, then save.';
    } else {
      $('bak-state').textContent = 'Automatic encrypted snapshots to S3-compatible storage.';
    }
    renderBackupStats(st);
    msg($('bak-err'), '');
    bakSec.snapshot();
  };

  const bakSec = registerSection('backup', {
    tab: 'account',
    form: $('bak-form'),
    btn: $('bak-save'),
    collect: collectBak,
    reset: () => { if (bakStatus) renderBackupStatus(bakStatus); },
    submit: async () => {
      msg($('bak-err'), '');
      msg($('bak-test-msg'), '');
      try {
        const st = await api('/backup', { method: 'PUT', body: JSON.stringify(collectBak()) });
        renderBackupStatus(st);
        flashOk($('bak-ok'));
        loadBackupList();
        return true;
      } catch (err) { msg($('bak-err'), err.message); return false; }
    },
  });

  $('bak-test').onclick = async () => {
    msg($('bak-test-msg'), '');
    const btn = $('bak-test'); btn.disabled = true;
    try {
      await api('/backup/test', { method: 'POST', body: JSON.stringify(collectBak()) });
      msg($('bak-test-msg'), 'Connection OK (put, get, and delete verified).', true);
    } catch (err) { msg($('bak-test-msg'), err.message); }
    finally { btn.disabled = false; }
  };

  const loadBackupList = async () => {
    const tb = $('bak-table').querySelector('tbody');
    $('bak-refresh').disabled = true;
    try {
      const r = await api('/backup/list');
      if (!r.configured) {
        $('bak-bucket-sum').textContent = 'Configure a destination above to list and restore backups.';
        $('bak-total').textContent = '–';
        tb.innerHTML = '<tr class="empty-row"><td colspan="4">Destination not configured yet.</td></tr>';
        return;
      }
      const list = r.backups || [];
      $('bak-total').textContent = list.length ? `${fmt(list.length)} · ${bytes(r.total_size)}` : '0 backups';
      $('bak-bucket-sum').textContent = list.length
        ? `${fmt(list.length)} encrypted backup${list.length === 1 ? '' : 's'} · ${bytes(r.total_size)} total on bucket.`
        : 'Bucket connected. No backups stored under this prefix yet.';
      tb.innerHTML = '';
      if (!list.length) {
        tb.innerHTML = '<tr class="empty-row"><td colspan="4">No backups found yet. Press Backup now to create the first one.</td></tr>';
        return;
      }
      for (const b of list) {
        const tr = h('tr');
        const tdDate = h('td');
        const dateWrap = h('div', { class: 'bak-date' });
        const line = h('b', { text: when(b.created_at) });
        if (b.version) line.append(h('span', { class: 'bak-ver-sm', text: `v${b.version}` }));
        dateWrap.append(line, h('small', { text: b.name, 'data-tip': b.name }));
        tdDate.append(dateWrap);

        const tdVer = h('td', { class: 'mono bak-col-ver', text: b.version ? `v${b.version}` : '–' });
        const tdSize = h('td', { class: 'num', text: bytes(b.size) });
        const tdAct = h('td', { class: 'actions' });

        const dl = h('a', {
          class: 'icon-btn sm',
          href: `/admin/api/backup/download?key=${encodeURIComponent(b.key)}`,
          download: b.name,
          'data-tip': 'Download encrypted archive',
          'aria-label': `Download ${b.name}`,
          html: icon('i-download'),
        });
        const resBtn = h('button', { type: 'button', class: 'btn btn-glass btn-sm', text: 'Restore' });
        resBtn.onclick = () => openRestoreDialog({ mode: 'key', item: b });

        tdAct.append(dl, resBtn);
        tr.append(tdDate, tdVer, tdSize, tdAct);
        tb.append(tr);
      }
    } catch (err) {
      $('bak-bucket-sum').textContent = 'Could not list bucket.';
      msg($('bak-run-msg'), err.message);
    } finally {
      $('bak-refresh').disabled = false;
    }
  };

  $('bak-refresh').onclick = () => { msg($('bak-run-msg'), ''); loadBackupList(); };
  $('bak-now').onclick = async () => {
    msg($('bak-run-msg'), '');
    const btn = $('bak-now'); btn.disabled = true;
    try {
      const r = await api('/backup/run', { method: 'POST', body: '{}' });
      if (r.status) renderBackupStatus(r.status);
      msg($('bak-run-msg'), `Backup uploaded (${bytes(r.backup?.size || 0)}).`, true);
      await loadBackupList();
    } catch (err) {
      msg($('bak-run-msg'), err.message);
      api('/backup').then(renderBackupStatus).catch(() => {});
    } finally {
      btn.disabled = !(bakStatus?.ready && !bakStatus?.running);
    }
  };

  // Restore confirmation modal (handles both S3 key restore and uploaded file restore)
  let restoreCtx = null;
  const syncRestoreBtn = () => {
    $('bak-res-ok').disabled = !$('bak-res-pass').value || $('bak-res-confirm').value.trim() !== 'RESTORE';
  };
  $('bak-res-pass').addEventListener('input', syncRestoreBtn);
  $('bak-res-confirm').addEventListener('input', syncRestoreBtn);

  const openRestoreDialog = (ctx) => {
    restoreCtx = ctx;
    $('bak-res-pass').value = '';
    $('bak-res-confirm').value = '';
    msg($('bak-res-err'), '');
    syncRestoreBtn();
    if (ctx.mode === 'key') {
      const b = ctx.item;
      $('bak-res-info').textContent = `Restore ${b.name} (${when(b.created_at)}, ${bytes(b.size)}) from the bucket?`;
    } else {
      const f = ctx.file;
      $('bak-res-info').textContent = `Restore uploaded archive ${f.name} (${bytes(f.size)})?`;
    }
    MZ.openDialog($('bak-restore-dlg'));
    setTimeout(() => $('bak-res-pass').focus(), 20);
  };

  $('bak-up-btn').onclick = () => $('bak-up-file').click();
  $('bak-up-file').onchange = () => {
    const f = $('bak-up-file').files[0];
    $('bak-up-file').value = '';
    if (!f) return;
    openRestoreDialog({ mode: 'upload', file: f });
  };

  $('bak-res-form').onsubmit = async (e) => {
    e.preventDefault();
    if (!restoreCtx) return;
    msg($('bak-res-err'), '');
    const pass = $('bak-res-pass').value;
    const confirm = $('bak-res-confirm').value.trim();
    if (!pass || confirm !== 'RESTORE') return;
    const btn = $('bak-res-ok');
    btn.disabled = true;
    btn.textContent = 'Restoring…';
    try {
      let res;
      if (restoreCtx.mode === 'key') {
        res = await api('/backup/restore', {
          method: 'POST',
          body: JSON.stringify({ key: restoreCtx.item.key, passphrase: pass, confirm }),
        });
      } else {
        const fd = new FormData();
        fd.append('file', restoreCtx.file);
        fd.append('passphrase', pass);
        fd.append('confirm', confirm);
        const r = await fetch('/admin/api/backup/restore-upload', { method: 'POST', credentials: 'same-origin', body: fd });
        const j = await r.json().catch(() => ({}));
        if (r.status === 401) { showGate(false); throw new Error('Sign in first'); }
        if (!r.ok) throw new Error(j?.error?.message || `Restore failed (${r.status})`);
        res = j;
      }
      $('bak-restore-dlg').close();
      restoreCtx = null;
      if (res.relogin_needed) {
        showGate(false);
        msg($('gate-err'), 'Backup restored. Sign in with an admin account from the restored database.');
        return;
      }
      msg($('bak-run-msg'), 'Backup restored cleanly. Runtime state reloaded.', true);
      await Promise.allSettled([loadSettings(), loaders.account()]);
    } catch (err) {
      msg($('bak-res-err'), err.message);
    } finally {
      btn.textContent = 'Restore now';
      syncRestoreBtn();
    }
  };

  loaders.account = async () => {
    msg($('bak-err'), '');
    try {
      const st = await api('/backup');
      if (!bakSec.dirty()) renderBackupStatus(st);
      else renderBackupStats(st);
      await loadBackupList();
    } catch (err) { msg($('bak-err'), err.message); }
    if (!$('ver').textContent) {
      api('/overview?days=7').then((o) => { if (o?.version) $('ver').textContent = `MZInbox ${o.version}`; }).catch(() => {});
    }
  };

  $('imp-btn').onclick = () => $('imp').click();
  $('imp').onchange = async () => {
    const f = $('imp').files[0]; if (!f) return;
    try {
      await api('/import', { method: 'POST', body: await f.text() });
      msg($('imp-msg'), `Imported ${f.name}.`, true); await loadSettings();
    } catch (err) { msg($('imp-msg'), err.message); }
    $('imp').value = '';
  };

  // ── boot ───────────────────────────────────────────────────────────────
  const start = async () => {
    $('gate').hidden = true; $('tabs').hidden = false; $('menu-wrap').hidden = false; $('logout').hidden = false;
    // settings and the first tab load together; only the settings tabs need them first
    const settingsP = loadSettings();
    const want = location.hash.slice(1);
    const tab = TABS.includes(want) ? want : 'overview';
    if (tab === 'settings' || tab === 'senders') await settingsP;
    show(tab);
  };
  document.addEventListener('DOMContentLoaded', async () => {
    MZ.chrome({ langs: false });
    MZ.config().then((cfg) => { MZ.applyBrand(cfg); refreshLogo(!!cfg.has_logo); });
    try {
      const s = await api('/session');
      if (s.signed_in) start(); else showGate(s.setup_needed);
    } catch (e) { $('gate').hidden = false; msg($('gate-err'), e.message); }
  });
})();
