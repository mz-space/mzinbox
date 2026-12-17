// background.js — MZInbox MV3 service worker: API client, real-time /wait OTP
// watcher, desktop notifications, badge counter, and context menus.
const DEFAULTS = {
  serverUrl: 'https://mail.zmebase.com',
  apiKey: '',
  domain: '',
  inlineAutofill: true,
  otpNotify: true,
  theme: 'dark',
  currentAddress: '',
  latestOtp: '',
  latestOtpAddr: '',
};

const getCfg = async () => ({ ...DEFAULTS, ...(await chrome.storage.local.get(Object.keys(DEFAULTS))) });
const setCfg = (patch) => chrome.storage.local.set(patch);
const cleanBase = (u) => String(u || '').trim().replace(/\/+$/, '');

const apiFetch = async (path, opts = {}) => {
  const cfg = await getCfg();
  const base = cleanBase(cfg.serverUrl);
  if (!base) throw new Error('Set your MZInbox server URL in Settings.');
  const headers = { ...(opts.headers || {}) };
  if (opts.body && !headers['Content-Type']) headers['Content-Type'] = 'application/json';
  if (cfg.apiKey) headers['X-API-Key'] = cfg.apiKey;
  const r = await fetch(`${base}${path}`, { ...opts, headers });
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(j?.error?.message || `HTTP ${r.status}`);
  return j;
};

// Active long-poll watcher for the most recently created/filled temp address.
let watchSeq = 0;
const startOTPWatch = async (addr, tabId = null) => {
  if (!addr) return;
  const mySeq = ++watchSeq;
  const deadline = Date.now() + 3 * 60 * 1000; // watch up to 3 minutes
  let since = Math.floor(Date.now() / 1000) - 10;
  let seenIds = new Set();

  // Seed existing IDs so we only notify on brand-new OTPs.
  try {
    const cur = await apiFetch(`/api/inbox/${encodeURIComponent(addr)}`);
    for (const m of cur.messages || []) seenIds.add(m.id);
  } catch { /* ignore */ }

  while (watchSeq === mySeq && Date.now() < deadline) {
    try {
      const qs = new URLSearchParams({ timeout: '25', since: String(since), has_code: '1' });
      const res = await apiFetch(`/api/inbox/${encodeURIComponent(addr)}/wait?${qs.toString()}`);
      if (watchSeq !== mySeq) return;
      const fresh = (res.messages || []).filter((m) => !seenIds.has(m.id) && (m.code || m.link));
      if (fresh.length) {
        const top = fresh[0];
        seenIds.add(top.id);
        since = Math.max(since, top.received_at || Math.floor(Date.now() / 1000));
        await handleOTPArrived(addr, top, tabId);
        return;
      }
    } catch {
      await new Promise((r) => setTimeout(r, 3000));
    }
  }
};

const handleOTPArrived = async (addr, msg, tabId) => {
  const cfg = await getCfg();
  if (msg.code) {
    await setCfg({ latestOtp: msg.code, latestOtpAddr: addr });
    chrome.action.setBadgeBackgroundColor({ color: '#34e39b' });
    chrome.action.setBadgeText({ text: 'OTP' });
    setTimeout(() => chrome.action.setBadgeText({ text: '' }), 90000);
  }
  if (cfg.otpNotify) {
    const title = msg.code ? `OTP Code: ${msg.code}` : 'Verification link received';
    chrome.notifications.create(`mzi-${msg.id}`, {
      type: 'basic',
      iconUrl: 'icons/icon-128.png',
      title,
      message: `${msg.subject || 'New message'}\n${addr}`,
    });
  }
  const payload = {
    type: 'MZINBOX_OTP_ARRIVED',
    address: addr,
    code: msg.code || '',
    link: msg.link || '',
    subject: msg.subject || '',
    from: msg.from || '',
  };
  if (tabId) {
    chrome.tabs.sendMessage(tabId, payload).catch(() => {});
  } else {
    const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
    if (tab?.id) chrome.tabs.sendMessage(tab.id, payload).catch(() => {});
  }
};

