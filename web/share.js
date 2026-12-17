// share.js — public read-only temporary share page (/s/{token}).
// Supports otp_only mode (hides message bodies) and full read-only mode.
(() => {
  const { h, icon } = MZ;
  const $ = (id) => document.getElementById(id);
  const tok = decodeURIComponent(location.pathname.replace(/^\/s\//, '').split('/')[0] || '');
  let pollTimer = null;
  let shareInfo = null;

  const relTime = (unix) => {
    if (!unix) return '';
    const d = Math.round(Date.now() / 1000 - unix);
    if (d < 60) return 'just now';
    if (d < 3600) return `${Math.floor(d / 60)}m ago`;
    if (d < 86400) return `${Math.floor(d / 3600)}h ago`;
    return `${Math.floor(d / 86400)}d ago`;
  };
  const leftTime = (exp) => {
    const d = exp - Math.floor(Date.now() / 1000);
    if (d <= 0) return 'Expired';
    if (d < 3600) return `Expires in ${Math.max(1, Math.ceil(d / 60))}m`;
    if (d < 86400) return `Expires in ${Math.ceil(d / 3600)}h`;
    return `Expires in ${Math.ceil(d / 86400)}d`;
  };

  const showError = (msg) => {
    clearTimeout(pollTimer);
    $('sh-hero').hidden = true;
    $('sh-panel').hidden = true;
    $('sh-err-card').hidden = false;
    $('sh-err-msg').textContent = msg || 'This share link has expired, reached its view limit, or been revoked.';
  };

  const openMsg = async (id) => {
    try {
      const r = await fetch(`/api/share/${encodeURIComponent(tok)}/msg/${encodeURIComponent(id)}`);
      const m = await r.json();
      if (!r.ok) throw new Error(m?.error?.message || `Error ${r.status}`);
      $('sh-msg-subj').textContent = m.subject || '(no subject)';
      $('sh-msg-meta').textContent = `${m.from || 'Unknown'} · ${relTime(m.received_at)}`;
      const ext = $('sh-msg-extract');
      ext.innerHTML = '';
      if (m.code) {
        const b = h('button', { type: 'button', class: 'btn btn-primary btn-sm' }, h('span', { class: 'mono', text: m.code }), h('span', { text: 'Copy OTP' }));
        b.onclick = async () => { if (await MZ.copy(m.code)) MZ.flash(b, `${icon('i-check')}<span>Copied</span>`); };
        ext.append(b);
      }
      if (m.link) {
        ext.append(h('a', { class: 'btn btn-glass btn-sm', href: m.link, target: '_blank', rel: 'noopener noreferrer', html: `${icon('i-external')}<span>Open verification link</span>` }));
      }
      ext.hidden = !m.code && !m.link;
      const ifr = $('sh-msg-html'), pre = $('sh-msg-text');
      if (m.html) {
        ifr.srcdoc = `<base target="_blank">${m.html}`;
        ifr.hidden = false; pre.hidden = true;
      } else {
        pre.textContent = m.text || '(empty body)';
        pre.hidden = false; ifr.hidden = true;
      }
      MZ.openDialog($('sh-msg-dlg'));
    } catch (e) {
      alert(e.message);
    }
  };

  const render = (data) => {
    shareInfo = data.share;
    $('sh-err-card').hidden = true;
    $('sh-hero').hidden = false;
    $('sh-panel').hidden = false;
    $('sh-title').textContent = shareInfo.title || 'Shared inbox';
    const isOTP = shareInfo.mode === 'otp_only';
    $('sh-scope-tag').textContent = isOTP ? 'OTP-only share' : 'Read-only share';
    const badge = $('sh-mode-badge');
    badge.hidden = false;
    badge.textContent = isOTP ? 'OTP & links only' : 'Full read-only';
    $('sh-expiry').textContent = leftTime(shareInfo.expires_at);
    $('sh-views').textContent = shareInfo.max_views > 0
      ? `Views: ${shareInfo.views}/${shareInfo.max_views}`
      : `Views: ${shareInfo.views}`;

    const list = $('sh-list');
    list.innerHTML = '';
    const msgs = data.messages || [];
    if (!msgs.length) {
      list.append(h('div', { class: 'acct-empty' },
        h('span', { class: 'acct-empty-ic', html: icon('i-inbox') }),
        h('p', { text: 'Waiting for incoming mail… This page refreshes automatically every 4 seconds.' }),
      ));
      return;
    }
    for (const m of msgs) {
      const row = h('div', { class: `sh-row${!isOTP ? ' clickable' : ''}` });
      const main = h('div', { class: 'sh-row-m' });
      const top = h('div', { class: 'sh-row-top' });
      top.append(h('b', { text: m.subject || '(no subject)' }), h('small', { class: 'muted', text: relTime(m.received_at) }));
      const sub = h('div', { class: 'small muted sh-row-sub', text: `${m.from || 'Unknown'}${m.to ? ` → ${m.to}` : ''}` });
      main.append(top, sub);
      if (!isOTP && m.snippet) main.append(h('p', { class: 'small sh-row-snip', text: m.snippet }));
      const acts = h('div', { class: 'sh-row-acts' });
      if (m.code) {
        const cp = h('button', { type: 'button', class: 'btn btn-primary btn-sm sh-otp' }, h('span', { class: 'mono', text: m.code }), h('span', { html: icon('i-copy', 'sm') }));
        cp.onclick = async (e) => { e.stopPropagation(); if (await MZ.copy(m.code)) MZ.flash(cp, `${icon('i-check', 'sm')}<span>Copied</span>`); };
        acts.append(cp);
      }
      if (m.link) {
        const lnk = h('a', { class: 'btn btn-glass btn-sm', href: m.link, target: '_blank', rel: 'noopener noreferrer', html: `${icon('i-external', 'sm')}<span>Open link</span>` });
        lnk.onclick = (e) => e.stopPropagation();
        acts.append(lnk);
      }
      if (!isOTP) {
        row.onclick = () => openMsg(m.id);
      }
      row.append(main, acts);
      list.append(row);
    }
  };

  const load = async (poll = false) => {
    clearTimeout(pollTimer);
    try {
      const r = await fetch(`/api/share/${encodeURIComponent(tok)}${poll ? '?poll=1' : ''}`, { cache: 'no-store' });
      const data = await r.json().catch(() => ({}));
      if (!r.ok) { showError(data?.error?.message); return; }
      render(data);
      pollTimer = setTimeout(() => load(true), 4000);
    } catch {
      pollTimer = setTimeout(() => load(true), 6000);
    }
  };

  document.addEventListener('DOMContentLoaded', () => {
    MZ.chrome({ langs: false });
    MZ.config().then((cfg) => { MZ.applyBrand(cfg); document.title = `Shared inbox — ${cfg.brand}`; });
    $('sh-refresh').onclick = () => load(true);
    if (!tok) { showError('Missing share token.'); return; }
    load(false);
  });
})();
