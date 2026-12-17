// extras.js — Push Notifications & Keyword Alerts (#notify-drawer) and
// Temporary Read-Only Share Links (#share-drawer) on /account.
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

  // ── Push Notifications & Keyword Watchlist Drawer ─────────────────────
  const renderNotify = () => {
    const host = $('notify-body');
    if (!host) return;
    host.innerHTML = '';

    const ed = editingRule;
    const form = h('form', { class: 'org-form ex-form' });
    const kindSeg = h('div', { class: 'seg ex-kind-seg', role: 'radiogroup' });
    let kind = ed ? ed.kind : 'telegram';

    const nameIn = h('input', { class: 'field', placeholder: 'Rule name, e.g. Ads OTPs → Telegram', value: ed ? ed.name : '', maxlength: 80 });
    const tgTok = h('input', { class: 'field mono secret-in', placeholder: ed ? 'Leave empty to keep existing token' : '123456:ABC-DEF…', autocomplete: 'off' });
    const tgChat = h('input', { class: 'field mono', placeholder: '-1001234567890 or 987654321', autocomplete: 'off' });
    const urlIn = h('input', { class: 'field mono', type: 'url', placeholder: 'https://discord.com/api/webhooks/…', autocomplete: 'off' });
    const secIn = h('input', { class: 'field mono secret-in', placeholder: 'Optional HMAC-SHA256 signing secret', autocomplete: 'off' });

    const tgBox = h('div', { class: 'ex-2' },
      h('label', { class: 'fld' }, h('span', { text: 'Bot token' }), tgTok),
      h('label', { class: 'fld' }, h('span', { text: 'Chat ID' }), tgChat),
    );
    const urlFld = h('label', { class: 'fld' }, h('span', { text: 'Webhook URL' }), urlIn);
    const secFld = h('label', { class: 'fld' }, h('span', { text: 'Signing secret (optional)' }), secIn);

    const syncKind = () => {
      kindSeg.querySelectorAll('button').forEach((b) => b.classList.toggle('on', b.dataset.k === kind));
      tgBox.hidden = kind !== 'telegram';
      urlFld.hidden = kind === 'telegram';
      secFld.hidden = kind !== 'webhook';
      if (kind === 'discord') urlIn.placeholder = ed ? 'Leave empty to keep current URL' : 'https://discord.com/api/webhooks/…';
      else if (kind === 'slack') urlIn.placeholder = ed ? 'Leave empty to keep current URL' : 'https://hooks.slack.com/services/…';
      else if (kind === 'webhook') urlIn.placeholder = ed ? 'Leave empty to keep current URL' : 'https://your-api.example.com/hooks/mzinbox';
    };
    for (const [k, lbl] of Object.entries(kindLabel)) {
      const b = h('button', { type: 'button', 'data-k': k, text: lbl });
      b.onclick = () => { kind = k; syncKind(); };
      kindSeg.append(b);
    }

    // Scope selector
    const scType = h('select', { class: 'field' });
    for (const [v, lbl] of [['all', 'All mail'], ['group', 'Specific group'], ['tag', 'Specific tag'], ['mailbox', 'Specific mailbox'], ['addresses', 'Temp addresses only']]) {
      scType.append(h('option', { value: v, text: lbl }));
    }
    scType.value = ed ? (ed.scope_type || 'all') : 'all';
    const scValSel = h('select', { class: 'field' });
    const scValWrap = h('label', { class: 'fld' }, h('span', { text: 'Target scope' }), scValSel);
    const fillScopeVal = () => {
      const t = scType.value;
      scValSel.innerHTML = '';
      if (t === 'all' || t === 'addresses') { scValWrap.hidden = true; return; }
      scValWrap.hidden = false;
      if (t === 'group') {
        for (const g of mbSnap.groups || []) scValSel.append(h('option', { value: g.name, text: `${g.name} (${g.count})` }));
      } else if (t === 'tag') {
        for (const tg of mbSnap.tags || []) scValSel.append(h('option', { value: tg.name, text: `#${tg.name} (${tg.count})` }));
      } else if (t === 'mailbox') {
        for (const m of mbSnap.mailboxes || []) scValSel.append(h('option', { value: String(m.id), text: m.label ? `${m.label} · ${m.email}` : m.email }));
      }
      if (!scValSel.options.length) scValSel.append(h('option', { value: '', text: `No ${t}s yet` }));
      if (ed && ed.scope_type === t && ed.scope_value) scValSel.value = ed.scope_value;
    };
    scType.onchange = fillScopeVal;
    fillScopeVal();

    // Trigger + Watchlist keywords
    const trigSel = h('select', { class: 'field' });
    for (const [v, lbl] of Object.entries(triggerLabel)) trigSel.append(h('option', { value: v, text: lbl }));
    trigSel.value = ed ? (ed.trigger || 'codes_or_keywords') : 'codes_or_keywords';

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
    const senderIn = h('input', { class: 'field mono', placeholder: 'Optional, e.g. meta.com, stripe.com', value: ed ? (ed.sender_filter || '') : '' });

    const foot = h('div', { class: 'org-form-foot' });
    const acts = h('div', { class: 'org-row-acts' });
    if (ed) {
      const cancelB = h('button', { type: 'button', class: 'btn btn-glass btn-sm', text: 'Cancel' });
      cancelB.onclick = () => { editingRule = null; renderNotify(); };
      acts.append(cancelB);
    }
    acts.append(h('button', { type: 'submit', class: 'btn btn-primary btn-sm', text: ed ? 'Save rule' : 'Add push rule' }));
    foot.append(h('span', { class: 'small muted', text: ed ? `Editing "${ed.name}"` : 'Secrets are AES-256 encrypted' }), acts);

    form.append(
      kindSeg,
      h('label', { class: 'fld' }, h('span', { text: 'Name' }), nameIn),
      tgBox, urlFld, secFld,
      h('div', { class: 'ex-2' },
        h('label', { class: 'fld' }, h('span', { text: 'Scope' }), scType),
        scValWrap,
      ),
      h('div', { class: 'ex-2' },
        h('label', { class: 'fld' }, h('span', { text: 'When to push' }), trigSel),
        h('label', { class: 'fld' }, h('span', { text: 'Sender filter (optional)' }), senderIn),
      ),
      h('label', { class: 'fld' }, h('span', { text: 'Keyword watchlist (comma-separated)' }), kwIn, kwChips),
      foot,
    );
    syncKind();

    form.onsubmit = async (e) => {
      e.preventDefault(); msg($('notify-err'), '');
      const payload = {
        name: nameIn.value.trim(),
        kind,
        scope_type: scType.value,
        scope_value: scValWrap.hidden ? '' : scValSel.value,
        trigger: trigSel.value,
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

    // Existing rules list
    const list = h('div', { class: 'org-list' });
    const rules = notifyRules || [];
    if (!rules.length) {
      list.append(h('div', { class: 'empty-note', text: 'No push rules yet. Add Telegram, Discord, Slack or a Webhook above.' }));
    }
    for (const r of rules) {
      const row = h('div', { class: 'org-row ex-row' });
      const info = h('div', { class: 'ex-row-info' });
      const top = h('div', { class: 'ex-row-top' });
      top.append(
        h('span', { class: 'ex-pill', text: kindLabel[r.kind] || r.kind }),
        h('b', { text: r.name }),
        h('small', { class: 'muted', text: `${r.target_hint} · ${triggerLabel[r.trigger] || r.trigger}` }),
      );
      const meta = h('div', { class: 'ex-row-meta small muted' });
      const scopeTxt = r.scope_type === 'all' ? 'All mail' : r.scope_type === 'addresses' ? 'Temp addresses' : `${r.scope_type}: ${r.scope_value}`;
      const kwTxt = (r.keywords || []).length ? ` · Watch: ${r.keywords.join(', ')}` : '';
      const errTxt = r.last_error ? ` · Error: ${r.last_error}` : ` · ${r.sent_count} sent`;
      meta.textContent = `${scopeTxt}${kwTxt}${errTxt}`;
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

    const form = h('form', { class: 'org-form ex-form' });
    const scType = h('select', { class: 'field' });
    for (const [v, lbl] of [['mailbox', 'Connected mailbox'], ['group', 'Mailbox group'], ['tag', 'Mailbox tag'], ['address', 'Temp address']]) {
      scType.append(h('option', { value: v, text: lbl }));
    }
    if (prefillShare?.scopeType) scType.value = prefillShare.scopeType;
    const scValSel = h('select', { class: 'field' });
    const fillVal = () => {
      const t = scType.value;
      scValSel.innerHTML = '';
      if (t === 'mailbox') {
        for (const m of mbSnap.mailboxes || []) scValSel.append(h('option', { value: String(m.id), text: m.label ? `${m.label} · ${m.email}` : m.email }));
      } else if (t === 'group') {
        for (const g of mbSnap.groups || []) scValSel.append(h('option', { value: g.name, text: `${g.name} (${g.count})` }));
      } else if (t === 'tag') {
        for (const tg of mbSnap.tags || []) scValSel.append(h('option', { value: tg.name, text: `#${tg.name} (${tg.count})` }));
      } else if (t === 'address') {
        for (const a of addrSnap || []) scValSel.append(h('option', { value: a.address, text: a.address }));
      }
      if (!scValSel.options.length) scValSel.append(h('option', { value: '', text: `No ${t}s available` }));
      if (prefillShare?.scopeType === t && prefillShare.scopeValue) scValSel.value = prefillShare.scopeValue;
    };
    scType.onchange = fillVal;
    fillVal();

    const modeSel = h('select', { class: 'field' });
    modeSel.append(
      h('option', { value: 'otp_only', text: 'OTP & links only (hide mail bodies)' }),
      h('option', { value: 'full', text: 'Full read-only inbox' }),
    );
    const ttlSel = h('select', { class: 'field' });
    for (const [m, lbl] of [[15, '15 minutes'], [60, '1 hour'], [1440, '24 hours'], [10080, '7 days'], [43200, '30 days']]) {
      ttlSel.append(h('option', { value: String(m), text: lbl }));
    }
    ttlSel.value = '60';
    const viewsSel = h('select', { class: 'field' });
    for (const [v, lbl] of [[0, 'Unlimited views'], [1, '1 view (one-time)'], [5, '5 views'], [20, '20 views']]) {
      viewsSel.append(h('option', { value: String(v), text: lbl }));
    }
    const labelIn = h('input', { class: 'field', placeholder: 'Optional label, e.g. VA Facebook login', value: prefillShare?.label || '', maxlength: 80 });

    const foot = h('div', { class: 'org-form-foot' });
    foot.append(
      h('span', { class: 'small muted', text: 'Read-only · revocable anytime · no password exposed' }),
      h('button', { type: 'submit', class: 'btn btn-primary btn-sm', html: `${icon('i-share', 'sm')}<span>Create share link</span>` }),
    );
    form.append(
      h('div', { class: 'ex-2' },
        h('label', { class: 'fld' }, h('span', { text: 'Share what' }), scType),
        h('label', { class: 'fld' }, h('span', { text: 'Target' }), scValSel),
      ),
      h('div', { class: 'ex-3' },
        h('label', { class: 'fld' }, h('span', { text: 'Access mode' }), modeSel),
        h('label', { class: 'fld' }, h('span', { text: 'Expires in' }), ttlSel),
        h('label', { class: 'fld' }, h('span', { text: 'View limit' }), viewsSel),
      ),
      h('label', { class: 'fld' }, h('span', { text: 'Label (optional)' }), labelIn),
      foot,
    );
    form.onsubmit = async (e) => {
      e.preventDefault(); msg($('share-err'), '');
      if (!scValSel.value) { msg($('share-err'), 'Select a target to share.'); return; }
      try {
        const res = await api('/shares', {
          method: 'POST',
          body: JSON.stringify({
            label: labelIn.value.trim(),
            scope_type: scType.value,
            scope_value: scValSel.value,
            mode: modeSel.value,
            ttl_minutes: Number(ttlSel.value),
            max_views: Number(viewsSel.value),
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

    const list = h('div', { class: 'org-list' });
    const shares = shareLinks || [];
    if (!shares.length) {
      list.append(h('div', { class: 'empty-note', text: 'No active share links yet. Create one above to share OTP codes safely.' }));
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