const createTempAddress = async (domainOverride = '') => {
  const cfg = await getCfg();
  const body = {};
  const dom = domainOverride || cfg.domain;
  if (dom) body.domain = dom;
  const res = await apiFetch('/api/address', { method: 'POST', body: JSON.stringify(body) });
  await setCfg({ currentAddress: res.address });
  return res;
};

// Context menus (right-click any input)
chrome.runtime.onInstalled.addListener(() => {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({ id: 'mzi-fill-email', title: 'Fill with new MZInbox temp email', contexts: ['editable'] });
    chrome.contextMenus.create({ id: 'mzi-fill-otp', title: 'Fill latest MZInbox OTP', contexts: ['editable'] });
  });
});

chrome.contextMenus.onClicked.addListener(async (info, tab) => {
  if (!tab?.id) return;
  if (info.menuItemId === 'mzi-fill-email') {
    try {
      const res = await createTempAddress();
      chrome.tabs.sendMessage(tab.id, { type: 'MZINBOX_FILL_EMAIL', address: res.address }).catch(() => {});
      startOTPWatch(res.address, tab.id);
    } catch { /* ignore */ }
  } else if (info.menuItemId === 'mzi-fill-otp') {
    const cfg = await getCfg();
    if (cfg.latestOtp) {
      chrome.tabs.sendMessage(tab.id, { type: 'MZINBOX_FILL_OTP', code: cfg.latestOtp }).catch(() => {});
    }
  }
});

// Message bridge for popup.js & content.js
chrome.runtime.onMessage.addListener((req, sender, sendResponse) => {
  (async () => {
    switch (req?.type) {
      case 'GET_CFG':
        return { ok: true, cfg: await getCfg() };
      case 'TEST_AND_SAVE': {
        const base = cleanBase(req.serverUrl);
        if (!/^https?:\/\//i.test(base)) throw new Error('Enter a valid http(s):// server URL.');
        await setCfg({
          serverUrl: base,
          apiKey: (req.apiKey || '').trim(),
          inlineAutofill: !!req.inlineAutofill,
          otpNotify: !!req.otpNotify,
        });
        const config = await apiFetch('/api/config');
        const patch = {};
        if (config.domains?.length) patch.domain = config.domains[0];
        await setCfg(patch);
        return { ok: true, config };
      }
      case 'GET_CONFIG':
        return { ok: true, config: await apiFetch('/api/config') };
      case 'NEW_ADDRESS': {
        const res = await createTempAddress(req.domain || '');
        startOTPWatch(res.address, sender.tab?.id || req.tabId || null);
        return { ok: true, ...res };
      }
      case 'START_WATCH':
        startOTPWatch(req.address, sender.tab?.id || req.tabId || null);
        return { ok: true };
      case 'GET_INBOX': {
        const res = await apiFetch(`/api/inbox/${encodeURIComponent(req.address)}`);
        const withCode = (res.messages || []).find((m) => m.code);
        if (withCode) await setCfg({ latestOtp: withCode.code, latestOtpAddr: req.address });
        return { ok: true, ...res };
      }
      case 'GET_MSG':
        return { ok: true, message: await apiFetch(`/api/inbox/${encodeURIComponent(req.address)}/${encodeURIComponent(req.id)}`) };
      case 'GET_PRIVATE_HUB': {
        const [mbs, inbox] = await Promise.all([
          apiFetch('/api/me/mailboxes'),
          apiFetch(`/api/me/inbox?${new URLSearchParams({ limit: '50', ...(req.group ? { group: req.group } : {}), ...(req.q ? { q: req.q } : {}) })}`),
        ]);
        return { ok: true, mailboxes: mbs, inbox };
      }
      default:
        return { ok: false, error: 'Unknown action' };
    }
  })()
    .then(sendResponse)
    .catch((err) => sendResponse({ ok: false, error: err?.message || String(err) }));
  return true;
});
