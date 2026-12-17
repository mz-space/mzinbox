// auth.js — /login (sign in, create account, forgot password, reset link,
// recovery codes after sign-up) and /account (profile, password, recovery
// codes). MZInbox never sends mail: recovery codes and admin reset links
// replace e-mail resets.
(() => {
  const { t, h, icon } = MZ;
  const $ = (id) => document.getElementById(id);

  MZ.add({
    en: {
      'a.signin.t': 'Sign in', 'a.signin.l': 'Welcome back. Your mailboxes and API keys are waiting.',
      'a.signup.t': 'Create your account', 'a.signup.l': 'Free. Connect your own mailboxes and get higher API limits.',
      'a.forgot.t': 'Reset your password', 'a.forgot.l': 'Use one of the recovery codes you saved when you signed up.',
      'a.reset.t': 'Choose a new password', 'a.reset.l': 'This link works once.',
      'a.mail.t': 'Reset your password', 'a.mail.l': 'We\'ll email you a link to choose a new one.', 'a.mail.b': 'Email me a link',
      'a.mail.sent': 'If that email has an account, a reset link is on its way. It works once, for 1 hour.', 'a.to.code': 'Use a recovery code', 'a.to.mail': 'Email me a link instead',
      'a.forgot.h2': 'Lost your recovery codes too? Get a link by email instead.',
      'a.codes.t': 'Save your recovery codes', 'a.codes.l': 'MZInbox never sends mail, so these codes are how you get back in if you forget your password. Each works once. They are shown only now.',
      'a.closed': 'Sign-ups are closed on this site.',
      'pw.show': 'Show password', 'pw.hide': 'Hide password', 'pw.gen': 'Generate a strong password',
      'pw.copied': 'Generated and copied. Save it in your password manager.',
      'pw.s1': 'Weak', 'pw.s2': 'Fair', 'pw.s3': 'Good', 'pw.s4': 'Strong',
      'ac.recovery.h': 'Each code resets your password once if you forget it. Keep them somewhere safe.',
      'ac.settings': 'Account settings', 'ac.settings.h': 'Your name, private inbox default, password and recovery codes.', 'ac.signin.with': 'Used to sign in',
      'ac.privdef': 'Default private inbox', 'ac.privdef.l': 'Open this view by default on Gmail & Outlook (/private)',
      'ac.privdef.h': 'Defaults to All mailboxes. Pick a specific group, tag, mailbox, or remember last opened.',
      'ac.privdef.all': 'All mailboxes (default)', 'ac.privdef.last': 'Remember last opened',
      'ac.privdef.grp': 'Group: {g}', 'ac.privdef.tag': 'Tag: #{t}', 'ac.privdef.mb': 'Mailbox: {e}',
      'ac.edit': 'Edit', 'ac.change.open': 'Change', 'ac.cancel': 'Cancel', 'ac.noname': 'Not set',
      'ac.left': '{n} of 10 codes left.', 'ac.left0': 'No codes left — create new ones now.',
      'ac.confirm.t': 'Create new recovery codes?', 'ac.confirm.b': 'Your old codes stop working right away.', 'ac.confirm.ok': 'Create new codes',
      'ad.sum': '{n} saved · {p} of {max} private · only you can read private ones.', 'ad.empty': 'No addresses yet. Create one on the Inbox page while signed in and it shows up here, on every device.',
      'ad.msgs': '{n} messages', 'ad.used': 'used {t}', 'ad.private': 'Private', 'ad.public': 'Public', 'ad.remove': 'Remove from history',
      'ad.remove.t': 'Remove {a} from your history?', 'ad.remove.b': 'It stops being private. Mail already in it stays until it expires.',
      'ky.sum': '{n} of {max} keys · {rate} requests per minute each · they act as you.', 'ky.empty': 'No keys yet. Name one above and create it.',
      'ky.meta': '{p}… · created {c} · {u} uses · last used {l}', 'ky.never': 'never', 'ky.del': 'Revoke key',
      'ky.del.t': 'Revoke "{n}"?', 'ky.del.b': 'Anything using it stops working right away.', 'ky.del.ok': 'Revoke',
    },
  });

  const api = async (path, opts = {}) => {
    const r = await fetch(path, { credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, ...opts });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw Object.assign(new Error(j?.error?.message || `Request failed (${r.status})`), { status: r.status });
    return j;
  };
  const err = (m) => { const e = $('auth-err'); e.hidden = !m; e.textContent = m || ''; };
  const busy = (form, on) => form.querySelectorAll('button[type=submit]').forEach((b) => (b.disabled = on));

  // shows a set of recovery codes in a grid
  const showCodes = (box, codes) => {
    box.innerHTML = ''; box.hidden = false;
    codes.forEach((c) => box.append(h('code', { text: c })));
  };
  const codesText = (codes) => `MZInbox recovery codes (${location.host})\nEach code works once.\n\n${codes.join('\n')}\n`;


  // ── password fields: show/hide eye inside the input; new-password fields
  // also get a generate button and a strength meter.
  const PW_CHARS = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%&*?-_';
  const genPass = (n = 18) => {
    const groups = [/[A-Z]/, /[a-z]/, /[0-9]/, /[^A-Za-z0-9]/];
    for (;;) {
      const r = crypto.getRandomValues(new Uint32Array(n));
      const p = Array.from(r, (x) => PW_CHARS[x % PW_CHARS.length]).join('');
      if (groups.every((g) => g.test(p))) return p;
    }
  };
  const pwScore = (v) => {
    if (!v) return 0;
    const kinds = [/[A-Z]/, /[a-z]/, /[0-9]/, /[^A-Za-z0-9]/].filter((g) => g.test(v)).length;
    let s = v.length >= 10 ? 1 : 0;
    if (v.length >= 12 && kinds >= 2) s++;
    if (v.length >= 14 && kinds >= 3) s++;
    if (v.length >= 16 && kinds >= 3) s++;
    return Math.max(1, s);
  };
  const pwFields = (root = document) => root.querySelectorAll('input[type=password]').forEach((inp) => {
    if (inp.dataset.pw) return;
    inp.dataset.pw = '1';
    let wrap = inp.closest('.inp');
    if (!wrap) { wrap = h('div', { class: 'inp' }); inp.before(wrap); wrap.append(inp); }
    wrap.classList.add('has-acts');
    const acts = h('div', { class: 'inp-acts' });
    const isNew = inp.autocomplete === 'new-password';
    const eye = h('button', { type: 'button', class: 'inp-btn', 'data-tip': '' });
    const paintEye = () => {
      const shown = inp.type === 'text';
      eye.innerHTML = icon(shown ? 'i-eye-off' : 'i-eye');
      eye.setAttribute('aria-label', t(shown ? 'pw.hide' : 'pw.show'));
      eye.setAttribute('aria-pressed', String(shown));
    };
    eye.onclick = () => { inp.type = inp.type === 'password' ? 'text' : 'password'; paintEye(); inp.focus(); };
    paintEye(); MZ.onLang(paintEye);
    if (isNew) {
      wrap.classList.add('two');
      const gen = h('button', { type: 'button', class: 'inp-btn', 'data-tip': '', 'aria-label': t('pw.gen'), html: icon('i-wand') });
      MZ.onLang(() => gen.setAttribute('aria-label', t('pw.gen')));
      const fld = wrap.parentElement;
      const meter = h('div', { class: 'pw-meter', hidden: true });
      for (let i = 0; i < 4; i++) meter.append(h('i', {}));
      const lbl = h('span', {}); meter.append(lbl);
      const hint = fld.querySelector('small.pw-hint, :scope > small');
      const hintKey = hint?.dataset.i18n;
      wrap.after(meter);
      const paint = () => {
        const sc = pwScore(inp.value);
        meter.hidden = !inp.value; meter.dataset.s = sc;
        lbl.textContent = sc ? t(`pw.s${sc}`) : '';
      };
      inp.addEventListener('input', () => { paint(); if (hint && hintKey) { hint.dataset.i18n = hintKey; hint.textContent = t(hintKey); hint.classList.remove('ok'); } });
      MZ.onLang(paint);
      gen.onclick = async () => {
        inp.value = genPass(); inp.type = 'text'; paintEye(); paint();
        inp.dispatchEvent(new Event('change'));
        if (await MZ.copy(inp.value) && hint) { hint.dataset.i18n = 'pw.copied'; hint.textContent = t('pw.copied'); hint.classList.add('ok'); }
        MZ.flash(gen, icon('i-check'));
      };
      acts.append(gen);
    }
    acts.append(eye);
    wrap.append(acts);
  });

  // ── /login ─────────────────────────────────────────────────────────────
  const login = async () => {
    const next = new URLSearchParams(location.search).get('next');
    const goNext = () => { location.href = next && next.startsWith('/') && !next.startsWith('//') ? next : '/account'; };
    let mode = 'signin', signupsOpen = true;
    const MODES = { signin: 'f-signin', signup: 'f-signup', mail: 'f-mail', forgot: 'f-forgot', reset: 'f-reset', codes: 'codes-view' };
    const set = (m) => {
      mode = m; err('');
      for (const [k, id] of Object.entries(MODES)) $(id).hidden = k !== m;
      const tabs = $('auth-tabs');
      tabs.hidden = !signupsOpen || (m !== 'signin' && m !== 'signup');
      tabs.querySelectorAll('[data-go]').forEach((b) => { const on = b.dataset.go === m; b.classList.toggle('on', on); b.setAttribute('aria-selected', String(on)); });
      const key = m === 'signup' && !signupsOpen ? 'signin' : m;
      $('auth-title').dataset.i18n = `a.${key}.t`; $('auth-title').textContent = t(`a.${key}.t`);
      $('auth-lead').dataset.i18n = `a.${key}.l`; $('auth-lead').textContent = t(`a.${key}.l`);
      if (m === 'signup' && !signupsOpen) { $('f-signup').hidden = true; $('f-signin').hidden = false; err(t('a.closed')); }
      setTimeout(() => $(MODES[m])?.querySelector('input')?.focus(), 30);
    };
    pwFields();
    document.querySelectorAll('[data-go]').forEach((b) => (b.onclick = () => set(b.dataset.go)));
    MZ.onLang(() => set(mode));

    const st = await MZ.me();
    signupsOpen = st.signups_open !== false;
    if (st.email_reset) { // email reset is set up: "Forgot password?" emails a link first
      document.querySelectorAll('[data-go="forgot"]').forEach((b) => { if (!b.closest('#f-mail')) b.dataset.go = 'mail'; });
      $('fg-mail').hidden = false; $('fg-help').dataset.i18n = 'a.forgot.h2'; $('fg-help').textContent = t('a.forgot.h2');
    }
    const reset = /^#reset=(.+)$/.exec(location.hash);
    if (reset) { history.replaceState(null, '', location.pathname + location.search); set('reset'); }
    else if (st.user) { goNext(); return; }
    else set(new URLSearchParams(location.search).get('mode') === 'signup' ? 'signup' : 'signin');

    $('f-signin').onsubmit = async (e) => {
      e.preventDefault(); err(''); busy(e.target, true);
      try { await api('/api/auth/login', { method: 'POST', body: JSON.stringify({ email: $('si-email').value, password: $('si-pass').value }) }); goNext(); }
      catch (x) { err(x.message); } finally { busy(e.target, false); }
    };
    let codes = [];
    $('f-signup').onsubmit = async (e) => {
      e.preventDefault(); err(''); busy(e.target, true);
      try {
        const r = await api('/api/auth/signup', { method: 'POST', body: JSON.stringify({ name: $('su-name').value, email: $('su-email').value, password: $('su-pass').value }) });
        codes = r.recovery_codes || [];
        showCodes($('codes'), codes); set('codes');
      } catch (x) { err(x.message); } finally { busy(e.target, false); }
    };
    $('f-mail').onsubmit = async (e) => {
      e.preventDefault(); err(''); $('ml-ok').hidden = true; busy(e.target, true);
      try { await api('/api/auth/forgot', { method: 'POST', body: JSON.stringify({ email: $('ml-email').value }) }); $('ml-ok').hidden = false; }
      catch (x) { err(x.message); } finally { busy(e.target, false); }
    };
    $('f-forgot').onsubmit = async (e) => {
      e.preventDefault(); err(''); busy(e.target, true);
      try { await api('/api/auth/recover', { method: 'POST', body: JSON.stringify({ email: $('fg-email').value, code: $('fg-code').value, password: $('fg-pass').value }) }); goNext(); }
      catch (x) { err(x.message); } finally { busy(e.target, false); }
    };
    $('f-reset').onsubmit = async (e) => {
      e.preventDefault(); err(''); busy(e.target, true);
      try { await api('/api/auth/recover', { method: 'POST', body: JSON.stringify({ token: reset ? reset[1] : '', password: $('rs-pass').value }) }); goNext(); }
      catch (x) { err(x.message); } finally { busy(e.target, false); }
    };
    $('codes-ok').onchange = () => ($('codes-go').disabled = !$('codes-ok').checked);
    $('codes-go').onclick = goNext;
    $('codes-copy').onclick = async () => { if (await MZ.copy(codes.join('\n'))) MZ.flash($('codes-copy'), `${icon('i-check')}<span>${t('copied')}</span>`); };
    $('codes-dl').onclick = () => {
      const a = h('a', { href: URL.createObjectURL(new Blob([codesText(codes)], { type: 'text/plain' })), download: 'mzinbox-recovery-codes.txt' });
      a.click(); setTimeout(() => URL.revokeObjectURL(a.href), 1000);
    };
  };

  // ── /account ───────────────────────────────────────────────────────────
  const account = async () => {
    const st = await MZ.me();
    if (!st.user) { location.href = `/login?next=${encodeURIComponent('/account')}`; return; }
    let u = st.user;
    let mbSnap = { mailboxes: [], groups: [], tags: [] };
    const privDefLabel = (val) => {
      const v = val || 'all';
      if (v === 'all') return t('ac.privdef.all');
      if (v === 'last') return t('ac.privdef.last');
      if (v.startsWith('group:')) return t('ac.privdef.grp', { g: v.slice(6) });
      if (v.startsWith('tag:')) return t('ac.privdef.tag', { t: v.slice(4) });
      if (v.startsWith('mailbox:')) {
        const id = Number(v.slice(8));
        const m = (mbSnap.mailboxes || []).find((x) => x.id === id);
        return t('ac.privdef.mb', { e: m ? m.email : `#${id}` });
      }
      return t('ac.privdef.all');
    };
    const fillPrivDef = () => {
      const sel = $('ac-privdef-sel');
      if (!sel) return;
      const cur = u.private_default || 'all';
      sel.innerHTML = '';
      sel.append(h('option', { value: 'all', text: t('ac.privdef.all') }));
      sel.append(h('option', { value: 'last', text: t('ac.privdef.last') }));
      if ((mbSnap.groups || []).length) {
        const og = h('optgroup', { label: 'Groups' });
        for (const g of mbSnap.groups) og.append(h('option', { value: `group:${g.name}`, text: `${g.name} (${g.count})` }));
        sel.append(og);
      }
      if ((mbSnap.tags || []).length) {
        const og = h('optgroup', { label: 'Tags' });
        for (const tg of mbSnap.tags) og.append(h('option', { value: `tag:${tg.name}`, text: `#${tg.name} (${tg.count})` }));
        sel.append(og);
      }
      if ((mbSnap.mailboxes || []).length) {
        const og = h('optgroup', { label: 'Mailboxes' });
        for (const m of mbSnap.mailboxes) og.append(h('option', { value: `mailbox:${m.id}`, text: m.label ? `${m.email} (${m.label})` : m.email }));
        sel.append(og);
      }
      if (![...sel.options].some((o) => o.value === cur)) sel.append(h('option', { value: cur, text: privDefLabel(cur) }));
      sel.value = cur;
      const vEl = $('ac-privdef-v');
      if (vEl) vEl.textContent = privDefLabel(cur);
    };
    const paint = () => {
      $('ac-hello').textContent = u.name || u.email.split('@')[0];
      $('ac-email').textContent = u.email; $('ac-mail').textContent = u.email; $('ac-name').value = u.name || '';
      $('ac-name-v').textContent = u.name || t('ac.noname'); $('ac-name-v').classList.toggle('dim', !u.name);
      $('ac-av').textContent = (u.name || u.email).trim().charAt(0).toUpperCase();
      $('ac-admin').hidden = u.role !== 'admin';
      fillPrivDef();
    };
    window.addEventListener('mzinbox:mailboxes', (e) => { mbSnap = e.detail || mbSnap; fillPrivDef(); });
    let left = st.recovery_left ?? 0;
    const paintLeft = () => {
      $('ac-rc-left').textContent = left ? t('ac.left', { n: left }) : t('ac.left0');
      $('ac-rc-left').classList.toggle('warn-txt', left <= 2);
    };
    paint(); paintLeft(); pwFields();
    MZ.onLang(() => { paintLeft(); fillPrivDef(); });
    // expandable rows: Edit / Change opens the form inline
    const openRow = (row, on) => {
      row.querySelector('.set-body').hidden = !on;
      row.querySelector('[data-set-open]').hidden = on;
      row.classList.toggle('open', on);
      if (on) setTimeout(() => row.querySelector('.set-body input')?.focus(), 30);
    };
    document.querySelectorAll('[data-set]').forEach((row) => {
      row.querySelector('[data-set-open]').onclick = () => openRow(row, true);
      row.querySelector('[data-set-close]').onclick = () => { openRow(row, false); err(''); if (row.id === 'ac-pass') { $('ac-cur').value = ''; $('ac-new').value = ''; } else paint(); };
    });
    const ok = (id) => { const el = $(id); el.hidden = false; clearTimeout(el._t); el._t = setTimeout(() => (el.hidden = true), 2200); };

    $('ac-profile').onsubmit = async (e) => {
      e.preventDefault(); err('');
      try { u = (await api('/api/me', { method: 'PATCH', body: JSON.stringify({ name: $('ac-name').value }) })).user; paint(); openRow($('ac-profile'), false); ok('ac-profile-ok'); }
      catch (x) { err(x.message); }
    };
    if ($('ac-privdef')) {
      $('ac-privdef').onsubmit = async (e) => {
        e.preventDefault(); err('');
        try { u = (await api('/api/me', { method: 'PATCH', body: JSON.stringify({ private_default: $('ac-privdef-sel').value }) })).user; paint(); openRow($('ac-privdef'), false); ok('ac-privdef-ok'); }
        catch (x) { err(x.message); }
      };
    }
    $('ac-pass').onsubmit = async (e) => {
      e.preventDefault(); err(''); busy(e.target, true);
      try { await api('/api/me/password', { method: 'PUT', body: JSON.stringify({ current: $('ac-cur').value, new: $('ac-new').value }) }); $('ac-cur').value = ''; $('ac-new').value = ''; openRow($('ac-pass'), false); ok('ac-pass-ok'); }
      catch (x) { err(x.message); } finally { busy(e.target, false); }
    };
    $('ac-rc-new').onclick = async () => {
      if (!(await MZ.confirm({ title: t('ac.confirm.t'), body: t('ac.confirm.b'), ok: t('ac.confirm.ok'), icon: 'i-key' }))) return;
      try {
        const r = await api('/api/me/recovery-codes', { method: 'POST', body: '{}' });
        showCodes($('ac-codes'), r.recovery_codes); left = r.recovery_codes.length; paintLeft();
      } catch (x) { err(x.message); }
    };
    $('ac-out').onclick = async () => { MZ.store.set('mzinbox.signed', null); MZ.store.set('mzinbox.locked', null); await api('/api/auth/logout', { method: 'POST', body: '{}' }).catch(() => {}); location.href = '/'; };

    // 4-tab navigation directly below the hero (Mailboxes · Addresses · API keys · Account settings)
    const VALID_TABS = ['mailboxes', 'addresses', 'keys', 'settings'];
    let curTab = '';
    const setTab = (tab, pushHash = true, animate = false) => {
      const k = VALID_TABS.includes(tab) ? tab : 'mailboxes';
      if (k === curTab) return;
      curTab = k;
      document.querySelectorAll('[data-acct-tab]').forEach((b) => {
        const on = b.dataset.acctTab === k;
        b.classList.toggle('active', on);
        b.setAttribute('aria-selected', String(on));
      });
      document.querySelectorAll('[data-acct-panel]').forEach((p) => {
        const on = p.dataset.acctPanel === k;
        p.classList.remove('panel-in');
        p.hidden = !on;
        if (on && animate) { void p.offsetWidth; p.classList.add('panel-in'); }
      });
      if (pushHash && location.hash !== `#${k}`) history.replaceState(null, '', `#${k}`);
    };
    document.querySelectorAll('[data-acct-tab]').forEach((b) => {
      b.onclick = () => setTab(b.dataset.acctTab, true, true);
    });
    window.addEventListener('hashchange', () => {
      const hTab = location.hash.slice(1).toLowerCase();
      if (VALID_TABS.includes(hTab)) setTab(hTab, false, true);
    });
    const initTab = VALID_TABS.includes(location.hash.slice(1).toLowerCase()) ? location.hash.slice(1).toLowerCase() : 'mailboxes';
    setTab(initTab, false, false);

    const setTabCount = (id, n) => {
      const el = $(`tab-n-${id}`);
      if (!el) return;
      el.textContent = String(n);
      el.hidden = !n;
    };
    window.addEventListener('mzinbox:mailboxes', (e) => setTabCount('mailboxes', (e.detail?.mailboxes || []).length));

    // Reveal immediately once the active tab has data (don't block first paint
    // on inactive tabs), then warm the remaining tabs in the background so tab
    // counts appear and switching tabs is instant (0ms).
    let adP = null, kyP = null;
    const loadAddresses = () => (adP ||= addresses());
    const loadKeys = () => (kyP ||= keys());
    const activeReady = initTab === 'addresses' ? loadAddresses()
      : initTab === 'keys' ? loadKeys()
        : initTab === 'settings' ? Promise.resolve()
          : MZ.get('/api/me/mailboxes').catch(() => {});
    const reveal = () => {
      requestAnimationFrame(() => {
        $('acct-main')?.classList.remove('loading');
        loadAddresses();
        loadKeys();
      });
    };
    Promise.race([activeReady, new Promise((r) => setTimeout(r, 2000))]).then(reveal);
  };

  const msgEl = (id, text) => { const e = $(id); e.hidden = !text; e.textContent = text || ''; };
  const ago = (s) => {
    if (!s) return t('ky.never');
    const d = Math.max(0, Date.now() / 1000 - s);
    const rtf = new Intl.RelativeTimeFormat(MZ.lang, { numeric: 'auto' });
    return d < 3600 ? rtf.format(-Math.max(1, Math.round(d / 60)), 'minute') : d < 86400 ? rtf.format(-Math.round(d / 3600), 'hour') : rtf.format(-Math.round(d / 86400), 'day');
  };
  const iconBtn = (id, label, cls = '') => h('button', { type: 'button', class: `icon-btn sm ${cls}`, 'data-tip': label, 'aria-label': label, html: icon(id) });

  // ── /account → Addresses ──────────────────────────────────────────────
  const addresses = async () => {
    let r;
    const draw = () => {
      const priv = r.addresses.filter((a) => a.private).length;
      $('ad-sum').textContent = t('ad.sum', { n: r.addresses.length, p: priv, max: r.limits.admin ? '∞' : r.limits.private });
      const adBadge = $('tab-n-addresses'); if (adBadge) { adBadge.textContent = String(r.addresses.length); adBadge.hidden = !r.addresses.length; }
      const box = $('ad-list'); box.innerHTML = '';
      if (!r.addresses.length) {
        box.append(h('div', { class: 'acct-empty' }, h('span', { class: 'acct-empty-ic', html: icon('i-inbox') }), h('p', { text: t('ad.empty') })));
        return;
      }
      for (const a of r.addresses) {
        const row = h('div', { class: 'ad-row' });
        const main = h('div', { class: 'ad-main' });
        main.append(h('a', { href: `/#${encodeURIComponent(a.address)}`, text: a.address }));
        main.append(h('small', { text: `${t('ad.msgs', { n: a.messages })} · ${t('ad.used', { t: ago(a.last_used) })}` }));
        const pv = h('label', { class: `ad-priv${a.private ? ' on' : ''}` });
        pv.innerHTML = `${icon(a.private ? 'i-lock' : 'i-unlock')}<span></span>`;
        pv.querySelector('span').textContent = t(a.private ? 'ad.private' : 'ad.public');
        pv.append(MZ.switchEl(a.private, `${t('ad.private')}: ${a.address}`, async (v) => {
          msgEl('ad-err', '');
          try { r = await api(`/api/me/addresses/${encodeURIComponent(a.address)}`, { method: 'PATCH', body: JSON.stringify({ private: v }) }); draw(); }
          catch (x) { msgEl('ad-err', x.message); draw(); }
        }));
        const del = iconBtn('i-trash', t('ad.remove'), 'danger');
        del.onclick = async () => {
          if (!(await MZ.confirm({ title: t('ad.remove.t', { a: a.address }), body: t('ad.remove.b'), ok: t('ad.remove'), danger: true }))) return;
          try { r = await api(`/api/me/addresses/${encodeURIComponent(a.address)}`, { method: 'DELETE' }); draw(); } catch (x) { msgEl('ad-err', x.message); }
        };
        const acts = h('div', { class: 'ad-acts' }); acts.append(del);
        row.append(main, pv, acts);
        box.append(row);
      }
    };
    try { r = await MZ.get('/api/me/addresses'); draw(); MZ.onLang(draw); } catch (x) { msgEl('ad-err', x.message); }
  };

  // ── /account → API keys ───────────────────────────────────────────────
  const keys = async () => {
    let r;
    const draw = () => {
      $('ky-sum').textContent = t('ky.sum', { n: r.keys.length, max: r.limits.admin ? '∞' : r.limits.keys, rate: r.limits.key_per_min });
      const kyBadge = $('tab-n-keys'); if (kyBadge) { kyBadge.textContent = String(r.keys.length); kyBadge.hidden = !r.keys.length; }
      const box = $('ky-list'); box.innerHTML = '';
      if (!r.keys.length) {
        box.append(h('div', { class: 'acct-empty' }, h('span', { class: 'acct-empty-ic', html: icon('i-key') }), h('p', { text: t('ky.empty') })));
        return;
      }
      for (const k of r.keys) {
        const row = h('div', { class: 'ad-row' });
        const main = h('div', { class: 'ad-main' });
        main.append(h('b', { text: k.name }));
        main.append(h('small', { text: t('ky.meta', { p: k.prefix, c: ago(k.created_at), u: k.uses, l: ago(k.last_used_at) }) }));
        const del = iconBtn('i-trash', t('ky.del'), 'danger');
        del.onclick = async () => {
          if (!(await MZ.confirm({ title: t('ky.del.t', { n: k.name }), body: t('ky.del.b'), ok: t('ky.del.ok'), danger: true }))) return;
          try { r = await api(`/api/me/keys/${k.id}`, { method: 'DELETE' }); draw(); } catch (x) { msgEl('ky-err', x.message); }
        };
        const acts = h('div', { class: 'ad-acts' }); acts.append(del);
        row.append(main, acts);
        box.append(row);
      }
    };
    $('ky-form').onsubmit = async (e) => {
      e.preventDefault(); msgEl('ky-err', ''); busy(e.target, true);
      try {
        r = await api('/api/me/keys', { method: 'POST', body: JSON.stringify({ name: $('ky-name').value }) });
        $('ky-name').value = ''; $('ky-secret-v').textContent = r.secret; $('ky-secret').hidden = false; draw();
      } catch (x) { msgEl('ky-err', x.message); } finally { busy(e.target, false); }
    };
    $('ky-copy').onclick = async () => { if (await MZ.copy($('ky-secret-v').textContent)) MZ.flash($('ky-copy'), `${icon('i-check')}<span>${t('copied')}</span>`); };
    try { r = await MZ.get('/api/me/keys'); draw(); MZ.onLang(draw); } catch (x) { msgEl('ky-err', x.message); }
  };

  document.addEventListener('DOMContentLoaded', async () => {
    MZ.chrome();
    MZ.config().then((cfg) => {
      MZ.applyBrand(cfg);
      document.title = `${t(location.pathname === '/account' ? 'acct.account' : 'a.signin.t')} — ${cfg.brand}`;
    });
    if (location.pathname === '/account') account(); else login();
  });
})();
