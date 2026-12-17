// developers.js — the /developers page: fills the code samples with this
// site's base URL and first domain, adds a tiny syntax highlighter, copy
// buttons, language tabs for the polling example and a scroll-spy TOC.
(() => {
  const { t, h, icon } = MZ;
  const $ = (id) => document.getElementById(id);

  MZ.add({
    en: {
      'd.lim.anon': 'Anonymous (per IP)', 'd.lim.acct': 'Signed in (your account)', 'd.lim.key': 'Personal API key',
      'd.lim.shared': '{n} requests / minute, all calls together',
    },
  });

  // ── samples ────────────────────────────────────────────────────────────
  const samples = (B, A, D, cfg) => {
    const j = (o) => JSON.stringify(o, null, 2);
    const now = 1795718400;
    const list = {
      id: '08e76d408dceae565e8e2677', from: 'GitHub <noreply@github.com>', subject: '[GitHub] Please verify your device',
      snippet: 'Here is your GitHub verification code: 482913 …', received_at: now, size: 6120, has_html: true, attachments: 0, code: '482913', link: '',
    };
    return {
      auth: { lang: 'bash', label: 'Headers', code: `curl ${B}/api/inbox/${A} \\\n  -H "Authorization: Bearer mzt_3f9c…"\n\n# or\ncurl ${B}/api/inbox/${A} \\\n  -H "X-API-Key: mzt_3f9c…"` },
      'config.req': { lang: 'bash', label: 'Request', code: `curl ${B}/api/config` },
      'config.res': { lang: 'json', label: 'Response', code: j({ brand: cfg.brand, domains: cfg.domains.length ? cfg.domains : [D], ttl_seconds: cfg.ttl_seconds, name_min: cfg.name_min ?? 3, name_max: cfg.name_max ?? 32, footer: cfg.footer || '', accent: cfg.accent || '', has_logo: !!cfg.has_logo, locked: false, limits: cfg.limits ?? {} }) },
      'address.req': { lang: 'bash', label: 'Request', code: `# random name, default domain\ncurl -X POST ${B}/api/address\n\n# a chosen name and domain\ncurl -X POST ${B}/api/address \\\n  -H "Content-Type: application/json" \\\n  -d '{"name": "signup-test", "domain": "${D}"}'` },
      'address.res': { lang: 'json', label: 'Response', code: j({ address: A, ttl_seconds: cfg.ttl_seconds, private: false }) },
      'private.req': { lang: 'bash', label: 'Request', code: `KEY=mzt_3f9c…   # Account → API keys\n\n# a private address in one call\ncurl -X POST ${B}/api/address \\\n  -H "Authorization: Bearer $KEY" \\\n  -H "Content-Type: application/json" \\\n  -d '{"private": true}'\n# → {"address": "${A}", "ttl_seconds": ${cfg.ttl_seconds}, "private": true}\n\n# read it with the same key (anyone else gets 404)\ncurl ${B}/api/inbox/${A} \\\n  -H "Authorization: Bearer $KEY"` },
      'mine.req': { lang: 'bash', label: 'Request', code: `# your history\ncurl ${B}/api/me/addresses -H "Authorization: Bearer $KEY"\n\n# make one public again (or private: true)\ncurl -X PATCH ${B}/api/me/addresses/${A} \\\n  -H "Authorization: Bearer $KEY" \\\n  -H "Content-Type: application/json" \\\n  -d '{"private": false}'\n\n# remove it from your history\ncurl -X DELETE ${B}/api/me/addresses/${A} \\\n  -H "Authorization: Bearer $KEY"` },
      'mine.res': { lang: 'json', label: 'Response', code: j({ addresses: [{ address: A, private: true, created_at: now, last_used: now, messages: 1 }], limits: { private: 25, keys: 5, key_per_min: cfg.limits?.api_key?.requests_per_min ?? 300 } }) },
      'inbox.req': { lang: 'bash', label: 'Request', code: `curl ${B}/api/inbox/${A}` },
      'inbox.res': { lang: 'json', label: 'Response', code: j({ address: A, messages: [list], ttl_seconds: cfg.ttl_seconds }) },
      'message.req': { lang: 'bash', label: 'Request', code: `curl ${B}/api/inbox/${A}/${list.id}` },
      'message.res': { lang: 'json', label: 'Response', code: j({ ...list, attachments: 1, to: A, mail_from: 'bounce@github.com', date: 'Thu, 27 Nov 2026 08:00:00 +0000',
        text: 'Here is your GitHub verification code: 482913\n…', html: '<p>Here is your GitHub verification code: <b>482913</b></p>…',
        files: [{ name: 'invoice.pdf', type: 'application/pdf', size: 40213 }, { name: 'setup.exe', type: 'application/octet-stream', size: 9002, blocked: true }] }) },
      files: { lang: 'bash', label: 'Request', code: `INBOX=${B}/api/inbox/${A}\nID=${list.id}\n\n# the original message (.eml)\ncurl -o message.eml $INBOX/$ID/raw\n\n# attachment 0\ncurl -OJ $INBOX/$ID/file/0\n\n# keep it longer (DELETE to unpin)\ncurl -X PUT $INBOX/$ID/pin\n\n# delete it\ncurl -X DELETE $INBOX/$ID\n\n# QR code (SVG) that opens the inbox on a phone\ncurl -o inbox.svg $INBOX/qr.svg` },
      error: { lang: 'json', label: 'Error body', code: j({ error: { message: 'This site is private. Enter the password to continue.', code: 'locked' } }) },
      wait: {
        bash: { lang: 'bash', code: `BASE=${B}\nADDR=$(curl -s -X POST $BASE/api/address | jq -r .address)\necho "Sign up with $ADDR"\n\nCODE=""\nfor i in $(seq 1 60); do\n  CODE=$(curl -s "$BASE/api/inbox/$ADDR" | jq -r '[.messages[] | select(.code != "")][0].code // empty')\n  [ -n "$CODE" ] && break\n  sleep 2\ndone\necho "Code: \${CODE:?no code arrived}"` },
        node: { lang: 'js', code: `// Node 18+ (built-in fetch)\nconst BASE = '${B}';\n\nconst { address } = await (await fetch(\`\${BASE}/api/address\`, { method: 'POST' })).json();\nconsole.log('Sign up with', address);\n\nasync function waitForCode(addr, timeoutMs = 120_000) {\n  const end = Date.now() + timeoutMs;\n  while (Date.now() < end) {\n    const { messages } = await (await fetch(\`\${BASE}/api/inbox/\${addr}\`)).json();\n    const hit = messages.find((m) => m.code);\n    if (hit) return hit.code;\n    await new Promise((r) => setTimeout(r, 2000));\n  }\n  throw new Error('No code arrived in time');\n}\n\nconst code = await waitForCode(address);` },
        python: { lang: 'py', code: `import time, requests\n\nBASE = "${B}"\naddress = requests.post(f"{BASE}/api/address").json()["address"]\nprint("Sign up with", address)\n\ndef wait_for_code(addr, timeout=120):\n    end = time.time() + timeout\n    while time.time() < end:\n        msgs = requests.get(f"{BASE}/api/inbox/{addr}").json()["messages"]\n        hit = next((m for m in msgs if m["code"]), None)\n        if hit:\n            return hit["code"]\n        time.sleep(2)\n    raise TimeoutError("No code arrived in time")\n\ncode = wait_for_code(address)` },
      },
    };
  };

  // ── highlighter: one regex pass per language, output built as text nodes ─
  const KW = {
    bash: /^(curl|jq|for|in|do|done|if|then|fi|echo|sleep|seq|break)$/,
    js: /^(const|let|await|async|function|while|return|if|throw|new|of)$/,
    py: /^(import|def|while|return|if|for|in|raise|print|next|None)$/,
  };
  const RX = {
    json: /("(?:\\.|[^"\\])*")(\s*:)?|\b(true|false|null)\b|(-?\b\d+(?:\.\d+)?\b)/g,
    bash: /(#[^\n]*)|('(?:[^'])*'|"(?:\\.|[^"\\])*")|(\s-{1,2}[A-Za-z][\w-]*)|\b([A-Za-z_][\w-]*)\b|(\$\(?\{?[A-Za-z_]\w*)/g,
    js: /(\/\/[^\n]*)|('(?:\\.|[^'\\])*'|`(?:\\.|[^`\\])*`|"(?:\\.|[^"\\])*")|(\b\d[\d_]*\b)|\b([A-Za-z_]\w*)\b(\s*\()?/g,
    py: /(#[^\n]*)|(f?"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')|(\b\d+\b)|\b([A-Za-z_]\w*)\b(\s*\()?/g,
  };
  const highlight = (pre, code, lang) => {
    pre.textContent = '';
    const rx = RX[lang]; rx.lastIndex = 0;
    let last = 0, m;
    const span = (cls, txt) => pre.append(h('span', { class: cls, text: txt }));
    while ((m = rx.exec(code))) {
      if (m.index > last) pre.append(code.slice(last, m.index));
      if (lang === 'json') {
        if (m[1]) { span(m[2] ? 'tk-k' : 'tk-s', m[1]); if (m[2]) pre.append(m[2]); }
        else if (m[3]) span('tk-b', m[3]); else span('tk-n', m[4]);
      } else if (lang === 'bash') {
        if (m[1]) span('tk-c', m[1]); else if (m[2]) span('tk-s', m[2]); else if (m[3]) span('tk-f', m[3]);
        else if (m[4]) { if (KW.bash.test(m[4])) span('tk-x', m[4]); else pre.append(m[4]); } else span('tk-k', m[5]);
      } else {
        if (m[1]) span('tk-c', m[1]); else if (m[2]) span('tk-s', m[2]); else if (m[3]) span('tk-n', m[3]);
        else { if (KW[lang].test(m[4])) span('tk-x', m[4]); else if (m[5]) span('tk-k', m[4]); else pre.append(m[4]); if (m[5]) pre.append(m[5]); }
      }
      last = rx.lastIndex;
    }
    pre.append(code.slice(last));
  };

  const LABELS = { bash: 'cURL · bash', node: 'Node.js', python: 'Python' };
  const renderSamples = (S) => {
    document.querySelectorAll('[data-sample]').forEach((box) => {
      const key = box.dataset.sample;
      const tabs = box.dataset.tabs?.split(',');
      let cur = tabs ? box.dataset.cur || tabs[0] : null;
      const sample = () => (tabs ? S[key][cur] : S[key]);
      box.innerHTML = '';
      const head = h('div', { class: 'code-h' });
      if (tabs) {
        const seg = h('div', { class: 'seg', role: 'tablist' });
        tabs.forEach((tb) => seg.append(h('button', { type: 'button', role: 'tab', class: tb === cur ? 'on' : '', 'aria-selected': String(tb === cur), text: LABELS[tb],
          onclick: () => { box.dataset.cur = tb; renderSamples(S); } })));
        head.append(seg);
      } else head.append(h('span', { class: 'lbl', text: S[key].label }));
      const btn = h('button', { type: 'button', class: 'code-copy', html: `${icon('i-copy')}<span>${t('copy')}</span>` });
      btn.onclick = async () => { if (await MZ.copy(sample().code)) MZ.flash(btn, `${icon('i-check')}<span>${t('copied')}</span>`); };
      head.append(btn);
      const pre = h('pre'); highlight(pre, sample().code, sample().lang);
      box.append(head, pre);
    });
  };

  // ── hero terminal: two typed commands and their answers (CSS-animated) ─
  const terminal = (B, A) => {
    const host = $('term'); host.innerHTML = '';
    const line = (cls, parts) => { const d = h('div', { class: `tl ${cls}` }); parts.forEach((p) => d.append(p)); host.append(d); return d; };
    const typed = (text, cls) => { const s = h('span', { class: `typed ${cls}`, text }); s.style.setProperty('--n', text.length); return s; };
    line('cmd', [h('span', { class: 'pr', text: '$ ' }), typed(`export BASE=${B}`, 't1')]);
    line('cmd c2', [h('span', { class: 'pr', text: '$ ' }), typed('curl -s -X POST $BASE/api/address', 't2')]);
    line('out o1', [h('span', { class: 'tk-k', text: '{"address"' }), ': ', h('span', { class: 'tk-s', text: `"${A}"` }), ', ', h('span', { class: 'tk-k', text: '"ttl_seconds"' }), ': ', h('span', { class: 'tk-n', text: '86400' }), '}']);
    line('cmd c3', [h('span', { class: 'pr', text: '$ ' }), typed("curl -s $BASE/api/inbox/$ADDR | jq -r '.messages[0].code'", 't3')]);
    line('out o2', [h('span', { class: 'tk-s', text: '482913' })]);
    line('cmd c4', [h('span', { class: 'pr', text: '$ ' }), h('span', { class: 'caret' })]);
  };

  // ── scroll-spy TOC ─────────────────────────────────────────────────────
  const spy = () => {
    const links = [...document.querySelectorAll('#toc a')];
    const secs = links.map((a) => document.querySelector(a.getAttribute('href')));
    const on = () => {
      let idx = 0;
      secs.forEach((s, i) => { if (s && s.getBoundingClientRect().top < 140) idx = i; });
      const pg = document.getElementById('page'); // the scroller on desktop, display:contents on phones
      const atEnd = pg.scrollHeight > pg.clientHeight ? pg.scrollTop + pg.clientHeight >= pg.scrollHeight - 4 : innerHeight + scrollY >= document.body.scrollHeight - 4;
      if (atEnd) idx = secs.length - 1;
      links.forEach((a, i) => a.classList.toggle('on', i === idx));
    };
    addEventListener('scroll', on, { passive: true, capture: true }); on();
  };

  document.addEventListener('DOMContentLoaded', async () => {
    MZ.chrome();
    const B = location.origin;
    $('base').textContent = B;
    document.querySelector('[data-copy-base]').onclick = async (e) => { const b = e.currentTarget; if (await MZ.copy(B)) MZ.flash(b, icon('i-check')); };
    spy();
    const cfg = await MZ.config();
    MZ.applyBrand(cfg);
    document.title = `${t('nav.dev')} — ${cfg.brand}`;
    const D = cfg.domains[0] || 'example.com';
    const S = samples(B, `bovaki42@${D}`, D, cfg);
    renderSamples(S);
    const limits = () => {
      const L = cfg.limits || {}, n = (v) => (v == null ? '—' : MZ.num ? MZ.num(v) : String(v));
      const rows = [[t('d.lim.anon'), L.anonymous?.new_per_hour, L.anonymous?.reads_per_min],
        [t('d.lim.acct'), L.account?.new_per_hour, L.account?.reads_per_min],
        [t('d.lim.key'), t('d.lim.shared', { n: n(L.api_key?.requests_per_min) }), null]];
      const tb = $('lim-rows'); tb.innerHTML = '';
      rows.forEach(([who, a, b]) => {
        const tr = h('tr', {}); tr.append(h('td', { text: who }));
        if (b === null) tr.append(h('td', { colspan: '2', text: String(a) }));
        else tr.append(h('td', { text: n(a) }), h('td', { text: n(b) }));
        tb.append(tr);
      });
    };
    limits();
    terminal(B, `bovaki42@${D}`);
    MZ.onLang(() => { renderSamples(S); limits(); document.title = `${t('nav.dev')} — ${cfg.brand}`; });
  });
})();
