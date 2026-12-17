// ui.js — shared runtime for every MZInbox page (public inbox, /developers,
// /admin). Loaded in <head> without defer so the theme is resolved before the
// first paint (CSP forbids inline scripts). Exposes window.MZ with:
//   storage, theme, i18n (t / add / setLang / onLang), brand + accent from
//   /api/config, and the custom controls the pages use instead of native
//   ones: dropdown (listbox), popover, tooltip, dialog, confirm, switch, copy.
(() => {
  const root = document.documentElement;
  const K = { theme: 'mzinbox.theme', lang: 'mzinbox.lang', signed: 'mzinbox.signed', locked: 'mzinbox.locked' };
  // carry browser state over from before the rename (mztemp.* → mzinbox.*),
  // so visitors keep their current address and recent inboxes
  try {
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const k = localStorage.key(i);
      if (k?.startsWith('mztemp.')) {
        const nk = `mzinbox.${k.slice(7)}`;
        if (localStorage.getItem(nk) == null) localStorage.setItem(nk, localStorage.getItem(k));
        localStorage.removeItem(k);
      }
    }
  } catch { /* storage blocked */ }

  // ── icon sprite (lucide-derived), injected once so pages share it ──────
  const SPRITE = {
    copy: '<rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>',
    check: '<path d="M20 6 9 17l-5-5"/>',
    qr: '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><path d="M14 14h3v3h-3zM20 14v.01M14 20h.01M17 20h4v-3"/>',
    refresh: '<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/>',
    edit: '<path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z"/>',
    shuffle: '<path d="m18 14 4 4-4 4"/><path d="m18 2 4 4-4 4"/><path d="M2 18h1.97a4 4 0 0 0 3.3-1.7l5.45-8.6a4 4 0 0 1 3.3-1.7H22"/><path d="M2 6h1.97a4 4 0 0 1 3.3 1.7l.84 1.32"/><path d="M22 18h-6.04a4 4 0 0 1-3.3-1.8l-.36-.45"/>',
    trash: '<path d="M3 6h18"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/>',
    back: '<path d="M19 12H5"/><path d="m12 19-7-7 7-7"/>',
    download: '<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m7 10 5 5 5-5"/><path d="M12 15V3"/>',
    upload: '<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m17 8-5-5-5 5"/><path d="M12 3v12"/>',
    external: '<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>',
    key: '<path d="m15.5 7.5 2.3 2.3a1 1 0 0 0 1.4 0l2.1-2.1a1 1 0 0 0 0-1.4L18.5 4"/><path d="m21 2-9.6 9.6"/><circle cx="7.5" cy="15.5" r="5.5"/>',
    clip: '<path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48"/>',
    bell: '<path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/>',
    history: '<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l4 2"/>',
    zap: '<path d="M13 2 3 14h9l-1 8 10-12h-9z"/>',
    shield: '<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/>',
    phone: '<rect width="14" height="20" x="5" y="2" rx="2"/><path d="M12 18h.01"/>',
    x: '<path d="M18 6 6 18"/><path d="m6 6 12 12"/>',
    info: '<circle cx="12" cy="12" r="10"/><path d="M12 16v-4"/><path d="M12 8h.01"/>',
    alert: '<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3"/><path d="M12 9v4"/><path d="M12 17h.01"/>',
    lock: '<rect width="18" height="11" x="3" y="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>',
    unlock: '<rect width="18" height="11" x="3" y="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 9.9-1"/>',
    inbox: '<path d="M22 12h-6l-2 3h-4l-2-3H2"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/>',
    mail: '<rect width="20" height="16" x="2" y="4" rx="2"/><path d="m22 7-8.97 5.7a1.94 1.94 0 0 1-2.06 0L2 7"/>',
    code: '<path d="m16 18 6-6-6-6"/><path d="m8 6-6 6 6 6"/>',
    terminal: '<path d="m4 17 6-6-6-6"/><path d="M12 19h8"/>',
    clock: '<circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/>',
    plus: '<path d="M5 12h14"/><path d="M12 5v14"/>',
    image: '<rect width="18" height="18" x="3" y="3" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.09-3.09a2 2 0 0 0-2.82 0L6 21"/>',
    'eye-off': '<path d="M10.73 5.08A10.43 10.43 0 0 1 12 5c4.97 0 8.7 3.6 9.94 6.65a1 1 0 0 1 0 .7 13.2 13.2 0 0 1-1.67 2.68"/><path d="M14.08 14.16a3 3 0 0 1-4.24-4.24"/><path d="M17.48 17.5A10.75 10.75 0 0 1 2.06 12.35a1 1 0 0 1 0-.7 13.3 13.3 0 0 1 4.46-5.15"/><path d="m2 2 20 20"/>',
    wand: '<path d="m21.64 3.64-1.28-1.28a1.21 1.21 0 0 0-1.72 0L2.36 18.64a1.21 1.21 0 0 0 0 1.72l1.28 1.28a1.2 1.2 0 0 0 1.72 0L21.64 5.36a1.2 1.2 0 0 0 0-1.72"/><path d="m14 7 3 3"/><path d="M5 6v4M19 14v4M10 2v2M7 8H3M21 16h-4M11 3H9"/>',
    eye: '<path d="M2.06 12.35a1 1 0 0 1 0-.7 10.75 10.75 0 0 1 19.88 0 1 1 0 0 1 0 .7 10.75 10.75 0 0 1-19.88 0"/><circle cx="12" cy="12" r="3"/>',
    chart: '<path d="M3 3v18h18"/><path d="M18 17V9"/><path d="M13 17V5"/><path d="M8 17v-3"/>',
    globe: '<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/>',
    settings: '<path d="M20 7h-9"/><path d="M14 17H5"/><circle cx="17" cy="17" r="3"/><circle cx="7" cy="7" r="3"/>',
    users: '<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>',
    user: '<path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2"/><circle cx="12" cy="7" r="4"/>',
    logout: '<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><path d="m16 17 5-5-5-5"/><path d="M21 12H9"/>',
    ban: '<circle cx="12" cy="12" r="10"/><path d="m4.9 4.9 14.2 14.2"/>',
    search: '<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/>',
    database: '<ellipse cx="12" cy="5" rx="9" ry="3"/><path d="M3 5V19A9 3 0 0 0 21 19V5"/><path d="M3 12A9 3 0 0 0 21 12"/>',
    sparkles: '<path d="M9.94 14.06A2 2 0 0 0 8.5 12.62L2.37 11.04a.5.5 0 0 1 0-.96L8.5 8.5a2 2 0 0 0 1.44-1.44L11.52.92a.5.5 0 0 1 .96 0l1.58 6.14A2 2 0 0 0 15.5 8.5l6.13 1.58a.5.5 0 0 1 0 .96L15.5 12.62a2 2 0 0 0-1.44 1.44l-1.58 6.14a.5.5 0 0 1-.96 0z"/>',
    palette: '<circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.93 0 1.65-.75 1.65-1.69 0-.44-.18-.84-.44-1.13-.29-.29-.44-.65-.44-1.13a1.64 1.64 0 0 1 1.67-1.67h2c3.05 0 5.56-2.5 5.56-5.55C21.97 6.01 17.46 2 12 2"/>',
    book: '<path d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H20v20H6.5a2.5 2.5 0 0 1 0-5H20"/>',
    arrow: '<path d="M5 12h14"/><path d="m12 5 7 7-7 7"/>',
    sun: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/>',
    menu: '<path d="M4 6h16M4 12h16M4 18h16"/>',
    cloud: '<path d="M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9Z"/>',
    server: '<rect x="2" y="2" width="20" height="8" rx="2"/><rect x="2" y="14" width="20" height="8" rx="2"/><path d="M6 6h.01M6 18h.01"/>',
    star: '<path d="M12 3.5l2.6 5.3 5.9.9-4.3 4.1 1 5.8L12 16.9l-5.2 2.7 1-5.8-4.3-4.1 5.9-.9z"/>',
    pin: '<path d="M19 21l-7-4-7 4V5a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2z"/>',
    folder: '<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>',
    tag: '<path d="M12.586 2.586A2 2 0 0 0 11.172 2H4a2 2 0 0 0-2 2v7.172a2 2 0 0 0 .586 1.414l8.704 8.704a2.426 2.426 0 0 0 3.42 0l6.58-6.58a2.426 2.426 0 0 0 0-3.42z"/><circle cx="7.5" cy="7.5" r=".5" fill="currentColor"/>',
    tags: '<path d="m15 5 6.3 6.3a2.4 2.4 0 0 1 0 3.4L17 19"/><path d="M9.586 5.586A2 2 0 0 0 8.172 5H3a1 1 0 0 0-1 1v5.172a2 2 0 0 0 .586 1.414L8.29 18.29a2.426 2.426 0 0 0 3.42 0l3.58-3.58a2.426 2.426 0 0 0 0-3.42z"/><circle cx="6.5" cy="9.5" r=".5" fill="currentColor"/>',
    briefcase: '<rect width="20" height="14" x="2" y="7" rx="2"/><path d="M16 21V5a2 2 0 0 0-2-2h-4a2 2 0 0 0-2 2v16"/>',
    megaphone: '<path d="m3 11 18-5v12L3 14v-3z"/><path d="M11.6 16.8a3 3 0 1 1-5.8-1.6"/>',
    shopping: '<path d="M6 2 3 6v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2V6l-3-4Z"/><path d="M3 6h18"/><path d="M16 10a4 4 0 0 1-8 0"/>',
    heart: '<path d="M19 14c1.49-1.46 3-3.21 3-5.5A5.5 5.5 0 0 0 16.5 3c-1.76 0-3 .5-4.5 2-1.5-1.5-2.74-2-4.5-2A5.5 5.5 0 0 0 2 8.5c0 2.3 1.5 4.05 3 5.5l7 7Z"/>',
    layers: '<polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 17 12 22 22 17"/><polyline points="2 12 12 17 22 12"/>',
    chevron: '<path d="m6 9 6 6 6-6"/>',
    share: '<circle cx="18" cy="5" r="3"/><circle cx="6" cy="12" r="3"/><circle cx="18" cy="19" r="3"/><path d="m8.59 13.51 6.83 3.98M15.41 6.51l-6.82 3.98"/>',
  };
  const injectSprite = () => {
    if (document.getElementById('mz-sprite')) return;
    const ns = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(ns, 'svg');
    svg.id = 'mz-sprite'; svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('style', 'position:absolute;width:0;height:0;overflow:hidden');
    svg.innerHTML = Object.entries(SPRITE).map(([k, v]) => `<symbol id="i-${k}" viewBox="0 0 24 24">${v}</symbol>`).join('');
    document.body.prepend(svg);
  };
  if (document.body) injectSprite(); else document.addEventListener('DOMContentLoaded', injectSprite);

  // ── storage (private windows can throw) ────────────────────────────────
  const store = {
    get(k) { try { return localStorage.getItem(k); } catch { return null; } },
    set(k, v) { try { if (v == null) localStorage.removeItem(k); else localStorage.setItem(k, v); } catch { /* ignore */ } },
  };

  // ── theme: dark by default, OS preference on first visit ───────────────
  const prefersLight = matchMedia('(prefers-color-scheme: light)');
  const theme = () => {
    const t = store.get(K.theme);
    return t === 'light' || t === 'dark' ? t : prefersLight.matches ? 'light' : 'dark';
  };
  const applyTheme = () => {
    const t = theme();
    root.dataset.theme = t;
    root.style.colorScheme = t;
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.content = t === 'dark' ? '#06090d' : '#edf1f6';
  };
  applyTheme();
  prefersLight.addEventListener('change', applyTheme);
  const toggleTheme = () => { store.set(K.theme, theme() === 'dark' ? 'light' : 'dark'); applyTheme(); };

  // ── subtle pointer-following background glow (fine pointer, motion ok) ─
  if (matchMedia('(pointer: fine) and (prefers-reduced-motion: no-preference)').matches) {
    let px = 0, py = 0, lx = -99, ly = -99, raf = 0;
    addEventListener('pointermove', (e) => {
      px = e.clientX; py = e.clientY;
      if (raf || (Math.abs(px - lx) < 4 && Math.abs(py - ly) < 4)) return;
      raf = requestAnimationFrame(() => {
        raf = 0; lx = px; ly = py;
        const tEl = document.body || root;
        tEl.style.setProperty('--mx', `${px}px`);
        tEl.style.setProperty('--my', `${py}px`);
      });
    }, { passive: true });
  }

  // ── i18n ───────────────────────────────────────────────────────────────
  // Supported locales with crisp inline SVG flags (24x16 viewBox).
  // Translations live in /i18n/{code}.json and are loaded on demand.
  const LANGS = [
    {
      code: 'en', hint: 'EN', label: 'English',
      flag: '<svg class="flag" viewBox="0 0 24 16" aria-hidden="true"><rect width="24" height="16" rx="2" fill="#012169"/><path d="M0 0l24 16M24 0L0 16" stroke="#fff" stroke-width="3"/><path d="M0 0l24 16M24 0L0 16" stroke="#C8102E" stroke-width="1.6"/><path d="M12 0v16M0 8h24" stroke="#fff" stroke-width="5"/><path d="M12 0v16M0 8h24" stroke="#C8102E" stroke-width="3"/></svg>',
    },
    {
      code: 'vi', hint: 'VI', label: 'Tiếng Việt',
      flag: '<svg class="flag" viewBox="0 0 24 16" aria-hidden="true"><rect width="24" height="16" rx="2" fill="#DA251D"/><path fill="#FF0" d="M12 3.2l1.18 3.63h3.82l-3.09 2.24 1.18 3.63L12 10.46 8.91 12.7l1.18-3.63L7 6.83h3.82z"/></svg>',
    },
    {
      code: 'zh', hint: 'ZH', label: '简体中文',
      flag: '<svg class="flag" viewBox="0 0 24 16" aria-hidden="true"><rect width="24" height="16" rx="2" fill="#DE2910"/><path fill="#FFDE00" d="M5.5 2.4l.7 2.15h2.26L6.63 5.88l.7 2.15-1.83-1.33-1.83 1.33.7-2.15-1.83-1.33h2.26z"/><circle cx="10.2" cy="2.6" r=".6" fill="#FFDE00"/><circle cx="11.6" cy="4.2" r=".6" fill="#FFDE00"/><circle cx="11.6" cy="6.4" r=".6" fill="#FFDE00"/><circle cx="10.2" cy="8" r=".6" fill="#FFDE00"/></svg>',
    },
    {
      code: 'ja', hint: 'JA', label: '日本語',
      flag: '<svg class="flag" viewBox="0 0 24 16" aria-hidden="true"><rect width="24" height="16" rx="2" fill="#fff"/><circle cx="12" cy="8" r="4.5" fill="#BC002D"/></svg>',
    },
    {
      code: 'ko', hint: 'KO', label: '한국어',
      flag: '<svg class="flag" viewBox="0 0 24 16" aria-hidden="true"><rect width="24" height="16" rx="2" fill="#fff"/><circle cx="12" cy="8" r="4" fill="#CD2E3A"/><path d="M8 8a4 4 0 0 0 8 0 2 2 0 0 0-4 0 2 2 0 0 1-4 0z" fill="#0047A0"/><g stroke="#111" stroke-width="1"><path d="M4 4l2-1.5M4.8 5.2l2-1.5M18 12l2-1.5M17.2 10.8l2-1.5M18 4l2 1.5M17.2 5.2l2 1.5M4 12l2 1.5M4.8 10.8l2 1.5"/></g></svg>',
    },
    {
      code: 'es', hint: 'ES', label: 'Español',
      flag: '<svg class="flag" viewBox="0 0 24 16" aria-hidden="true"><rect width="24" height="16" rx="2" fill="#AA151B"/><rect y="4" width="24" height="8" fill="#F1BF00"/></svg>',
    },
    {
      code: 'fr', hint: 'FR', label: 'Français',
      flag: '<svg class="flag" viewBox="0 0 24 16" aria-hidden="true"><rect width="24" height="16" rx="2" fill="#fff"/><rect width="8" height="16" rx="2" fill="#002395"/><rect x="16" width="8" height="16" rx="2" fill="#ED2939"/><rect x="6" width="2" height="16" fill="#002395"/><rect x="16" width="2" height="16" fill="#ED2939"/></svg>',
    },
    {
      code: 'de', hint: 'DE', label: 'Deutsch',
      flag: '<svg class="flag" viewBox="0 0 24 16" aria-hidden="true"><rect width="24" height="16" rx="2" fill="#FFCE00"/><rect width="24" height="10.7" rx="2" fill="#DD0000"/><rect width="24" height="5.3" rx="2" fill="#111"/></svg>',
    },
  ];
  const LANG_MAP = Object.fromEntries(LANGS.map((x) => [x.code, x]));
  const dicts = Object.fromEntries(LANGS.map((x) => [x.code, {}]));
  const loadedLangs = new Set(['en']);
  const langFetches = new Map();
  const defaults = {};
  const langListeners = [];
  const detectLang = () => {
    const saved = store.get(K.lang);
    if (saved && LANG_MAP[saved]) return saved;
    const navs = navigator.languages?.length ? navigator.languages : [navigator.language || 'en'];
    for (const raw of navs) {
      const code = String(raw || '').toLowerCase().split('-')[0];
      if (LANG_MAP[code]) return code;
    }
    return 'en';
  };
  const assetVer = (() => {
    try { return new URL(document.currentScript?.src || '', location.href).searchParams.get('v') || ''; }
    catch { return ''; }
  })();
  let lang = detectLang();
  const loadLang = (code) => {
    if (loadedLangs.has(code)) return Promise.resolve();
    if (!langFetches.has(code)) {
      const qs = assetVer ? `?v=${encodeURIComponent(assetVer)}` : '';
      langFetches.set(code, fetch(`/i18n/${code}.json${qs}`, { credentials: 'same-origin' })
        .then((r) => (r.ok ? r.json() : {}))
        .catch(() => ({}))
        .then((map) => { Object.assign((dicts[code] ||= {}), map); loadedLangs.add(code); }));
    }
    return langFetches.get(code);
  };
  if (lang !== 'en') loadLang(lang);
  const t = (k, vars) => {
    let s = dicts[lang]?.[k] ?? dicts.en[k] ?? defaults[k] ?? k;
    if (vars) for (const [a, b] of Object.entries(vars)) s = s.split(`{${a}}`).join(String(b));
    return s;
  };
  const captureDefaults = (scope = document) => {
    scope.querySelectorAll('[data-i18n]').forEach((el) => { if (!(el.dataset.i18n in defaults)) defaults[el.dataset.i18n] = el.textContent; });
    scope.querySelectorAll('[data-i18n-ph]').forEach((el) => { if (!(el.dataset.i18nPh in defaults)) defaults[el.dataset.i18nPh] = el.getAttribute('placeholder') || ''; });
    scope.querySelectorAll('[data-i18n-aria]').forEach((el) => { if (!(el.dataset.i18nAria in defaults)) defaults[el.dataset.i18nAria] = el.getAttribute('aria-label') || ''; });
  };
  const translate = (scope = document) => {
    captureDefaults(scope);
    scope.querySelectorAll('[data-i18n]').forEach((el) => (el.textContent = t(el.dataset.i18n)));
    scope.querySelectorAll('[data-i18n-ph]').forEach((el) => el.setAttribute('placeholder', t(el.dataset.i18nPh)));
    scope.querySelectorAll('[data-i18n-aria]').forEach((el) => el.setAttribute('aria-label', t(el.dataset.i18nAria)));
  };
  const setLang = async (l) => {
    if (!LANG_MAP[l]) return;
    lang = l; store.set(K.lang, l); root.lang = l;
    await loadLang(l);
    if (lang !== l) return;
    translate();
    langListeners.forEach((f) => f(l));
  };
  const add = (d) => { for (const [l, map] of Object.entries(d)) Object.assign((dicts[l] ||= {}), map); };

  // Shared English defaults for header, footer, and dialogs.
  add({
    en: {
      'copy': 'Copy', 'copied': 'Copied', 'dlg.cancel': 'Cancel', 'dlg.ok': 'OK', 'dlg.close': 'Close',
      'aria.lang': 'Language', 'nav.signin': 'Sign in', 'acct.account': 'Account', 'acct.admin': 'Admin', 'acct.signout': 'Sign out',
    },
  });

  // ── config / brand / accent ────────────────────────────────────────────
  const hexRe = /^#[0-9a-f]{6}$/i;
  const setAccent = (hex) => {
    const props = ['--accent', '--accent-rgb', '--on-accent'];
    if (!hex || !hexRe.test(hex)) { props.forEach((p) => root.style.removeProperty(p)); return; }
    const n = parseInt(hex.slice(1), 16);
    const [r, g, b] = [(n >> 16) & 255, (n >> 8) & 255, n & 255];
    // Relative luminance decides whether text on the accent is dark or white.
    const lin = (c) => { c /= 255; return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4; };
    const L = 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
    root.style.setProperty('--accent', hex);
    root.style.setProperty('--accent-rgb', `${r}, ${g}, ${b}`);
    root.style.setProperty('--on-accent', L > 0.36 ? '#04110b' : '#ffffff');
  };
  let configPromise = null;
  const config = () => (configPromise ||= fetch('/api/config', { credentials: 'same-origin' })
    .then((r) => r.json())
    .catch(() => ({}))
    .then((c) => ({ brand: 'MZInbox', domains: [], ttl_seconds: 86400, ...c })));
  const reloadConfig = () => { configPromise = null; return config(); };
  const applyBrand = (cfg) => {
    setAccent(cfg.accent);
    document.querySelectorAll('[data-brand]').forEach((el) => (el.textContent = cfg.brand));
    document.querySelectorAll('img[data-logo]').forEach((img) => { img.src = cfg.has_logo ? '/brand/logo' : '/favicon.svg'; });
    document.querySelectorAll('[data-foot-note]').forEach((el) => { el.textContent = cfg.footer || ''; el.hidden = !cfg.footer; });
  };

  // ── helpers ────────────────────────────────────────────────────────────
  const h = (tag, attrs = {}, ...kids) => {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === 'class') el.className = v;
      else if (k === 'text') el.textContent = v;
      else if (k === 'html') el.innerHTML = v;
      else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
      else el.setAttribute(k, v === true ? '' : v);
    }
    for (const c of kids.flat()) if (c != null) el.append(c);
    return el;
  };
  const icon = (id, cls = '') => `<svg class="ic ${cls}" aria-hidden="true"><use href="#${id}"/></svg>`;
  let uid = 0;
  const nextId = (p) => `${p}-${++uid}`;
  const copy = async (text) => {
    try { await navigator.clipboard.writeText(text); return true; } catch { /* fall through */ }
    try {
      const ta = h('textarea', { style: 'position:fixed;opacity:0;top:0;left:0' }); ta.value = text;
      document.body.append(ta); ta.select(); const ok = document.execCommand('copy'); ta.remove(); return ok;
    } catch { return false; }
  };
  // flash swaps a button's content for a moment (inline "Copied" feedback).
  const flash = (btn, html, ms = 1500) => {
    if (btn._flashT) clearTimeout(btn._flashT); else btn._flashOld = btn.innerHTML;
    btn.innerHTML = html; btn.classList.add('done');
    btn._flashT = setTimeout(() => { btn.innerHTML = btn._flashOld; btn.classList.remove('done'); btn._flashT = null; }, ms);
  };

  // ── outside-click / Escape registry for popovers ───────────────────────
  const openPops = new Set();
  document.addEventListener('pointerdown', (e) => { for (const p of [...openPops]) if (!p.contains(e.target)) p.close(false); }, true);
  const placeUp = (anchor, menu) => {
    menu.classList.remove('up');
    const a = anchor.getBoundingClientRect();
    const box = anchor.closest('.drawer-body')?.getBoundingClientRect() || { top: 0, bottom: innerHeight };
    const mh = Math.min(menu.scrollHeight, 300) + 10;
    const below = box.bottom - a.bottom;
    const above = a.top - box.top;
    if (below < mh && above > below) menu.classList.add('up');
  };

  // ── dropdown: a keyboard-accessible listbox replacing <select> ─────────
  // MZ.dropdown(host, {options:[{value,label,hint?}], value, label, onChange, align})
  const chev = '<svg class="ic chev" aria-hidden="true" viewBox="0 0 24 24"><path d="m6 9 6 6 6-6"/></svg>';
  const check = '<svg class="ic" aria-hidden="true" viewBox="0 0 24 24"><path d="M20 6 9 17l-5-5"/></svg>';
  const dropdown = (host, o) => {
    host.classList.add('dd');
    host.innerHTML = '';
    const listId = nextId('lb');
    const btn = h('button', { type: 'button', class: 'dd-btn', 'aria-haspopup': 'listbox', 'aria-expanded': 'false', 'aria-controls': listId });
    const list = h('ul', { class: `pop ${o.align === 'right' ? 'right' : 'left'}`, role: 'listbox', id: listId, tabindex: '-1', hidden: true });
    host.append(btn, list);
    let opts = [], value = o.value, active = -1, typed = '', typedT = null;
    const label = () => (typeof o.label === 'function' ? o.label() : o.label || '');
    const render = () => {
      list.innerHTML = '';
      opts.forEach((op, i) => {
        const li = h('li', { role: 'option', id: `${listId}-${i}`, class: 'opt', 'aria-selected': String(op.value === value) });
        li.innerHTML = `<span></span>${op.hint ? '<small></small>' : ''}${check}`;
        li.firstChild.textContent = op.label;
        if (op.hint) li.querySelector('small').textContent = op.hint;
        li.addEventListener('pointermove', () => setActive(i, false));
        li.addEventListener('click', () => choose(i));
        list.append(li);
      });
      const cur = opts.find((x) => x.value === value) || opts[0];
      btn.innerHTML = `${o.prefix || ''}<span class="dd-val"></span>${chev}`;
      btn.querySelector('.dd-val').textContent = cur ? (o.short ? o.short(cur) : cur.label) : '';
      btn.setAttribute('aria-label', label());
    };
    const setActive = (i, scroll = true) => {
      active = Math.max(0, Math.min(opts.length - 1, i));
      [...list.children].forEach((li, j) => li.classList.toggle('active', j === active));
      list.setAttribute('aria-activedescendant', `${listId}-${active}`);
      if (scroll) list.children[active]?.scrollIntoView({ block: 'nearest' });
    };
    const ctl = {
      contains: (n) => host.contains(n),
      open() {
        if (!list.hidden) return;
        for (const p of [...openPops]) p.close(false);
        list.hidden = false; btn.setAttribute('aria-expanded', 'true'); openPops.add(ctl);
        placeUp(btn, list);
        setActive(Math.max(0, opts.findIndex((x) => x.value === value)));
        list.focus({ preventScroll: true });
      },
      close(focus = true) {
        if (list.hidden) return;
        list.hidden = true; btn.setAttribute('aria-expanded', 'false'); openPops.delete(ctl);
        if (focus) btn.focus({ preventScroll: true });
      },
      get value() { return value; },
      set(v) { value = v; render(); },
      setOptions(list2, v) { opts = list2; if (v !== undefined) value = v; if (!opts.some((x) => x.value === value)) value = opts[0]?.value; render(); },
      relabel: () => render(),
      el: host,
    };
    const choose = (i) => {
      const op = opts[i]; if (!op) return;
      const changed = op.value !== value;
      value = op.value; render(); ctl.close(true);
      if (changed) o.onChange?.(value);
    };
    btn.addEventListener('click', () => (list.hidden ? ctl.open() : ctl.close()));
    btn.addEventListener('keydown', (e) => {
      if (['ArrowDown', 'ArrowUp', 'Enter', ' '].includes(e.key)) { e.preventDefault(); ctl.open(); }
    });
    list.addEventListener('keydown', (e) => {
      switch (e.key) {
        case 'ArrowDown': e.preventDefault(); setActive(active + 1); break;
        case 'ArrowUp': e.preventDefault(); setActive(active - 1); break;
        case 'Home': e.preventDefault(); setActive(0); break;
        case 'End': e.preventDefault(); setActive(opts.length - 1); break;
        case 'Enter': case ' ': e.preventDefault(); choose(active); break;
        case 'Escape': e.preventDefault(); e.stopPropagation(); ctl.close(true); break;
        case 'Tab': ctl.close(false); break;
        default:
          if (e.key.length === 1 && !e.metaKey && !e.ctrlKey) {
            clearTimeout(typedT); typed += e.key.toLowerCase(); typedT = setTimeout(() => (typed = ''), 600);
            const i = opts.findIndex((x) => x.label.toLowerCase().startsWith(typed));
            if (i >= 0) setActive(i);
          }
      }
    });
    ctl.setOptions(o.options || [], o.value);
    return ctl;
  };

  // ── popover: a button that toggles a floating panel (menus) ────────────
  const popover = (btn, panel, { onOpen } = {}) => {
    const ctl = {
      contains: (n) => btn.contains(n) || panel.contains(n),
      open() {
        for (const p of [...openPops]) p.close(false);
        panel.hidden = false; btn.setAttribute('aria-expanded', 'true'); openPops.add(ctl);
        onOpen?.();
        panel.querySelector('button, a, [tabindex]')?.focus({ preventScroll: true });
      },
      close(focus = true) {
        if (panel.hidden) return;
        panel.hidden = true; btn.setAttribute('aria-expanded', 'false'); openPops.delete(ctl);
        if (focus) btn.focus({ preventScroll: true });
      },
      toggle() { panel.hidden ? ctl.open() : ctl.close(false); },
      get isOpen() { return !panel.hidden; },
    };
    btn.setAttribute('aria-expanded', 'false');
    btn.addEventListener('click', () => ctl.toggle());
    panel.addEventListener('keydown', (e) => {
      const items = [...panel.querySelectorAll('button, a')];
      const i = items.indexOf(document.activeElement);
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); ctl.close(true); }
      else if (e.key === 'ArrowDown') { e.preventDefault(); items[(i + 1) % items.length]?.focus(); }
      else if (e.key === 'ArrowUp') { e.preventDefault(); items[(i - 1 + items.length) % items.length]?.focus(); }
    });
    return ctl;
  };
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && openPops.size) { for (const p of [...openPops]) p.close(true); e.stopPropagation(); } }, true);

  // ── tooltip: [data-tip] (text) or [data-tip=""] (uses aria-label) ──────
  // Shown after 180 ms on mouse hover, at once on keyboard focus; never on touch.
  let tipEl = null, tipFor = null, tipT = null;
  const tipText = (el) => el.dataset.tip || el.getAttribute('aria-label') || '';
  const showTip = (el) => {
    const text = tipText(el); if (!text) return;
    if (!tipEl) { tipEl = h('div', { class: 'tip', role: 'tooltip', id: 'mz-tip' }); document.body.append(tipEl); }
    tipEl.textContent = text; tipFor = el; el.setAttribute('aria-describedby', 'mz-tip');
    tipEl.style.left = '0px'; tipEl.style.top = '0px';
    const r = el.getBoundingClientRect(), tr = tipEl.getBoundingClientRect();
    let side = el.dataset.tipPos === 'bottom' ? 'bottom' : 'top';
    if (side === 'top' && r.top - tr.height - 10 < 4) side = 'bottom';
    if (side === 'bottom' && r.bottom + tr.height + 10 > innerHeight) side = 'top';
    const top = side === 'top' ? r.top - tr.height - 9 : r.bottom + 9;
    const cx = r.left + r.width / 2;
    const left = Math.max(8, Math.min(innerWidth - tr.width - 8, cx - tr.width / 2));
    tipEl.style.left = `${left}px`; tipEl.style.top = `${top}px`;
    tipEl.style.setProperty('--ax', `${Math.max(10, Math.min(tr.width - 10, cx - left))}px`);
    tipEl.dataset.side = side;
    requestAnimationFrame(() => tipEl.classList.add('on'));
  };
  const hideTip = () => {
    clearTimeout(tipT); tipT = null;
    if (tipFor) tipFor.removeAttribute('aria-describedby');
    tipFor = null; tipEl?.classList.remove('on');
  };
  document.addEventListener('pointerover', (e) => {
    if (e.pointerType !== 'mouse') return;
    const el = e.target.closest?.('[data-tip]');
    if (!el || el === tipFor) return;
    hideTip(); tipT = setTimeout(() => showTip(el), 180);
  });
  document.addEventListener('pointerout', (e) => {
    const el = e.target.closest?.('[data-tip]');
    if (el && !el.contains(e.relatedTarget)) hideTip();
  });
  document.addEventListener('focusin', (e) => {
    const el = e.target.closest?.('[data-tip]');
    if (el && el.matches(':focus-visible')) { hideTip(); showTip(el); }
  });
  document.addEventListener('focusout', hideTip);
  document.addEventListener('pointerdown', hideTip, true);
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape') hideTip(); });
  addEventListener('scroll', hideTip, { passive: true, capture: true });
  const refreshTip = (el) => { if (tipFor === el && tipEl) tipEl.textContent = tipText(el); };

  // ── dialogs ────────────────────────────────────────────────────────────
  // Native <dialog> for focus trapping + Esc, fully styled; backdrop click closes.
  const wireDialog = (dlg) => {
    if (dlg._wired) return dlg; dlg._wired = true;
    dlg.addEventListener('click', (e) => { if (e.target === dlg) dlg.close('cancel'); });
    dlg.querySelectorAll('[data-close]').forEach((b) => b.addEventListener('click', () => dlg.close('cancel')));
    return dlg;
  };
  const openDialog = (dlg) => { wireDialog(dlg); hideTip(); if (!dlg.open) dlg.showModal(); return dlg; };
  // MZ.confirm({title, body, ok, cancel, danger, icon}) → Promise<boolean>
  let confirmDlg = null;
  const confirm = (o) => new Promise((resolve) => {
    if (!confirmDlg) {
      confirmDlg = h('dialog', { class: 'dlg', 'aria-labelledby': 'cf-title' });
      confirmDlg.innerHTML = `<div class="dlg-in"><div class="dlg-icon"></div><h3 id="cf-title"></h3><p class="cf-body"></p>
        <div class="dlg-actions"><button type="button" class="btn btn-glass cf-no"></button><button type="button" class="btn btn-glass cf-alt"></button><button type="button" class="btn cf-yes"></button></div></div>`;
      document.body.append(confirmDlg); wireDialog(confirmDlg);
    }
    const d = confirmDlg;
    d.querySelector('.dlg-icon').className = `dlg-icon${o.danger ? ' danger' : ''}`;
    d.querySelector('.dlg-icon').innerHTML = icon(o.icon || (o.danger ? 'i-trash' : 'i-info'), 'lg');
    d.querySelector('#cf-title').textContent = o.title || '';
    d.querySelector('.cf-body').textContent = o.body || '';
    // o.alt adds a middle button that resolves 'alt' (e.g. Save / Discard / Stay).
    const yes = d.querySelector('.cf-yes'), no = d.querySelector('.cf-no'), alt = d.querySelector('.cf-alt');
    alt.hidden = !o.alt; alt.textContent = o.alt || ''; d.querySelector('.dlg-actions').classList.toggle('three', !!o.alt);
    yes.className = `btn cf-yes ${o.danger ? 'btn-danger solid' : 'btn-primary'}`;
    yes.textContent = o.ok || t('dlg.ok'); no.textContent = o.cancel || t('dlg.cancel');
    const done = (v) => { yes.onclick = no.onclick = alt.onclick = null; d.onclose = null; if (d.open) d.close(); resolve(v); };
    yes.onclick = () => done(true); no.onclick = () => done(false); alt.onclick = () => done('alt'); d.onclose = () => done(false);
    openDialog(d); no.focus();
  });

  // ── switch: <button role=switch> toggle ────────────────────────────────
  const switchEl = (on, label, onChange) => {
    const b = h('button', { type: 'button', class: 'switch', role: 'switch', 'aria-checked': String(!!on), 'aria-label': label });
    b.addEventListener('click', () => { const v = b.getAttribute('aria-checked') !== 'true'; b.setAttribute('aria-checked', String(v)); onChange?.(v, b); });
    return b;
  };
  const bindSwitch = (b, onChange) => {
    b.addEventListener('click', () => { const v = b.getAttribute('aria-checked') !== 'true'; b.setAttribute('aria-checked', String(v)); onChange?.(v, b); });
    return { get on() { return b.getAttribute('aria-checked') === 'true'; }, set(v) { b.setAttribute('aria-checked', String(!!v)); } };
  };

  // ── shared page chrome ─────────────────────────────────────────────────
  // Header: theme toggle + language dropdown; footer year. Pages call
  // MZ.chrome() once the DOM is ready.
  // accountNav fills #acct: "Sign in" when signed out, an avatar menu
  // (Account, Admin for admins, Sign out) when signed in.
  let mePromise = null;
  // The last answer is remembered as a hint (`mzinbox.signed`), so a page can
  // draw signed-in controls and start its private reads before /api/me lands.
  const me = () => (mePromise ||= fetch('/api/me', { credentials: 'same-origin' }).then((r) => r.json()).catch(() => ({ user: null, failed: true }))
    .then((j) => { if (!j.failed) { store.set(K.signed, j.user ? '1' : null); if (!j.user) store.set(K.locked, null); } return j; }));
  const signedHint = () => store.get(K.signed) === '1';
  const syncAccountNav = (on) => {
    document.querySelectorAll('[data-nav-account]').forEach((a) => {
      a.hidden = !on;
      const active = location.pathname === '/account';
      a.classList.toggle('active', on && active);
      if (on && active) a.setAttribute('aria-current', 'page');
      else a.removeAttribute('aria-current');
    });
  };
  const accountNav = async (host) => {
    const { user } = await me();
    syncAccountNav(!!user);
    host.innerHTML = '';
    if (!user) {
      if (location.pathname === '/login') return;
      const a = h('a', { class: 'btn btn-glass acct-in', href: `/login?next=${encodeURIComponent(location.pathname + location.search)}` });
      a.innerHTML = `${icon('i-user')}<span></span>`; a.querySelector('span').textContent = t('nav.signin');
      a.querySelector('span').dataset.i18n = 'nav.signin';
      host.append(a);
      return;
    }
    const btn = h('button', { type: 'button', class: 'acct-btn', 'aria-haspopup': 'true', 'aria-label': user.email, 'data-tip': user.email, 'data-tip-pos': 'bottom' });
    btn.append(h('span', { class: 'acct-av', text: (user.name || user.email).trim().charAt(0).toUpperCase() }));
    const pop = h('div', { class: 'pop right acct-pop', role: 'menu', hidden: true });
    const head = h('div', { class: 'acct-pop-h' });
    head.append(h('b', { text: user.name || user.email.split('@')[0] }), h('small', { text: user.email }));
    pop.append(head);
    const item = (href, ic, key) => {
      const a = h('a', { href, role: 'menuitem' });
      a.innerHTML = `${icon(ic)}<span data-i18n="${key}"></span>`; a.querySelector('span').textContent = t(key);
      return a;
    };
    pop.append(item('/account', 'i-user', 'acct.account'));
    if (user.role === 'admin') pop.append(item('/admin', 'i-settings', 'acct.admin'));
    const out = h('button', { type: 'button', role: 'menuitem' });
    out.innerHTML = `${icon('i-logout')}<span data-i18n="acct.signout"></span>`; out.querySelector('span').textContent = t('acct.signout');
    out.onclick = async () => {
      store.set(K.signed, null); store.set(K.locked, null);
      await fetch('/api/auth/logout', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: '{}' }).catch(() => {});
      location.href = '/';
    };
    pop.append(out);
    host.append(btn, pop);
    popover(btn, pop);
  };

  const chrome = ({ langs = true } = {}) => {
    captureDefaults();
    root.lang = lang;
    document.querySelectorAll('[data-theme-toggle]').forEach((b) => b.addEventListener('click', toggleTheme));
    document.querySelectorAll('[data-year]').forEach((el) => (el.textContent = new Date().getFullYear()));
    const host = document.getElementById('lang');
    if (host && langs) {
      host.classList.add('dd', 'lang-dd');
      host.innerHTML = '';
      const btn = h('button', { type: 'button', class: 'dd-btn lang-btn', 'aria-haspopup': 'menu', 'aria-label': t('aria.lang') });
      const pop = h('div', { class: 'pop right lang-pop', role: 'menu', hidden: true });
      const paintLang = () => {
        const cur = LANG_MAP[lang] || LANGS[0];
        btn.innerHTML = `${cur.flag}<span class="dd-val">${cur.hint}</span>${chev}`;
        btn.setAttribute('aria-label', t('aria.lang'));
        pop.querySelectorAll('.lang-opt').forEach((b) => {
          const on = b.dataset.code === lang;
          b.setAttribute('aria-checked', String(on));
          b.classList.toggle('active', on);
        });
      };
      const ctl = popover(btn, pop, { onOpen: () => placeUp(btn, pop) });
      LANGS.forEach((op) => {
        const b = h('button', { type: 'button', class: 'lang-opt', role: 'menuitemradio', 'data-code': op.code, 'aria-checked': String(op.code === lang) });
        b.innerHTML = `${op.flag}<span class="lang-name"></span><small>${op.hint}</small>${check}`;
        b.querySelector('.lang-name').textContent = op.label;
        b.addEventListener('click', () => { ctl.close(true); setLang(op.code); });
        pop.append(b);
      });
      host.append(btn, pop);
      paintLang();
      langListeners.push(paintLang);
    }
    translate();
    if (lang !== 'en') {
      loadLang(lang).then(() => { translate(); langListeners.forEach((f) => f(lang)); });
    }
    syncAccountNav(signedHint() || location.pathname === '/account');
    const ah = document.getElementById('acct');
    if (ah) accountNav(ah);
  };

  // get: one shared GET per path for a page's first load. A page lists its
  // reads in <script src="/ui.js" data-prefetch="…">, so they start in <head>
  // alongside /api/me and /api/config instead of one after another.
  const gets = new Map();
  const get = (path) => {
    if (!gets.has(path)) {
      gets.set(path, fetch(path, { credentials: 'same-origin' }).then(async (r) => {
        const j = await r.json().catch(() => ({}));
        if (!r.ok) throw Object.assign(new Error(j?.error?.message || `Request failed (${r.status})`), { status: r.status });
        return j;
      }));
    }
    return gets.get(path);
  };
  const prefetch = document.currentScript?.dataset.prefetch;
  if (prefetch != null) { // the attribute alone starts /api/me + /api/config
    me(); config();
    prefetch.split(/\s+/).filter(Boolean).forEach((p) => get(p).catch(() => {}));
    // data-prefetch-signed: reads that need a session, started only on the hint.
    // On /private (shares index.html), prefetch /api/me/mailboxes instead of /api/me/addresses.
    if (signedHint()) {
      const signed = location.pathname === '/private'
        ? '/api/me/mailboxes'
        : (document.currentScript.dataset.prefetchSigned || '');
      signed.split(/\s+/).filter(Boolean).forEach((p) => get(p).catch(() => {}));
    }
  }

  window.MZ = {
    signedHint,
    store, theme, toggleTheme, t, add, setLang, translate, onLang: (f) => langListeners.push(f), get lang() { return lang; },
    config, reloadConfig, applyBrand, setAccent, h, icon, copy, flash,
    dropdown, popover, tip: { show: showTip, hide: hideTip, refresh: refreshTip }, openDialog, wireDialog, confirm, switchEl, bindSwitch, chrome, me, get,
  };
})();
