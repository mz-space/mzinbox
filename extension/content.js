// content.js — MZInbox inline email autofill button & Shadow-DOM OTP toast pill.
// Uses closed Shadow DOM so styles stay 100% synced with MZInbox web and never
// leak into or get overridden by the host webpage.
(() => {
  if (window.__MZInboxExtLoaded) return;
  window.__MZInboxExtLoaded = true;

  let inlineEnabled = true;
  chrome.storage.local.get(['inlineAutofill'], (r) => { inlineEnabled = r.inlineAutofill !== false; });
  chrome.storage.onChanged.addListener((ch) => { if (ch.inlineAutofill) inlineEnabled = ch.inlineAutofill.newValue !== false; });

  const setInputVal = (el, val) => {
    const proto = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value');
    if (proto?.set) proto.set.call(el, val); else el.value = val;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  };

  const isEmailInput = (el) => {
    if (!el || el.tagName !== 'INPUT' || el.disabled || el.readOnly) return false;
    const t = (el.type || 'text').toLowerCase();
    if (t === 'email') return true;
    if (t !== 'text') return false;
    const hint = `${el.name} ${el.id} ${el.autocomplete} ${el.placeholder}`.toLowerCase();
    return /\b(e-?mail|mail)\b/.test(hint);
  };

  const findEmailInput = () => {
    if (isEmailInput(document.activeElement)) return document.activeElement;
    return [...document.querySelectorAll('input')].find((el) => isEmailInput(el) && el.offsetParent !== null) || null;
  };

  // Fill OTP into either a multi-box OTP grid (4-8 single-char inputs) or a single OTP input.
  const fillOTPIntoPage = (code) => {
    const clean = String(code || '').trim();
    if (!clean) return false;
    const visibleInputs = [...document.querySelectorAll('input')].filter((el) => {
      if (el.disabled || el.readOnly || el.offsetParent === null) return false;
      const t = (el.type || 'text').toLowerCase();
      return ['text', 'tel', 'number', 'password'].includes(t);
    });
    // 1. Multi-box OTP inputs (maxLength === 1, at least 4 boxes)
    const boxes = visibleInputs.filter((el) => el.maxLength === 1);
    if (boxes.length >= 4 && boxes.length <= 8) {
      for (let i = 0; i < Math.min(boxes.length, clean.length); i++) {
        setInputVal(boxes[i], clean[i]);
      }
      boxes[Math.min(boxes.length, clean.length) - 1]?.focus();
      return true;
    }
    // 2. Single OTP input
    const single = visibleInputs.find((el) => {
      const h = `${el.autocomplete} ${el.name} ${el.id} ${el.placeholder}`.toLowerCase();
      return el.autocomplete === 'one-time-code' || /\b(otp|code|pin|token|verify|verification|2fa)\b/.test(h);
    }) || (document.activeElement?.tagName === 'INPUT' ? document.activeElement : null);
    if (single) {
      setInputVal(single, clean);
      single.focus();
      return true;
    }
    return false;
  };

  // ── Inline floating autofill pill next to focused email input ─────────
  let btnHost = null, btnShadow = null, targetInput = null;
  const hideInlineBtn = () => { if (btnHost) btnHost.style.display = 'none'; };
  const showInlineBtn = (inp) => {
    if (!inlineEnabled) return;
    targetInput = inp;
    if (!btnHost) {
      btnHost = document.createElement('div');
      btnHost.style.cssText = 'position:fixed;z-index:2147483646;display:none';
      btnShadow = btnHost.attachShadow({ mode: 'closed' });
      btnShadow.innerHTML = `
        <style>
          button{all:unset;display:inline-flex;align-items:center;gap:5px;height:26px;padding:0 9px;border-radius:8px;
            background:#0d1218;color:#eaf0f4;border:1px solid rgba(52,227,155,.55);box-shadow:0 6px 18px rgba(0,0,0,.38);
            font:600 11.5px/1 system-ui,-apple-system,sans-serif;cursor:pointer;white-space:nowrap}
          button:hover{background:#131c26;border-color:#34e39b}
          .dot{width:6px;height:6px;border-radius:50%;background:#34e39b}
        </style>
        <button type="button"><span class="dot"></span><span>MZInbox</span></button>`;
      btnShadow.querySelector('button').addEventListener('mousedown', (e) => {
        e.preventDefault();
        const b = e.currentTarget;
        b.querySelector('span:last-child').textContent = 'Creating…';
        chrome.runtime.sendMessage({ type: 'NEW_ADDRESS' }, (res) => {
          b.querySelector('span:last-child').textContent = 'MZInbox';
          if (res?.ok && res.address && targetInput) {
            setInputVal(targetInput, res.address);
            hideInlineBtn();
          }
        });
      });
      document.documentElement.append(btnHost);
    }
    const r = inp.getBoundingClientRect();
    btnHost.style.top = `${Math.max(4, r.top + (r.height - 26) / 2)}px`;
    btnHost.style.left = `${Math.max(4, r.right - 92)}px`;
    btnHost.style.display = 'block';
  };

  document.addEventListener('focusin', (e) => {
    if (isEmailInput(e.target)) showInlineBtn(e.target);
    else hideInlineBtn();
  }, true);
  addEventListener('scroll', hideInlineBtn, { passive: true, capture: true });

  // ── Floating Glass OTP Toast (Shadow DOM, synced with MZInbox web) ────
  let toastHost = null;
  const showOTPToast = ({ code, link, subject, address }) => {
    if (toastHost) toastHost.remove();
    toastHost = document.createElement('div');
    toastHost.style.cssText = 'position:fixed;right:18px;bottom:18px;z-index:2147483647';
    const sh = toastHost.attachShadow({ mode: 'closed' });
    sh.innerHTML = `
      <style>
        .card{width:316px;padding:13px 14px;border-radius:16px;background:rgba(13,18,24,.94);color:#eaf0f4;
          border:1px solid rgba(52,227,155,.45);box-shadow:0 20px 50px rgba(0,0,0,.55);backdrop-filter:blur(12px);
          font:13px/1.4 system-ui,-apple-system,sans-serif;display:grid;gap:9px;animation:in .18s ease-out}
        @keyframes in{from{opacity:0;transform:translateY(8px)}to{opacity:1;transform:translateY(0)}}
        .top{display:flex;align-items:center;justify-content:space-between;gap:8px}
        .badge{display:inline-flex;align-items:center;gap:6px;font:700 11.5px/1 system-ui,sans-serif;color:#7ff0be}
        .dot{width:7px;height:7px;border-radius:50%;background:#34e39b;box-shadow:0 0 8px #34e39b}
        .x{all:unset;cursor:pointer;color:#9aa6b2;font-size:16px;padding:2px 5px;border-radius:6px}
        .x:hover{color:#fff;background:rgba(255,255,255,.08)}
        .code{font:700 22px/1.1 ui-monospace,Menlo,monospace;letter-spacing:.12em;color:#fff;
          padding:9px 11px;border-radius:10px;background:rgba(52,227,155,.1);border:1px solid rgba(52,227,155,.3);text-align:center}
        .sub{font-size:11.5px;color:#9aa6b2;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
        .acts{display:flex;gap:7px}
        .btn{all:unset;flex:1;display:inline-flex;align-items:center;justify-content:center;height:32px;border-radius:9px;
          font:700 12.5px/1 system-ui,sans-serif;cursor:pointer;text-decoration:none}
        .pri{background:#34e39b;color:#04110b}
        .pri:hover{filter:brightness(1.06)}
        .gls{background:rgba(255,255,255,.06);border:1px solid rgba(255,255,255,.14);color:#eaf0f4}
        .gls:hover{background:rgba(255,255,255,.12)}
      </style>
      <div class="card">
        <div class="top"><span class="badge"><span class="dot"></span>MZInbox OTP arrived</span><button class="x" aria-label="Close">×</button></div>
        ${code ? `<div class="code"></div>` : ''}
        <div class="sub"></div>
        <div class="acts">
          ${code ? '<button class="btn pri" id="fill">Auto-fill OTP</button><button class="btn gls" id="copy">Copy</button>' : ''}
          ${!code && link ? '<a class="btn pri" id="lnk" target="_blank" rel="noopener">Open verification link ↗</a>' : ''}
        </div>
      </div>`;
    if (code) sh.querySelector('.code').textContent = code;
    sh.querySelector('.sub').textContent = `${subject || 'Verification mail'} · ${address}`;
    sh.querySelector('.x').onclick = () => toastHost?.remove();
    const fillB = sh.querySelector('#fill');
    if (fillB) fillB.onclick = () => {
      if (fillOTPIntoPage(code)) { fillB.textContent = 'Filled ✓'; setTimeout(() => toastHost?.remove(), 900); }
      else { navigator.clipboard?.writeText(code); fillB.textContent = 'Copied ✓'; }
    };
    const cpB = sh.querySelector('#copy');
    if (cpB) cpB.onclick = () => { navigator.clipboard?.writeText(code); cpB.textContent = 'Copied ✓'; };
    const lnkA = sh.querySelector('#lnk');
    if (lnkA) lnkA.href = link;
    document.documentElement.append(toastHost);
    setTimeout(() => toastHost?.remove(), 35000);
  };

  chrome.runtime.onMessage.addListener((msg) => {
    if (msg?.type === 'MZINBOX_FILL_EMAIL' && msg.address) {
      const inp = targetInput || findEmailInput();
      if (inp) setInputVal(inp, msg.address);
    } else if (msg?.type === 'MZINBOX_FILL_OTP' && msg.code) {
      fillOTPIntoPage(msg.code);
    } else if (msg?.type === 'MZINBOX_OTP_ARRIVED') {
      showOTPToast(msg);
    }
  });
})();
