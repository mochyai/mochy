(function (TOKEN, INIT) {
  if (typeof window.__mochyUpdateDesktopFrame === 'function') {
    window.__mochyUpdateDesktopFrame(INIT);
    return;
  }
  function postRaw(msg) {
    if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.external) {
      window.webkit.messageHandlers.external.postMessage(msg);
      return true;
    }
    if (window.chrome && window.chrome.webview) {
      window.chrome.webview.postMessage(msg);
      return true;
    }
    return false;
  }
  function postAction(payload) {
    payload.type = 'mochy:frame-action';
    payload.token = TOKEN;
    postRaw(JSON.stringify(payload));
  }

  var S = INIT;
  var popOpen = false;
  var lastDark = null;
  var lastThemePref = '';
  var lastPushedLocaleKey = '';
  var rafPos = 0;
  var dragStart = null;

  var I18N = {
    'zh-CN': {
      ctrlTitle: 'Mochy 控制',
      dialogLabel: 'Mochy 桌面控制',
      min: '最小化',
      max: '最大化',
      restore: '还原',
      close: '关闭',
      modeWeb: '在线模式',
      editServer: '修改服务端地址…',
      modeLocal: '本地独立模式',
      execPrefix: '本机执行器 · ',
      unpaired: '未配对',
      paused: '已暂停',
      connected: '已连接',
      cliActive: '终端运行中',
      reconnecting: '重连中…',
      connecting: '连接中…',
      disconnected: '已断开',
      toggleExecTitle: '启用或暂停本机执行器',
      rePair: '重新配对本机…',
      connectExec: '连接本机执行器…',
      reload: '刷新',
      newWindow: '新窗口',
      browser: '浏览器',
      logs: '日志',
    },
    en: {
      ctrlTitle: 'Mochy Controls',
      dialogLabel: 'Mochy Desktop Controls',
      min: 'Minimize',
      max: 'Maximize',
      restore: 'Restore',
      close: 'Close',
      modeWeb: 'Online Mode',
      editServer: 'Change Server URL…',
      modeLocal: 'Standalone Mode',
      execPrefix: 'Local Executor · ',
      unpaired: 'Unpaired',
      paused: 'Paused',
      connected: 'Connected',
      cliActive: 'CLI Active',
      reconnecting: 'Reconnecting…',
      connecting: 'Connecting…',
      disconnected: 'Disconnected',
      toggleExecTitle: 'Enable or pause local executor',
      rePair: 'Re-pair This Computer…',
      connectExec: 'Connect Local Executor…',
      reload: 'Reload',
      newWindow: 'New Window',
      browser: 'Browser',
      logs: 'Logs',
    },
  };

  function resolveLangTag(tag) {
    var s = String(tag || '').trim();
    if (!s) return '';
    if (/^zh(?:[-_]|$)/i.test(s)) return 'zh-CN';
    if (/^[a-z]{2,3}(?:[-_]|$)/i.test(s)) return 'en';
    return '';
  }

  function currentLocale() {
    if (!S.onCard && document.getElementById('first-paint-theme')) {
      var docLang = document.documentElement && document.documentElement.getAttribute('lang');
      var fromDoc = resolveLangTag(docLang);
      if (fromDoc) return fromDoc;
    }
    if (S.locale === 'en' || S.locale === 'zh-CN') return S.locale;
    return 'en';
  }

  function pushDesktopLocaleToPage() {
    if (S.onCard || !S.expectedOrigin || window.location.origin !== S.expectedOrigin) return;
    var loc = S.locale === 'zh-CN' ? 'zh-CN' : 'en';
    var pref = S.localePref === 'zh-CN' || S.localePref === 'en' ? S.localePref : 'system';
    var detail = { locale: loc, localePref: pref };
    window.__mochyDesktopLocale = detail;
    try {
      sessionStorage.setItem('mochy:desktop-locale', JSON.stringify(detail));
    } catch (_) {}
    var key = loc + ':' + pref;
    if (key !== lastPushedLocaleKey) {
      lastPushedLocaleKey = key;
      try {
        window.dispatchEvent(new CustomEvent('mochy:desktop-locale', { detail: detail }));
      } catch (_) {}
    }
  }

  var GLOBAL_CSS =
    'html[data-mochy-desktop="true"]:not([data-mochy-fullscreen="true"]){--desktop-top-strip:28px}' +
    'html[data-mochy-desktop="true"] #app{top:var(--desktop-top-strip,0px)!important;height:calc(100dvh - var(--desktop-top-strip,0px))!important}';

  var SHADOW_CSS =
    ':host{all:initial;position:fixed;inset:0;pointer-events:none;z-index:2147483646;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"PingFang SC","Microsoft YaHei",sans-serif;--c-bg:var(--canvas,#ededf1);--c-pop:var(--popover-glass,rgba(255,255,255,.88));--c-ink:var(--ink,#111827);--c-ink2:var(--ink-2,#4b5563);--c-ink3:var(--ink-3,#6b7280);--c-f1:var(--fill-1,rgba(0,0,0,.05));--c-f2:var(--fill-2,rgba(0,0,0,.09));--c-ln:var(--line,rgba(0,0,0,.1));--c-sh:var(--elev-2,0 12px 32px rgba(0,0,0,.14));--c-ok:var(--ok,#22c55e);--c-warn:var(--warn,#f59e0b);--c-err:var(--danger,#ef4444)}' +
    ':host([data-dark="true"]){--c-bg:var(--canvas,#0d0d0e);--c-pop:var(--popover-glass,rgba(24,24,28,.9));--c-ink:var(--ink,#f3f4f6);--c-ink2:var(--ink-2,#cbd5e1);--c-ink3:var(--ink-3,#9ca3af);--c-f1:var(--fill-1,rgba(255,255,255,.07));--c-f2:var(--fill-2,rgba(255,255,255,.12));--c-ln:var(--line,rgba(255,255,255,.12));--c-sh:var(--elev-2,0 14px 36px rgba(0,0,0,.48))}' +
    '*{box-sizing:border-box}button{font:inherit;color:inherit;border:0;background:transparent;cursor:pointer;padding:0}' +
    '.strip-bg{position:fixed;top:0;left:0;right:0;height:28px;background:var(--c-bg);pointer-events:none;display:none}' +
    '.strip-drag{position:fixed;top:0;left:0;right:0;height:28px;pointer-events:auto;display:none;align-items:center;justify-content:flex-end}' +
    '.ctrl-btn{position:relative;display:inline-flex;align-items:center;justify-content:center;width:28px;height:28px;color:var(--c-ink2);transition:background .12s,color .12s;pointer-events:auto}' +
    '.ctrl-btn:hover,.ctrl-btn[aria-expanded="true"]{background:var(--c-f1);color:var(--c-ink)}' +
    '.dot{position:absolute;right:5px;bottom:5px;width:5px;height:5px;border-radius:50%;background:var(--c-ink3)}' +
    '.dot.ok{background:var(--c-ok)}.dot.warn{background:var(--c-warn)}.dot.err{background:var(--c-err)}' +
    '.cap{display:inline-flex;align-items:center;justify-content:center;width:38px;height:28px;color:var(--c-ink2);transition:background .1s,color .1s}' +
    '.cap:hover{background:var(--c-f1);color:var(--c-ink)}.cap.close:hover{background:#e81123;color:#fff}' +
    '.pop{position:fixed;top:34px;right:8px;width:256px;border-radius:12px;background:var(--c-pop);backdrop-filter:blur(20px);-webkit-backdrop-filter:blur(20px);box-shadow:var(--c-sh);border:1px solid var(--c-ln);color:var(--c-ink);padding:6px;pointer-events:auto;display:none;font-size:12.5px;line-height:1.35}' +
    '.pop.open{display:block}.sec{padding:2px 0}.sep{height:1px;background:var(--c-ln);margin:5px 4px}' +
    '.item{width:100%;display:flex;align-items:center;justify-content:space-between;gap:8px;padding:6px 8px;border-radius:8px;text-align:left;color:var(--c-ink)}' +
    '.item:hover:not(:disabled){background:var(--c-f1)}.item:disabled{opacity:.42;cursor:default}' +
    '.sub{font-size:11px;color:var(--c-ink3);display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;max-width:170px}' +
    '.chk{font-size:11px;color:var(--c-ink2);width:14px;text-align:right;flex-shrink:0}' +
    '.ex-row{display:flex;align-items:center;justify-content:space-between;gap:8px;padding:5px 8px}' +
    '.ex-lbl{display:flex;align-items:center;gap:6px;font-size:12px;color:var(--c-ink2)}' +
    '.lamp{width:6px;height:6px;border-radius:50%;background:var(--c-ink3);flex-shrink:0}.lamp.ok{background:var(--c-ok)}.lamp.warn{background:var(--c-warn)}' +
    '.sw{width:30px;height:17px;border-radius:999px;background:var(--c-f2);position:relative;transition:background .15s;flex-shrink:0}' +
    '.sw.on{background:var(--c-ok)}.sw::after{content:"";position:absolute;top:2px;left:2px;width:13px;height:13px;border-radius:50%;background:#fff;transition:transform .15s}' +
    '.sw.on::after{transform:translateX(13px)}' +
    '.utils{display:flex;align-items:center;justify-content:space-between;gap:2px;padding-top:2px}' +
    '.utils button{padding:5px 6px;border-radius:7px;font-size:11px;color:var(--c-ink2);text-align:center;white-space:nowrap}' +
    '.utils button:hover:not(:disabled){background:var(--c-f1);color:var(--c-ink)}.utils button:disabled{opacity:.38;cursor:default}';

  var host = null;
  var sr = null;
  var els = {};

  function svg(p, w) {
    return (
      '<svg width="' +
      (w || 14) +
      '" height="' +
      (w || 14) +
      '" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">' +
      p +
      '</svg>'
    );
  }
  var ICON_SHELL = svg('<rect x="2.2" y="3.2" width="11.6" height="8" rx="1.6"/><path d="M1.5 13h13"/>', 15);
  var ICON_MIN = svg('<path d="M3.5 8.5h9"/>', 12);
  var ICON_MAX = svg('<rect x="3.5" y="3.5" width="9" height="9" rx="1"/>', 12);
  var ICON_RES = svg('<path d="M5.5 3.5h7v7"/><rect x="3.5" y="5.5" width="7" height="7" rx="1"/>', 12);
  var ICON_CLS = svg('<path d="M4 4l8 8M12 4l-8 8"/>', 12);

  function ensureStyle() {
    var root = document.head || document.documentElement;
    if (!root || document.getElementById('mochy-desktop-chrome-style')) return;
    var st = document.createElement('style');
    st.id = 'mochy-desktop-chrome-style';
    st.textContent = GLOBAL_CSS;
    root.appendChild(st);
  }

  function isDarkTheme() {
    var cl = document.documentElement.classList;
    if (cl.contains('dark')) return true;
    if (cl.contains('light')) return false;
    if (document.getElementById('first-paint-theme')) return false;
    return !!(window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
  }

  function readPageThemePref() {
    if (S.onCard || !S.expectedOrigin || window.location.origin !== S.expectedOrigin) return '';
    try {
      var stored = localStorage.getItem('eino_flow_ui:v1:theme');
      if (stored === 'light' || stored === 'dark') return stored;
    } catch (_) {}
    return 'system';
  }

  function syncTheme() {
    var dark = isDarkTheme();
    var pref = readPageThemePref();
    if (host) host.setAttribute('data-dark', dark ? 'true' : 'false');
    if (dark !== lastDark || (pref && pref !== lastThemePref)) {
      lastDark = dark;
      if (pref) lastThemePref = pref;
      var payload = { action: 'sync-bg', dark: dark };
      if (pref) payload.themePref = pref;
      postAction(payload);
    }
  }

  function execInfo(L) {
    if (!S.paired) return { text: L.unpaired, cls: '' };
    if (!S.executorEnabled) return { text: L.paused, cls: '' };
    if (S.execState === 'connected') return { text: L.connected, cls: 'ok' };
    if (S.execState === 'cli_active') return { text: L.cliActive, cls: 'warn' };
    if (S.execState === 'reconnecting') return { text: L.reconnecting, cls: 'warn' };
    if (S.execState === 'connecting') return { text: L.connecting, cls: 'warn' };
    return { text: L.disconnected, cls: '' };
  }

  function closePop() {
    popOpen = false;
    if (els.pop) els.pop.classList.remove('open');
    if (els.ctrl) els.ctrl.setAttribute('aria-expanded', 'false');
  }

  function edgeAt(x, y) {
    if (S.os === 'darwin' || S.maximised || S.fullscreen) return '';
    var w = window.innerWidth;
    var h = window.innerHeight;
    var E = 5;
    var C = 15;
    if (x <= C && y <= C) return 'nw';
    if (x >= w - C && y <= C) return 'ne';
    if (x <= C && y >= h - C) return 'sw';
    if (x >= w - C && y >= h - C) return 'se';
    if (y <= E) return 'n';
    if (y >= h - E) return 's';
    if (x <= E) return 'w';
    if (x >= w - E) return 'e';
    return '';
  }

  function render() {
    ensureStyle();
    var de = document.documentElement;
    var stripOn = !S.fullscreen;
    var winCaps = S.os !== 'darwin';
    de.setAttribute('data-mochy-desktop', 'true');
    de.setAttribute('data-mochy-desktop-os', S.os || '');
    de.setAttribute('data-mochy-fullscreen', S.fullscreen ? 'true' : 'false');
    if (!host) return;
    if (!host.isConnected && de) de.appendChild(host);
    syncTheme();
    pushDesktopLocaleToPage();
    var L = I18N[currentLocale()] || I18N.en;

    els.stripBg.style.display = stripOn ? 'block' : 'none';
    els.stripDrag.style.display = stripOn ? 'flex' : 'none';
    els.stripDrag.style.left = S.os === 'darwin' ? '72px' : '0px';
    if (!stripOn) closePop();

    var caps = [els.min, els.max, els.cls];
    for (var i = 0; i < caps.length; i++) {
      caps[i].style.display = winCaps ? 'inline-flex' : 'none';
    }
    els.icoMax.style.display = S.maximised ? 'none' : 'inline-flex';
    els.icoRes.style.display = S.maximised ? 'inline-flex' : 'none';
    els.ctrl.title = L.ctrlTitle;
    els.pop.setAttribute('aria-label', L.dialogLabel);
    els.min.title = L.min;
    els.max.title = S.maximised ? L.restore : L.max;
    els.cls.title = L.close;
    els.mWebTxt.textContent = L.modeWeb;
    els.mEditTxt.textContent = L.editServer;
    els.mLocTxt.textContent = L.modeLocal;
    els.exSw.title = L.toggleExecTitle;
    els.uRel.textContent = L.reload;
    els.uNew.textContent = L.newWindow;
    els.uBrw.textContent = L.browser;
    els.uLog.textContent = L.logs;

    var ex = execInfo(L);
    els.dot.className = 'dot' + (S.mode === 'web' && ex.cls ? ' ' + ex.cls : '');
    els.mWebChk.textContent = S.mode === 'web' ? '✓' : '';
    els.mLocChk.textContent = S.mode === 'local' ? '✓' : '';
    els.mHost.textContent = S.host || '';
    els.mHost.style.display = S.host ? 'block' : 'none';
    els.exSec.style.display = S.mode === 'web' ? 'block' : 'none';
    els.exSep.style.display = S.mode === 'web' ? 'block' : 'none';
    els.exLamp.className = 'lamp' + (ex.cls ? ' ' + ex.cls : '');
    els.exTxt.textContent = L.execPrefix + ex.text;
    els.exSw.style.display = S.paired ? 'inline-block' : 'none';
    els.exSw.classList.toggle('on', !!S.executorEnabled);
    els.exAct.textContent = S.paired ? L.rePair : L.connectExec;
    els.exAct.disabled = !(S.mode === 'web' && S.webURL && !S.onCard && S.execState !== 'cli_active');
    els.uBrw.disabled = !S.canOpenBrowser;
  }

  function scheduleRender() {
    if (rafPos) return;
    rafPos = requestAnimationFrame(function () {
      rafPos = 0;
      render();
    });
  }

  function mount() {
    if (host) {
      render();
      return;
    }
    if (!document.documentElement) return;
    host = document.createElement('div');
    host.setAttribute('data-mochy-desktop-host', 'true');
    sr = host.attachShadow({ mode: 'closed' });
    sr.innerHTML =
      '<style>' +
      SHADOW_CSS +
      '</style>' +
      '<div class="strip-bg"></div>' +
      '<div class="strip-drag">' +
      '<button type="button" class="ctrl-btn" title="Mochy 控制" aria-expanded="false">' +
      ICON_SHELL +
      '<span class="dot"></span></button>' +
      '<button type="button" class="cap" title="最小化">' +
      ICON_MIN +
      '</button>' +
      '<button type="button" class="cap" title="最大化"><span class="i-max">' +
      ICON_MAX +
      '</span><span class="i-res" style="display:none">' +
      ICON_RES +
      '</span></button>' +
      '<button type="button" class="cap close" title="关闭">' +
      ICON_CLS +
      '</button>' +
      '</div>' +
      '<div class="pop" role="dialog" aria-label="Mochy 桌面控制">' +
      '<div class="sec">' +
      '<button type="button" class="item" data-act="web"><span><span class="m-web-txt">在线模式</span><span class="sub"></span></span><span class="chk"></span></button>' +
      '<button type="button" class="item" data-act="edit"><span class="m-edit-txt">修改服务端地址…</span></button>' +
      '<button type="button" class="item" data-act="local"><span class="m-loc-txt">本地独立模式</span><span class="chk"></span></button>' +
      '</div><div class="sep ex-sep"></div>' +
      '<div class="sec ex-sec">' +
      '<div class="ex-row"><span class="ex-lbl"><span class="lamp"></span><span class="ex-txt"></span></span><button type="button" class="sw"></button></div>' +
      '<button type="button" class="item ex-act"></button>' +
      '</div><div class="sep"></div>' +
      '<div class="utils"><button type="button" data-u="reload">刷新</button><button type="button" data-u="new-window">新窗口</button><button type="button" data-u="open-browser">浏览器</button><button type="button" data-u="show-log">日志</button></div>' +
      '</div>';

    var q = function (sel) {
      return sr.querySelector(sel);
    };
    var capList = sr.querySelectorAll('.cap');
    els = {
      stripBg: q('.strip-bg'),
      stripDrag: q('.strip-drag'),
      ctrl: q('.ctrl-btn'),
      dot: q('.dot'),
      pop: q('.pop'),
      min: capList[0],
      max: capList[1],
      cls: capList[2],
      icoMax: q('.i-max'),
      icoRes: q('.i-res'),
      mWeb: q('[data-act="web"]'),
      mWebTxt: q('.m-web-txt'),
      mHost: q('.sub'),
      mWebChk: q('[data-act="web"] .chk'),
      mEdit: q('[data-act="edit"]'),
      mEditTxt: q('.m-edit-txt'),
      mLoc: q('[data-act="local"]'),
      mLocTxt: q('.m-loc-txt'),
      mLocChk: q('[data-act="local"] .chk'),
      exSep: q('.ex-sep'),
      exSec: q('.ex-sec'),
      exLamp: q('.lamp'),
      exTxt: q('.ex-txt'),
      exSw: q('.sw'),
      exAct: q('.ex-act'),
      uRel: q('[data-u="reload"]'),
      uNew: q('[data-u="new-window"]'),
      uBrw: q('[data-u="open-browser"]'),
      uLog: q('[data-u="show-log"]'),
    };

    els.pop.addEventListener('mousedown', function (e) {
      e.stopPropagation();
    });
    els.ctrl.addEventListener('mousedown', function (e) {
      e.stopPropagation();
    });
    els.ctrl.addEventListener('click', function (e) {
      e.stopPropagation();
      popOpen = !popOpen;
      els.pop.classList.toggle('open', popOpen);
      els.ctrl.setAttribute('aria-expanded', popOpen ? 'true' : 'false');
    });
    els.stripDrag.addEventListener('mousedown', function (e) {
      if (e.target && e.target.closest && e.target.closest('button')) return;
      if (popOpen) closePop();
      if (e.button !== 0) return;
      var edge = edgeAt(e.clientX, e.clientY);
      if (edge) {
        e.preventDefault();
        e.stopPropagation();
        postRaw('wails:resize:' + edge);
        return;
      }
      if (e.detail === 1) {
        e.stopPropagation();
        dragStart = { x: e.clientX, y: e.clientY };
      }
    });
    els.stripDrag.addEventListener('dblclick', function (e) {
      if (e.target && e.target.closest && e.target.closest('button')) return;
      if (e.button === 0) {
        e.stopPropagation();
        postAction({ action: 'titlebar-doubleclick' });
      }
    });
    els.min.addEventListener('click', function () {
      closePop();
      postAction({ action: 'win-minimise' });
    });
    els.max.addEventListener('click', function () {
      closePop();
      postAction({ action: 'win-toggle-maximise' });
    });
    els.cls.addEventListener('click', function () {
      closePop();
      postAction({ action: 'win-close' });
    });

    var actClick = function (el, fn) {
      el.addEventListener('click', function () {
        closePop();
        fn();
      });
    };
    actClick(els.mWeb, function () {
      postAction({ action: 'switch-mode', mode: 'web' });
    });
    actClick(els.mEdit, function () {
      postAction({ action: 'edit-server' });
    });
    actClick(els.mLoc, function () {
      postAction({ action: 'switch-mode', mode: 'local' });
    });
    actClick(els.exSw, function () {
      postAction({ action: 'toggle-executor' });
    });
    actClick(els.exAct, function () {
      postAction({ action: 'pair-executor' });
    });
    sr.querySelectorAll('[data-u]').forEach(function (b) {
      actClick(b, function () {
        postAction({ action: b.getAttribute('data-u') });
      });
    });
    document.documentElement.appendChild(host);
    render();
  }

  var CUR = {
    n: 'ns-resize',
    s: 'ns-resize',
    e: 'ew-resize',
    w: 'ew-resize',
    nw: 'nwse-resize',
    se: 'nwse-resize',
    ne: 'nesw-resize',
    sw: 'nesw-resize',
  };

  document.addEventListener(
    'mousedown',
    function (e) {
      if (e.target === host) return;
      if (popOpen) closePop();
      if (e.button !== 0) return;
      var edge = edgeAt(e.clientX, e.clientY);
      if (edge) {
        e.preventDefault();
        postRaw('wails:resize:' + edge);
      }
    },
    true
  );
  window.addEventListener(
    'mousemove',
    function (e) {
      if (dragStart && (Math.abs(e.clientX - dragStart.x) >= 2 || Math.abs(e.clientY - dragStart.y) >= 2)) {
        dragStart = null;
        postRaw('wails:drag');
        return;
      }
      if (S.os !== 'darwin') {
        var edge = edgeAt(e.clientX, e.clientY);
        var c = edge ? CUR[edge] : '';
        if (document.documentElement.style.cursor !== c) document.documentElement.style.cursor = c;
      }
    },
    true
  );
  window.addEventListener(
    'mouseup',
    function () {
      dragStart = null;
    },
    true
  );
  window.addEventListener('blur', function () {
    dragStart = null;
    closePop();
  });
  window.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && popOpen) closePop();
  });

  window.__mochyUpdateDesktopFrame = function (next) {
    if (next && typeof next === 'object') S = next;
    mount();
  };
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', mount, { once: true });
  }
  mount();
  window.addEventListener('mochy:set-theme', syncTheme);
  window.addEventListener('mochy:set-locale', function (e) {
    if (S.onCard || !S.expectedOrigin || window.location.origin !== S.expectedOrigin) return;
    var d = (e && e.detail) || {};
    var pref = d.localePref === 'zh-CN' || d.localePref === 'en' ? d.localePref : 'system';
    postAction({ action: 'sync-locale', localePref: pref });
  });
  try {
    new MutationObserver(function () {
      syncTheme();
      scheduleRender();
    }).observe(document.documentElement, { attributes: true, attributeFilter: ['class', 'lang'] });
    if (window.matchMedia) window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', syncTheme);
  } catch (_) {}
})
