// extras.js — Push Notifications & Keyword Alerts (#notify-drawer) and
// Temporary Read-Only Share Links (#share-drawer) on /account.
// Uses unified MZ.dropdown custom popovers, clean 2-column grids, and
// drawer-footer primary actions matching #paste-drawer and #ways-drawer.
(() => {
  const { h, icon } = MZ;
  const $ = (id) => document.getElementById(id);

  const api = async (path, opts = {}) => {
    const r = await fetch(`/api/me${path}`, {
      credentials: 'same-origin',
      headers: opts.body ? { 'Content-Type': 'application/json' } : {},
      ...opts,
    });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j?.error?.message || `Request failed (${r.status})`);
    return j;
  };
  const msg = (el, s) => { if (!el) return; el.hidden = !s; el.textContent = s || ''; };
  const iconBtn = (id, label, cls = '') => h('button', { type: 'button', class: `icon-btn sm ${cls}`, 'data-tip': label, 'aria-label': label, html: icon(id) });

  let mbSnap = { mailboxes: [], groups: [], tags: [] };
  let addrSnap = [];
  let notifyRules = null;
  let shareLinks = null;
  let editingRule = null;
  let prefillShare = null;

  const PRESET_KW = ['suspended', 'disabled', 'payment failed', 'unusual sign-in', 'verify identity', 'chargeback'];

  const kindLabel = { telegram: 'Telegram', discord: 'Discord', slack: 'Slack', webhook: 'Webhook' };
  const triggerLabel = {
    codes_or_keywords: 'OTP/links or watchlist',
    codes: 'OTP & verify links',
    keywords: 'Watchlist keywords',
    all: 'Every message',
  };

  const relLeft = (unix) => {
    const d = unix - Math.floor(Date.now() / 1000);
    if (d <= 0) return 'Expired';
    if (d < 3600) return `${Math.max(1, Math.ceil(d / 60))}m left`;
    if (d < 86400) return `${Math.ceil(d / 3600)}h left`;
    return `${Math.ceil(d / 86400)}d left`;
  };

  const makeDD = (options, value, label, onChange) => {
    const host = h('div', { class: 'dd full' });
    const ctl = MZ.dropdown(host, { options, value, label, onChange });
    return { host, ctl };
  };

  // ── Push Notifications & Keyword Watchlist Drawer ─────────────────────
  const renderNotify = () => {
    const host = $('notify-body');
    if (!host) return;
    host.innerHTML = '';

    const ed = editingRule;
    const subTxt = $('notify-submit-t');
    const canBtn = $('notify-cancel');
    if (subTxt) subTxt.textContent = ed ? 'Save rule' : 'Add push rule';
    if (canBtn) {
      canBtn.textContent = ed ? 'Cancel edit' : 'Done';
      if (ed) {
        canBtn.removeAttribute('data-close');
        canBtn.onclick = () => { editingRule = null; renderNotify(); };
      } else {
        canBtn.setAttribute('data-close', '');
        canBtn.onclick = () => $('notify-drawer')?.close('cancel');
      }
    }

    const form = h('form', { class: 'org-form ex-form', id: 'notify-form' });
    const kindSeg = h('div', { class: 'seg ex-kind-seg', role: 'radiogroup' });
    let kind = ed ? ed.kind : 'telegram';

    const nameIn = h('input', { class: 'field', placeholder: 'e.g. Ads OTPs → Telegram', value: ed ? ed.name : '', maxlength: 80 });
    const tgTok = h('input', { class: 'field mono secret-in', placeholder: ed ? 'Leave empty to keep token' : '123456:ABC-DEF…', autocomplete: 'off' });
    const tgChat = h('input', { class: 'field mono', placeholder: '-1001234567890', autocomplete: 'off' });
    const urlIn = h('input', { class: 'field mono', type: 'url', placeholder: 'https://discord.com/api/webhooks/…', autocomplete: 'off' });
    const secIn = h('input', { class: 'field mono secret-in', placeholder: 'Optional HMAC-SHA256 secret', autocomplete: 'off' });

    const tgBox = h('div', { class: 'ex-2' },
      h('label', { class: 'fld' }, h('span', { text: 'Bot token' }), tgTok),
      h('label', { class: 'fld' }, h('span', { text: 'Chat ID' }), tgChat),
    );
    const urlFld = h('label', { class: 'fld' }, h('span', { text: 'Webhook URL' }), urlIn);
    const secFld = h('label', { class: 'fld' }, h('span', { text: 'Signing secret' }), secIn);

    const syncKind = () => {
      kindSeg.querySelectorAll('button').forEach((b) => b.classList.toggle('on', b.dataset.k === kind));
      tgBox.hidden = kind !== 'telegram';
      urlFld.hidden = kind === 'telegram';
      secFld.hidden = kind !== 'webhook';
      if (kind === 'discord') urlIn.placeholder = ed ? 'Leave empty to keep URL' : 'https://discord.com/api/webhooks/…';
      else if (kind === 'slack') urlIn.placeholder = ed ? 'Leave empty to keep URL' : 'https://hooks.slack.com/services/…';
      else if (kind === 'webhook') urlIn.placeholder = ed ? 'Leave empty to keep URL' : 'https://api.example.com/hooks/mzinbox';
    };
    for (const [k, lbl] of Object.entries(kindLabel)) {
      const b = h('button', { type: 'button', 'data-k': k, text: lbl });
      b.onclick = () => { kind = k; syncKind(); };
      kindSeg.append(b);
    }

    // Scope custom popover dropdowns
    const scValDD = makeDD([{ value: '', label: '—' }], '', 'Target scope');
    const scValWrap = h('div', { class: 'fld' }, h('span', { text: 'Target' }), scValDD.host);
    const scopeRow = h('div', { class: 'ex-2' });

    const fillScopeVal = (t) => {
      if (t === 'all' || t === 'addresses') {
        scValWrap.hidden = true;
        scopeRow.classList.add('single');
        return;
      }
      scValWrap.hidden = false;
      scopeRow.classList.remove('single');
      const opts = [];
      if (t === 'group') {
        for (const g of mbSnap.groups || []) opts.push({ value: g.name, label: g.name, hint: `${g.count}` });
      } else if (t === 'tag') {
        for (const tg of mbSnap.tags || []) opts.push({ value: tg.name, label: `#${tg.name}`, hint: `${tg.count}` });
      } else if (t === 'mailbox') {
        for (const m of mbSnap.mailboxes || []) opts.push({ value: String(m.id), label: m.label || m.email, hint: m.label ? m.email : '' });
      }
      if (!opts.length) opts.push({ value: '', label: `No ${t}s yet` });
      const want = ed && ed.scope_type === t && ed.scope_value ? ed.scope_value : opts[0].value;
      scValDD.ctl.setOptions(opts, want);
    };

    const scTypeDD = makeDD([
      { value: 'all', label: 'All mail' },
      { value: 'group', label: 'Specific group' },
      { value: 'tag', label: 'Specific tag' },
      { value: 'mailbox', label: 'Specific mailbox' },
      { value: 'addresses', label: 'Temp addresses only' },
    ], ed ? (ed.scope_type || 'all') : 'all', 'Scope', (v) => fillScopeVal(v));
    scopeRow.append(h('div', { class: 'fld' }, h('span', { text: 'Scope' }), scTypeDD.host), scValWrap);
    fillScopeVal(scTypeDD.ctl.value);

    // Trigger custom popover dropdown
    const trigDD = makeDD(
      Object.entries(triggerLabel).map(([value, label]) => ({ value, label })),
      ed ? (ed.trigger || 'codes_or_keywords') : 'codes_or_keywords',
      'When to push',
    );

    const senderIn = h('input', { class: 'field mono', placeholder: 'meta.com, stripe.com', value: ed ? (ed.sender_filter || '') : '' });
    const kwIn = h('input', { class: 'field mono', placeholder: 'suspended, payment failed, unusual sign-in', value: ed ? (ed.keywords || []).join(', ') : '' });
    const kwChips = h('div', { class: 'ex-kw-chips' });
    for (const kw of PRESET_KW) {
      const chip = h('button', { type: 'button', class: 'ex-kw-btn', text: `+ ${kw}` });
      chip.onclick = () => {
        const cur = kwIn.value.split(',').map((s) => s.trim().toLowerCase()).filter(Boolean);
        if (!cur.includes(kw)) { cur.push(kw); kwIn.value = cur.join(', '); }
      };
      kwChips.append(chip);
    }

    form.append(
      kindSeg,
      h('label', { class: 'fld' }, h('span', { text: ed ? `Rule name (editing)` : 'Rule name' }), nameIn),
      tgBox, urlFld, secFld,
      scopeRow,
      h('div', { class: 'ex-2' },
        h('div', { class: 'fld' }, h('span', { text: 'When to push' }), trigDD.host),
        h('label', { class: 'fld' }, h('span', { text: 'Sender filter (optional)' }), senderIn),
      ),
      h('label', { class: 'fld' }, h('span', { text: 'Keyword watchlist (optional)' }), kwIn, kwChips),
      h('p', { class: 'small muted ex-note', text: 'Tokens & webhook URLs are encrypted at rest with AES-256.' }),
    );
    syncKind();

    form.onsubmit = async (e) => {
      e.preventDefault(); msg($('notify-err'), '');
      const payload = {
        name: nameIn.value.trim(),
        kind,
        scope_type: scTypeDD.ctl.value,
        scope_value: scValWrap.hidden ? '' : (scValDD.ctl.value || ''),
        trigger: trigDD.ctl.value,
        keywords: kwIn.value.split(',').map((s) => s.trim()).filter(Boolean),
        sender_filter: senderIn.value.trim(),
      };
      if (kind === 'telegram') {
        if (tgTok.value.trim() || tgChat.value.trim() || !ed) {
          payload.bot_token = tgTok.value.trim();
          payload.chat_id = tgChat.value.trim();
        }
      } else if (urlIn.value.trim() || !ed) {
        payload.url = urlIn.value.trim();
      }
      if (kind === 'webhook' && secIn.value.trim()) payload.secret = secIn.value.trim();
      try {
        const res = ed
          ? await api(`/notify/${ed.id}`, { method: 'PATCH', body: JSON.stringify(payload) })
          : await api('/notify', { method: 'POST', body: JSON.stringify(payload) });
        notifyRules = res.rules || [];
        editingRule = null;
        updateSettingsBadges();
        renderNotify();
      } catch (err) { msg($('notify-err'), err.message); }
    };
    host.append(form);

    const rules = notifyRules || [];
    host.append(h('div', { class: 'ex-sec-title', text: `Active rules (${rules.length})` }));
    const list = h('div', { class: 'org-list' });
    if (!rules.length) {
      list.append(h('div', { class: 'empty-note', text: 'No push rules yet. Configure a channel above and click Add push rule.' }));
    }
    for (const r of rules) {
      const row = h('div', { class: 'org-row ex-row' });
      const info = h('div', { class: 'ex-row-info' });
      const top = h('div', { class: 'ex-row-top' });
      top.append(
        h('span', { class: 'ex-pill', text: kindLabel[r.kind] || r.kind }),
        h('b', { text: r.name }),
        h('small', { class: 'muted', text: r.target_hint }),
      );
      const meta = h('div', { class: 'ex-row-meta small muted' });
      const scopeTxt = r.scope_type === 'all' ? 'All mail' : r.scope_type === 'addresses' ? 'Temp addresses' : `${r.scope_type}: ${r.scope_value}`;
      const kwTxt = (r.keywords || []).length ? ` · Watch: ${r.keywords.join(', ')}` : '';
      const errTxt = r.last_error ? ` · Error: ${r.last_error}` : ` · ${r.sent_count} sent`;
      meta.textContent = `${scopeTxt} · ${triggerLabel[r.trigger] || r.trigger}${kwTxt}${errTxt}`;
      if (r.last_error) meta.classList.add('warn-txt');
      info.append(top, meta);

      const acts = h('div', { class: 'org-row-acts' });
      const sw = MZ.switchEl(r.enabled, `Toggle ${r.name}`, async (on) => {
        try {
          const res = await api(`/notify/${r.id}`, { method: 'PATCH', body: JSON.stringify({ enabled: on }) });
          notifyRules = res.rules || []; updateSettingsBadges(); renderNotify();
        } catch (err) { msg($('notify-err'), err.message); }
      });
      const testB = h('button', { type: 'button', class: 'btn btn-glass btn-sm', text: 'Test' });
      testB.onclick = async () => {
        testB.disabled = true; msg($('notify-err'), '');
        try {
          const res = await api(`/notify/${r.id}/test`, { method: 'POST', body: '{}' });
          notifyRules = res.rules || [];
          MZ.flash(testB, `${icon('i-check', 'sm')}<span>Sent</span>`);
          setTimeout(renderNotify, 900);
        } catch (err) { msg($('notify-err'), err.message); }
        finally { testB.disabled = false; }
      };
      const edB = iconBtn('i-edit', 'Edit rule');
      edB.onclick = () => { editingRule = r; renderNotify(); };
      const delB = iconBtn('i-trash', 'Delete rule', 'danger');
      delB.onclick = async () => {
        const ok = await MZ.confirm({ title: `Delete "${r.name}"?`, body: 'Outbound push notifications for this rule will stop immediately.', ok: 'Delete rule', danger: true });
        if (!ok) return;
        try {
          const res = await api(`/notify/${r.id}`, { method: 'DELETE' });
          notifyRules = res.rules || []; updateSettingsBadges(); renderNotify();
        } catch (err) { msg($('notify-err'), err.message); }
      };
      acts.append(sw, testB, edB, delB);
      row.append(info, acts);
      list.append(row);
    }
    host.append(list);
  };

  // ── Temporary Read-Only Share Links Drawer ────────────────────────────
  let lastCreatedUrl = '';
  const renderShares = () => {
    const host = $('share-body');
    if (!host) return;
    host.innerHTML = '';

    if (lastCreatedUrl) {
      const box = h('div', { class: 'ky-secret ex-created' });
      const t = h('div', { class: 'ky-secret-t' }, h('b', { text: 'Share link ready (copied to clipboard)' }), h('code', { text: lastCreatedUrl }));
      const cp = h('button', { type: 'button', class: 'btn btn-primary btn-sm', html: `${icon('i-copy', 'sm')}<span>Copy</span>` });
      cp.onclick = async () => { if (await MZ.copy(lastCreatedUrl)) MZ.flash(cp, `${icon('i-check', 'sm')}<span>Copied</span>`); };
      box.append(t, cp);
      host.append(box);
    }

    const form = h('form', { class: 'org-form ex-form', id: 'share-form' });
    const scValDD = makeDD([{ value: '', label: '—' }], '', 'Target');

    const fillVal = (t) => {
      const opts = [];
      if (t === 'mailbox') {
        for (const m of mbSnap.mailboxes || []) opts.push({ value: String(m.id), label: m.label || m.email, hint: m.label ? m.email : '' });
      } else if (t === 'group') {
        for (const g of mbSnap.groups || []) opts.push({ value: g.name, label: g.name, hint: `${g.count}` });
      } else if (t === 'tag') {
        for (const tg of mbSnap.tags || []) opts.push({ value: tg.name, label: `#${tg.name}`, hint: `${tg.count}` });
      } else if (t === 'address') {
        for (const a of addrSnap || []) opts.push({ value: a.address, label: a.address });
      }
      if (!opts.length) opts.push({ value: '', label: `No ${t}s available` });
      const want = prefillShare?.scopeType === t && prefillShare.scopeValue ? prefillShare.scopeValue : opts[0].value;
      scValDD.ctl.setOptions(opts, want);
    };

    const scTypeDD = makeDD([
      { value: 'mailbox', label: 'Connected mailbox' },
      { value: 'group', label: 'Mailbox group' },
      { value: 'tag', label: 'Mailbox tag' },
      { value: 'address', label: 'Temp address' },
    ], prefillShare?.scopeType || 'mailbox', 'Share what', (v) => fillVal(v));
    fillVal(scTypeDD.ctl.value);

    const modeDD = makeDD([
      { value: 'otp_only', label: 'OTP & links only', hint: 'Hide mail bodies' },
      { value: 'full', label: 'Full read-only inbox', hint: 'Read full messages' },
    ], 'otp_only', 'Access mode');

    const ttlDD = makeDD([
      { value: '15', label: '15 minutes' },
      { value: '60', label: '1 hour' },
      { value: '1440', label: '24 hours' },
      { value: '10080', label: '7 days' },
      { value: '43200', label: '30 days' },
    ], '60', 'Expires in');

    const viewsDD = makeDD([
      { value: '0', label: 'Unlimited views' },
      { value: '1', label: '1 view', hint: 'One-time' },
      { value: '5', label: '5 views' },
      { value: '20', label: '20 views' },
    ], '0', 'View limit');

    const labelIn = h('input', { class: 'field', placeholder: 'Optional, e.g. VA Facebook login', value: prefillShare?.label || '', maxlength: 80 });

    form.append(
      h('div', { class: 'ex-2' },
        h('div', { class: 'fld' }, h('span', { text: 'Share what' }), scTypeDD.host),
        h('div', { class: 'fld' }, h('span', { text: 'Target' }), scValDD.host),
      ),
      h('div', { class: 'fld' }, h('span', { text: 'Access mode' }), modeDD.host),
      h('div', { class: 'ex-2' },
        h('div', { class: 'fld' }, h('span', { text: 'Expires in' }), ttlDD.host),
        h('div', { class: 'fld' }, h('span', { text: 'View limit' }), viewsDD.host),
      ),
      h('label', { class: 'fld' }, h('span', { text: 'Label (optional)' }), labelIn),
      h('p', { class: 'small muted ex-note', text: 'Read-only · revocable anytime · account passwords are never exposed.' }),
    );
    form.onsubmit = async (e) => {
      e.preventDefault(); msg($('share-err'), '');
      if (!scValDD.ctl.value) { msg($('share-err'), 'Select a target to share.'); return; }
      try {
        const res = await api('/shares', {
          method: 'POST',
          body: JSON.stringify({
            label: labelIn.value.trim(),
            scope_type: scTypeDD.ctl.value,
            scope_value: scValDD.ctl.value,
            mode: modeDD.ctl.value,
            ttl_minutes: Number(ttlDD.ctl.value),
            max_views: Number(viewsDD.ctl.value),
          }),
        });
        shareLinks = res.shares || [];
        lastCreatedUrl = res.created?.url || '';
        prefillShare = null;
        if (lastCreatedUrl) MZ.copy(lastCreatedUrl).catch(() => {});
        updateSettingsBadges();
        renderShares();
      } catch (err) { msg($('share-err'), err.message); }
    };
    host.append(form);

    const shares = shareLinks || [];
    host.append(h('div', { class: 'ex-sec-title', text: `Share links (${shares.length})` }));
    const list = h('div', { class: 'org-list' });
    if (!shares.length) {
      list.append(h('div', { class: 'empty-note', text: 'No active share links yet. Choose a target above and click Create share link.' }));
    }
    for (const sh of shares) {
      const row = h('div', { class: 'org-row ex-row' });
      const info = h('div', { class: 'ex-row-info' });
      const top = h('div', { class: 'ex-row-top' });
      const stCls = sh.status === 'active' ? 'good' : 'off';
      top.append(
        h('span', { class: `ex-pill ${stCls}`, text: sh.status }),
        h('b', { text: sh.label || `${sh.scope_type}: ${sh.scope_value}` }),
        h('small', { class: 'muted', text: sh.mode === 'otp_only' ? 'OTP only' : 'Full read-only' }),
      );
      const vTxt = sh.max_views > 0 ? `${sh.views}/${sh.max_views} views` : `${sh.views} views`;
      info.append(top, h('div', { class: 'ex-row-meta small muted', text: `${relLeft(sh.expires_at)} · ${vTxt}` }));
      const acts = h('div', { class: 'org-row-acts' });
      if (sh.status === 'active') {
        const cp = iconBtn('i-copy', 'Copy share link');
        cp.onclick = async () => { if (await MZ.copy(sh.url)) MZ.flash(cp, icon('i-check')); };
        const op = iconBtn('i-external', 'Open share link');
        op.onclick = () => window.open(sh.url, '_blank', 'noopener');
        acts.append(cp, op);
      }
      const del = iconBtn('i-trash', 'Revoke & delete link', 'danger');
      del.onclick = async () => {
        try {
          const res = await api(`/shares/${encodeURIComponent(sh.id)}`, { method: 'DELETE' });
          shareLinks = res.shares || [];
          if (lastCreatedUrl === sh.url) lastCreatedUrl = '';
          updateSettingsBadges();
          renderShares();
        } catch (err) { msg($('share-err'), err.message); }
      };
      acts.append(del);
      row.append(info, acts);
      list.append(row);
    }
    host.append(list);
  };

  const updateSettingsBadges = () => {
    const nv = $('ac-notify-v');
    if (nv && notifyRules) {
      const active = notifyRules.filter((r) => r.enabled).length;
      nv.textContent = active ? `${active} active push rule${active === 1 ? '' : 's'} (Telegram / Discord / Slack / Webhook)` : 'Telegram, Discord, Slack & Webhook push + keyword watchlist';
    }
    const sv = $('ac-share-v');
    if (sv && shareLinks) {
      const active = shareLinks.filter((s) => s.status === 'active').length;
      sv.textContent = active ? `${active} active read-only share link${active === 1 ? '' : 's'}` : 'Read-only OTP or inbox links with expiry & view limits';
    }
  };

  const openNotify = async () => {
    editingRule = null; msg($('notify-err'), '');
    MZ.openDialog($('notify-drawer'));
    if (notifyRules === null) {
      try { notifyRules = (await api('/notify')).rules || []; updateSettingsBadges(); }
      catch (err) { msg($('notify-err'), err.message); notifyRules = []; }
    }
    renderNotify();
  };

  const openShare = async (scopeType = '', scopeValue = '', label = '') => {
    lastCreatedUrl = ''; msg($('share-err'), '');
    prefillShare = scopeType ? { scopeType, scopeValue, label } : null;
    MZ.openDialog($('share-drawer'));
    const jobs = [];
    if (shareLinks === null) jobs.push(api('/shares').then((r) => { shareLinks = r.shares || []; }));
    if (!addrSnap.length) jobs.push(MZ.get('/api/me/addresses').then((r) => { addrSnap = r.addresses || []; }).catch(() => {}));
    if (jobs.length) {
      try { await Promise.all(jobs); updateSettingsBadges(); }
      catch (err) { msg($('share-err'), err.message); shareLinks ||= []; }
    }
    renderShares();
  };

  window.MZOpenNotify = openNotify;
  window.MZOpenShare = openShare;

  window.addEventListener('mzinbox:mailboxes', (e) => { mbSnap = e.detail || mbSnap; });

  document.addEventListener('DOMContentLoaded', () => {
    ['open-notify-hero', 'open-notify-set'].forEach((id) => { const b = $(id); if (b) b.onclick = openNotify; });
    ['open-share-hero', 'open-share-set'].forEach((id) => { const b = $(id); if (b) b.onclick = () => openShare(); });
  });
})();
