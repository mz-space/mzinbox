// app.js — the public inbox. One address at a time (with a recent list), the
// inbox polled every 5 s while visible, codes and links surfaced as one-tap
// chips, HTML mail in a script-less sandbox, QR hand-off to a phone, and the
// private-site unlock card. Shared chrome, i18n and controls come from ui.js.
(() => {
  const { t, h, icon, store } = MZ;
  const $ = (id) => document.getElementById(id);
  const K = { read: 'mzinbox.read', addr: 'mzinbox.address', recent: 'mzinbox.recent', notify: 'mzinbox.notify', priv: 'mzinbox.private' };
  // /private is the same page reading connected mailboxes (Gmail, Outlook,
  // MZPanel, IMAP) with unified All / Group / Tag / Mailbox views.
  const PRIV = location.pathname === '/private';
  let curMb = 0, privMbs = [], privGroups = [], privTags = [], privAuthed = false, privDefault = 'all';
  let privScope = { mode: 'all', group: '', tag: '', mbId: 0 };
  let privFilter = { q: '', unread: false, hasCode: false, kind: '' };
  let privSearchTimer = 0;
  // signed in on the Inbox page: the account's address history (all devices)
  let signedIn = false, mine = new Map();
  const POLL = 5000;

  // ── i18n (English defaults are the HTML text or the EN map) ────────────
  MZ.add({
    en: {
      'btn.copied': 'Copied', 'ttl': 'Auto-delete after {t}', 'eyebrow': 'Receive-only · auto-delete after {t}', 'checking': 'Checking…',
      'next': 'Refresh in {s}s', 'paused': 'Paused (tab hidden)', 'copyCode': 'Copy code', 'openLink': 'Open confirm link', 'openLinkShort': 'Open link', 'copied': 'Copied',
      'noSubject': '(no subject)', 'unknown': '(unknown sender)', 'justNow': 'just now', 'minAgo': '{n} min ago', 'hAgo': '{n} h ago',
      'noRecent': 'No addresses yet.', 'recent.h': 'Recent addresses', 'notify.off': 'Notify me about new mail', 'notify.on': 'New-mail alerts on (click to turn off)',
      'notifyDenied': 'Notifications are blocked by the browser.', 'newMail': 'New mail from {f}', 'noText': '(no plain-text part)',
      'copyFail': 'Copy failed; select the address and copy it by hand.', 'blockedType': 'File type blocked', 'hours': '{n} h', 'minutes': '{n} min',
      'days': '{n} days', 'clickCopy': 'Click to copy', 'edit.hint': '{min}–{max} letters, digits, dots, dashes or underscores. Anyone who types the same name sees the same inbox.',
      'lock.wrong': 'Wrong password.', 'lock.many': 'Too many attempts. Wait a few minutes and try again.', 'title.tail': 'disposable email',
      'to': 'to {a}', 'del.failed': 'Couldn’t delete the message.', 'col.domain': 'Domain', 'has.files': 'Has attachments', 'file.dl': 'Download', 'att.title': 'Attachments', 'type.dsn': 'Delivery report', 'type.eml': 'Email message', 'type.headers': 'Message headers', 'type.ics': 'Calendar invite', 'type.text': 'Text', 'type.image': 'image', 'type.file': 'File',
      'pin.on': 'Keep for {d} days', 'pin.off': 'Kept until {t} (click to stop keeping)', 'pinned': 'Kept',
      'exp.in': 'Deletes {t}', 'exp.kept': 'Kept until {t}',
      'card.create': 'Create your temporary address', 'btn.create': 'Create', 'btn.use': 'Use address', 'notStarted': 'Not started yet', 'addr.label': 'Your temporary address',
      'priv.label': 'Your private address', 'btn.private': 'Make private', 'btn.privateOn': 'Private', 'lock.tip.off': 'Only you can read it while signed in', 'lock.tip.on': 'Private: only you can read it. Click to make it public.', 'recent.mine': 'Your addresses',
      'priv.card': 'Open a mailbox', 'priv.pick': 'Open a mailbox', 'priv.bad': "Couldn't open that mailbox.", 'priv.recent': 'Connected mailboxes', 'priv.title': 'reader',
      'priv.pick.ph': 'you@gmail.com', 'priv.pick.go': 'Open', 'priv.pick.bad': 'Not a connected mailbox.',
      'priv.none.t': 'No connected mailboxes', 'priv.none.b': 'Connect a Gmail, Outlook, MZPanel or IMAP account in your account first.', 'priv.none.btn': 'Connect a mailbox',
      'priv.signin.t': 'Sign in to read', 'priv.signin.b': 'Read your own Gmail, Outlook, MZPanel and IMAP mailboxes here. Sign in or create a free account.', 'priv.signin.btn': 'Sign in', 'priv.signup.btn': 'Create account',
      'priv.all': 'All mailboxes', 'priv.ungrouped': 'Ungrouped', 'priv.jump.ph': 'Jump to mailbox (search email, label, group, tag)…',
      'priv.search.ph': 'Search sender, subject, mailbox, OTP…', 'priv.f.unread': 'Unread', 'priv.f.codes': 'Codes & links',
      'priv.f.allProv': 'All providers', 'priv.manage': 'Manage', 'priv.default': 'Default view', 'priv.noMatch': 'No matching mailboxes',
      'priv.emptyFilter': 'No messages match this filter', 'priv.emptyFilter.b': 'Try clearing the search query or filter chips above.',
      'priv.activeMb': 'Viewing mailbox', 'priv.backAll': 'All mailboxes', 'priv.clear': 'Clear',
    },
  });

  // ── state ──────────────────────────────────────────────────────────────
  let cfg = { brand: 'MZInbox', domains: [], ttl_seconds: 86400, name_min: 3, name_max: 32 };
  let address = '';
  let messages = [];
  let seen = new Set();
  let current = null;
  let pollTimer = null, nextAt = 0, unread = 0, started = false, busy = false;
  let domainDD = null, recentPop = null;
  const baseTitle = () => `${cfg.brand} — ${t(PRIV ? 'priv.title' : 'title.tail')}`;
  const syncTitle = () => (document.title = unread ? `(${unread}) ${baseTitle()}` : baseTitle());

  // api throws an Error carrying status + server code; a locked site swaps
  // the page for the unlock card wherever it happens.
  const api = async (path, opts = {}) => {
    const headers = { 'Content-Type': 'application/json', ...(opts.headers || {}) };
    const r = await fetch(path, { credentials: 'same-origin', ...opts, headers });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) {
      const err = Object.assign(new Error(j?.error?.message || `Request failed (${r.status})`), { status: r.status, code: j?.error?.code });
      if (r.status === 401 && err.code === 'locked') showLock();
      throw err;
    }
    return j;
  };
  const inboxURL = () => {
    if (!PRIV) return `/api/inbox/${encodeURIComponent(address)}`;
    const p = new URLSearchParams();
    p.set('limit', '120');
    if (privScope.mode === 'mailbox' && privScope.mbId) p.set('mailbox_id', String(privScope.mbId));
    if (privScope.mode === 'group' && privScope.group) p.set('group', privScope.group);
    if (privScope.mode === 'tag' && privScope.tag) p.set('tag', privScope.tag);
    if (privFilter.q.trim()) p.set('q', privFilter.q.trim());
    if (privFilter.hasCode) p.set('has_code', '1');
    if (privFilter.kind) p.set('kind', privFilter.kind);
    return `/api/me/inbox?${p.toString()}`;
  };
  const msgURL = (id, mbId) => {
    if (!PRIV) return `/api/inbox/${encodeURIComponent(address)}/${id}`;
    const mb = mbId || current?.mailbox_id || privScope.mbId || curMb;
    return `/api/me/mailboxes/${mb}/msg/${id}`;
  };
  const showError = (msg) => { $('error').textContent = msg || ''; $('error').hidden = !msg; };

  // The first inbox read starts at once, next to /api/config, for the address
  // (or connected mailboxes) saved from last time; the first poll reuses it.
  let early = null;
  const takeEarly = (url) => { const e = early && early.url === url ? early.p : null; early = null; return e; };
  const startEarly = (url) => { const p = api(url); p.catch(() => {}); early = { url, p }; };
  {
    const a = !PRIV && store.get(K.addr);
    if (a && /^[a-z0-9._+-]{1,64}@[a-z0-9.-]+$/.test(a)) startEarly(`/api/inbox/${encodeURIComponent(a)}`);
    if (PRIV) { MZ.get('/api/me/mailboxes').catch(() => {}); }
  }
  // Messages are fetched once and kept while the inbox is open; rows prefetch
  // theirs on hover, focus or touch so opening one is instant.
  const msgs = new Map();
  const fetchMsg = (id, mbId) => {
    const url = msgURL(id, mbId);
    if (!msgs.has(url)) { const p = api(url); msgs.set(url, p); p.catch(() => msgs.delete(url)); }
    return msgs.get(url);
  };
  const forgetMsg = (id, mbId) => msgs.delete(msgURL(id, mbId));
  const ago = (s) => {
    const d = Math.max(0, Date.now() / 1000 - s);
    if (d < 45) return t('justNow');
    if (d < 3600) return t('minAgo', { n: Math.max(1, Math.round(d / 60)) });
    if (d < 86400) return t('hAgo', { n: Math.floor(d / 3600) });
    return new Date(s * 1000).toLocaleString(MZ.lang);
  };
  const dur = (sec) => (sec >= 172800 && sec % 86400 === 0 ? t('days', { n: sec / 86400 })
    : sec >= 3600 ? t('hours', { n: Math.round(sec / 3600) }) : t('minutes', { n: Math.round(sec / 60) }));
  const parseFrom = (f) => {
    const m = /^(.*?)\s*<([^>]+)>$/.exec(f || '');
    return m ? { name: m[1].replace(/^"|"$/g, '') || m[2], email: m[2] } : { name: f || t('unknown'), email: f || '' };
  };
  const GRADS = [['#10b981', '#0e7c66'], ['#3b82f6', '#2563eb'], ['#8b5cf6', '#6d28d9'], ['#ec4899', '#be185d'], ['#f97316', '#c2410c'], ['#06b6d4', '#0e7490'], ['#6366f1', '#4338ca'], ['#84cc16', '#4d7c0f']];
  const avatar = (el, who) => {
    const s = (who.name || who.email || '?').trim();
    let n = 0; for (const c of who.email || s) n = (n * 31 + c.charCodeAt(0)) >>> 0;
    const [a, b] = GRADS[n % GRADS.length];
    el.style.background = `linear-gradient(140deg, ${a}, ${b})`;
    el.textContent = s.replace(/[^\p{L}\p{N} ]/gu, '').split(/\s+/).filter(Boolean).slice(0, 2).map((w) => w[0]).join('').toUpperCase() || '?';
  };
  const renderAddress = () => {
    const el = $('address'); el.classList.toggle('loading', !address);
    if (!address) { el.textContent = '…'; return; }
    const [n, d] = address.split('@');
    el.innerHTML = '';
    el.append(n, document.createElement('wbr'), h('span', { class: 'at', text: '@' }), d);
  };

  // ── recent ─────────────────────────────────────────────────────────────
  const recentList = () => { try { return JSON.parse(store.get(K.recent) || '[]'); } catch { return []; } };
  // Read state lives in this browser only (the server keeps none): the ids
  // of opened messages, newest last, capped so storage stays small.
  const readIds = (() => { try { return new Set(JSON.parse(store.get(K.read) || '[]')); } catch { return new Set(); } })();
  const markRead = (id) => {
    if (readIds.has(id)) return;
    readIds.add(id);
    store.set(K.read, JSON.stringify([...readIds].slice(-500)));
    document.querySelector(`#list .row[data-id="${CSS.escape(id)}"]`)?.classList.remove('unread');
    if (unread > 0) { unread -= 1; syncTitle(); }
  };
  const remember = (a) => store.set(K.recent, JSON.stringify([a, ...recentList().filter((x) => x !== a)].slice(0, 8)));
  const renderRecent = () => {
    const box = $('recent'); box.innerHTML = '';
    if (PRIV) {
      box.append(h('div', { class: 'pop-h', text: t('priv.recent') }));
      for (const m of privMbs) {
        const b = h('button', { type: 'button', class: m.id === curMb ? 'cur' : '', role: 'menuitem' });
        b.innerHTML = `${icon(m.id === curMb ? 'i-check' : 'i-mail')}<span></span>`;
        b.querySelector('span').textContent = m.email;
        b.onclick = () => { recentPop.close(false); openMailbox(m.id); };
        box.append(b);
      }
      const add = h('button', { type: 'button', role: 'menuitem' });
      add.innerHTML = `${icon('i-plus')}<span></span>`; add.querySelector('span').textContent = t('priv.pick');
      add.onclick = () => { recentPop.close(false); showPicker(true); };
      box.append(add);
      return;
    }
    box.append(h('div', { class: 'pop-h', text: t(signedIn ? 'recent.mine' : 'recent.h') }));
    const list = (signedIn && mine.size ? [...mine.keys()].slice(0, 12) : recentList()).filter((a) => cfg.domains.includes(a.split('@')[1]));
    if (!list.length) { box.append(h('div', { class: 'empty-note', text: t('noRecent') })); return; }
    for (const a of list) {
      const b = h('button', { type: 'button', class: a === address ? 'cur' : '', role: 'menuitem' });
      b.innerHTML = `${icon(a === address ? 'i-check' : mine.get(a)?.private ? 'i-lock' : 'i-mail')}<span></span>`;
      b.querySelector('span').textContent = a;
      b.onclick = () => { recentPop.close(false); setAddress(a); };
      box.append(b);
    }
  };

  // ── create / change form ───────────────────────────────────────────────
  // Nothing is created until the visitor presses Create: a first visit shows
  // the form with a client-side suggestion in the server's random style.
  const rnd = (set) => set[crypto.getRandomValues(new Uint32Array(1))[0] % set.length];
  const suggest = () => {
    const n = Math.max(cfg.name_min || 3, Math.min(cfg.name_max || 32, cfg.random_len || 10));
    let b = '';
    if (cfg.random_style === 'chars') { while (b.length < n) b += rnd('abcdefghijkmnpqrstuvwxyz23456789'); return b; }
    while (b.length < n - 2) { b += rnd('bcdfghjklmnprstvz'); if (b.length < n - 2) b += rnd('aeiou'); }
    return b + rnd('23456789') + rnd('0123456789');
  };
  // serverSuggest swaps the instant local guess for a server name (human-like,
  // screened for sensitive words, not used by anyone this week) unless the
  // visitor has started typing.
  const serverSuggest = async () => {
    const shown = $('custom-name').value;
    try {
      const r = await fetch('/api/suggest', { credentials: 'same-origin' });
      if (!r.ok) return;
      const j = await r.json();
      if (j.name && $('custom-name').value === shown) { $('custom-name').value = j.name; if (document.activeElement === $('custom-name')) $('custom-name').select(); }
    } catch { /* keep the local suggestion */ }
  };
  let mode = 'view';
  // setMode: 'create' (form only), 'change' (address + form) or 'view'.
  const setMode = (m, focus = true) => {
    mode = m;
    const creating = m === 'create', form = m !== 'view';
    $('addr-view').hidden = creating;
    $('addr-form').hidden = !form;
    $('addr-form').classList.toggle('inset', m === 'change');
    $('expiry').hidden = creating;
    $('cancel-new').hidden = !(creating && address);
    $('card-label').textContent = t(PRIV ? 'priv.label' : creating ? 'card.create' : 'addr.label');
    $('form-go-t').textContent = t(creating ? 'btn.create' : 'btn.use');
    $('edit').setAttribute('aria-expanded', String(m === 'change'));
    $('addr-card').classList.toggle('creating', creating);
    if (form) {
      $('custom-name').value = m === 'change' ? address.split('@')[0] : suggest();
      if (m !== 'change') serverSuggest();
      domainDD?.set(m === 'change' ? address.split('@')[1] : (address.split('@')[1] || cfg.domains[0]));
      if (focus) { $('custom-name').focus(); $('custom-name').select(); }
    }
    syncFresh();
  };
  // syncFresh shows the explainer instead of the inbox until an address exists.
  const syncFresh = () => {
    const fresh = !address;
    $('fresh').hidden = !fresh || PRIV;
    $('inbox-panel').hidden = PRIV && fresh; // nothing to show until a key opens it
    $('list').hidden = fresh;
    document.querySelector('#inbox-panel .thead').hidden = fresh;
    document.querySelector('#inbox-panel .panel-foot').hidden = fresh;
    $('notify').hidden = fresh;
    if (fresh) { $('empty').hidden = true; $('count').textContent = '0'; $('count').classList.remove('has'); setStatus(t('notStarted'), 'off'); }
  };

  // ── address ────────────────────────────────────────────────────────────
  const setAddress = (a) => {
    address = a; messages = []; seen = new Set(); unread = 0; syncTitle();
    if (!PRIV) { store.set(K.addr, a); remember(a); syncLock(); }
    if (location.hash) history.replaceState(null, '', location.pathname);
    renderAddress(); $('qr-addr').textContent = a;
    setMode('view', false);
    $('list').innerHTML = ''; $('empty').hidden = true; skeleton();
    closeReader(); poll(true);
  };
  const createAddress = async () => {
    showError('');
    const name = $('custom-name').value.trim();
    if (!name) { $('custom-name').focus(); return; }
    $('form-go').disabled = true;
    try {
      const j = await api('/api/address', { method: 'POST', body: JSON.stringify({ domain: domainDD?.value || cfg.domains[0], name }) });
      if (signedIn) await loadMine();
      setAddress(j.address);
    } catch (e) { if (e.code !== 'locked') showError(e.message); }
    finally { $('form-go').disabled = false; }
  };

  // ── inbox ──────────────────────────────────────────────────────────────
  const skeleton = () => {
    const ul = $('list'); ul.innerHTML = '';
    for (let i = 0; i < 3; i++) {
      const li = h('li', { class: 'row', 'aria-hidden': 'true' });
      li.innerHTML = '<div class="who"><span class="avatar skel" style="width:38px;height:38px;border-radius:12px"></span><div style="flex:1"><div class="skel" style="width:80%"></div><div class="skel" style="width:55%"></div></div></div>'
        + '<div><div class="skel" style="width:70%"></div><div class="skel" style="width:90%"></div></div><div class="row-hints"></div><div><div class="skel" style="width:60%;margin-left:auto"></div></div>';
      ul.append(li);
    }
  };
  const hintChips = (m, big) => {
    const out = [];
    if (m.code) {
      const b = h('button', { type: 'button', class: `chip${big ? ' big' : ''}`, 'data-tip': t('copyCode'), 'aria-label': `${t('copyCode')} ${m.code}` });
      b.innerHTML = `${icon('i-key')}<code></code>`; b.querySelector('code').textContent = m.code;
      b.onclick = async (e) => {
        e.stopPropagation();
        markRead(m.id);
        if (await MZ.copy(m.code)) MZ.flash(b, `${icon('i-check')}<span>${t('copied')}</span>`);
      };
      out.push(b);
    }
    if (m.link) {
      const a = h('a', { class: `chip link${big ? ' big' : ''}`, href: m.link, target: '_blank', rel: 'noopener noreferrer nofollow' });
      a.innerHTML = `${icon('i-external')}<span>${t(big ? 'openLink' : 'openLinkShort')}</span>`;
      a.onclick = (e) => { e.stopPropagation(); markRead(m.id); };
      a.onauxclick = (e) => { if (e.button === 1) { e.stopPropagation(); markRead(m.id); } };
      out.push(a);
    }
    return out;
  };
  const render = () => {
    const ul = $('list'); ul.innerHTML = '';
    const shown = PRIV && privFilter.unread ? messages.filter((m) => !readIds.has(m.id)) : messages;
    const hasFilter = PRIV && (privFilter.unread || privFilter.hasCode || !!privFilter.q.trim() || !!privFilter.kind);
    $('empty').hidden = shown.length > 0;
    if (shown.length === 0) {
      $('empty').querySelector('h3').textContent = t(hasFilter ? 'priv.emptyFilter' : 'empty.title');
      $('empty').querySelector('p').textContent = t(hasFilter ? 'priv.emptyFilter.b' : 'empty.body');
    }
    $('count').textContent = shown.length; $('count').classList.toggle('has', shown.length > 0);
    const showDest = PRIV && privScope.mode !== 'mailbox';
    for (const m of shown) {
      const who = parseFrom(m.from);
      const li = h('li', { class: readIds.has(m.id) ? 'row' : 'row unread', tabindex: '0', 'data-id': m.id });
      if (seen.size && !seen.has(m.id)) li.classList.add('new');
      li.innerHTML = '<div class="who"><span class="avatar"></span><div class="who-text"><span class="who-name"></span><span class="who-mail"></span></div></div>'
        + '<div class="subj-cell"><div class="subj"></div><div class="snip"></div></div><div class="row-hints"></div><time class="time"></time>';
      avatar(li.querySelector('.avatar'), who);
      li.querySelector('.who-name').textContent = who.name;
      li.querySelector('.who-mail').textContent = who.email;
      li.querySelector('.subj').textContent = m.subject || t('noSubject');
      if (m.pinned) li.querySelector('.subj').prepend(h('span', { class: 'pinned', 'aria-label': t('pinned'), html: icon('i-pin') }));
      if (m.attachments) li.querySelector('.subj').prepend(h('span', { class: 'att', 'aria-label': t('has.files'), html: icon('i-clip') }));
      li.querySelector('.snip').textContent = m.snippet || '';
      if (showDest && m.mailbox_email) {
        const meta = h('div', { class: 'row-meta' });
        const dest = h('span', { class: 'row-to mono' });
        dest.textContent = m.mailbox_label ? `${m.mailbox_label} · ${m.mailbox_email}` : m.mailbox_email;
        meta.append(dest);
        if (m.mailbox_group) {
          const gm = privGroups.find((g) => g.name === m.mailbox_group);
          const gb = h('span', { class: 'row-grp' });
          gb.style.setProperty('--c', gm?.color || '#10b981');
          gb.innerHTML = `${icon(`i-${gm?.icon || 'folder'}`)}<span></span>`;
          gb.querySelector('span').textContent = m.mailbox_group;
          meta.append(gb);
        }
        for (const tg of (m.mailbox_tags || []).slice(0, 2)) {
          const tm = privTags.find((x) => x.name === tg);
          const tb = h('span', { class: 'row-tg' });
          tb.style.setProperty('--c', tm?.color || '#6366f1');
          tb.append(h('span', { class: 'row-tg-dot' }), h('span', { text: `#${tg}` }));
          meta.append(tb);
        }
        li.querySelector('.subj-cell').append(meta);
      }
      const time = li.querySelector('.time'); time.textContent = ago(m.received_at); time.dateTime = new Date(m.received_at * 1000).toISOString();
      li.querySelector('.row-hints').append(...hintChips(m, false));
      const mbId = m.mailbox_id || curMb;
      li.onclick = () => open(m.id, mbId);
      const warm = () => fetchMsg(m.id, mbId).catch(() => {});
      li.addEventListener('pointerenter', warm, { once: true });
      li.addEventListener('focus', warm, { once: true });
      li.addEventListener('touchstart', warm, { once: true, passive: true });
      li.onkeydown = (e) => { if (e.key === 'Enter' && e.target === li) open(m.id, mbId); };
      ul.append(li);
    }
  };
  const notifyNew = (fresh) => {
    // Looking at the inbox already: the row highlight is enough.
    if (document.visibilityState === 'visible' && $('reader').hidden) return;
    unread += fresh.length; syncTitle();
    if (store.get(K.notify) === '1' && 'Notification' in window && Notification.permission === 'granted' && document.visibilityState !== 'visible') {
      const m = fresh[0];
      new Notification(t('newMail', { f: parseFrom(m.from).name }), { body: m.code ? `${m.subject} · ${m.code}` : m.subject, icon: '/favicon.svg', tag: m.id });
    }
  };
  const setStatus = (text, state) => {
    $('status-text').textContent = text;
    const b = $('status').querySelector('.beacon');
    b.classList.toggle('busy', state === 'busy'); b.classList.toggle('off', state === 'off');
  };
  const poll = async (now) => {
    clearTimeout(pollTimer);
    if (!started) return;
    if (address && (now || document.visibilityState === 'visible')) {
      busy = true; setStatus(t('checking'), 'busy'); $('refresh').classList.add('spin');
      try {
        const j = await (takeEarly(inboxURL()) || api(inboxURL()));
        const fresh = j.messages.filter((m) => seen.size && !seen.has(m.id));
        if (j.messages[0] && !msgs.has(msgURL(j.messages[0].id, j.messages[0].mailbox_id))) fetchMsg(j.messages[0].id, j.messages[0].mailbox_id).catch(() => {}); // the newest is the likely next click
        messages = j.messages; render();
        if (fresh.length) notifyNew(fresh);
        j.messages.forEach((m) => seen.add(m.id)); if (!seen.size) seen.add('');
        showError('');
      } catch (e) { if (e.code === 'locked') return; showError(e.message); }
      busy = false;
      setTimeout(() => $('refresh').classList.remove('spin'), 400);
    }
    nextAt = Date.now() + POLL;
    if (address) setStatus(t('next', { s: POLL / 1000 }));
    if (address) pollTimer = setTimeout(() => poll(false), POLL);
  };
  setInterval(() => {
    if (!started || busy || !address) return;
    if (document.visibilityState !== 'visible') { setStatus(t('paused'), 'off'); return; }
    setStatus(t('next', { s: Math.max(1, Math.ceil((nextAt - Date.now()) / 1000)) }));
  }, 500);

  // ── reader ─────────────────────────────────────────────────────────────
  const closeReader = () => { current = null; $('reader').hidden = true; $('inbox-panel').hidden = false; };
  const frameDoc = (html) => '<!doctype html><meta charset="utf-8"><base target="_blank">'
    + '<style>html,body{margin:0;background:#fff}body{padding:20px;font:15px/1.6 -apple-system,"Segoe UI",Roboto,Arial,sans-serif;color:#111;overflow-wrap:break-word}img{max-width:100%;height:auto}table{max-width:100%}html{overflow-y:hidden}@media(max-width:420px){body{padding:12px 10px}}</style>' + html;
  // The frame grows to its content, so the page is the only scroller. The
  // body's height is measured (not the root's, which never drops below the
  // frame itself), so the frame also shrinks when the content gets shorter.
  const fit = () => {
    const f = $('r-html');
    try { const b = f.contentDocument?.body; if (b) f.style.height = `${Math.max(240, b.scrollHeight + 2)}px`; } catch { /* cross-origin */ }
  };
  // `load` waits for every remote image, which can take many seconds (or
  // never come for a dead tracker), so the frame is watched from the moment
  // its document exists: images report as they land, and a short poll covers
  // late layout shifts from fonts and tables.
  let fitTimer = 0, watched = null;
  const watchFrame = () => {
    clearInterval(fitTimer);
    let n = 0;
    fitTimer = setInterval(() => {
      let d = null; try { d = $('r-html').contentDocument; } catch { /* cross-origin */ }
      if (d?.body && d.URL === 'about:srcdoc' && watched !== d) {
        watched = d;
        try { new ResizeObserver(fit).observe(d.body); } catch { /* old browser */ }
      }
      if (d?.body) d.querySelectorAll('img:not([data-fit])').forEach((i) => { i.dataset.fit = '1'; i.addEventListener('load', fit); i.addEventListener('error', fit); });
      fit();
      if (++n > 60) clearInterval(fitTimer);
    }, 150);
  };
  $('r-html').addEventListener('load', fit);
  // HTML mail renders in the sandbox; text-only mail falls back to <pre>.
  const view = (which) => { $('r-paper').hidden = which !== 'html'; $('r-text').hidden = which !== 'text'; if (which === 'html') fit(); };
  const fileExt = (n) => (/\.([a-z0-9]{1,4})$/i.exec(n || '')?.[1] || 'file').slice(0, 4);
  const kb = (b) => (b >= 1 << 20 ? `${(b / (1 << 20)).toFixed(1)} MB` : `${Math.max(1, Math.round(b / 1024))} KB`);
  const fileKind = (f) => {
    const n = (f.name || '').toLowerCase(), ty = (f.type || '').toLowerCase();
    if (ty.startsWith('image/')) return 'image';
    if (ty === 'application/pdf' || n.endsWith('.pdf')) return 'pdf';
    if (ty.startsWith('message/') || n.endsWith('.eml')) return 'mail';
    if (/zip|rar|7z|tar|gzip/.test(ty) || /\.(zip|rar|7z|gz|tgz)$/.test(n)) return 'archive';
    if (ty.startsWith('text/') || /\.(txt|csv|log|json|xml|ics)$/.test(n)) return 'text';
    return 'file';
  };
  // Friendly type names; a part without a real file name ("part-1",
  // "attachment") is labelled by its type instead.
  const TYPE_NAME = {
    'message/delivery-status': 'type.dsn', 'message/rfc822': 'type.eml', 'text/rfc822-headers': 'type.headers',
    'application/pdf': 'PDF', 'text/calendar': 'type.ics', 'text/plain': 'type.text', 'text/html': 'HTML',
  };
  const typeName = (f) => {
    const ty = (f.type || '').split(';')[0].trim().toLowerCase();
    const k = TYPE_NAME[ty];
    if (k) return k.startsWith('type.') ? t(k) : k;
    if (ty.startsWith('image/')) return `${ty.slice(6).toUpperCase()} ${t('type.image')}`;
    return ty || t('type.file');
  };
  const fileLabel = (f) => (f.name && !/^(part-\d+|attachment|file|noname)$/i.test(f.name) ? f.name : typeName(f));
  const KIND_ICON = { image: 'i-image', pdf: 'i-book', mail: 'i-mail', archive: 'i-download', text: 'i-code', file: 'i-clip' };
  // the short badge on a tile: the extension, else the kind
  const badgeOf = (f, kind) => {
    const ext = /\.([a-z0-9]{1,4})$/i.exec(f.name || '')?.[1];
    if (ext && !/^(part-\d+|attachment|file|noname)$/i.test(f.name)) return ext.toUpperCase();
    return { mail: 'EML', pdf: 'PDF', image: 'IMG', archive: 'ZIP', text: 'TXT' }[kind] || 'FILE';
  };
  // Gmail-like tiles: a preview area (image thumbnail or a big type badge),
  // a footer with the badge and name, and on hover the full name, size and a
  // download button. The whole tile downloads; blocked types don't.
  const renderFiles = (m, id, mbId) => {
    const files = m.files || [];
    $('r-attach').hidden = files.length === 0;
    $('r-attach-n').textContent = String(files.length);
    $('r-files').replaceChildren(...files.map((f, i) => {
      const kind = fileKind(f), badge = badgeOf(f, kind), name = fileLabel(f), url = `${msgURL(id, mbId)}/file/${i}`;
      const li = h('li', { class: `att-tile k-${kind}${f.blocked ? ' blocked' : ''}` });
      const box = f.blocked
        ? h('div', { class: 'att-link', tabindex: '0', 'aria-label': `${name} · ${t('blockedType')}` })
        : h('a', { class: 'att-link', href: url, download: f.name || '', 'aria-label': `${t('file.dl')} ${name} (${kb(f.size)})` });
      const thumb = h('div', { class: 'att-thumb' });
      const big = h('span', { class: 'att-big', text: badge });
      thumb.append(big);
      if (kind === 'image' && !f.blocked) {
        const img = h('img', { alt: '', loading: 'lazy', decoding: 'async', src: `${url}?preview=1` });
        img.onload = () => { big.remove(); thumb.classList.add('has-img'); };
        img.onerror = () => img.remove();
        thumb.append(img);
      }
      const foot = h('div', { class: 'att-foot' });
      foot.append(h('span', { class: 'att-badge', text: badge }), h('span', { class: 'att-name', text: name }));
      const over = h('div', { class: 'att-over' });
      over.append(h('span', { class: 'att-oname', text: name }),
        h('span', { class: 'att-osize', text: f.blocked ? `${kb(f.size)} · ${t('blockedType')}` : [kb(f.size), fileLabel(f) === typeName(f) ? '' : typeName(f)].filter(Boolean).join(' · ') }),
        h('span', { class: 'att-dl', html: icon(f.blocked ? 'i-ban' : 'i-download') }));
      box.append(thumb, foot, over);
      li.append(box);
      return li;
    }));
  };
  const open = async (id, mbId) => {
    showError('');
    markRead(id);
    // Show the reader at once with what the list already knows.
    const row = messages.find((x) => x.id === id);
    const resolvedMb = mbId || row?.mailbox_id || privScope.mbId || curMb;
    const fill = (m) => {
      const who = parseFrom(m.from || m.mail_from);
      $('r-subject').textContent = m.subject || t('noSubject');
      avatar($('r-avatar'), who);
      $('r-name').textContent = who.name; $('r-email').textContent = m.to ? `${who.email} · ${t('to', { a: m.to })}` : who.email;
      $('r-date').textContent = new Date(m.received_at * 1000).toLocaleString(MZ.lang, { dateStyle: 'medium', timeStyle: 'short' });
    };
    const p = fetchMsg(id, resolvedMb);
    if (row) {
      fill(row);
      $('r-hints').replaceChildren(...hintChips(row, false));
      $('r-attach').hidden = true; $('r-exp').innerHTML = '';
      $('reader').classList.add('loading'); view('text'); $('r-text').textContent = row.snippet || '';
      $('inbox-panel').hidden = true; $('reader').hidden = false;
      $('reader').scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
    try {
      const m = await p;
      m.mailbox_id = resolvedMb;
      current = m;
      fill(m);
      syncPin();
      $('raw').href = `${msgURL(id, resolvedMb)}/raw`;
      $('r-hints').replaceChildren(...hintChips(m, false));
      renderFiles(m, id, resolvedMb);
      $('r-text').textContent = m.text || t('noText');
      if (m.html) { $('r-html').srcdoc = frameDoc(m.html); view('html'); watchFrame(); } else { $('r-html').srcdoc = ''; view('text'); }
      $('reader').classList.remove('loading');
      if (!row) { $('inbox-panel').hidden = true; $('reader').hidden = false; $('reader').scrollIntoView({ behavior: 'smooth', block: 'start' }); }
      unread = 0; syncTitle();
    } catch (e) {
      $('reader').classList.remove('loading');
      if (e.code !== 'locked') { closeReader(); showError(e.message); poll(true); }
    }
  };

  // ── keep (pin) ─────────────────────────────────────────────────────────
  const when = (s) => {
    const d = s - Date.now() / 1000;
    if (d < 86400 * 2) return new Intl.RelativeTimeFormat(MZ.lang, { numeric: 'auto' }).format(d < 3600 ? Math.max(1, Math.round(d / 60)) : Math.round(d / 3600), d < 3600 ? 'minute' : 'hour');
    return new Date(s * 1000).toLocaleString(MZ.lang, { dateStyle: 'medium', timeStyle: 'short' });
  };
  const syncPin = () => {
    const m = current; if (!m) return;
    const b = $('pin'); b.hidden = !(cfg.pin_max > 0) && !m.pinned;
    b.classList.toggle('on', !!m.pinned); b.setAttribute('aria-pressed', String(!!m.pinned));
    const label = m.pinned ? t('pin.off', { t: when(m.expires_at) }) : t('pin.on', { d: cfg.pin_days || 7 });
    b.setAttribute('aria-label', label); b.dataset.tip = label; MZ.tip.refresh(b);
    const kept = m.expires_at > m.received_at + cfg.ttl_seconds + 60;
    const exp = $('r-exp'); exp.className = `r-exp${kept ? ' kept' : ''}`;
    exp.innerHTML = icon(kept ? 'i-pin' : 'i-clock') + '<span></span>';
    exp.querySelector('span').textContent = t(kept ? 'exp.kept' : 'exp.in', { t: when(m.expires_at) });
  };
  $('pin').onclick = async () => {
    if (!current) return;
    const on = !current.pinned; showError('');
    try {
      await api(`${msgURL(current.id, current.mailbox_id)}/pin`, { method: on ? 'PUT' : 'DELETE' });
      forgetMsg(current.id, current.mailbox_id);
      current = await fetchMsg(current.id, current.mailbox_id);
      syncPin(); poll(true);
    } catch (e) { if (e.code !== 'locked') showError(e.message); }
  };

  // ── private inbox: unified All / Group / Tag / Mailbox reader ──────────
  const scopeKey = (sc) => (
    sc.mode === 'mailbox' ? `mailbox:${sc.mbId}`
      : sc.mode === 'group' ? `group:${sc.group}`
        : sc.mode === 'tag' ? `tag:${sc.tag}`
          : 'all'
  );
  const parseScopeKey = (raw) => {
    const v = String(raw || '').trim();
    if (!v || v === 'all') return { mode: 'all', group: '', tag: '', mbId: 0 };
    if (v.startsWith('group:')) {
      const g = v.slice(6);
      if (g === '__ungrouped__' || privGroups.some((x) => x.name === g)) return { mode: 'group', group: g, tag: '', mbId: 0 };
    }
    if (v.startsWith('tag:')) {
      const tg = v.slice(4).toLowerCase();
      if (privTags.some((x) => x.name === tg)) return { mode: 'tag', group: '', tag: tg, mbId: 0 };
    }
    if (v.startsWith('mailbox:')) {
      const id = Number(v.slice(8));
      if (privMbs.some((m) => m.id === id)) return { mode: 'mailbox', group: '', tag: '', mbId: id };
    }
    if (/^\d+$/.test(v) && privMbs.some((m) => m.id === Number(v))) return { mode: 'mailbox', group: '', tag: '', mbId: Number(v) };
    return { mode: 'all', group: '', tag: '', mbId: 0 };
  };
  const brandMini = (kind) => icon(kind === 'imap' ? 'i-server' : kind === 'mzpanel' ? 'i-cloud' : 'i-mail');
  const setPrivScope = (sc) => {
    privScope = sc;
    curMb = sc.mode === 'mailbox' ? sc.mbId : 0;
    store.set(`${K.priv}.last`, scopeKey(sc));
    const activeMb = sc.mode === 'mailbox' ? privMbs.find((m) => m.id === sc.mbId) : null;
    address = activeMb ? activeMb.email : '__all__';
    messages = []; seen = new Set(); unread = 0; syncTitle();
    $('addr-view').hidden = true;
    $('addr-form').hidden = true;
    $('priv-form').hidden = false;
    $('expiry').hidden = true;
    $('card-label').classList.remove('center');
    $('card-label').textContent = sc.mode === 'mailbox' && activeMb
      ? t('priv.activeMb')
      : sc.mode === 'group'
        ? (sc.group === '__ungrouped__' ? t('priv.ungrouped') : sc.group)
        : sc.mode === 'tag'
          ? `#${sc.tag}`
          : t('priv.all');
    renderPrivCard();
    renderPrivBar();
    syncFresh();
    $('list').innerHTML = ''; $('empty').hidden = true; skeleton();
    closeReader();
    poll(true);
  };
  const showPicker = (on) => {
    $('addr-view').hidden = true; $('priv-form').hidden = false; $('addr-form').hidden = true; $('expiry').hidden = true;
    $('priv-bar').hidden = on || !privAuthed || !privMbs.length;
    if (on) renderPrivCard();
    syncFresh();
  };
  const renderPrivBar = () => {
    const bar = $('priv-bar');
    if (!PRIV || !privAuthed || !privMbs.length) { bar.hidden = true; return; }
    bar.hidden = false;
    if (bar.dataset.built === '1') {
      bar.querySelector('[data-f-unread]')?.classList.toggle('on', privFilter.unread);
      bar.querySelector('[data-f-codes]')?.classList.toggle('on', privFilter.hasCode);
      const sel = bar.querySelector('[data-f-kind]');
      if (sel) sel.value = privFilter.kind;
      return;
    }
    bar.dataset.built = '1';
    bar.innerHTML = '';
    const sw = h('div', { class: 'priv-search' });
    sw.innerHTML = icon('i-search');
    const qIn = h('input', { type: 'search', class: 'field', placeholder: t('priv.search.ph'), 'aria-label': t('priv.search.ph'), value: privFilter.q });
    qIn.oninput = () => {
      privFilter.q = qIn.value;
      clearTimeout(privSearchTimer);
      privSearchTimer = setTimeout(() => poll(true), 240);
    };
    sw.append(qIn);
    const chips = h('div', { class: 'priv-fchips' });
    const unBtn = h('button', { type: 'button', class: `priv-fchip${privFilter.unread ? ' on' : ''}`, 'data-f-unread': '1', text: t('priv.f.unread') });
    unBtn.onclick = () => { privFilter.unread = !privFilter.unread; unBtn.classList.toggle('on', privFilter.unread); render(); };
    const cdBtn = h('button', { type: 'button', class: `priv-fchip${privFilter.hasCode ? ' on' : ''}`, 'data-f-codes': '1', html: `${icon('i-key')}<span>${t('priv.f.codes')}</span>` });
    cdBtn.onclick = () => { privFilter.hasCode = !privFilter.hasCode; cdBtn.classList.toggle('on', privFilter.hasCode); poll(true); };
    chips.append(unBtn, cdBtn);
    const kinds = [...new Set(privMbs.map((m) => m.kind))];
    if (kinds.length > 1) {
      const sel = h('select', { class: 'field priv-kind-sel', 'data-f-kind': '1', 'aria-label': t('priv.f.allProv') });
      sel.append(h('option', { value: '', text: t('priv.f.allProv') }));
      const labels = { gmail: 'Gmail', outlook: 'Outlook', mzpanel: 'MZPanel', imap: 'IMAP' };
      for (const k of kinds) sel.append(h('option', { value: k, text: labels[k] || k }));
      sel.value = privFilter.kind;
      sel.onchange = () => { privFilter.kind = sel.value; poll(true); };
      chips.append(sel);
    }
    bar.append(sw, chips);
  };
  const renderPrivCard = () => {
    const box = $('priv-form'); box.innerHTML = '';
    $('card-label').classList.toggle('center', !privAuthed || !privMbs.length);
    const openCard = (ic, title, body, ...btns) => {
      const card = h('div', { class: 'priv-open center' });
      card.append(h('span', { class: 'priv-open-ic', html: icon(ic) }), h('b', { text: title }), h('p', { class: 'small', text: body }), h('div', { class: 'priv-acts' }, ...btns));
      box.append(card);
    };
    const mk = (cls, href, ic, label) => { const a = h('a', { class: `btn ${cls}`, href, html: `${icon(ic)}<span></span>` }); a.querySelector('span').textContent = label; return a; };
    if (!privAuthed) {
      openCard('i-lock', t('priv.signin.t'), t('priv.signin.b'),
        mk('btn-primary', '/login?next=/private', 'i-unlock', t('priv.signin.btn')),
        mk('btn-glass', '/login?mode=signup&next=/private', 'i-user', t('priv.signup.btn')));
      return;
    }
    if (!privMbs.length) {
      openCard('i-inbox', t('priv.none.t'), t('priv.none.b'), mk('btn-primary', '/account#mailboxes', 'i-plus', t('priv.none.btn')));
      return;
    }
    const wrap = h('div', { class: 'priv-scope' });
    // Active single-mailbox banner when scoped to 1 mailbox
    if (privScope.mode === 'mailbox') {
      const cur = privMbs.find((m) => m.id === privScope.mbId);
      if (cur) {
        const active = h('div', { class: 'priv-cur-mb' });
        const left = h('div', { class: 'priv-cur-l' });
        left.append(h('span', { class: 'priv-mb-ic', html: brandMini(cur.kind) }));
        const info = h('div', { class: 'priv-cur-t' });
        info.append(h('code', { class: 'mono', text: cur.email }));
        const sub = h('div', { class: 'priv-cur-meta' });
        if (cur.label) sub.append(h('span', { text: cur.label }));
        if (cur.group) {
          const gm = privGroups.find((g) => g.name === cur.group);
          const gb = h('span', { class: 'row-grp' });
          gb.style.setProperty('--c', gm?.color || '#10b981');
          gb.innerHTML = `${icon(`i-${gm?.icon || 'folder'}`)}<span></span>`;
          gb.querySelector('span').textContent = cur.group;
          sub.append(gb);
        }
        for (const tg of (cur.tags || [])) {
          const tm = privTags.find((x) => x.name === tg);
          const tb = h('span', { class: 'row-tg' });
          tb.style.setProperty('--c', tm?.color || '#6366f1');
          tb.append(h('span', { class: 'row-tg-dot' }), h('span', { text: `#${tg}` }));
          sub.append(tb);
        }
        info.append(sub);
        left.append(info);
        const right = h('div', { class: 'priv-cur-r' });
        const cp = h('button', { type: 'button', class: 'tool', html: `${icon('i-copy')}<span>${t('copy') || 'Copy'}</span>` });
        cp.onclick = async () => { if (await MZ.copy(cur.email)) MZ.flash(cp, `${icon('i-check')}<span>${t('copied')}</span>`); };
        const backAll = h('button', { type: 'button', class: 'tool', html: `${icon('i-back')}<span>${t('priv.backAll')}</span>` });
        backAll.onclick = () => setPrivScope({ mode: 'all', group: '', tag: '', mbId: 0 });
        right.append(cp, backAll);
        active.append(left, right);
        wrap.append(active);
      }
    }
    // Row 1: All + Groups pills (with custom icon + colour)
    const tabs = h('div', { class: 'priv-tabs', role: 'tablist' });
    const addTab = (label, count, active, onClick, icName, color) => {
      const b = h('button', { type: 'button', class: `priv-tab${active ? ' on' : ''}`, role: 'tab', 'aria-selected': String(active) });
      if (color) b.style.setProperty('--c', color);
      if (icName) {
        const icEl = h('span', { class: 'priv-tab-ic', html: icon(`i-${icName}`) });
        b.append(icEl);
      }
      b.append(h('span', { text: label }), h('small', { text: String(count) }));
      b.onclick = onClick;
      tabs.append(b);
    };
    addTab(t('priv.all'), privMbs.length, privScope.mode === 'all', () => setPrivScope({ mode: 'all', group: '', tag: '', mbId: 0 }), 'inbox');
    for (const g of privGroups) {
      addTab(g.name, g.count, privScope.mode === 'group' && privScope.group === g.name, () => setPrivScope({ mode: 'group', group: g.name, tag: '', mbId: 0 }), g.icon || 'folder', g.color || '#10b981');
    }
    const ungroupedN = privMbs.filter((m) => !m.group).length;
    if (privGroups.length > 0 && ungroupedN > 0) {
      addTab(t('priv.ungrouped'), ungroupedN, privScope.mode === 'group' && privScope.group === '__ungrouped__', () => setPrivScope({ mode: 'group', group: '__ungrouped__', tag: '', mbId: 0 }), 'folder');
    }
    wrap.append(tabs);
    // Row 2: Tags chips (when any mailbox or tag definition exists)
    if (privTags.length > 0) {
      const tRow = h('div', { class: 'priv-tags' });
      for (const tg of privTags) {
        const on = privScope.mode === 'tag' && privScope.tag === tg.name;
        const b = h('button', { type: 'button', class: `priv-tag${on ? ' on' : ''}`, 'aria-pressed': String(on) });
        b.style.setProperty('--c', tg.color || '#6366f1');
        b.append(h('span', { class: 'row-tg-dot' }), h('span', { text: `#${tg.name}` }), h('small', { text: String(tg.count) }));
        b.onclick = () => setPrivScope(on ? { mode: 'all', group: '', tag: '', mbId: 0 } : { mode: 'tag', group: '', tag: tg.name, mbId: 0 });
        tRow.append(b);
      }
      wrap.append(tRow);
    }
    // Row 3: Live searchable mailbox jumper + quick actions
    const tools = h('div', { class: 'priv-tools' });
    const jWrap = h('div', { class: 'priv-jump' });
    jWrap.innerHTML = icon('i-search');
    const jIn = h('input', { type: 'text', class: 'field', placeholder: t('priv.jump.ph'), autocomplete: 'off', spellcheck: 'false' });
    const jPop = h('div', { class: 'priv-jump-pop', hidden: true });
    const fillJump = (q) => {
      const needle = q.trim().toLowerCase();
      const hits = privMbs.filter((m) => {
        if (!needle) return true;
        return m.email.toLowerCase().includes(needle)
          || (m.label || '').toLowerCase().includes(needle)
          || (m.group || '').toLowerCase().includes(needle)
          || (m.server_name || '').toLowerCase().includes(needle)
          || (m.tags || []).some((tg) => tg.includes(needle));
      }).slice(0, 60);
      jPop.innerHTML = '';
      if (!hits.length) { jPop.append(h('div', { class: 'empty-note', text: t('priv.noMatch') })); return; }
      for (const m of hits) {
        const b = h('button', { type: 'button', class: `priv-jopt${privScope.mode === 'mailbox' && privScope.mbId === m.id ? ' cur' : ''}` });
        b.innerHTML = `<span class="priv-mb-ic sm">${brandMini(m.kind)}</span><span class="priv-mb-t"><b></b><small></small></span>`;
        b.querySelector('b').textContent = m.email;
        const meta = [m.label, m.group, ...(m.tags || []).map((tg) => `#${tg}`), `${m.messages}`].filter(Boolean);
        b.querySelector('small').textContent = meta.join(' · ');
        b.onmousedown = (e) => { e.preventDefault(); jPop.hidden = true; jIn.value = ''; setPrivScope({ mode: 'mailbox', group: '', tag: '', mbId: m.id }); };
        jPop.append(b);
      }
    };
    jIn.onfocus = () => { fillJump(jIn.value); jPop.hidden = false; };
    jIn.oninput = () => { fillJump(jIn.value); jPop.hidden = false; };
    jIn.onblur = () => setTimeout(() => { jPop.hidden = true; }, 140);
    jIn.onkeydown = (e) => {
      if (e.key === 'Escape') { jPop.hidden = true; jIn.blur(); }
      if (e.key === 'Enter') {
        e.preventDefault();
        const first = jPop.querySelector('.priv-jopt');
        if (first) first.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
      }
    };
    jWrap.append(jIn, jPop);
    const acts = h('div', { class: 'priv-tool-acts' });
    const refBtn = h('button', { type: 'button', class: 'tool', html: `${icon('i-refresh')}<span>${t('btn.refresh') || 'Refresh'}</span>` });
    refBtn.onclick = () => poll(true);
    const mng = h('a', { class: 'tool', href: '/account#mailboxes', html: `${icon('i-settings')}<span>${t('priv.manage')}</span>` });
    acts.append(refBtn, mng);
    tools.append(jWrap, acts);
    wrap.append(tools);
    box.append(wrap);
  };
  // opening /private#<id|group:...|tag:...|all> while already on the page
  window.addEventListener('hashchange', () => {
    if (!PRIV || !privAuthed || !privMbs.length) return;
    const k = decodeURIComponent(location.hash.slice(1)).trim();
    if (!k) return;
    history.replaceState(null, '', location.pathname);
    setPrivScope(parseScopeKey(k));
  });
  const privBoot = async () => {
    started = true;
    const mbsP = MZ.get('/api/me/mailboxes'); mbsP.catch(() => {});
    const meRes = await MZ.me();
    privAuthed = !!meRes.user;
    privDefault = meRes.user?.private_default || 'all';
    if (privAuthed) {
      try {
        const r = await mbsP;
        privMbs = r.mailboxes || [];
        privGroups = r.groups || [];
        privTags = r.tags || [];
      } catch { privMbs = []; privGroups = []; privTags = []; }
    }
    const fromHash = decodeURIComponent(location.hash.slice(1)).trim();
    if (location.hash) history.replaceState(null, '', location.pathname);
    if (!privAuthed || !privMbs.length) {
      showPicker(true);
      return;
    }
    if (fromHash) {
      setPrivScope(parseScopeKey(fromHash));
      return;
    }
    if (privDefault === 'last') {
      const saved = store.get(`${K.priv}.last`) || store.get(`${K.priv}.cur`);
      setPrivScope(parseScopeKey(saved || 'all'));
      return;
    }
    setPrivScope(parseScopeKey(privDefault));
  };
  // privPrep turns the hero into the Gmail & Outlook page before i18n
  // captures its defaults: own headline, decoration and proof points.
  const privPrep = () => {
    document.body.classList.add('private');
    const map = { 'hero.eyebrow': ['priv.eyebrow', 'Gmail & Outlook · private inbox'], 'hero.t1': ['priv.t1', 'Your Gmail & Outlook mail,'],
      'hero.t2': ['priv.t2', 'in one private inbox.'], 'hero.lead': ['priv.lead', 'Connect your own accounts, then read them here — read-only, only you can see them, codes and confirm links one tap away.'],
      'proof.ro': ['priv.p1', 'Read-only'], 'proof.codes': ['proof.codes', 'Codes detected'] };
    for (const [from, [to, text]] of Object.entries(map)) {
      const el = document.querySelector(`[data-i18n="${from}"]`);
      if (el) { el.dataset.i18n = to; el.textContent = text; }
    }
    const ttl = $('proof-ttl'); // the private proof: only the code holder reads it
    ttl.dataset.i18n = 'priv.p2'; ttl.textContent = 'Only you';
    ttl.previousElementSibling?.querySelector('use')?.setAttribute('href', '#i-lock');
    const deco = document.querySelector('.hero-deco');
    deco.innerHTML = ''; deco.append($('priv-deco').content.cloneNode(true));
    document.querySelectorAll('.nav-links a').forEach((a) => {
      const on = a.getAttribute('href') === '/private';
      a.classList.toggle('active', on); if (on) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
    });
  };
  // ── lock screen ────────────────────────────────────────────────────────
  const showLock = () => {
    started = false; clearTimeout(pollTimer);
    $('app').hidden = true; $('lock').hidden = false;
    setTimeout(() => $('lock-pass').focus(), 30);
  };
  $('lock-form').onsubmit = async (e) => {
    e.preventDefault();
    const err = $('lock-err'); err.hidden = true;
    const btn = $('lock-btn'); btn.disabled = true;
    try {
      const r = await fetch('/api/unlock', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ password: $('lock-pass').value }) });
      if (!r.ok) {
        const j = await r.json().catch(() => ({}));
        err.textContent = r.status === 403 ? t('lock.wrong') : r.status === 429 ? t('lock.many') : j?.error?.message || `Request failed (${r.status})`;
        err.hidden = false; $('lock-pass').select();
        return;
      }
      $('lock-pass').value = '';
      $('lock').hidden = true; $('app').hidden = false;
      cfg = await MZ.reloadConfig(); boot();
    } catch (ex) { err.textContent = ex.message; err.hidden = false; }
    finally { btn.disabled = false; }
  };

  // ── wiring ─────────────────────────────────────────────────────────────
  const copyAddress = async () => {
    if (!address || mode === 'create') return;
    if (await MZ.copy(address)) { MZ.flash($('copy'), icon('i-check')); $('addr-pill').classList.add('copied'); setTimeout(() => $('addr-pill').classList.remove('copied'), 1500); }
    else showError(t('copyFail'));
  };
  $('addr-pill').onclick = copyAddress; // the text and the icon both bubble here
  $('address').onkeydown = (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); copyAddress(); } };
  $('refresh').onclick = () => poll(true);
  $('edit').onclick = () => { showError(''); setMode(mode === 'change' ? 'view' : 'change', mode !== 'change'); };
  $('cancel-new').onclick = () => { showError(''); setMode('view', false); $('edit').focus(); };
  $('suggest').onclick = () => { $('custom-name').value = suggest(); serverSuggest(); $('custom-name').focus(); };
  recentPop = MZ.popover($('recent-btn'), $('recent'), { onOpen: renderRecent });
  $('addr-form').onsubmit = (e) => { e.preventDefault(); createAddress(); };
  $('custom-name').addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && address) { e.stopPropagation(); setMode('view', false); $('edit').focus(); }
  });
  $('qr').onclick = () => { if (!address) return; $('qr-img').src = `/api/inbox/${encodeURIComponent(address)}/qr.svg`; MZ.openDialog($('qr-dialog')); };
  $('back').onclick = closeReader;
  $('delete').onclick = async () => {
    if (!current) return;
    try { await api(msgURL(current.id, current.mailbox_id), { method: 'DELETE' }); forgetMsg(current.id, current.mailbox_id); closeReader(); poll(true); }
    catch (e) { if (e.code !== 'locked') showError(e.message || t('del.failed')); }
  };
  const notifyOn = () => store.get(K.notify) === '1' && 'Notification' in window && Notification.permission === 'granted';
  const syncNotify = () => {
    const on = notifyOn();
    $('notify').classList.toggle('on', on);
    $('notify').setAttribute('aria-label', t(on ? 'notify.on' : 'notify.off'));
    $('notify').setAttribute('aria-pressed', String(on));
    MZ.tip.refresh($('notify'));
  };
  $('notify').onclick = async () => {
    if (!('Notification' in window)) return showError(t('notifyDenied'));
    if (store.get(K.notify) === '1') { store.set(K.notify, null); return syncNotify(); }
    const p = await Notification.requestPermission();
    if (p === 'granted') { store.set(K.notify, '1'); showError(''); } else showError(t('notifyDenied'));
    syncNotify();
  };
  document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') { unread = 0; syncTitle(); poll(true); } });
  document.addEventListener('keydown', (e) => {
    if (e.target.closest('input, textarea, [role=listbox], dialog') || e.metaKey || e.ctrlKey || e.altKey || !started) return;
    if (e.key === 'Escape' && !$('reader').hidden) closeReader();
    else if (!address) return;
    else if (e.key === 'r' || e.key === 'R') poll(true);
    else if ((e.key === 'c' || e.key === 'C') && $('reader').hidden) copyAddress();
  });

  const afterConfig = () => {
    MZ.applyBrand(cfg); syncTitle();
    $('ttl').textContent = t('ttl', { t: dur(cfg.ttl_seconds) });
    if (!PRIV) $('proof-ttl').textContent = t('ttl', { t: dur(cfg.ttl_seconds) });
    $('card-label').textContent = t(PRIV ? ($('priv-form').hidden ? 'priv.label' : 'priv.pick') : mode === 'create' ? 'card.create' : 'addr.label');
    $('form-go-t').textContent = t(mode === 'create' ? 'btn.create' : 'btn.use');
    if (!address) setStatus(t('notStarted'), 'off');
    $('edit-hint').textContent = t('edit.hint', { min: cfg.name_min || 3, max: cfg.name_max || 32 });
    $('custom-name').maxLength = cfg.name_max || 64;
    $('address').dataset.tip = t('clickCopy');
    $('address').setAttribute('aria-label', t('clickCopy'));
    syncNotify();
  };
  MZ.onLang(() => { afterConfig(); render(); syncLock(); if (PRIV && privAuthed && privMbs.length) { $('priv-bar').dataset.built = ''; renderPrivCard(); renderPrivBar(); } if (recentPop?.isOpen) renderRecent(); domainDD?.relabel(); });

  // ── private addresses (signed in): only you can read them ─────────────
  // setMine also remembers which addresses are private, so the lock button
  // shows its real state on the next load before the list arrives.
  const setMine = (list) => {
    mine = new Map(list.map((x) => [x.address, x]));
    store.set('mzinbox.locked', JSON.stringify(list.filter((x) => x.private).map((x) => x.address)));
  };
  const loadMine = async () => {
    try { setMine((await api('/api/me/addresses')).addresses); } catch { /* keep what we have */ }
  };
  function syncLock() {
    const b = $('lockbtn'); if (!b) return;
    b.hidden = PRIV || !signedIn || !address;
    const on = !!mine.get(address)?.private;
    b.classList.toggle('on', on); b.setAttribute('aria-pressed', String(on));
    b.innerHTML = `${icon(on ? 'i-lock' : 'i-unlock')}<span></span>`;
    b.querySelector('span').textContent = t(on ? 'btn.privateOn' : 'btn.private');
    b.dataset.tip = t(on ? 'lock.tip.on' : 'lock.tip.off');
  }
  $('lockbtn').onclick = async () => {
    if (!address) return;
    showError('');
    const on = !mine.get(address)?.private;
    try {
      if (!mine.has(address)) { // opened, not created, while signed in: add it to the history first
        const [n, d] = address.split('@');
        await api('/api/address', { method: 'POST', body: JSON.stringify({ name: n, domain: d }) });
      }
      const r = await api(`/api/me/addresses/${encodeURIComponent(address)}`, { method: 'PATCH', body: JSON.stringify({ private: on }) });
      setMine(r.addresses);
      syncLock();
    } catch (e) { if (e.code !== 'locked') showError(e.message); }
  };

  const boot = () => {
    afterConfig();
    if (PRIV) { privBoot(); return; } // the key is the credential: no site lock here
    // Signed in last time: draw the lock button now (state from the remembered
    // private list) and read the address list in parallel with /api/me.
    const hinted = MZ.signedHint();
    if (hinted) {
      signedIn = true;
      try { for (const a of JSON.parse(store.get('mzinbox.locked') || '[]')) mine.set(a, { address: a, private: true }); } catch { /* none */ }
      MZ.get('/api/me/addresses').then((r) => { setMine(r.addresses); syncLock(); }).catch(() => {});
    }
    MZ.me().then(async (m) => { signedIn = !!m.user; if (signedIn && !hinted) await loadMine(); syncLock(); });
    if (cfg.locked) { showLock(); return; }
    started = true;
    domainDD = MZ.dropdown($('domain'), { options: cfg.domains.map((d) => ({ value: d, label: d })), value: cfg.domains[0], label: () => t('col.domain') });
    const fromHash = decodeURIComponent(location.hash.slice(1)).toLowerCase();
    const saved = store.get(K.addr);
    const ok = (a) => a && /^[a-z0-9._+-]{1,64}@/.test(a) && cfg.domains.includes(a.split('@')[1]);
    if (ok(fromHash)) setAddress(fromHash);
    else if (ok(saved)) setAddress(saved);
    else setMode('create', false);
  };

  document.addEventListener('DOMContentLoaded', async () => {
    if (PRIV) privPrep();
    MZ.chrome();
    renderAddress();
    cfg = await MZ.config();
    boot();
  });
})();
