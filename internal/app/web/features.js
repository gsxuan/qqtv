'use strict';
// QQTV frontend feature pack: auth, progressive search, home filters,
// detail actions (favorite/follow/subtitles/meta/cast/download), live IPTV,
// favorites/follows pages, TV mode, player tools (speed/pip/marks/danmaku),
// and extra admin panels. Loaded after app.js and reuses its globals.

const FX = {
  auth: null,
  playbackCfg: null,
  follows: [],
  catActive: false,
  catView: [],
  catFilter: { genre: '', region: '', year: '', minRating: '', sort: '' },
  live: null,
  liveGroup: '',
  liveQuery: '',
  liveTab: 'all',
  livePrefs: { favorites: [], recent: [] },
  livePrefsError: '',
  livePrefsLoading: false,
  liveHealth: [],
  liveLimit: 48,
  liveRank: false,
  liveProbeBusy: false,
  liveProbeStatus: '',
  liveEpgStatus: '',
  liveGuide: null,
  liveGuideDate: '',
  tvActive: false,
  tvCreds: null,
  quark: null,
  drama: null,
  adminData: {},
  features: null,
  featureDefs: null,
  aiInsight: {},
  pwaPrompt: null,
  pwaInstalled: false,
};

const FX_ORIG = {
  runSearch: window.runSearch,
  renderSearchPage: window.renderSearchPage,
  renderHomeExtras: window.renderHomeExtras,
  renderDetail: window.renderDetail,
  openPlayer: window.openPlayer,
  renderAdmin: window.renderAdmin,
  bindAdmin: window.bindAdmin,
  headerHTML: window.headerHTML,
  showAdmin: window.showAdmin,
  toast: window.toast,
};

const FX_ADMIN_TABS = [
  { id: 'features', label: '功能开关', desc: 'AI 与各功能模块开关' },
  { id: 'users', label: '用户管理', desc: '多用户账号、角色、停用与重置密码' },
  { id: 'security', label: '安全与访问', desc: '登录、API Token、CORS 与流控' },
  { id: 'sites', label: '源站管理', desc: '启停、置顶、权重与健康度' },
  { id: 'adblock', label: '广告净化', desc: 'HLS 广告过滤与分片缓存' },
  { id: 'dns', label: '内网 DNS', desc: '内网域名记录与上游 DNS' },
  { id: 'meta', label: '元数据刮削', desc: 'TMDB 刮削与模糊匹配' },
  { id: 'notify', label: '通知 Webhook', desc: '追更与任务通知' },
  { id: 'ops', label: '运维与备份', desc: '备份恢复、日志、指标与缓存' },
  { id: 'interop', label: '源生态互通', desc: 'TVBox 导入导出与订阅' },
  { id: 'tv', label: 'TV 与投屏', desc: 'TV 遥控与 DLNA 投屏' },
];
if (typeof ADMIN_TABS !== 'undefined' && Array.isArray(ADMIN_TABS)) {
  FX_ADMIN_TABS.forEach((t) => { if (!ADMIN_TABS.some((x) => x.id === t.id)) ADMIN_TABS.push(t); });
}

// ---------------- small helpers ----------------
function fxModal(id, html, onClose) {
  fxCloseModal(id);
  const previousFocus = document.activeElement || null;
  const wrap = document.createElement('div');
  wrap.id = id;
  wrap.className = 'fx-overlay';
  wrap.innerHTML = `<div class="fx-modal" role="dialog" aria-modal="true" tabindex="-1">${html}</div>`;
  const dialog = (() => { try { return wrap.querySelector('.fx-modal') || wrap; } catch (e) { return wrap; } })();
  const focusables = () => {
    try {
      return Array.from(wrap.querySelectorAll('button:not([disabled]), [href], input:not([type="hidden"]):not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'))
        .filter((el) => el && !el.disabled && !(el.attributes && el.attributes.hidden !== undefined));
    } catch (e) { return []; }
  };
  const within = (el) => !!el && (typeof wrap.contains === 'function' ? wrap.contains(el) : true);
  let cleaned = false, observer = null;
  const cleanup = () => {
    if (cleaned) return;
    cleaned = true;
    if (document.removeEventListener) document.removeEventListener('keydown', onKey, true);
    if (observer && observer.disconnect) observer.disconnect();
    if (previousFocus && previousFocus.isConnected !== false && previousFocus !== document.body && typeof previousFocus.focus === 'function') {
      try { previousFocus.focus(); } catch (e) {}
    }
  };
  const close = () => {
    if (wrap.isConnected === false) { cleanup(); return; }
    wrap.remove();
    cleanup();
    if (onClose) onClose();
  };
  const onKey = (e) => {
    if (!wrap.isConnected) { cleanup(); return; }
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      if (typeof e.stopImmediatePropagation === 'function') e.stopImmediatePropagation();
      close();
      return;
    }
    if (e.key !== 'Tab') return;
    const list = focusables();
    if (!list.length) {
      e.preventDefault();
      try { dialog.focus(); } catch (err) {}
      return;
    }
    const first = list[0], last = list[list.length - 1], active = document.activeElement;
    if (e.shiftKey && (active === first || !within(active))) {
      e.preventDefault();
      try { last.focus(); } catch (err) {}
    } else if (!e.shiftKey && (active === last || !within(active))) {
      e.preventDefault();
      try { first.focus(); } catch (err) {}
    }
  };
  wrap.addEventListener('click', (e) => {
    if (e.target === wrap) close();
  });
  document.body.appendChild(wrap);
  if (document.addEventListener) document.addEventListener('keydown', onKey, true);
  if (typeof MutationObserver === 'function') {
    observer = new MutationObserver(() => { if (!wrap.isConnected) cleanup(); });
    try { observer.observe(document.body, { childList: true }); } catch (e) {}
  }
  const list = focusables();
  if (list.length) { try { list[0].focus(); } catch (e) {} }
  else { try { dialog.focus(); } catch (e) {} }
  return wrap;
}
function fxCloseModal(id) {
  const el = document.getElementById(id);
  if (el) el.remove();
}

// ================= PWA 安装体验 =================
function fxPwaStandalone() {
  try {
    if (typeof navigator !== 'undefined' && navigator.standalone === true) return true;
    if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
      if (window.matchMedia('(display-mode: standalone)').matches) return true;
      if (window.matchMedia('(display-mode: minimal-ui)').matches) return true;
    }
    if (typeof document !== 'undefined' && document.referrer && document.referrer.indexOf('android-app://') === 0) return true;
  } catch (e) {}
  return false;
}

function fxPwaPlatform() {
  try {
    const ua = String((typeof navigator !== 'undefined' && navigator.userAgent) || '');
    const plat = String((typeof navigator !== 'undefined' && navigator.platform) || '');
    const touch = Number((typeof navigator !== 'undefined' && navigator.maxTouchPoints) || 0);
    if (/MicroMessenger|QQ\/|Weibo|DingTalk|AlipayClient/i.test(ua)) return 'inapp';
    if (/iPad|iPhone|iPod/.test(ua) || (plat === 'MacIntel' && touch > 1)) return 'ios';
    if (/Android/i.test(ua)) return 'android';
  } catch (e) {}
  return 'desktop';
}

function fxPwaPlatformLabel(platform) {
  return ({ ios: 'iPhone / iPad', android: 'Android 浏览器', inapp: '应用内浏览器', desktop: '电脑浏览器' })[platform || fxPwaPlatform()] || '浏览器';
}

function fxPwaSecure() {
  try {
    if (typeof window !== 'undefined' && window.isSecureContext === true) return true;
    if (typeof window !== 'undefined' && window.isSecureContext === false) return false;
    const proto = (typeof location !== 'undefined' && location.protocol) || '';
    const host = (typeof location !== 'undefined' && location.hostname) || '';
    return proto === 'https:' || host === 'localhost' || host === '127.0.0.1' || host === '[::1]';
  } catch (e) { return false; }
}

function fxPwaOfflineLabel() {
  if (!fxPwaSecure()) return '需 HTTPS 后启用';
  try {
    if (typeof navigator !== 'undefined' && 'serviceWorker' in navigator) {
      if (navigator.serviceWorker && navigator.serviceWorker.controller) return '已缓存界面外壳';
      return '已启用（首次加载后生效）';
    }
  } catch (e) {}
  return '当前浏览器不支持';
}

function fxPwaHelpText() {
  if (fxPwaStandalone()) return '当前已作为独立 App 窗口运行，无需重复安装。';
  const platform = fxPwaPlatform();
  if (platform === 'ios') {
    return fxPwaSecure()
      ? 'iPhone / iPad：在 Safari 中点「分享」→「添加到主屏幕」，即可从主屏幕独立窗口启动。'
      : 'iPhone / iPad：可先用 Safari「添加到主屏幕」以独立窗口运行；离线缓存需要 HTTPS。';
  }
  if (!fxPwaSecure()) return '当前是 HTTP 内网地址：可查看手动安装说明；安卓 / 桌面浏览器的可安装 PWA 与离线外壳需要 HTTPS。';
  if (FX.pwaPrompt) return '浏览器已准备就绪，点击「立即安装 QQTV」即可调起系统安装窗口。';
  return '点击「查看安装方法」查看适用于当前浏览器的安装步骤。';
}

function fxPwaSteps() {
  const platform = fxPwaPlatform(), secure = fxPwaSecure();
  if (platform === 'ios') {
    const steps = [
      '确认使用 Safari 打开本页（微信 / QQ 等内置浏览器请先点右上角菜单，选择「在浏览器中打开」）。',
      '点击底部工具栏的「分享」按钮。',
      '在菜单中向下滑动，选择「添加到主屏幕」，再点右上角「添加」。',
      '之后从主屏幕的 QQTV 图标打开，即可以独立窗口运行。',
    ];
    if (!secure) steps.push('当前为 HTTP 内网地址：添加到主屏幕后可独立窗口打开，但离线缓存需在 HTTPS 下生效。');
    return steps;
  }
  if (platform === 'inapp') {
    return [
      '微信 / QQ 等内置浏览器不支持安装 PWA。',
      '点击右上角菜单，选择「在浏览器中打开」。',
      '在 Safari / Chrome / Edge 中按对应设备步骤添加到主屏幕或安装应用。',
    ];
  }
  if (platform === 'android') {
    if (FX.pwaPrompt) {
      return [
        '点击下方或页面顶部的「安装 QQTV」，在系统弹窗中确认安装。',
        '若未弹出，请点浏览器右上角菜单，选择「安装应用」或「添加到主屏幕」。',
      ];
    }
    const steps = [
      '使用 Chrome 或 Edge 打开本页（应用内浏览器请先选择在浏览器中打开）。',
      '点浏览器右上角菜单，选择「安装应用」或「添加到主屏幕」。',
    ];
    if (!secure) steps.push('当前 HTTP 地址无法启用可安装 PWA 与离线外壳；需通过 HTTPS 访问，或先添加主屏幕快捷方式。');
    return steps;
  }
  if (FX.pwaPrompt) {
    return [
      '点击「立即安装」，在浏览器弹出的窗口中确认安装。',
      '安装完成后可从桌面 / 开始菜单以独立窗口启动 QQTV。',
    ];
  }
  const steps = [
    '使用 Chrome 或 Edge 打开本页（应用内浏览器请先选择在浏览器中打开）。',
    '点击地址栏右侧的安装图标，或打开浏览器菜单选择「安装 QQTV / 将此站点作为应用安装」。',
  ];
  if (!secure) steps.push('当前 HTTP 地址（非 localhost）浏览器不会提供安装入口，也无法启用离线外壳；请为 QQTV 配置 HTTPS 后重试。');
  return steps;
}

function fxPwaHelpHTML() {
  const standalone = fxPwaStandalone(), secure = fxPwaSecure(), platform = fxPwaPlatform();
  const steps = standalone ? ['QQTV 当前已在独立 App 窗口中运行，无需重复安装。'] : fxPwaSteps();
  const canPrompt = !standalone && !!FX.pwaPrompt;
  let origin = '';
  try { origin = (typeof location !== 'undefined' && location.origin) || ''; } catch (e) {}
  return `<h3>安装 QQTV 到设备</h3>
    <p class="fx-sub">把 QQTV 添加到主屏幕或桌面，以独立窗口运行，启动更直接、界面更沉浸。</p>
    <div class="pwa-status-list">
      <div class="pwa-status-row"><span>运行方式</span><b>${standalone ? '独立 App 窗口' : '浏览器标签页'}</b></div>
      <div class="pwa-status-row"><span>设备 / 浏览器</span><b>${esc(fxPwaPlatformLabel(platform))}</b></div>
      <div class="pwa-status-row"><span>访问地址</span><code>${esc(origin || '当前页面')}</code></div>
      <div class="pwa-status-row"><span>连接安全</span><b class="${secure ? 'pwa-status-ok' : 'pwa-status-warn'}">${secure ? 'HTTPS / 本机安全上下文' : 'HTTP 内网地址'}</b></div>
      <div class="pwa-status-row"><span>离线外壳</span><b class="${secure ? 'pwa-status-ok' : 'pwa-status-warn'}">${esc(fxPwaOfflineLabel())}</b></div>
    </div>
    <ol class="pwa-steps">${steps.map((step) => `<li>${esc(step)}</li>`).join('')}</ol>
    <div class="pwa-note${secure ? '' : ' warn'}">${secure ? 'QQTV 的数据仍保存在 NAS；离线外壳只缓存页面、脚本与图标，播放和搜索需要连接 NAS。' : '提示：HTTP 内网访问时，iPhone / iPad 仍可用 Safari 添加到主屏幕；安卓与桌面浏览器的可安装 PWA、离线缓存需要 HTTPS。'}</div>
    <div class="row-btns pwa-modal-actions">
      ${canPrompt ? '<button type="button" class="btn primary" data-pwa-install>立即安装</button>' : ''}
      <button type="button" class="btn" data-pwa-close>关闭</button>
    </div>`;
}

function fxPwaHelpModal() {
  const wrap = fxModal('fx-pwa-modal', fxPwaHelpHTML());
  return wrap;
}

function fxPwaSyncUI() {
  try {
    if (typeof document === 'undefined' || typeof document.querySelectorAll !== 'function') return;
    const standalone = fxPwaStandalone(), secure = fxPwaSecure();
    const mode = standalone ? '独立 App 窗口' : '浏览器标签页';
    const platform = fxPwaPlatformLabel(fxPwaPlatform());
    const secureText = secure ? 'HTTPS / 本机安全上下文' : 'HTTP 内网连接';
    const offlineText = fxPwaOfflineLabel();
    const help = fxPwaHelpText();
    const action = standalone ? '已安装' : (FX.pwaPrompt ? '立即安装 QQTV' : '查看安装方法');
    document.querySelectorAll('[data-pwa-mode]').forEach((el) => { el.textContent = mode; });
    document.querySelectorAll('[data-pwa-platform]').forEach((el) => { el.textContent = platform; });
    document.querySelectorAll('[data-pwa-secure]').forEach((el) => { el.textContent = secureText; });
    document.querySelectorAll('[data-pwa-offline]').forEach((el) => { el.textContent = offlineText; });
    document.querySelectorAll('[data-pwa-help]').forEach((el) => { el.textContent = help; });
    document.querySelectorAll('[data-pwa-action-label]').forEach((el) => { el.textContent = action; });
    document.querySelectorAll('[data-pwa-panel-btn]').forEach((el) => { el.hidden = standalone; });
    if (standalone) {
      document.querySelectorAll('.pwa-install-btn').forEach((el) => { if (typeof el.remove === 'function') el.remove(); });
    }
  } catch (e) {}
}

async function fxPwaInstallClick() {
  if (fxPwaStandalone()) {
    toast('QQTV 已作为 App 运行');
    fxPwaSyncUI();
    return 'standalone';
  }
  const prompt = FX.pwaPrompt;
  if (prompt) {
    FX.pwaPrompt = null;
    try {
      prompt.prompt();
      const choice = await prompt.userChoice;
      const accepted = !!(choice && choice.outcome === 'accepted');
      fxPwaSyncUI();
      if (accepted) toast('正在安装 QQTV…', 2400);
      else toast('已取消安装');
      return accepted ? 'accepted' : 'dismissed';
    } catch (e) {
      fxPwaSyncUI();
      toast('无法调起安装窗口，请查看手动安装方法', 3200);
      return 'error';
    }
  }
  fxPwaHelpModal();
  fxPwaSyncUI();
  return 'help';
}

function fxPwaInit() {
  if (FX.pwaInit) return;
  FX.pwaInit = true;
  window.addEventListener('beforeinstallprompt', (e) => {
    if (e && typeof e.preventDefault === 'function') e.preventDefault();
    FX.pwaPrompt = e;
    fxPwaSyncUI();
  });
  window.addEventListener('appinstalled', () => {
    FX.pwaPrompt = null;
    FX.pwaInstalled = true;
    fxPwaSyncUI();
    toast('QQTV 已安装到设备', 2600);
  });
  try {
    if (typeof window.matchMedia === 'function') {
      ['(display-mode: standalone)', '(display-mode: minimal-ui)'].forEach((q) => {
        const mq = window.matchMedia(q);
        if (mq && typeof mq.addEventListener === 'function') mq.addEventListener('change', () => fxPwaSyncUI());
      });
    }
  } catch (e) {}
  if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
    document.addEventListener('click', (e) => {
      const target = e && e.target;
      if (!target || typeof target.closest !== 'function') return;
      if (target.closest('[data-pwa-close]')) {
        if (typeof e.preventDefault === 'function') e.preventDefault();
        fxCloseModal('fx-pwa-modal');
        return;
      }
      if (target.closest('[data-pwa-install]')) {
        if (typeof e.preventDefault === 'function') e.preventDefault();
        fxPwaInstallClick();
      }
    });
  }
  fxPwaSyncUI();
}
function fxHandle401(res, data) {
  if (res && res.status === 401 && data && data.authRequired && typeof showLoginOverlay === 'function') {
    showLoginOverlay();
  }
}
function fxStatusLabel(s) {
  return ({ queued: '排队中', running: '缓存中', done: '已缓存', error: '失败', canceled: '已取消' })[s] || s || '';
}
function fxTimeHM(ts) {
  try {
    const d = new Date(Number(ts) * 1000);
    return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
  } catch (e) { return ''; }
}
function fxDateStr(ts) {
  try {
    const d = new Date(Number(ts) * 1000);
    const m = d.getMonth() + 1, day = d.getDate();
    const wd = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'][d.getDay()];
    return `${m}月${day}日 ${wd}`;
  } catch (e) { return ''; }
}
function fxBytes(n) {
  n = Number(n || 0);
  if (n <= 0) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return n.toFixed(i ? 1 : 0) + ' ' + u[i];
}

// ================= FEATURE TOGGLES (功能开关) =================
const FX_FEATURE_NAV = [['/#/drama', 'drama'], ['/#/vip', 'vip'], ['/#/live', 'live'], ['/#/quark', 'quark'], ['/#/favorites', 'favorites'], ['/#/follows', 'follows']];

function fxFeatureOn(key) {
  const f = FX.features;
  if (!f) return true;
  if (key === 'ai') return f.ai !== false;
  if (key.indexOf('ai') === 0 && f.ai === false) return false;
  const defs = FX.featureDefs || [];
  const def = defs.find((d) => d.key === key);
  if (def && def.parent && f[def.parent] === false) return false;
  return f[key] !== false;
}

function fxFeatureLabel(key) {
  const def = (FX.featureDefs || []).find((d) => d.key === key);
  return (def && def.label) || key;
}

function fxAccountButtonHTML() {
  const a = FX.auth;
  if (!a || !a.hasPassword || !a.authenticated || !a.username) return '';
  const admin = !!a.isAdmin;
  const initial = String(a.username).slice(0, 1).toUpperCase();
  return `<button type="button" class="fx-account-btn" id="fx-account-btn" data-fx-account aria-label="账号菜单：${esc(a.username)}" title="账号与退出登录"><span class="fx-account-avatar" aria-hidden="true">${esc(initial)}</span><span class="fx-account-name">${esc(a.username)}</span><span class="fx-role-tag ${admin ? 'admin' : ''}">${admin ? '管理员' : '普通用户'}</span></button>`;
}

function fxHeaderHTMLWrap(active) {
  let h = FX_ORIG.headerHTML(active);
  FX_FEATURE_NAV.forEach(([href, key]) => {
    if (fxFeatureOn(key)) return;
    const escHref = href.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    h = h.replace(new RegExp('<a href="' + escHref + '"[^>]*>[\\s\\S]*?</a>\\s*', 'g'), '');
  });
  if (!fxIsAdminUser()) {
    h = h.replace(/<a href="\/#\/monitor"[\s\S]*?<\/a>\s*/g, '');
    h = h.replace(/<a href="\/admin"[\s\S]*?<\/a>\s*/g, '');
  }
  const account = fxAccountButtonHTML();
  const pwa = !fxPwaStandalone()
    ? '<button type="button" class="btn small pwa-install-btn" data-pwa-install aria-label="安装 QQTV 到主屏幕或桌面">安装<span class="pwa-long"> App</span></button>'
    : '';
  if (account || pwa) h = h.replace('</nav>', '</nav>' + account + pwa);
  return h;
}

async function fxLoadFeatures() {
  const res = await api('/api/features');
  if (res && !res.error && res.features) {
    FX.features = res.features;
    if (res.defs) FX.featureDefs = res.defs;
    fxApplyFeatureUI();
    return true;
  }
  return false;
}

function fxApplyFeatureUI() {
  if (typeof appEl === 'undefined' || !appEl) return;
  appEl.querySelectorAll('.topbar .nav a').forEach((a) => {
    const href = a.getAttribute('href') || '';
    FX_FEATURE_NAV.forEach(([h, key]) => { if (href === h) a.hidden = !fxFeatureOn(key); });
  });
  const insBox = document.getElementById('fx-ai-insight-box');
  if (insBox && !(fxFeatureOn('ai') && fxFeatureOn('aiInsight'))) insBox.remove();
}

function fxFeatureOffPage(key, title) {
  const label = fxFeatureLabel(key) || title || key;
  closePlayerIfOpen();
  window.scrollTo(0, 0);
  const admin = fxIsAdminUser();
  appEl.innerHTML = headerHTML('') + `<main class="wrap">
    <div class="panel fx-off-panel">
      <div class="fx-off-ico" aria-hidden="true"><i></i><i></i></div>
      <h2>「${esc(label)}」已关闭</h2>
      <p class="help">该功能已在「设置 → 功能开关」中关闭。${admin ? '管理员可随时重新开启，数据不会丢失。' : '请联系管理员重新开启，数据不会丢失。'}</p>
      <div class="row-btns"><a class="btn primary" href="/#/">返回首页</a>${admin ? '<a class="btn" href="/admin">前往设置</a>' : ''}</div>
    </div>
  </main>`;
}

// ================= AUTH / LOGIN OVERLAY =================
function fxIsAdminUser() {
  const a = FX.auth;
  if (!a) return true;
  if (!a.hasPassword) return true;
  if (a.enabled === false) return true;
  return !!a.isAdmin;
}
window.fxIsAdminUser = fxIsAdminUser;

function fxSetAuthBlocked(blocked) {
  try { window.fxAuthBlocked = !!blocked; } catch (e) {}
}

function fxResetPersonalState() {
  try {
    if (typeof S !== 'undefined' && S) {
      S.catalog = []; S.history = []; S.hot = []; S.search = null; S.title = null; S.compare = null;
      S.aiCfg = null; S.aiUsage = null; S.tasks = null; S.xptx = null; S.hotCategoryOrder = null;
      S._homeCfgLoaded = false; S.detailSel = null; S.detailEpPage = null; S.autoOpenQuery = '';
    }
  } catch (e) {}
  FX.follows = []; FX.followItems = []; FX.favItems = []; FX.favLiveItems = [];
  FX.livePrefs = { favorites: [], recent: [] }; FX.live = null; FX.liveHealth = [];
  FX.adminData = {}; FX.quark = null; FX.drama = null; FX.aiInsight = {};
}

function fxLockForAuth() {
  fxSetAuthBlocked(true);
  try { if (typeof fxStopLivePlayback === 'function') fxStopLivePlayback(); } catch (e) {}
  try { if (typeof fxMonitorStop === 'function') fxMonitorStop(); } catch (e) {}
  try { if (typeof fxQuarkStopQR === 'function') fxQuarkStopQR(); } catch (e) {}
  try { if (typeof closePlayerIfOpen === 'function') closePlayerIfOpen(); } catch (e) {}
  try { if (typeof cancelSearch === 'function') cancelSearch(); } catch (e) {}
  try { if (typeof hideSug === 'function') hideSug(); } catch (e) {}
  try { FX.tvActive = false; } catch (e) {}
  if (typeof appEl !== 'undefined' && appEl) appEl.innerHTML = '';
  if (typeof playerRoot !== 'undefined' && playerRoot) playerRoot.innerHTML = '';
  try {
    if (document.querySelectorAll) {
      document.querySelectorAll('.fx-overlay:not(#fx-auth-overlay)').forEach((el) => { try { el.remove(); } catch (e) {} });
    }
  } catch (e) {}
  try { if (document.body && document.body.classList) document.body.classList.add('fx-auth-locked'); } catch (e) {}
}

function fxUnlockForAuth() {
  fxSetAuthBlocked(false);
  try { if (document.body && document.body.classList) document.body.classList.remove('fx-auth-locked'); } catch (e) {}
}

function fxMigrateAdminLocalScope(scope) {
  if (!scope) return;
  const keys = ['qqtv_prefs', 'qqtv_search_history', 'qqtv_auto_pipe', 'qqtv_last_episode', 'qqtv_skip_learn', 'qqtv_tv'];
  const marker = 'qqtv_scope_migrated::' + scope;
  keys.forEach((k) => {
    try {
      const old = localStorage.getItem(k);
      const next = k + '::' + scope;
      if (old !== null && localStorage.getItem(next) === null) localStorage.setItem(next, old);
    } catch (e) {}
  });
  try { localStorage.setItem(marker, '1'); } catch (e) {}
}

function fxApplySyncDevice(st) {
  const scope = st && st.authenticated && st.syncDeviceId ? st.syncDeviceId : '';
  if (scope && st && st.isAdmin) {
    let migrated = false;
    try { migrated = localStorage.getItem('qqtv_scope_migrated::' + scope) === '1'; } catch (e) {}
    if (!migrated) fxMigrateAdminLocalScope(scope);
  }
  if (typeof setQQTVStorageScope === 'function') setQQTVStorageScope(scope);
  if (typeof applyReadingPrefs === 'function') { try { applyReadingPrefs(); } catch (e) {} }
  if (!scope) return false;
  if (S.deviceId === scope) return false;
  S.deviceId = scope;
  try { localStorage.setItem('qqtv_device', S.deviceId); } catch (e) {}
  return true;
}

async function fxEnsureAppBootData() {
  try { await fxLoadFeatures(); } catch (e) {}
}

async function fxEnterApp() {
  fxUnlockForAuth();
  await fxEnsureAppBootData();
  try { route(); } catch (e) {}
  try { fxAfterRoute(); } catch (e) {}
}

async function fxLogoutToAuth() {
  fxCloseModal('fx-account-modal');
  FX.auth = null;
  FX.adminData = {};
  if (typeof setQQTVStorageScope === 'function') setQQTVStorageScope('');
  if (typeof applyReadingPrefs === 'function') { try { applyReadingPrefs(); } catch (e) {} }
  fxResetPersonalState();
  fxLockForAuth();
  await showLoginOverlay();
}

let fxAuthOpening = false;
async function showLoginOverlay() {
  if (document.getElementById('fx-auth-overlay')) return;
  if (fxAuthOpening) return;
  fxAuthOpening = true;
  let st = null;
  try { st = await api('/api/auth/status'); } catch (e) {}
  fxAuthOpening = false;
  if (!st || st.error) {
    toast((st && st.error) || '无法读取登录状态，请检查网络后重试', 3500);
    return;
  }
  FX.auth = st;
  // A fresh NAS may protect APIs before it has a password. Status, not a
  // failed ordinary login, determines whether to use the public setup endpoint.
  const hasPw = !!st.hasPassword;
  if (hasPw && (!st.enabled || st.authenticated)) return;
  fxLockForAuth();
  fxResetPersonalState();
  const wrap = document.createElement('div');
  wrap.id = 'fx-auth-overlay';
  wrap.className = 'fx-overlay fx-auth-screen';
  wrap.innerHTML = `<form class="fx-modal fx-auth-card" id="fx-auth-form" autocomplete="off">
    <div class="fx-auth-brand"><span class="brand-mark"></span><span>QQTV</span></div>
    <h3>${hasPw ? '登录后继续' : '创建管理员账号'}</h3>
    <p class="fx-sub">${hasPw ? '请输入用户名和密码。登录一次永久有效，无需重复输入；收藏、追更、观看记录、自建列表与夸克网盘登录会在同一账号下多端同步，各账号数据互相隔离。' : '首次初始化：请自行设置管理员用户名和密码（至少 4 位）。用户名不会默认填写；之后可在「设置 → 用户管理」创建普通用户或更多管理员。'}</p>
    <div class="field"><label for="fx-auth-user">用户名</label><input class="input" id="fx-auth-user" placeholder="${hasPw ? '请输入用户名' : '请输入管理员用户名（例如 admin）'}" autocomplete="username" autocapitalize="off" spellcheck="false" required></div>
    <div class="field"><label for="fx-auth-pass">${hasPw ? '密码' : '设置密码'}</label><input class="input" id="fx-auth-pass" type="password" autocomplete="${hasPw ? 'current-password' : 'new-password'}" required></div>
    ${hasPw ? '' : `<div class="field"><label for="fx-auth-pass2">确认密码</label><input class="input" id="fx-auth-pass2" type="password" autocomplete="new-password" required></div>`}
    <div class="status-box bad" id="fx-auth-err" style="display:none"></div>
    <div class="row-btns"><button class="btn primary big" type="submit" id="fx-auth-submit">${hasPw ? '登录' : '设置并登录'}</button></div>
    <p class="fx-sub fx-mt">多用户模式下访问控制保持开启。普通用户忘记密码请联系管理员重置；管理员忘记密码可在 NAS 上停止 QQTV 后编辑 <code>store.json</code> 中 <code>settings.security.users</code> 后重启。</p>
  </form>`;
  document.body.appendChild(wrap);
  const form = wrap.querySelector('#fx-auth-form');
  const errEl = wrap.querySelector('#fx-auth-err');
  const btn = wrap.querySelector('#fx-auth-submit');
  const userEl = wrap.querySelector('#fx-auth-user');
  const passEl = wrap.querySelector('#fx-auth-pass');
  const showErr = (m) => { if (!errEl) return; errEl.style.display = 'block'; errEl.textContent = m; };
  setTimeout(() => {
    const uVal = userEl ? String(userEl.value || '').trim() : '';
    const p = uVal ? passEl : (userEl || (hasPw ? passEl : wrap.querySelector('#fx-auth-pass2')));
    if (p && p.focus) p.focus();
  }, 60);
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    if (btn.disabled) return;
    const username = String((userEl && userEl.value) || '').trim();
    const password = String((passEl && passEl.value) || '');
    if (!username) { showErr('请输入用户名'); if (userEl && userEl.focus) userEl.focus(); return; }
    if (password.length < 4) { showErr('密码至少 4 位'); return; }
    if (!hasPw) {
      const pw2 = String(((wrap.querySelector('#fx-auth-pass2') || {}).value) || '');
      if (pw2 !== password) { showErr('两次输入的密码不一致'); return; }
    }
    btn.disabled = true;
    errEl.style.display = 'none';
    const res = await api(hasPw ? '/api/auth/login' : '/api/auth/setup', { method: 'POST', body: { username, password } });
    btn.disabled = false;
    if (!res || res.error) { showErr((res && res.error) || '操作失败'); return; }
    const st2 = await api('/api/auth/status');
    if (!st2 || st2.error) { showErr((st2 && st2.error) || '无法确认登录状态，请重试'); return; }
    if (!st2.hasPassword) {
      wrap.remove();
      await showLoginOverlay();
      return;
    }
    if (st2.enabled && !st2.authenticated) { showErr('登录会话未生效，请检查浏览器 Cookie 设置'); return; }
    FX.auth = st2;
    fxApplySyncDevice(FX.auth);
    wrap.remove();
    toast(hasPw ? '已登录' : '管理员账号已创建并登录', 2200);
    await fxEnterApp();
  };
}

async function fxBootAuth(mode) {
  fxSetAuthBlocked(true);
  const st = await api('/api/auth/status');
  if (!st || st.error) return;
  FX.auth = st;
  if (!st.hasPassword || (st.enabled && !st.authenticated)) { await showLoginOverlay(); return; }
  fxApplySyncDevice(st);
  await fxEnterApp();
  if (mode === 'boot') {
    try { fxEnsurePlaybackCfg(); } catch (e) {}
  }
}

function fxAccountModalHTML(a) {
  a = a || {};
  const admin = !!a.isAdmin;
  const name = String(a.username || '');
  const initial = name ? name.slice(0, 1).toUpperCase() : '?';
  return `<h3>账号设置</h3>
    <div class="fx-account-head"><div class="fx-account-avatar" aria-hidden="true">${esc(initial)}</div><div class="fx-account-info"><b>${esc(name)}</b><span class="tag ${admin ? 'rec' : 'ok'}">${admin ? '管理员' : '普通用户'}</span><div class="fx-sub">${admin ? '管理员可使用全部功能，并管理用户、源站、设置、监控与缓存下载。' : '可使用搜索、播放、收藏、追更、历史、自建列表、直播与个人夸克网盘；设置、监控、缓存下载和用户管理仅管理员可用。'}</div></div></div>
    <h3 style="margin-top:14px">修改我的密码</h3>
    <form id="fx-account-pw-form" autocomplete="off">
      <div class="field"><label for="fx-account-old">原密码</label><input class="input" id="fx-account-old" type="password" autocomplete="current-password"></div>
      <div class="fx-two">
        <div class="field"><label for="fx-account-new">新密码（至少 4 位）</label><input class="input" id="fx-account-new" type="password" autocomplete="new-password"></div>
        <div class="field"><label for="fx-account-new2">确认新密码</label><input class="input" id="fx-account-new2" type="password" autocomplete="new-password"></div>
      </div>
      <div class="status-box bad" id="fx-account-pw-err" style="display:none"></div>
      <div class="row-btns"><button class="btn primary" type="submit" id="fx-account-pw-save">保存新密码</button><button class="btn danger" type="button" id="fx-account-logout">退出登录</button></div>
    </form>
    <p class="fx-sub fx-mt">登录凭据保存在 HttpOnly Cookie 中。修改密码后当前浏览器会自动续期，其他设备上的该账号需要重新登录；退出后需重新输入用户名和密码。</p>`;
}

function fxOpenAccountModal() {
  const wrap = fxModal('fx-account-modal', fxAccountModalHTML(FX.auth));
  if (!wrap) return;
  const q = (sel) => { try { return wrap.querySelector(sel); } catch (e) { return null; } };
  const form = q('#fx-account-pw-form');
  const errEl = q('#fx-account-pw-err');
  const saveBtn = q('#fx-account-pw-save');
  const showErr = (m) => { if (!errEl) return; errEl.style.display = 'block'; errEl.textContent = m; };
  if (form) form.onsubmit = async (ev) => {
    ev.preventDefault();
    if (saveBtn && saveBtn.disabled) return;
    const oldPw = String((q('#fx-account-old') || {}).value || '');
    const newPw = String((q('#fx-account-new') || {}).value || '');
    const newPw2 = String((q('#fx-account-new2') || {}).value || '');
    if (!oldPw) { showErr('请输入原密码'); return; }
    if (newPw.length < 4) { showErr('新密码至少 4 位'); return; }
    if (newPw !== newPw2) { showErr('两次输入的新密码不一致'); return; }
    if (saveBtn) saveBtn.disabled = true;
    if (errEl) errEl.style.display = 'none';
    const res = await api('/api/auth/password', { method: 'POST', body: { oldPassword: oldPw, newPassword: newPw } });
    if (saveBtn) saveBtn.disabled = false;
    if (!res || res.error) { showErr((res && res.error) || '修改失败'); return; }
    fxCloseModal('fx-account-modal');
    toast('密码已修改，当前登录保持有效', 2400);
  };
  const outBtn = q('#fx-account-logout');
  if (outBtn) outBtn.onclick = async () => {
    outBtn.disabled = true;
    const res = await api('/api/auth/logout', { method: 'POST', body: {} });
    outBtn.disabled = false;
    if (res && res.error) { showErr('退出失败：' + res.error); return; }
    FX.auth = null;
    await fxLogoutToAuth();
  };
}

if (typeof document !== 'undefined' && document.addEventListener) {
  document.addEventListener('click', (e) => {
    const target = e.target && e.target.closest ? e.target.closest('[data-fx-account]') : null;
    if (!target) return;
    if (e.preventDefault) e.preventDefault();
    fxOpenAccountModal();
  });
}

// ================= PROGRESSIVE SEARCH (SSE) =================
const FX_SEARCH_TOTAL_MS = 60000; // Longer than the server's 45s work budget.
const FX_SEARCH_IDLE_MS = 20000;
async function fxRunSearch(query, opts) {
  query = String(query || '').trim();
  const run = beginSearch(query);
  if (!isCurrentSearch(run)) return;
  if (!fxFeatureOn('searchStream')) {
    if (await loadSearchResults(run) && opts && opts.auto && isCurrentSearch(run)) {
      await autoOpenSearchTop(query, run);
    }
    return;
  }
  const scope = requestScope(run.controller.signal, FX_SEARCH_TOTAL_MS);
  let idleTimer = null;
  let reader = null;
  let completed = false;
  let needsFallback = false;
  let lastRender = 0;
  const resetIdle = () => {
    clearTimeout(idleTimer);
    idleTimer = setTimeout(() => scope.controller.abort(), FX_SEARCH_IDLE_MS);
  };
  const apply = (payload, final) => {
    if (!isCurrentSearch(run) || scope.controller.signal.aborted) return;
    S.search = Object.assign({}, payload, { query, partial: !final, loading: !final, loaded: final });
    const now = performance.now();
    if (final || now - lastRender > 150) { lastRender = now; renderSearchPage(); }
  };
  try {
    resetIdle();
    const res = await fetch('/api/search/stream?q=' + encodeURIComponent(query), {
      headers: { Accept: 'text/event-stream' }, cache: 'no-store', signal: scope.controller.signal,
    });
    if (!isCurrentSearch(run)) return;
    if (scope.controller.signal.aborted) throw new Error('搜索连接超时');
    resetIdle();
    if (res.status === 401) {
      const d = await res.json().catch(() => ({}));
      if (!isCurrentSearch(run)) return;
      if (scope.controller.signal.aborted) throw new Error('搜索连接超时');
      fxHandle401(res, d);
      S.search = { loading: false, query, loaded: true, error: d.error || '需要登录后访问' };
      renderSearchPage();
      return;
    }
    const ct = res.headers.get('content-type') || '';
    if (!res.ok || !res.body || ct.indexOf('text/event-stream') < 0) throw new Error('HTTP ' + res.status);
    reader = res.body.getReader();
    const dec = new TextDecoder();
    let buf = '';
    while (!completed) {
      const chunk = await reader.read();
      if (!isCurrentSearch(run)) return;
      if (scope.controller.signal.aborted) throw new Error('搜索连接超时');
      if (chunk.done) break;
      resetIdle();
      buf = (buf + dec.decode(chunk.value, { stream: true })).replace(/\r\n/g, '\n');
      let idx;
      while (!completed && (idx = buf.indexOf('\n\n')) >= 0) {
        const block = buf.slice(0, idx);
        buf = buf.slice(idx + 2);
        let ev = 'message';
        const dataLines = [];
        block.split('\n').forEach((ln) => {
          if (ln.indexOf('event:') === 0) ev = ln.slice(6).trim();
          else if (ln.indexOf('data:') === 0) dataLines.push(ln.slice(5).trim());
        });
        if (!dataLines.length) continue;
        let payload = null;
        try { payload = JSON.parse(dataLines.join('\n')); } catch (e) {}
        if (!payload || typeof payload !== 'object') continue;
        if (!isCurrentSearch(run)) return;
        if (ev === 'error' || payload.error) throw new Error(payload.error || '搜索失败');
        completed = ev === 'done' || payload.partial === false;
        apply(payload, completed);
      }
    }
    if (!isCurrentSearch(run)) return;
    // A progress frame followed by EOF is not a successful final result.
    if (!completed) throw new Error('搜索连接中断');
  } catch (e) {
    if (!isCurrentSearch(run)) return;
    needsFallback = true;
  } finally {
    clearTimeout(idleTimer);
    scope.cleanup();
    scope.controller.abort();
    if (reader) {
      reader.cancel().catch(() => {});
      reader.releaseLock();
    }
  }
  // Stream deadlines only cancel the stream; the same run owns its JSON fallback.
  if (needsFallback && !(await loadSearchResults(run))) return;
  if (opts && opts.auto && isCurrentSearch(run) && S.search && !S.search.error && !S.search.loading) {
    await autoOpenSearchTop(query, run);
  }
}

function fxRenderSearchPage() {
  const meta = $('#sr-meta');
  const box = $('#search-results');
  if (!box) return;
  const r = S.search;
  if (typeof renderSearchTaskBar === 'function') renderSearchTaskBar();
  if (!r || !r.query) { if (meta) meta.innerHTML = ''; box.innerHTML = ''; return; }
  const groups = r.groups || [];
  if (r.loading && !groups.length) {
    meta.innerHTML = '';
    box.innerHTML = `<div class="loading"><span class="spinner"></span> 正在并行检索“${esc(r.query)}”…${r.total ? `（${r.done || 0}/${r.total} 个源站）` : ''}</div><div class="sr-loading-actions"><button type="button" class="btn small danger" data-sr-stop="all"><span class="ico-stop" aria-hidden="true"></span>停止搜索</button></div>`;
    return;
  }
  if (r.error) {
    meta.innerHTML = '';
    box.innerHTML = `<div class="panel sr-idle"><div class="sr-warn">${esc(r.error)}</div><div class="help">${fxIsAdminUser() ? '请确认已在 <a href="/admin">设置</a> 中添加 XPTX 资源，并检查关键词或稍后重试。' : '请联系管理员在设置中添加 XPTX 资源，或稍后重试。'}</div></div>`;
    return;
  }
  const metaBits = [
    `关键词“${esc(r.query)}”`,
    r.resolvedQuery ? `已匹配“${esc(r.resolvedQuery)}”` : '',
    `${groups.length} 组影片`,
    `${r.resultsTotal || 0} 条结果`,
    `${r.sitesQueried || 0} 个源站（成功 ${r.sitesOk || 0} / 失败 ${r.sitesFailed || 0}）`,
    `${r.tookMs || 0} ms`,
  ].filter(Boolean);
  if (r.cached) metaBits.push('命中缓存');
  if (r.loading) metaBits.push(`搜索中 ${r.done || 0}/${r.total || 0} 站`);
  if (r.adultFiltered) metaBits.push(`已过滤成人站 ${r.adultFiltered} 个`);
  if (r.sitesSkipped) metaBits.push(`跳过近期故障站 ${r.sitesSkipped} 个`);
  if (r.stopped) metaBits.push('已停止搜索');
  meta.innerHTML = metaBits.map((x) => `<span>${x}</span>`).join('<i>·</i>');
  let progress = '';
  if (r.loading) {
    const p = Math.max(0, Math.min(100, Number(r.percent) || 0));
    progress = `<div class="fx-search-progress"><div class="score-bar"><i style="width:${p}%"></i></div><div class="fx-search-progress-row"><span>渐进搜索中：已完成 ${r.done || 0} / ${r.total || 0} 个源站，结果会陆续出现</span><button type="button" class="btn small danger" data-sr-stop="all"><span class="ico-stop" aria-hidden="true"></span>停止搜索</button></div></div>`;
  } else if (r.stopped) {
    progress = `<div class="sr-stopped"><span>已停止搜索${groups.length ? `，已保留 ${groups.length} 组结果` : '，暂未获得结果'}</span><button type="button" class="btn small" data-sr-retry>重新搜索</button></div>`;
  }
  const failed = (r.siteResults || []).filter((s) => !s.ok);
  const statuses = failed.length ? `<details class="sr-failed"><summary>${failed.length} 个源站失败 / 无结果，点击查看</summary><div class="sr-failed-list">${failed.map((s) => `<span class="sr-chip bad" title="${esc(s.error || '')}">${esc(s.siteName)}${s.siteType === 3 ? ' · JS' : ''}${s.error ? '：' + esc(s.error) : '：无结果'}</span>`).join('')}</div></details>` : '';
  const jsWarn = r.jsRuntime === false ? `<div class="sr-warn">未检测到 Node.js 运行时，type 3 JS 扩展源本次可能全部失败。</div>` : '';
  if (!groups.length) {
    box.innerHTML = r.loading ? `<div class="loading"><span class="spinner"></span> 已检索 ${r.done || 0}/${r.total || 0} 站，暂未发现“${esc(r.query)}”…</div><div class="sr-loading-actions"><button type="button" class="btn small danger" data-sr-stop="all"><span class="ico-stop" aria-hidden="true"></span>停止搜索</button></div>` : (r.stopped ? `<div class="panel sr-idle">${progress}${statuses}${jsWarn}</div>` : `<div class="panel sr-idle"><div class="empty" style="padding:18px 0">没有找到匹配“${esc(r.query)}”的影片</div>${statuses}${jsWarn}</div>`);
    return;
  }
  box.innerHTML = `${progress}${statuses}${jsWarn}<div class="sr-groups">${groups.map((g, gi) => searchGroupHTML(g, gi)).join('')}</div>`;
}

function fxRenderHomeExtras() {
  FX_ORIG.renderHomeExtras();
  if (fxFeatureOn('follows')) fxRefreshFollowBadge();
}


function fxAfterRoute() {
  if (typeof scrollActiveNavToCenter === 'function') { try { scrollActiveNavToCenter(); } catch (e) {} }
  if (typeof fxDramaRouteId === 'function' && fxDramaRouteId() === null && FX.drama) {
    FX.drama.listReq = (FX.drama.listReq || 0) + 1;
    FX.drama.detailReq = (FX.drama.detailReq || 0) + 1;
    FX.drama.loading = false; FX.drama.loadingMore = false; FX.drama.detailLoading = false; FX.drama.playing = '';
  }
  if (typeof fxCtxCloseMenu === 'function') fxCtxCloseMenu(false);
  if (location.hash !== '#/quark' && typeof fxQuarkStopQR === 'function') fxQuarkStopQR();
  if (location.hash !== '#/vip' && FX.vip && FX.vip.embed && typeof fxVipCloseEmbed === 'function') fxVipCloseEmbed();
  if (location.hash !== '#/monitor') fxMonitorStop();
  // Leaving TV page stops its long-poll loop.
  if (FX.tvActive && (location.hash !== '#/tv')) FX.tvActive = false;
  if (location.hash !== '#/live') {
    fxStopLivePlayback();
    FX.liveLoadRequest = (FX.liveLoadRequest || 0) + 1;
    FX.liveGuideRequest = (FX.liveGuideRequest || 0) + 1;
    FX.liveProbeRequest = (FX.liveProbeRequest || 0) + 1;
    FX.livePrefsRequest = (FX.livePrefsRequest || 0) + 1;
    FX.liveEpgRequest = (FX.liveEpgRequest || 0) + 1;
    FX.liveProbeBusy = false;
    FX.livePrefsLoading = false;
    FX.liveGuide = null;
  }
  const badgeTimer = setTimeout(() => fxRefreshFollowBadge(), 350);
  if (FX._badgeTimer) clearTimeout(FX._badgeTimer);
  FX._badgeTimer = badgeTimer;
}

function fxApplyFollowBadge() {
  const items = FX.follows || [];
  const n = items.reduce((m, it) => m + (Number(it.unread) || 0), 0);
  const el = document.getElementById('nav-follow-badge');
  if (el) {
    if (n > 0) { el.hidden = false; el.textContent = n > 99 ? '99+' : String(n); }
    else { el.hidden = true; el.textContent = ''; }
  }
  const fEl = document.getElementById('fx-follows-count');
  if (fEl) fEl.textContent = `${items.length} 部追更中${n > 0 ? ` · ${n} 条未读更新` : ''}`;
}
async function fxRefreshFollowBadge(force) {
  if (!fxFeatureOn('follows')) {
    const el0 = document.getElementById('nav-follow-badge');
    if (el0) { el0.hidden = true; el0.textContent = ''; }
    return;
  }
  if (!force && FX._followsFetchedAt && Date.now() - FX._followsFetchedAt < 15000) {
    fxApplyFollowBadge();
    return;
  }
  const oldDevice = S.deviceId;
  const res = await api('/api/follows?deviceId=' + encodeURIComponent(S.deviceId));
  if (oldDevice !== S.deviceId) return;
  if (!res || res.error) return;
  FX.follows = res.items || [];
  FX._followsFetchedAt = Date.now();
  fxApplyFollowBadge();
}

// ================= DETAIL ENHANCEMENTS =================
function fxAutoCacheControlHTML(d) {
  if (!fxFeatureOn('follows') || !fxIsAdminUser()) return '';
  const on = !!(d && d.autoCache);
  return `<label class="fx-auto-cache" title="追更发现新集时自动缓存到本地"><input type="checkbox" id="fx-btn-autocache" ${on ? 'checked' : ''}><span>自动缓存更新</span></label>`;
}
function fxSubsRow(s) {
  return `<div class="fx-sub-row" data-sub-id="${esc(s.id)}">
    <span class="fx-sub-label">${esc(s.label || '字幕')}${s.lang ? ` <small>${esc(s.lang)}</small>` : ''}${s.external ? ' <span class="tag">外链</span>' : ''}</span>
    <button class="btn small danger" data-fx-sub-del="${esc(s.id)}">删除</button>
  </div>`;
}

function fxEnhanceDetail() {
  const d = S.title;
  if (!d || !d.title) return;
  const t = d.title;
  const id = t.id;
  const info = appEl.querySelector('.detail-info');
  if (!info) return;
  const meta = d.meta;
  const subs = d.subtitles || [];

  // Meta info line (rating / genres / regions / original title).
  let metaLine = '';
  const bits = [];
  if (t.originalTitle) bits.push(`<span class="fx-orig">原名：${esc(t.originalTitle)}</span>`);
  if (meta && meta.tmdbId) bits.push(`<span class="tag ok">TMDB ${meta.mediaType === 'tv' ? '剧集' : '电影'} ${meta.tmdbId}</span>`);
  if (meta && meta.releaseDate) bits.push(`<span class="fx-orig">上映：${esc(meta.releaseDate)}</span>`);
  if (d.enrichPending) bits.push('<span class="fx-orig fx-pending">正在刮削元数据…</span>');
  if (bits.length) metaLine = `<div class="fx-meta-line">${bits.join('')}</div>`;
  const metaTags = [];
  if (t.rating > 0) metaTags.push(`<span class="tag fx-rating">★ ${Number(t.rating).toFixed(1)}</span>`);
  (t.genres || []).forEach((g) => metaTags.push(`<span class="tag">${esc(g)}</span>`));
  (t.regions || []).forEach((r) => metaTags.push(`<span class="tag">${esc(r)}</span>`));
  if (meta && meta.votes > 0) metaTags.push(`<span class="fx-orig">${fmtNum(meta.votes)} 人评分</span>`);
  let metaTagsHTML = metaTags.length ? `<div class="meta fx-meta-tags">${metaTags.join('')}</div>` : '';

  const actions = info.querySelector('.actions');
  let extra = info.querySelector('#fx-detail-extra');
  if (!extra) {
    extra = document.createElement('div');
    extra.id = 'fx-detail-extra';
    extra.className = 'fx-extra';
    if (actions && actions.parentNode) actions.parentNode.insertBefore(extra, actions.nextSibling);
    else info.appendChild(extra);
  }
  if (actions) {
    let row = info.querySelector('.fx-action-row');
    if (!row) {
      row = document.createElement('div');
      row.className = 'fx-action-row';
      actions.parentNode.insertBefore(row, actions.nextSibling);
    }
    const rowParts = [];
    if (fxFeatureOn('favorites')) rowParts.push(`<button class="btn small ${d.favorite ? 'primary' : ''}" id="fx-btn-fav">${d.favorite ? '已收藏' : '收藏'}</button>`);
    if (fxFeatureOn('follows')) rowParts.push(`<button class="btn small ${d.following ? 'primary' : ''}" id="fx-btn-follow">${d.following ? '已追更' : '追更'}</button>`);
    if (fxFeatureOn('follows')) rowParts.push(fxAutoCacheControlHTML(d));
    if (fxFeatureOn('cast')) rowParts.push('<button class="btn small" id="fx-btn-cast">投屏到电视</button>');
    if (fxFeatureOn('downloads') && fxIsAdminUser()) rowParts.push('<button class="btn small" id="fx-btn-dl" title="缓存剧集到 NAS 本地">缓存</button>');
    if (fxFeatureOn('ai') && fxFeatureOn('aiInsight')) rowParts.push('<button class="btn small fx-ai-btn" id="fx-btn-ai-insight">✦ AI 看点</button>');
    if (fxFeatureOn('ai') && fxFeatureOn('aiRecommend')) rowParts.push('<button class="btn small fx-ai-btn" id="fx-btn-ai-rec">✦ AI 推荐</button>');
    rowParts.push('<span class="fx-inline-note" id="fx-action-note"></span>');
    row.innerHTML = rowParts.join('\n      ');
  }
  const showSubs = fxFeatureOn('subtitles');
  const showDm = fxFeatureOn('danmaku');
  const subRows = subs.length ? subs.map(fxSubsRow).join('') : '<div class="fx-sub-empty">还没有外挂字幕，可上传 .srt / .vtt / .ass 或填写外链字幕地址。</div>';
  let subBoxHTML = '';
  if (showSubs || showDm) {
    const subPart = showSubs ? `
      <div class="fx-sub-list">${subRows}</div>
      <div class="fx-sub-form">
        <div class="fx-sub-line">
          <input type="file" id="fx-sub-file" accept=".srt,.vtt,.ass,.ssa" class="fx-file">
          <input class="input fx-sub-input" id="fx-sub-label" placeholder="字幕标签（可选）" maxlength="50">
          <button class="btn small primary" id="fx-sub-upload">上传字幕</button>
        </div>
        <div class="fx-sub-line">
          <input class="input fx-sub-input" id="fx-sub-url" placeholder="或填写字幕外链（http:// 或 https://）">
          <button class="btn small" id="fx-sub-url-add">添加外链字幕</button>
        </div>
      </div>` : '';
    const dmPart = showDm ? `
      <div class="fx-sub-form">
        <div class="fx-sub-line">
          <input class="input fx-sub-input" id="fx-dm-url" placeholder="弹幕 XML/JSON 地址，或粘贴到下方批量导入（B 站 XML / JSON 数组）">
          <button class="btn small" id="fx-dm-url-fetch">拉取弹幕</button>
        </div>
        <textarea class="input fx-dm-text" id="fx-dm-text" rows="2" placeholder="也可直接粘贴弹幕 XML（&lt;d p=&quot;秒,模式,颜色,...&quot;&gt;文本&lt;/d&gt;）或 JSON 数组"></textarea>
        <div class="row-btns"><button class="btn small" id="fx-dm-save">保存粘贴的弹幕</button><button class="btn small" id="fx-dm-view">试看弹幕数量</button><span class="fx-inline-note" id="fx-dm-note"></span></div>
      </div>` : '';
    const summaryBits = [];
    if (showSubs) summaryBits.push(subs.length ? `字幕 ${subs.length} 条` : '未添加字幕');
    if (showDm) summaryBits.push('弹幕');
    subBoxHTML = `<details class="fx-sub-box" id="fx-sub-box">
      <summary>${showSubs && showDm ? '外挂字幕与弹幕' : (showSubs ? '外挂字幕' : '弹幕')} <span class="fx-sub-count">${summaryBits.join(' · ')}</span></summary>
      ${subPart}${dmPart}
    </details>`;
  }
  extra.innerHTML = `${metaLine}${metaTagsHTML}<div class="fx-ai-insight" id="fx-ai-insight-box" hidden></div>${subBoxHTML}`;
  const cachedIns = FX.aiInsight[id];
  if (cachedIns) {
    const insBox0 = $('#fx-ai-insight-box');
    if (insBox0) { insBox0.hidden = false; insBox0.innerHTML = fxAiInsightHTML(cachedIns); }
  }

  const reload = async () => {
    await loadDetail(id, { keepCompare: true, noAutoCompare: true, noRefresh: true });
  };
  const setNote = (m) => { const n = $('#fx-action-note'); if (n) n.textContent = m || ''; };
  const favBtn = $('#fx-btn-fav');
  if (favBtn) favBtn.onclick = async () => {
    favBtn.disabled = true;
    const res = d.favorite
      ? await api('/api/favorites/' + encodeURIComponent(id) + '?deviceId=' + encodeURIComponent(S.deviceId), { method: 'DELETE' })
      : await api('/api/favorites', { method: 'POST', body: { deviceId: S.deviceId, titleId: id } });
    favBtn.disabled = false;
    if (res.error) { toast('收藏失败：' + res.error, 3200); return; }
    d.favorite = !d.favorite;
    fxEnhanceDetail();
    toast(d.favorite ? '已加入收藏' : '已取消收藏', 1800);
    fxRefreshFollowBadge();
  };
  const folBtn = $('#fx-btn-follow');
  if (folBtn) folBtn.onclick = async () => {
    folBtn.disabled = true;
    const wasFollowing = !!d.following;
    const res = wasFollowing
      ? await api('/api/follows/' + encodeURIComponent(id) + '?deviceId=' + encodeURIComponent(S.deviceId), { method: 'DELETE' })
      : await api('/api/follows', { method: 'POST', body: { deviceId: S.deviceId, titleId: id, autoCache: true } });
    folBtn.disabled = false;
    if (res.error) { toast('追更操作失败：' + res.error, 3200); return; }
    if (wasFollowing) { d.following = false; d.autoCache = false; }
    else { d.following = true; d.autoCache = res.follow ? !!res.follow.autoCache : true; }
    fxEnhanceDetail();
    toast(d.following ? '已追更，可在「追更」页查看更新' : '已取消追更', 2200);
    fxRefreshFollowBadge(true);
  };
  const autoChk = $('#fx-btn-autocache');
  if (autoChk) autoChk.onchange = async () => {
    const want = !!autoChk.checked;
    autoChk.disabled = true;
    const res = await api('/api/follows', { method: 'POST', body: { deviceId: S.deviceId, titleId: id, autoCache: want } });
    autoChk.disabled = false;
    if (res.error) { autoChk.checked = !want; toast('设置自动缓存失败：' + res.error, 3200); return; }
    d.autoCache = want;
    if (res.follow) { d.following = true; d.autoCache = !!res.follow.autoCache; }
    else if (want) d.following = true;
    fxEnhanceDetail();
    toast(want ? '已开启自动缓存更新：追更发现新集会自动缓存到本地' : '已关闭自动缓存更新', 2400);
    fxRefreshFollowBadge(true);
  };
  const castBtn = $('#fx-btn-cast');
  if (castBtn) castBtn.onclick = () => fxOpenCastModal({});
  const dlBtn = $('#fx-btn-dl');
  if (dlBtn) dlBtn.onclick = () => {
    const sel = (typeof S !== 'undefined' && S.detailSel && S.detailSel.titleId === id) ? S.detailSel : null;
    fxOpenDownloadModal(sel ? { sourceId: sel.sourceId, episodeIndex: sel.index } : {});
  };
  const aiInsBtn = $('#fx-btn-ai-insight');
  if (aiInsBtn) aiInsBtn.onclick = () => fxShowAIInsight(id);
  const aiRecBtn = $('#fx-btn-ai-rec');
  if (aiRecBtn) aiRecBtn.onclick = () => fxOpenAIRecModal({ titleId: id });

  const subDel = (sid) => async (e) => {
    e.preventDefault();
    const res = await api('/api/subtitles/' + encodeURIComponent(sid) + '?titleId=' + encodeURIComponent(id), { method: 'DELETE' });
    if (res.error) { toast('删除字幕失败：' + res.error, 3000); return; }
    toast('已删除字幕');
    reload();
  };
  extra.querySelectorAll('[data-fx-sub-del]').forEach((b) => { b.onclick = subDel(b.dataset.fxSubDel); });
  const upBtn = $('#fx-sub-upload');
  if (upBtn) upBtn.onclick = async () => {
    const fi = $('#fx-sub-file');
    if (!fi || !fi.files || !fi.files[0]) { toast('请先选择字幕文件（.srt / .vtt / .ass）'); return; }
    const fd = new FormData();
    fd.append('titleId', id);
    fd.append('label', ($('#fx-sub-label').value || '').trim());
    fd.append('file', fi.files[0]);
    upBtn.disabled = true;
    try {
      const res = await fetch('/api/subtitles', { method: 'POST', body: fd });
      const data = await res.json().catch(() => ({}));
      fxHandle401(res, data);
      if (!res.ok || data.error) { toast('上传失败：' + (data.error || ('HTTP ' + res.status)), 3600); upBtn.disabled = false; return; }
      toast('字幕已上传', 1800);
      reload();
    } catch (err) { upBtn.disabled = false; toast('上传失败：' + ((err && err.message) || err), 3600); }
  };
  const urlAdd = $('#fx-sub-url-add');
  if (urlAdd) urlAdd.onclick = async () => {
    const u = ($('#fx-sub-url').value || '').trim();
    if (!/^https?:\/\//i.test(u)) { toast('字幕外链需以 http:// 或 https:// 开头'); return; }
    const res = await api('/api/subtitles', { method: 'POST', body: { titleId: id, url: u, label: ($('#fx-sub-label').value || '').trim() } });
    if (res.error) { toast('添加失败：' + res.error, 3200); return; }
    toast('已添加外链字幕', 1800);
    reload();
  };
  const dmFetch = $('#fx-dm-url-fetch');
  if (dmFetch) dmFetch.onclick = async () => {
    const u = ($('#fx-dm-url').value || '').trim();
    dmFetch.disabled = true;
    const res = await api('/api/danmaku', { method: 'POST', body: { titleId: id, url: u, fetch: !u } });
    dmFetch.disabled = false;
    const note = $('#fx-dm-note');
    if (res.error) { if (note) note.textContent = res.error; toast('拉取弹幕失败：' + res.error, 3400); return; }
    if (note) note.textContent = `已缓存 ${res.count || 0} 条弹幕`;
    toast(`已缓存 ${res.count || 0} 条弹幕`, 2200);
  };
  const dmSave = $('#fx-dm-save');
  if (dmSave) dmSave.onclick = async () => {
    const raw = ($('#fx-dm-text').value || '').trim();
    if (!raw) { toast('请先粘贴弹幕 XML 或 JSON'); return; }
    const isJson = raw[0] === '[' || raw[0] === '{';
    const body = { titleId: id };
    if (isJson) {
      try { const arr = JSON.parse(raw); body.items = Array.isArray(arr) ? arr : (arr.items || arr.danmaku || arr.data || []); }
      catch (e) { toast('弹幕 JSON 解析失败：' + e.message); return; }
    } else body.xml = raw;
    dmSave.disabled = true;
    const res = await api('/api/danmaku', { method: 'POST', body });
    dmSave.disabled = false;
    const note = $('#fx-dm-note');
    if (res.error) { if (note) note.textContent = res.error; toast('保存弹幕失败：' + res.error, 3400); return; }
    if (note) note.textContent = `已缓存 ${res.count || 0} 条弹幕`;
    toast(`已保存 ${res.count || 0} 条弹幕`, 2200);
  };
  const dmView = $('#fx-dm-view');
  if (dmView) dmView.onclick = async () => {
    const res = await api('/api/danmaku?titleId=' + encodeURIComponent(id));
    const note = $('#fx-dm-note');
    const n = (res && res.items && res.items.length) || 0;
    if (note) note.textContent = n ? `已缓存 ${n} 条弹幕${res.fetchedAt ? ' · ' + fmtRel(res.fetchedAt) : ''}` : '暂无缓存弹幕';
    toast(n ? `已有 ${n} 条弹幕缓存` : '暂无弹幕缓存', 2000);
  };

  // If meta enrichment just kicked off in background, refresh detail once.
  if (d.enrichPending && !S._fxEnrichWait) {
    S._fxEnrichWait = true;
    setTimeout(async () => {
      S._fxEnrichWait = false;
      if (!S.title || !S.title.title || S.title.title.id !== id || P.open) return;
      const r2 = await api('/api/titles/' + encodeURIComponent(id) + '?deviceId=' + encodeURIComponent(S.deviceId));
      if (r2 && !r2.error && S.title && S.title.title && S.title.title.id === id && !P.open) {
        const y = window.scrollY;
        S.title = r2;
        renderDetail();
        window.scrollTo(0, y);
      }
    }, 4200);
  }
}
function fxRenderDetailWrap() {
  FX_ORIG.renderDetail();
  try { fxEnhanceDetail(); } catch (e) { console.warn('fxEnhanceDetail', e); }
}

// ================= AI: INSIGHT / RECOMMEND / CHAT =================
function fxAiInsightHTML(res) {
  const chip = res.mode === 'ai' ? `AI${res.model ? ' · ' + res.model : ''}` : '本地简介';
  return `<div class="fx-ai-insight-inner">
    <span class="fx-ai-insight-label">✦ AI 看点 <small>${esc(chip)}</small></span>
    <span class="fx-ai-insight-text">${esc(res.text || '')}</span>
    ${res.note ? `<div class="fx-ai-note">${esc(res.note)}</div>` : ''}
  </div>`;
}

async function fxShowAIInsight(titleId) {
  if (!fxFeatureOn('ai') || !fxFeatureOn('aiInsight')) { toast('AI 看点已在功能开关中关闭', 2800); return; }
  const box = document.getElementById('fx-ai-insight-box');
  if (!box) return;
  box.hidden = false;
  box.innerHTML = `<div class="fx-ai-insight-inner"><span class="fx-ai-insight-label">✦ AI 看点</span><span class="fx-ai-insight-text"><span class="spinner"></span> 正在生成看点…</span></div>`;
  const res = await api('/api/ai/insight', { method: 'POST', body: { titleId } });
  if (!S.title || !S.title.title || S.title.title.id !== titleId) return;
  const box2 = document.getElementById('fx-ai-insight-box');
  if (!box2) return;
  if (!res || res.error) {
    const msg = ((res && res.error) || '请求失败') + (res && res.featureDisabled ? '（可在 设置 → 功能开关 中开启）' : '');
    box2.innerHTML = `<div class="fx-ai-insight-inner"><span class="fx-ai-insight-label">✦ AI 看点</span><span class="fx-ai-insight-text">${esc(msg)}</span></div>`;
    return;
  }
  FX.aiInsight[titleId] = res;
  box2.innerHTML = fxAiInsightHTML(res);
  const y = window.scrollY;
  window.scrollTo(0, y);
}

function fxAiTitleCard(t) {
  const id = t.id || t.titleId || '';
  const bits = [];
  if (t.year) bits.push(String(t.year));
  if (t.rating > 0) bits.push('★ ' + Number(t.rating).toFixed(1));
  if ((t.genres || []).length) bits.push((t.genres || []).slice(0, 2).join(' / '));
  bits.push((Number(t.sourceCount) || 0) + ' 个源');
  const poster = (typeof coverImgHTML === 'function' && t.poster) ? coverImgHTML(t.poster) : '';
  return `<button type="button" class="fx-ai-card" data-fx-ai-open="${esc(id)}">
    <div class="fx-ai-card-cover" style="${coverStyle(id || t.title || 'x')}">${poster}</div>
    <div class="fx-ai-card-main">
      <div class="fx-ai-card-title">${esc(t.title || id)}</div>
      <div class="fx-ai-card-sub">${esc(bits.join(' · '))}</div>
      ${t.reason ? `<div class="fx-ai-card-reason">${esc(t.reason)}</div>` : ''}
    </div>
  </button>`;
}

function fxAiOpenTitle(id, closeIds) {
  (closeIds || []).forEach((cid) => fxCloseModal(cid));
  if (!id) return;
  openTitleFromCard(id);
}

function fxOpenAIRecModal(ctx) {
  ctx = ctx || {};
  if (!fxFeatureOn('ai') || !fxFeatureOn('aiRecommend')) { toast('AI 推荐已在功能开关中关闭', 2800); return; }
  const titleId = ctx.titleId || '';
  const query = ctx.query || '';
  const t = S.title && S.title.title ? S.title.title : null;
  const titleName = t && t.title ? t.title : '';
  const wrap = fxModal('fx-ai-rec-modal', `<div class="fx-ai-rec">
    <div class="fx-ai-head">
      <div class="fx-ai-title"><span class="fx-ai-spark">✦</span> ${titleId ? `AI 相似推荐${titleName ? ' · 《' + esc(titleName) + '》' : ''}` : 'AI 推荐'}</div>
      <div class="fx-ai-head-btns"><button type="button" class="btn small" id="fx-ai-rec-close">关闭</button></div>
    </div>
    <div id="fx-ai-rec-body" class="fx-ai-rec-body"><div class="loading"><span class="spinner"></span> 正在为你挑选影片…</div></div>
  </div>`);
  const closeBtn = wrap.querySelector('#fx-ai-rec-close');
  if (closeBtn) closeBtn.onclick = () => wrap.remove();
  wrap.addEventListener('click', (e) => {
    const card = e.target.closest && e.target.closest('[data-fx-ai-open]');
    if (card) fxAiOpenTitle(card.dataset.fxAiOpen, ['fx-ai-rec-modal']);
    else if (e.target === wrap) wrap.remove();
  });
  fxLoadAIRec(titleId, query);
}

async function fxLoadAIRec(titleId, query) {
  const body = document.getElementById('fx-ai-rec-body');
  if (!body) return;
  const res = await api('/api/ai/recommend', { method: 'POST', body: { titleId: titleId || '', query: query || '', deviceId: S.deviceId } });
  if (!document.getElementById('fx-ai-rec-body')) return;
  if (!res || res.error) {
    const msg = ((res && res.error) || '网络错误') + (res && res.featureDisabled ? '（可在 设置 → 功能开关 中开启）' : '');
    body.innerHTML = `<div class="status-box bad">推荐失败：${esc(msg)}</div><div class="row-btns"><button type="button" class="btn small" id="fx-ai-rec-again">重试</button></div>`;
  } else {
    const items = res.items || [];
    const head = `<div class="fx-ai-rec-head">
        <div class="fx-ai-rec-answer">${esc(res.answer || '')}</div>
        <div class="fx-ai-meta">
          ${res.mode === 'ai' ? `<span class="fx-ai-chip ok">AI${res.model ? ' · ' + esc(res.model) : ''}</span>` : '<span class="fx-ai-chip">本地推荐</span>'}
          ${res.tokens && res.tokens.totalTokens ? `<span class="fx-ai-chip">${fmtNum(res.tokens.totalTokens)} tokens</span>` : ''}
        </div>
        ${res.note ? `<div class="fx-ai-note">${esc(res.note)}</div>` : ''}
      </div>`;
    const cards = items.length ? `<div class="fx-ai-cards">${items.map(fxAiTitleCard).join('')}</div>` : '<div class="empty" style="padding:18px 0">暂时没有可推荐的影片</div>';
    body.innerHTML = `${head}${cards}<div class="row-btns"><button type="button" class="btn small" id="fx-ai-rec-again">换一批 / 重试</button></div>`;
  }
  const again = document.getElementById('fx-ai-rec-again');
  if (again) again.onclick = () => {
    const b = document.getElementById('fx-ai-rec-body');
    if (b) b.innerHTML = `<div class="loading"><span class="spinner"></span> 正在重新挑选影片…</div>`;
    fxLoadAIRec(titleId, query);
  };
}

// ================= CAST (DLNA) =================
async function fxOpenCastModal(ctx) {
  if (!fxFeatureOn('cast')) { toast('DLNA 投屏已在功能开关中关闭', 2800); return; }
  ctx = ctx || {};
  const wrap = fxModal('fx-cast-modal', `<h3>投屏到电视（DLNA）</h3><div id="fx-cast-body"><div class="loading"><span class="spinner"></span> 正在发现局域网内的 DLNA 设备…</div></div><div class="row-btns"><button class="btn small" id="fx-cast-refresh">重新搜索设备</button><button class="btn small" id="fx-cast-close">关闭</button></div>`);
  const closeBtn = wrap.querySelector('#fx-cast-close');
  if (closeBtn) closeBtn.onclick = () => wrap.remove();
  const refreshBtn = wrap.querySelector('#fx-cast-refresh');
  if (refreshBtn) refreshBtn.onclick = () => fxCastFillBody(ctx);
  await fxCastFillBody(ctx);
}

async function fxCastFillBody(ctx) {
  const body = document.getElementById('fx-cast-body');
  if (!body) return;
  body.innerHTML = `<div class="loading"><span class="spinner"></span> 正在发现局域网内的 DLNA 设备…</div>`;
  const res = await api('/api/cast/devices?refresh=1');
  if (!body.isConnected) return;
  if (res.error) { body.innerHTML = `<div class="status-box bad">发现设备失败：${esc(res.error)}</div>`; return; }
  const devices = res.devices || [];
  if (!devices.length) {
    body.innerHTML = `<div class="empty" style="padding:16px 0">没有发现 DLNA 投屏设备。<br>请确认电视/音箱与 NAS 在同一局域网，并已开启 DLNA / 媒体投屏功能。</div>`;
    return;
  }
  const sources = ((S.title && S.title.sources) || []).filter((s) => s.enabled);
  let srcHTML = '';
  if (!ctx.liveChannelId) {
    const fixed = ctx.sourceId || '';
    const opts = sources.map((s) => `<option value="${esc(s.id)}" ${fixed === s.id ? 'selected' : ''}>${esc(s.label)}（${esc(kindLabel(s.kind))}）</option>`).join('');
    srcHTML = `<div class="field"><label for="fx-cast-src">播放源</label><select class="input" id="fx-cast-src" ${fixed ? 'disabled' : ''}>${opts || '<option value="">没有可用源</option>'}</select></div>
      <div class="field"><label for="fx-cast-ep">剧集</label><select class="input" id="fx-cast-ep"></select></div>`;
  }
  body.innerHTML = `<div class="field"><label for="fx-cast-dev">投屏设备</label><select class="input" id="fx-cast-dev">${devices.map((dv) => `<option value="${esc(dv.id)}">${esc(dv.name)}${dv.model ? ' · ' + esc(dv.model) : ''}${dv.host ? ' · ' + esc(dv.host) : ''}</option>`).join('')}</select></div>
    ${srcHTML}
    <div class="status-box" id="fx-cast-msg" style="display:none"></div>
    <div class="row-btns" id="fx-cast-actions"><button class="btn primary" id="fx-cast-play">开始投屏</button></div>`;
  const epSel = body.querySelector('#fx-cast-ep');
  const srcSel = body.querySelector('#fx-cast-src');
  const fillEps = () => {
    if (!epSel || !srcSel) return;
    const src = sources.find((s) => s.id === srcSel.value);
    const eps = (src && Array.isArray(src.episodes)) ? src.episodes : [];
    if (!eps.length) { epSel.innerHTML = '<option value="">默认剧集</option>'; epSel.disabled = true; return; }
    epSel.disabled = false;
    epSel.innerHTML = eps.map((e, i) => `<option value="${i}" ${i === (ctx.episodeIndex >= 0 ? ctx.episodeIndex : eps.length - 1) ? 'selected' : ''}>${esc(e.name || ('第 ' + (i + 1) + ' 集'))}</option>`).join('');
  };
  if (srcSel) srcSel.onchange = fillEps;
  fillEps();
  const playBtn = body.querySelector('#fx-cast-play');
  const msg = body.querySelector('#fx-cast-msg');
  const showMsg = (text, cls) => { if (!msg) return; msg.style.display = 'block'; msg.className = 'status-box ' + (cls || ''); msg.textContent = text; };
  if (playBtn) playBtn.onclick = async () => {
    const devSel = body.querySelector('#fx-cast-dev');
    const rendererId = devSel && devSel.value;
    if (!rendererId) { showMsg('请选择投屏设备', 'bad'); return; }
    const payload = { rendererId };
    if (ctx.liveChannelId) payload.liveChannelId = ctx.liveChannelId;
    else {
      const sid = srcSel ? srcSel.value : ctx.sourceId;
      if (!sid) { showMsg('没有可投屏的播放源', 'bad'); return; }
      payload.sourceId = sid;
      if (epSel && epSel.value !== '') payload.episodeIndex = Number(epSel.value);
    }
    playBtn.disabled = true;
    const r = await api('/api/cast/play', { method: 'POST', body: payload });
    playBtn.disabled = false;
    if (r.error) { showMsg('投屏失败：' + r.error, 'bad'); return; }
    showMsg(`已发送到「${r.device || 'DLNA 设备'}」：${r.title || ''}`, 'ok');
    const acts = body.querySelector('#fx-cast-actions');
    if (acts) {
      acts.innerHTML = `<button class="btn small" data-fx-cast-ctl="pause">暂停</button><button class="btn small" data-fx-cast-ctl="play">继续播放</button><button class="btn small danger" data-fx-cast-ctl="stop">停止投屏</button>`;
      acts.querySelectorAll('[data-fx-cast-ctl]').forEach((b) => {
        b.onclick = async () => {
          const rr = await api('/api/cast/control', { method: 'POST', body: { rendererId, action: b.dataset.fxCastCtl } });
          if (rr.error) showMsg('控制失败：' + rr.error, 'bad');
          else showMsg('已发送控制指令：' + b.textContent, 'ok');
        };
      });
    }
  };
}

// ================= CACHE / OFFLINE DOWNLOAD =================
function fxCacheTaskScore(status) {
  return ({ done: 4, running: 3, queued: 2, error: 1, canceled: 0 })[status] || 0;
}
function fxCachePickTask(tasks, sourceId, episodeIndex) {
  let best = null, rank = -1;
  (Array.isArray(tasks) ? tasks : []).forEach((t) => {
    if (!t || t.sourceId !== sourceId || Number(t.episodeIndex) !== Number(episodeIndex)) return;
    const r = fxCacheTaskScore(t.status);
    const newer = !best || String(t.updatedAt || t.createdAt || '') > String(best.updatedAt || best.createdAt || '');
    if (r > rank || (r === rank && newer)) { best = t; rank = r; }
  });
  return best;
}
function fxCacheTaskInfo(task) {
  if (!task) return null;
  if (task.status === 'done') return { label: '已缓存', cls: 'ok', done: true };
  if (task.status === 'running') {
    let pct = 0;
    if (Number(task.totalSegments) > 0) pct = Math.round((Number(task.doneSegments) || 0) * 100 / Number(task.totalSegments));
    else if (Number(task.totalBytes) > 0) pct = Math.round((Number(task.bytes) || 0) * 100 / Number(task.totalBytes));
    return { label: pct > 0 && pct < 100 ? `缓存中 ${pct}%` : '缓存中', cls: 'rec', active: true };
  }
  if (task.status === 'queued') return { label: '排队中', cls: '', active: true };
  if (task.status === 'error') return { label: '失败', cls: 'bad', retry: true, title: task.error || '' };
  return { label: '已取消', cls: '', retry: true };
}
function fxCacheEpisodesHTML(episodes, tasks, sourceId, defaultIndex) {
  const list = (Array.isArray(episodes) && episodes.length) ? episodes : [{ name: '正片' }];
  const def = Number(defaultIndex);
  return list.map((ep, i) => {
    const info = fxCacheTaskInfo(fxCachePickTask(tasks, sourceId, i));
    const locked = !!(info && (info.done || info.active));
    const checked = !locked && def === i;
    return `<label class="fx-cache-ep${locked ? ' locked' : ''}" data-cache-ep="${i}">
      <input type="checkbox" data-dl-ep value="${i}" ${checked ? 'checked' : ''} ${locked ? 'disabled' : ''}>
      <span class="fx-cache-ep-name">${esc((ep && ep.name) || ('第 ' + (i + 1) + ' 集'))}</span>
      ${info ? `<span class="tag ${info.cls}"${info.title ? ` title="${esc(info.title)}"` : ''}>${esc(info.label)}</span>` : ''}
    </label>`;
  }).join('');
}
function fxCacheSummaryHTML(cache) {
  const seg = (cache && cache.segmentCache) || {};
  const dls = (cache && cache.downloads) || {};
  const segText = seg.enabled === false ? '已关闭' : `${fxBytes(seg.bytes || 0)} / ${fmtNum(seg.limitMB || 0)} MB`;
  return `<span>已缓存视频 <b>${fmtNum(dls.done || 0)}</b> 集 · ${fxBytes(dls.diskBytes || dls.bytes || 0)}</span>
    <span>进行中 <b>${fmtNum(dls.active || 0)}</b> 个任务</span>
    <span>边播分片缓存 <b>${esc(segText)}</b></span>`;
}
function fxOpenDownloadModal(ctx) {
  if (!fxFeatureOn('downloads')) { toast('视频缓存已在功能开关中关闭', 2800); return; }
  ctx = ctx || {};
  const sources = ((S.title && S.title.sources) || []).filter((s) => s.enabled && s.kind !== 'local');
  if (!sources.length) { toast('当前没有可缓存的在线播放源', 2800); return; }
  let sourceId = (ctx.sourceId && sources.some((s) => s.id === ctx.sourceId)) ? ctx.sourceId : sources[0].id;
  let defaultIndex = typeof ctx.episodeIndex === 'number' && ctx.episodeIndex >= 0 ? ctx.episodeIndex : -1;
  const initialEps = (sources.find((s) => s.id === sourceId) || {}).episodes || [];
  if (defaultIndex < 0 || (initialEps.length && defaultIndex >= initialEps.length)) defaultIndex = initialEps.length ? initialEps.length - 1 : 0;

  let tasks = [];
  let cache = {};
  const wrap = fxModal('fx-dl-modal', `<h3>缓存视频</h3><div class="loading"><span class="spinner"></span> 正在读取缓存状态…</div>`);
  const modal = wrap.querySelector('.fx-modal') || wrap;

  const loadData = async () => {
    const [dls, c] = await Promise.all([api('/api/downloads').catch(() => ({})), api('/api/cache').catch(() => ({}))]);
    tasks = (dls && Array.isArray(dls.items)) ? dls.items : [];
    cache = (c && !c.error) ? c : {};
  };
  const currentSource = () => sources.find((s) => s.id === sourceId) || sources[0];

  const render = () => {
    modal.innerHTML = `<h3>缓存视频到 NAS</h3>
      <p class="fx-sub">把所选剧集缓存到 NAS 本地媒体库，完成后会自动出现在详情页播放源中，重复播放不再依赖上游站点。支持多选、失败重试与取消；HLS 会合并分片为单个文件。</p>
      <div class="fx-cache-sum" id="fx-cache-sum">${fxCacheSummaryHTML(cache)}</div>
      <div class="field"><label for="fx-dl-src">播放源</label><select class="input" id="fx-dl-src">${sources.map((s) => `<option value="${esc(s.id)}" ${s.id === sourceId ? 'selected' : ''}>${esc(s.label)}（${esc(kindLabel(s.kind))}）</option>`).join('')}</select></div>
      <div class="fx-cache-tools">
        <button type="button" class="btn small" id="fx-dl-all">全选未缓存</button>
        <button type="button" class="btn small" id="fx-dl-none">清空选择</button>
        <span class="fx-inline-note" id="fx-dl-note">已缓存 / 缓存中的剧集不可重复选择</span>
      </div>
      <div class="field"><label>剧集（可多选）</label><div class="fx-cache-ep-list" id="fx-dl-eps"></div></div>
      <div class="status-box" id="fx-dl-msg" style="display:none"></div>
      <div class="row-btns">
        <button type="button" class="btn primary" id="fx-dl-go" disabled>缓存所选</button>
        <button type="button" class="btn small" id="fx-dl-clear-seg">清理分片缓存</button>
        <button type="button" class="btn small danger" id="fx-dl-clear-done">清空已缓存视频</button>
        <button type="button" class="btn" id="fx-dl-cancel">关闭</button>
      </div>`;
    const srcSel = modal.querySelector('#fx-dl-src');
    const epsEl = modal.querySelector('#fx-dl-eps');
    const msg = modal.querySelector('#fx-dl-msg');
    const goBtn = modal.querySelector('#fx-dl-go');
    const segBtn = modal.querySelector('#fx-dl-clear-seg');
    const doneBtn = modal.querySelector('#fx-dl-clear-done');
    const setMsg = (text, cls) => {
      if (!msg) return;
      if (!text) { msg.style.display = 'none'; msg.textContent = ''; return; }
      msg.style.display = 'block';
      msg.className = 'status-box ' + (cls || '');
      msg.textContent = text;
    };
    const updateGo = () => {
      if (!goBtn || !epsEl) return;
      const chosen = Array.from(epsEl.querySelectorAll('[data-dl-ep]')).filter((b) => !b.disabled && b.checked);
      goBtn.disabled = chosen.length === 0;
      goBtn.textContent = chosen.length ? `缓存所选（${chosen.length}）` : '缓存所选';
    };
    const renderEpisodes = () => {
      const src = currentSource();
      if (epsEl) epsEl.innerHTML = fxCacheEpisodesHTML((src && src.episodes) || [], tasks, src ? src.id : sourceId, defaultIndex);
      updateGo();
    };
    const updateSummary = () => {
      const sumEl = modal.querySelector('#fx-cache-sum');
      if (sumEl) sumEl.innerHTML = fxCacheSummaryHTML(cache);
    };
    if (srcSel) srcSel.onchange = () => {
      sourceId = srcSel.value;
      const eps = (currentSource() || {}).episodes || [];
      defaultIndex = eps.length ? eps.length - 1 : 0;
      renderEpisodes();
    };
    if (epsEl) epsEl.onchange = (e) => {
      if (e.target && e.target.matches && e.target.matches('[data-dl-ep]')) updateGo();
    };
    const allBtn = modal.querySelector('#fx-dl-all');
    if (allBtn) allBtn.onclick = () => {
      if (epsEl) epsEl.querySelectorAll('[data-dl-ep]:not([disabled])').forEach((b) => { b.checked = true; });
      updateGo();
    };
    const noneBtn = modal.querySelector('#fx-dl-none');
    if (noneBtn) noneBtn.onclick = () => {
      if (epsEl) epsEl.querySelectorAll('[data-dl-ep]').forEach((b) => { b.checked = false; });
      updateGo();
    };
    const cancelBtn = modal.querySelector('#fx-dl-cancel');
    if (cancelBtn) cancelBtn.onclick = () => wrap.remove();
    if (goBtn) goBtn.onclick = async () => {
      const chosen = Array.from(epsEl.querySelectorAll('[data-dl-ep]')).filter((b) => !b.disabled && b.checked).map((b) => Number(b.value));
      if (!chosen.length) return;
      goBtn.disabled = true;
      setMsg('正在解析并加入缓存队列…', '');
      const res = await api('/api/downloads', { method: 'POST', body: { sourceId, episodeIndexes: chosen } });
      if (res && res.error) { setMsg('缓存失败：' + res.error, 'bad'); updateGo(); return; }
      await loadData();
      defaultIndex = -1;
      renderEpisodes();
      updateSummary();
      const queued = Number(res.queued || 0);
      const skipped = Number(res.skipped || 0);
      const failed = Array.isArray(res.failed) ? res.failed.length : 0;
      let text = queued ? `已加入缓存队列 ${queued} 集` : '所选剧集已在缓存队列或已缓存';
      if (skipped && queued) text += `，跳过 ${skipped} 集`;
      if (failed) text += `，${failed} 集解析失败`;
      setMsg(text + '。可在「监控」页查看进度。', failed && !queued ? 'bad' : 'ok');
      toast(text, 3200);
    };
    if (segBtn) segBtn.onclick = async () => {
      if (!confirm('清理全部分片缓存？之后播放会重新从上游加载分片。')) return;
      segBtn.disabled = true;
      const res = await api('/api/cache/segments', { method: 'DELETE' });
      segBtn.disabled = false;
      if (res.error) { setMsg('清理分片缓存失败：' + res.error, 'bad'); return; }
      if (res.cache) cache = res.cache;
      updateSummary();
      setMsg(`已清理分片缓存，释放 ${fxBytes(res.freedBytes)}`, 'ok');
      toast(`已清理分片缓存，释放 ${fxBytes(res.freedBytes)}`, 2400);
    };
    if (doneBtn) doneBtn.onclick = async () => {
      if (!confirm('清空已缓存的视频与本地播放源？进行中的缓存任务会保留。')) return;
      doneBtn.disabled = true;
      const res = await api('/api/cache/downloads', { method: 'DELETE' });
      doneBtn.disabled = false;
      if (res.error) { setMsg('清空缓存视频失败：' + res.error, 'bad'); return; }
      if (res.cache) cache = res.cache;
      await loadData();
      defaultIndex = -1;
      renderEpisodes();
      updateSummary();
      const removed = Number(res.removed || 0);
      const text = `已移除 ${removed} 个已缓存任务，释放 ${fxBytes(res.freedBytes)}`;
      setMsg(text, 'ok');
      toast(text, 2800);
    };
    renderEpisodes();
    return true;
  };

  loadData().then(() => {
    if (!wrap || wrap.isConnected === false) return;
    render();
  });
}

// ================= LIVE IPTV =================
async function fxLiveApi(url, opts) {
  try { return (await api(url, opts)) || { error: '服务未返回数据' }; }
  catch (e) { return { error: (e && e.message) || '网络请求失败' }; }
}
function fxLivePageCurrent(body) { return !!body?.isConnected && (body === $('#fx-live-body') || body === $('#fx-fav-body')); }
function fxLiveIssuesHTML(issues) {
  return (Array.isArray(issues) ? issues : []).map((i) => `<div class="status-box bad">${esc(i.name || '')}：${esc(i.error || '')}</div>`).join('');
}
function fxLiveLines(ch) {
  const seen = new Set();
  return (Array.isArray(ch.lines) ? ch.lines : []).filter((l) => l && l.id && !seen.has(l.id) && seen.add(l.id)).slice(0, 8);
}
function fxLiveTimeMs(value) {
  if (typeof value === 'number') return value < 1e12 ? value * 1000 : value;
  return Date.parse(value) || 0;
}
function fxLiveQualityLabel(q) {
  switch (String(q || '').toLowerCase()) {
    case '4k': return '4K';
    case '1080p': return '1080P';
    case '720p': return '720P';
    case 'hd': return '高清';
    case 'sd': return '标清';
    default: return '';
  }
}
function fxLiveQualityRank(q) {
  switch (String(q || '').toLowerCase()) {
    case '4k': return 4;
    case '1080p': return 3;
    case 'hd': case '720p': return 2;
    case 'sd': return 1;
    default: return 0;
  }
}
function fxLiveLineById(ch, lineId) {
  return ch ? (fxLiveLines(ch).find((l) => l.id === lineId) || null) : null;
}
function fxLiveMonogram(name) {
  const s = String(name || '').trim();
  const cctv = s.match(/^CCTV[-\s]?(\d+\+?|4K|8K)/i);
  if (cctv) return 'C' + cctv[1].toUpperCase();
  if (/^CGTN/i.test(s)) return 'CGTN';
  const cn = s.replace(/(卫视|频道|综合|国际|纪录|西语|阿语|法语|体育赛事|体育|电影|电视剧|新闻|财经|综艺|戏曲|音乐|少儿|科教|社会与法|国防军事|奥林匹克|农业农村|中文|赛事)/g, '').replace(/[A-Za-z0-9\s·+_-]/g, '');
  if (cn) return cn.slice(0, 2);
  return s.slice(0, 4).toUpperCase() || 'TV';
}
function fxLiveBestLine(ch) {
  const lines = fxLiveLines(ch);
  let best = null, bestRank = -1;
  for (const line of lines) {
    const rank = fxLiveQualityRank(line.quality);
    if (rank > bestRank) { best = line; bestRank = rank; }
  }
  return best || lines[0] || null;
}
function fxLiveBestQuality(ch) {
  const line = fxLiveBestLine(ch);
  return line ? (line.quality || '') : '';
}
function fxLiveLatestHealth(channelId, lineId) {
  return (FX.liveHealth || []).filter((h) => h && h.channelId === channelId && (h.lineId || '') === (lineId || '') && Date.now() - fxLiveTimeMs(h.at) < 300000)
    .sort((a, b) => fxLiveTimeMs(b.at) - fxLiveTimeMs(a.at))[0] || null;
}
function fxLiveHealthWithQuality(h, channelId) {
  if (!h || h.quality) return h;
  const ch = fxFindLiveChannel(channelId || h.channelId);
  const line = ch && fxLiveLineById(ch, h.lineId);
  return line && line.quality ? { ...h, quality: line.quality } : h;
}
function fxBestLiveHealth(id) {
  const latest = new Map();
  (FX.liveHealth || []).filter((h) => h.channelId === id && Date.now() - fxLiveTimeMs(h.at) < 300000).forEach((h) => {
    const old = latest.get(h.lineId);
    if (!old || fxLiveTimeMs(h.at) >= fxLiveTimeMs(old.at)) latest.set(h.lineId, h);
  });
  const best = [...latest.values()].sort(fxCompareLiveHealth)[0] || null;
  return best ? fxLiveHealthWithQuality(best, id) : null;
}
function fxCompareLiveHealth(a, b) {
  const score = (h) => !h ? 1 : h.ok ? 0 : 2;
  const latency = (h) => Number.isFinite(Number(h?.ttfbMs)) && h?.ttfbMs != null ? Number(h.ttfbMs) : Infinity;
  return score(a) - score(b) || fxLiveQualityRank(b?.quality) - fxLiveQualityRank(a?.quality) || latency(a) - latency(b) || (Number(b?.kbps) || 0) - (Number(a?.kbps) || 0);
}
function fxPickBestLiveLine(ch) {
  const ranked = fxLiveLines(ch).map((line, idx) => ({ line, idx, health: fxLiveHealthWithQuality(fxLiveLatestHealth(ch.id, line.id), ch.id) }))
    .filter((x) => x.health && x.health.ok);
  if (ranked.length) {
    ranked.sort((a, b) => fxLiveQualityRank(b.line.quality) - fxLiveQualityRank(a.line.quality) ||
      (Number(a.health.ttfbMs) || 1e9) - (Number(b.health.ttfbMs) || 1e9) ||
      (Number(b.health.kbps) || 0) - (Number(a.health.kbps) || 0) || a.idx - b.idx);
    return ranked[0].line;
  }
  return fxLiveBestLine(ch);
}
function fxLiveHealthLabel(h) {
  if (!h) return '尚未测速';
  const at = h.at ? new Date(fxLiveTimeMs(h.at)).toLocaleString() : '';
  const quality = fxLiveQualityLabel(h.quality);
  return (h.ok ? `可用${quality ? ' · ' + quality : ''} · 首包 ${Math.round(Number(h.ttfbMs) || 0)} ms · 采样 ${Math.round(Number(h.kbps) || 0)} kbps` : '不可用 · ' + (h.error || '检测失败')) + (at ? ' · ' + at : '');
}
function fxLiveHealthCompact(h) {
  if (!h) return '尚未测速 · 点击「对比」测速优选';
  if (!h.ok) return '不可用 · ' + (h.error || '检测失败');
  const quality = fxLiveQualityLabel(h.quality);
  return `可用${quality ? ' · ' + quality : ''} · 首包 ${Math.round(Number(h.ttfbMs) || 0)} ms · 采样 ${Math.round(Number(h.kbps) || 0)} kbps`;
}
function fxLiveLatencyClass(ms) {
  ms = Number(ms) || 0;
  return ms <= 120 ? 'fast' : ms <= 350 ? 'mid' : 'slow';
}
function fxLiveFormatSpeed(kbps) {
  kbps = Number(kbps) || 0;
  return kbps >= 1000 ? (kbps / 1000).toFixed(1) + ' Mbps' : kbps + ' kbps';
}
function fxLiveFormatMs(ms) {
  ms = Math.max(0, Math.round(Number(ms) || 0));
  return ms >= 1000 ? (ms / 1000).toFixed(1) + ' s' : ms + ' ms';
}
function fxLiveHealthRaw(channelId, lineId) {
  return (FX.liveHealth || []).filter((h) => h && h.channelId === channelId && (h.lineId || '') === (lineId || ''))
    .sort((a, b) => fxLiveTimeMs(b.at) - fxLiveTimeMs(a.at))[0] || null;
}
function fxLiveLineSamples(channelId, lineId) {
  const h = fxLiveHealthRaw(channelId, lineId);
  if (!h) return [];
  const raw = Array.isArray(h.history) && h.history.length ? h.history : (h.at ? [h] : []);
  return raw.filter((s) => s && s.ok !== false && s.ttfbMs != null && Number.isFinite(Number(s.ttfbMs)))
    .map((s) => ({ at: fxLiveTimeMs(s.at) || fxLiveTimeMs(h.at), ttfbMs: Math.max(0, Number(s.ttfbMs) || 0), kbps: Math.max(0, Number(s.kbps) || 0) }))
    .sort((a, b) => a.at - b.at).slice(-16);
}
function fxLiveChannelSamples(channelId) {
  const ch = fxFindLiveChannel(channelId);
  const lines = ch ? fxLiveLines(ch) : [];
  let best = null;
  for (const line of lines) {
    const samples = fxLiveLineSamples(channelId, line.id);
    if (samples.length && (!best || samples.length > best.length)) best = samples;
  }
  return best || [];
}
function fxLiveHealthHTML(h) {
  if (!h) return '<span class="fx-health-note">尚未测速 · 点击「对比」测速优选</span>';
  if (!h.ok) return `<span class="fx-live-pill bad">不可用</span><span class="fx-health-err">${esc(h.error || '检测失败')}</span>`;
  const ms = Math.round(Number(h.ttfbMs) || 0);
  const kbps = Math.round(Number(h.kbps) || 0);
  const ql = fxLiveQualityLabel(h.quality);
  return `<span class="fx-live-pill ok">可用</span>${ql ? `<span class="fx-live-pill q-${esc(String(h.quality).toLowerCase())}">${ql}</span>` : ''}<span class="fx-health-kv lat-${fxLiveLatencyClass(ms)}">首包 <b>${ms}</b><small>ms</small></span><span class="fx-health-kv">采样 <b>${fxLiveFormatSpeed(kbps)}</b></span>`;
}
function fxLiveSparklineSVG(values, width, height) {
  values = (Array.isArray(values) ? values : []).map(Number).filter(Number.isFinite).slice(-16);
  if (!values.length) return '';
  const w = width || 120, h = height || 28, pad = 3;
  const min = Math.min(...values), max = Math.max(...values);
  const span = max - min || 1;
  const pts = values.map((v, i) => ({
    x: pad + (values.length === 1 ? (w - pad * 2) / 2 : (i * (w - pad * 2)) / (values.length - 1)),
    y: h - pad - ((v - min) / span) * (h - pad * 2),
  }));
  const line = pts.map((p, i) => `${i ? 'L' : 'M'}${p.x.toFixed(1)} ${p.y.toFixed(1)}`).join(' ');
  const area = values.length > 1 ? `${line} L${pts[pts.length - 1].x.toFixed(1)} ${h} L${pts[0].x.toFixed(1)} ${h} Z` : '';
  const cls = fxLiveLatencyClass(values[values.length - 1]);
  return `<svg class="fx-spark fx-spark-${cls}" viewBox="0 0 ${w} ${h}" width="${w}" height="${h}" role="img" aria-label="延迟趋势">${area ? `<path class="fx-spark-area" d="${area}"/>` : ''}${values.length > 1 ? `<path class="fx-spark-line" pathLength="1" d="${line}"/>` : ''}${pts.map((p, i) => `<circle class="fx-spark-dot${i === pts.length - 1 ? ' last' : ''}" cx="${p.x.toFixed(1)}" cy="${p.y.toFixed(1)}" r="${i === pts.length - 1 ? 2.5 : 1.4}" style="animation-delay:${i * 45}ms"/>`).join('')}</svg>`;
}
function fxLiveContinueChannels(limit) {
  const seen = new Set(), out = [];
  for (const item of ((FX.livePrefs && FX.livePrefs.recent) || [])) {
    if (!item || !item.channelId || seen.has(item.channelId)) continue;
    const ch = fxFindLiveChannel(item.channelId);
    if (!ch) continue;
    seen.add(item.channelId);
    out.push({ ch, at: item.at, atMs: fxLiveTimeMs(item.at) });
    if (limit && out.length >= limit) break;
  }
  return out;
}
function fxLiveContinueCardHTML(entry) {
  const ch = entry.ch || {}, name = ch.name || ch.id || '直播频道';
  const group = ch.group || ch.skillName || '直播';
  const nowTitle = ch.now && ch.now.title ? ch.now.title : '';
  const whenMs = entry.atMs || fxLiveTimeMs(entry.at);
  const when = whenMs ? fmtRel(new Date(whenMs).toISOString()) : '';
  const mono = esc(fxLiveMonogram(name));
  const logo = ch.logo ? `<img class="fx-live-cw-logo" src="${esc(ch.logo)}" alt="" loading="lazy" decoding="async" referrerpolicy="no-referrer" data-hide-on-error="1">` : '';
  return `<div class="fx-live-cw-card">
    <button type="button" class="fx-live-cw-main" data-fx-live-play="${esc(ch.id)}" aria-label="继续观看 ${esc(name)}">
      <span class="fx-live-cw-thumb">
        <span class="fx-live-cw-mono" aria-hidden="true">${mono}</span>
        ${logo}
        <span class="fx-live-cw-live"><i></i>LIVE</span>
        <span class="fx-live-cw-when">${when ? '上次观看 ' + esc(when) : '继续观看'}</span>
        <span class="fx-live-cw-play" aria-hidden="true"></span>
      </span>
      <span class="fx-live-cw-info">
        <b>${esc(name)}</b>
        <small>${esc(group)}${nowTitle ? ' · ' + esc(nowTitle) : ''}</small>
      </span>
    </button>
    <button type="button" class="fx-live-cw-del" data-fx-live-delete="${esc(ch.id)}" aria-label="从继续观看移除 ${esc(name)}"><span class="ico-x" aria-hidden="true"></span></button>
  </div>`;
}
function fxLiveContinueHTML(limit) {
  if (!FX.live || !FX.live.total || FX.liveTab === 'guide' || FX.liveTab === 'recent') return '';
  const entries = fxLiveContinueChannels(limit || 8);
  if (!entries.length) return '';
  return `<div class="section-head fx-live-cw-head"><h2>继续观看</h2><span class="sub">最近观看的直播频道 · 点击继续播放</span><button type="button" class="btn small" data-fx-live-jump="recent">查看全部（${(FX.livePrefs.recent || []).length}）</button></div>
    <div class="fx-live-cw-row">${entries.map(fxLiveContinueCardHTML).join('')}</div>`;
}
function fxRenderLiveContinue() {
  const el = $('#fx-live-continue');
  if (!el) return;
  const html = fxLiveContinueHTML(8);
  el.hidden = !html;
  el.innerHTML = html;
  el.onclick = html ? fxLiveBodyClick : null;
}
function fxVisibleLiveChannels() {
  const keyword = (FX.liveQuery || '').trim().toLowerCase();
  const entries = FX.liveTab === 'favorites' ? FX.livePrefs.favorites : FX.livePrefs.recent;
  const order = new Map(entries.map((x) => [x.channelId, fxLiveTimeMs(x.at)]));
  const seen = new Set(), channels = [];
  ((FX.live && FX.live.groups) || []).forEach((g) => {
    if (FX.liveGroup && g.name !== FX.liveGroup) return;
    (g.channels || []).forEach((ch) => {
      if (seen.has(ch.id) || (keyword && !(ch.name || '').toLowerCase().includes(keyword))) return;
      if (['favorites', 'recent'].includes(FX.liveTab) && !order.has(ch.id)) return;
      seen.add(ch.id); channels.push(ch);
    });
  });
  if (FX.liveRank) channels.sort((a, b) => fxCompareLiveHealth(fxBestLiveHealth(a.id), fxBestLiveHealth(b.id)));
  else if (FX.liveTab === 'recent') channels.sort((a, b) => order.get(b.id) - order.get(a.id));
  return channels;
}
function fxRenderLiveControls() {
  const tabs = $('#fx-live-tabs');
  if (tabs) {
    const favN = (FX.livePrefs && FX.livePrefs.favorites || []).length;
    const recN = (FX.livePrefs && FX.livePrefs.recent || []).length;
    const defs = [['all', '全部频道'], ['favorites', `直播收藏${favN ? `（${favN}）` : ''}`], ['recent', `最近观看${recN ? `（${recN}）` : ''}`], ['guide', '多频道日节目单']];
    tabs.setAttribute('role', 'tablist');
    tabs.innerHTML = defs.map(([id, label]) => `<button type="button" class="fx-chip ${FX.liveTab === id ? 'active' : ''}" role="tab" aria-selected="${FX.liveTab === id}" aria-controls="fx-live-body" data-fx-live-tab="${id}">${label}</button>`).join('');
    tabs.querySelectorAll('[data-fx-live-tab]').forEach((b) => { b.onclick = () => {
      FX.liveTab = b.dataset.fxLiveTab;
      FX.liveLimit = 48;
      fxRenderLive();
      $('#fx-live-tabs')?.querySelectorAll('[data-fx-live-tab]').forEach((tab) => { if (tab.dataset.fxLiveTab === FX.liveTab) tab.focus(); });
      if (FX.liveTab === 'guide' && !FX.liveGuide) fxLoadLiveGuide();
    }; });
  }
  const pref = $('#fx-live-pref-status');
  if (pref) {
    pref.innerHTML = FX.livePrefsError ? `<div class="status-box bad">读取直播收藏 / 最近观看失败：${esc(FX.livePrefsError)} <button type="button" class="btn small" id="fx-live-pref-retry">重试</button></div>` : '';
    const retry = pref.querySelector('#fx-live-pref-retry');
    if (retry) retry.onclick = () => fxLoadLivePreferences();
  }
  const probe = $('#fx-live-probe'), rank = $('#fx-live-rank'), clear = $('#fx-live-clear');
  if (probe) { probe.disabled = FX.liveProbeBusy || FX.liveTab === 'guide'; probe.textContent = FX.liveProbeBusy ? '测速中…' : '测速对比（前 20 个频道）'; }
  if (rank) {
    rank.hidden = FX.liveTab === 'guide';
    rank.setAttribute('aria-pressed', String(FX.liveRank));
    rank.textContent = FX.liveRank ? '已按画质/速度排序' : '按画质/速度排序';
    rank.classList.toggle('active', !!FX.liveRank);
  }
  if (clear) { clear.hidden = FX.liveTab !== 'recent'; clear.disabled = !!FX.livePrefsError || !FX.livePrefs.recent.length; }
  const status = $('#fx-live-probe-status'), epg = $('#fx-live-epg-status');
  if (status) status.textContent = FX.liveProbeStatus;
  if (epg) epg.textContent = FX.liveEpgStatus;
}
async function fxLoadLivePreferences() {
  const body = $('#fx-live-body'), device = S.deviceId;
  if (!body) return;
  const request = FX.livePrefsRequest = (FX.livePrefsRequest || 0) + 1;
  FX.livePrefsLoading = true;
  const res = await fxLiveApi('/api/live/preferences?deviceId=' + encodeURIComponent(device));
  if (!fxLivePageCurrent(body) || request !== FX.livePrefsRequest || device !== S.deviceId) return;
  FX.livePrefsLoading = false;
  FX.livePrefsError = res.error || '';
  if (!res.error) FX.livePrefs = { favorites: Array.isArray(res.favorites) ? res.favorites : [], recent: Array.isArray(res.recent) ? res.recent : [] };
  if (FX.live) fxRenderLive();
}
async function fxChangeLivePreference(kind, channelId, button) {
  if (button?.disabled) return;
  const body = $('#fx-live-body'), device = S.deviceId;
  const favorite = FX.livePrefs.favorites.some((x) => x.channelId === channelId);
  const add = kind === 'favorites' && !favorite;
  const path = kind === 'favorites' ? '/api/live/favorites' : '/api/live/history';
  if (button) button.disabled = true;
  const res = await fxLiveApi(path + (add ? '' : '?deviceId=' + encodeURIComponent(device) + (channelId ? '&channelId=' + encodeURIComponent(channelId) : '')), add ? { method: 'POST', body: { deviceId: device, channelId } } : { method: 'DELETE' });
  if (button?.isConnected) button.disabled = false;
  if (!fxLivePageCurrent(body) || device !== S.deviceId) return;
  if (res.error) { toast('操作失败：' + res.error, 3500); return; }
  // Invalidate older reads before applying a successful mutation locally.
  FX.livePrefsRequest = (FX.livePrefsRequest || 0) + 1;
  if (kind === 'favorites') {
    FX.livePrefs.favorites = FX.livePrefs.favorites.filter((x) => x.channelId !== channelId);
    if (add) FX.livePrefs.favorites.push({ channelId, at: Date.now() / 1000 });
  } else FX.livePrefs.recent = channelId ? FX.livePrefs.recent.filter((x) => x.channelId !== channelId) : [];
  fxRenderLive();
  await fxLoadLivePreferences();
  if (!fxLivePageCurrent(body)) return;
  const selector = kind === 'favorites' ? '[data-fx-live-favorite]' : '[data-fx-live-delete]';
  const actions = [...body.querySelectorAll(selector)];
  (actions.find((b) => b.dataset.fxLiveFavorite === channelId) || actions[0] || $('#fx-live-clear'))?.focus();
}
async function fxProbeLive(button) {
  if (FX.liveProbeBusy) return;
  const body = $('#fx-live-body'), visible = fxVisibleLiveChannels(), ids = visible.slice(0, 20).map((ch) => ch.id);
  if (!ids.length) { FX.liveProbeStatus = '没有可检测的频道'; fxRenderLiveControls(); return; }
  const request = FX.liveProbeRequest = (FX.liveProbeRequest || 0) + 1;
  FX.liveProbeBusy = true;
  FX.liveProbeStatus = `检测 ${ids.length} / ${visible.length} 个当前筛选频道${visible.length > 20 ? '（本次仅前 20 个；请缩小筛选后检测其余频道）' : ''}；每频道最多 8 条线路，总计最多 60 条，服务端最多 8 并发、70 秒超时；结果按画质与首包速度优选。`;
  fxRenderLiveControls();
  if (button) button.disabled = true;
  const res = await fxLiveApi('/api/live/probe', { method: 'POST', body: { channelIds: ids }, timeoutMs: 95000 });
  if (!fxLivePageCurrent(body) || request !== FX.liveProbeRequest) return;
  FX.liveProbeBusy = false;
  if (res.error) FX.liveProbeStatus = '检测失败：' + res.error;
  else {
    const results = (Array.isArray(res.results) ? res.results : []).filter((h) => ids.includes(h.channelId)).map((h) => fxLiveHealthWithQuality(h, h.channelId));
    const keys = new Set(results.map((h) => h.channelId + ':' + h.lineId));
    FX.liveHealth = (Array.isArray(FX.liveHealth) ? FX.liveHealth : []).filter((h) => !keys.has(h.channelId + ':' + h.lineId)).concat(results);
    FX.liveProbeStatus = `检测完成：${results.filter((h) => h.ok).length} / ${results.length} 条线路可用；按画质与首包速度排序，共 ${ids.length} / ${visible.length} 个频道（单次上限 60 条线路）${visible.length > 20 ? '，仅检测前 20 个，请缩小筛选' : ''}。`;
  }
  if (button?.isConnected) button.disabled = false;
  fxRenderLive();
}
async function fxRefreshLiveEpg(button) {
  if (button?.disabled) return;
  const body = $('#fx-live-body');
  if (button) { button.disabled = true; button.textContent = '节目单刷新中…'; }
  const request = FX.liveEpgRequest = (FX.liveEpgRequest || 0) + 1;
  const res = await fxLiveApi('/api/live/epg/refresh', { method: 'POST', body: {}, timeoutMs: 90000 });
  if (button?.isConnected) { button.disabled = false; button.textContent = '刷新节目单'; }
  if (!fxLivePageCurrent(body) || request !== FX.liveEpgRequest) return;
  FX.liveEpgStatus = res.error ? '节目单刷新失败：' + res.error : `最后刷新：${new Date().toLocaleString()} · ${Number(res.refreshed) || 0} 个节目单源已刷新${res.refreshed ? '' : '（未刷新任何源；未配置 EPG 时无节目数据）'}${(res.issues || []).map((i) => ' · ' + (i.name || '') + '：' + (i.error || '')).join('')}`;
  fxRenderLiveControls();
  if (!res.error) {
    FX.liveGuide = null;
    await fxLoadLive();
    if (fxLivePageCurrent(body) && FX.liveTab === 'guide') await fxLoadLiveGuide();
  }
}
function fxLiveToday() {
  const d = new Date();
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}
function fxCanLiveCatchup(ch, p, now) {
  const start = Number(p.start), stop = Number(p.stop), days = Number(ch.catchupDays);
  return !!ch.catchup && Number.isFinite(start) && Number.isFinite(stop) && start > 0 && stop > start && stop <= now && days > 0 && start >= now - days * 86400;
}
async function fxLoadLiveGuide(more = false) {
  const body = $('#fx-live-body');
  if (!body || FX.liveTab !== 'guide') return;
  const date = FX.liveGuideDate || (FX.liveGuideDate = fxLiveToday());
  const old = FX.liveGuide;
  if (more && (!old || old.loading || old.date !== date)) return;
  const offset = more ? old.channels.length : 0;
  const request = FX.liveGuideRequest = (FX.liveGuideRequest || 0) + 1;
  FX.liveGuide = { date, channels: more ? old.channels : [], total: more ? old.total : 0, loading: true, error: '', now: more ? old.now : 0 };
  fxRenderLiveGuide();
  const res = await fxLiveApi('/api/live/guide?date=' + encodeURIComponent(date) + '&offset=' + offset + '&limit=40');
  if (!fxLivePageCurrent(body) || request !== FX.liveGuideRequest || date !== FX.liveGuideDate) return;
  const guide = FX.liveGuide;
  guide.loading = false;
  if (res.error) guide.error = res.error;
  else {
    const channels = Array.isArray(res.channels) ? res.channels : [];
    guide.channels = guide.channels.concat(channels);
    guide.total = Number(res.total) || 0;
    guide.now = Number(res.now) || Date.now() / 1000;
    if (!channels.length && guide.channels.length < guide.total) guide.error = '服务未返回后续频道，请重试';
  }
  if (FX.liveTab === 'guide') fxRenderLiveGuide();
}
function fxRenderLiveGuide() {
  const body = $('#fx-live-body');
  if (!body) return;
  const guide = FX.liveGuide, date = FX.liveGuideDate || (FX.liveGuideDate = fxLiveToday());
  const now = Number(guide?.now) || Date.now() / 1000;
  const channels = guide?.channels || [];
  body.innerHTML = `<div class="panel fx-live-guide"><div class="fx-live-toolbar"><label for="fx-live-guide-date">节目日期</label><input class="input" type="date" id="fx-live-guide-date" value="${esc(date)}"><button type="button" class="btn small" id="fx-live-guide-load" ${guide?.loading ? 'disabled' : ''}>读取节目单</button><span class="sub">${channels.length} / ${Number(guide?.total) || 0} 个频道</span></div>
    ${fxLiveIssuesHTML([...(FX.live?.issues || []), ...(FX.live?.epgIssues || [])])}${guide?.error ? `<div class="status-box bad" role="alert">读取日节目单失败：${esc(guide.error)}</div>` : ''}
    ${channels.map((ch, ci) => `<section class="fx-live-guide-channel"><h3>${esc(ch.name)} <small>${esc(ch.group || '')}</small><button type="button" class="btn small" data-fx-guide-live="${ci}">播放直播</button></h3><div class="fx-epg-list">${(ch.programs || []).map((p, pi) => {
      const current = Number(p.start) <= now && now < Number(p.stop), catchup = fxCanLiveCatchup(ch, p, now);
      return `<div class="fx-epg-row ${current ? 'now' : ''}"><div class="fx-epg-time">${fxTimeHM(p.start)}<br><small>${fxTimeHM(p.stop)}</small></div><div class="fx-epg-main"><div class="fx-epg-title">${current ? '<span class="tag rec">直播中</span> ' : ''}${esc(p.title || '')}</div>${p.desc ? `<div class="fx-epg-desc">${esc(p.desc)}</div>` : ''}</div><button type="button" class="btn small" data-fx-guide-program="${ci}:${pi}" aria-label="${catchup ? '回看' : current ? '播放直播' : '节目详情'} ${esc(ch.name)} ${esc(p.title || '')}">${catchup ? '回看' : current ? '直播' : '详情'}</button></div>`;
    }).join('') || '<div class="empty">该频道暂无节目数据；可能未配置 EPG</div>'}</div></section>`).join('')}
    ${guide?.loading ? '<div class="loading" role="status"><span class="spinner"></span> 正在读取日节目单…</div>' : !channels.length && !guide?.error ? '<div class="empty">暂无节目数据；未配置 EPG 时不会生成节目</div>' : ''}
    ${channels.length < Number(guide?.total) ? `<button type="button" class="btn" id="fx-live-guide-more" ${guide.loading ? 'disabled' : ''}>加载更多频道（每页 40 个）</button>` : ''}</div>`;
  const input = body.querySelector('#fx-live-guide-date'), load = body.querySelector('#fx-live-guide-load'), more = body.querySelector('#fx-live-guide-more');
  if (input) input.onchange = () => { if (/^\d{4}-\d{2}-\d{2}$/.test(input.value)) { FX.liveGuideDate = input.value; fxLoadLiveGuide(); } };
  if (load) load.onclick = () => fxLoadLiveGuide();
  if (more) more.onclick = () => fxLoadLiveGuide(true);
  body.querySelectorAll('[data-fx-guide-live]').forEach((b) => { b.onclick = () => fxLivePlayButton(b, fxFindLiveChannel(channels[Number(b.dataset.fxGuideLive)].id) || channels[Number(b.dataset.fxGuideLive)]); });
  body.querySelectorAll('[data-fx-guide-program]').forEach((b) => { b.onclick = () => {
    const [ci, pi] = b.dataset.fxGuideProgram.split(':').map(Number), ch = channels[ci], p = ch.programs[pi];
    const channel = fxFindLiveChannel(ch.id) || ch;
    if (fxCanLiveCatchup(ch, p, now)) fxLivePlayButton(b, channel, Number(p.start), Number(p.stop));
    else if (Number(p.start) <= now && now < Number(p.stop)) fxLivePlayButton(b, channel);
    else fxLiveProgramDetail(ch, p);
  }; });
}
function fxPrepareLiveEpgModal(wrap, label) {
  const previous = document.activeElement;
  const dialog = wrap.querySelector('.fx-modal');
  if (dialog) dialog.setAttribute('aria-label', label);
  const close = () => { wrap.remove(); if (previous?.isConnected) previous.focus(); };
  const button = wrap.querySelector('#fx-epg-close');
  if (button) { button.onclick = close; button.focus(); }
  wrap.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(); }
    if (e.key === 'Tab') {
      const buttons = [...wrap.querySelectorAll('button, input, select')].filter((b) => !b.disabled);
      const first = buttons[0], last = buttons[buttons.length - 1];
      if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last?.focus(); }
      else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first?.focus(); }
    }
  });
}
function fxLiveProgramDetail(ch, p) {
  const wrap = fxModal('fx-epg-modal', `<h3>${esc(ch.name)} · ${esc(p.title || '')}</h3><p>${fxTimeHM(p.start)} - ${fxTimeHM(p.stop)}</p><p class="fx-sub">${esc(p.desc || '暂无节目简介；该节目当前不可回看')}</p><div class="row-btns"><button type="button" class="btn" id="fx-epg-play">播放直播</button><button type="button" class="btn" id="fx-epg-close">关闭</button></div>`);
  wrap.querySelector('#fx-epg-play').onclick = () => fxLivePlayButton(wrap.querySelector('#fx-epg-play'), fxFindLiveChannel(ch.id) || ch);
  fxPrepareLiveEpgModal(wrap, ch.name + ' · 节目单');
}
async function showLive() {
  fxStopLivePlayback();
  if (!fxFeatureOn('live')) { fxFeatureOffPage('live', '直播频道'); return; }
  closePlayerIfOpen();
  window.scrollTo(0, 0);
  appEl.innerHTML = headerHTML('live') + `<main class="wrap fx-live-page">
    <div class="section-head fx-page-head"><h2>直播频道</h2><span class="sub" id="fx-live-sub">加载中…</span><button type="button" class="btn small" id="fx-live-refresh">刷新频道</button><button type="button" class="btn small" id="fx-live-epg-refresh">刷新节目单</button></div>
    <div id="fx-live-tabs" class="fx-chips fx-tabbar" role="tablist" aria-label="直播视图"></div>
    <div class="fx-live-toolbar"><button type="button" class="btn small" id="fx-live-probe">测速对比（前 20 个频道）</button><button type="button" class="btn small" id="fx-live-rank" aria-pressed="${FX.liveRank}">${FX.liveRank ? '已按画质/速度排序' : '按画质/速度排序'}</button><button type="button" class="btn small danger" id="fx-live-clear">清空最近观看</button></div>
    <div id="fx-live-pref-status" role="status" aria-live="polite"></div>
    <div id="fx-live-probe-status" class="help" role="status" aria-live="polite"></div>
    <div id="fx-live-epg-status" class="help" role="status" aria-live="polite"></div>
    <div id="fx-live-continue" hidden></div>
    <div id="fx-live-groups" class="fx-chips"></div>
    <div id="fx-live-body"><div class="loading"><span class="spinner"></span> 正在加载直播频道与节目单…</div></div>
  </main>`;
  const rf = $('#fx-live-refresh');
  if (rf) rf.onclick = async () => {
    rf.disabled = true;
    rf.textContent = '刷新中…';
    const res = await fxLiveApi('/api/skills/reload', { method: 'POST', body: {}, timeoutMs: 90000 });
    if (!rf.isConnected) return;
    rf.disabled = false;
    rf.textContent = '刷新频道';
    if (res.error) { toast('刷新失败：' + res.error, 3600); return; }
    FX.live = null;
    await fxLoadLive();
  };
  const probe = $('#fx-live-probe'), rank = $('#fx-live-rank'), clear = $('#fx-live-clear'), epg = $('#fx-live-epg-refresh');
  if (probe) probe.onclick = () => fxProbeLive(probe);
  if (rank) rank.onclick = () => { FX.liveRank = !FX.liveRank; FX.liveLimit = 48; fxRenderLive(); };
  if (clear) clear.onclick = () => { if (confirm('清空所有直播最近观看记录？')) fxChangeLivePreference('recent', '', clear); };
  if (epg) epg.onclick = () => fxRefreshLiveEpg(epg);
  FX.liveProbeBusy = false;
  FX.liveGuide = null;
  const page = $('#fx-live-body');
  await fxLoadLivePreferences();
  await fxLoadLive();
  if (fxLivePageCurrent(page) && FX.liveTab === 'guide') await fxLoadLiveGuide();
}

async function fxLoadLive() {
  const body = $('#fx-live-body');
  if (!body) return;
  body.innerHTML = `<div class="loading"><span class="spinner"></span> 正在加载直播频道与节目单…</div>`;
  const request = FX.liveLoadRequest = (FX.liveLoadRequest || 0) + 1;
  const res = await fxLiveApi('/api/live/channels');
  if (request !== FX.liveLoadRequest || !body.isConnected || body !== $('#fx-live-body')) return;
  if (res.error) {
    FX.live = null;
    fxRenderLiveContinue();
    body.innerHTML = `<div class="panel"><div class="status-box bad">加载直播频道失败：${esc(res.error)}</div></div>`;
    return;
  }
  FX.live = res;
  if (Array.isArray(res.health)) FX.liveHealth = res.health;
  const total = res.total || 0;
  const sub = $('#fx-live-sub');
  if (sub) sub.textContent = total ? `共 ${total} 个频道 · ${(res.groups || []).length} 个分组${res.epgPrograms ? ` · 节目单 ${res.epgPrograms} 条` : ''}` : '还没有直播源';
  fxRenderLive();
}

function fxRenderLive() {
  const body = $('#fx-live-body');
  const groupsBox = $('#fx-live-groups');
  if (!body) return;
  const res = FX.live;
  fxRenderLiveControls();
  fxRenderLiveContinue();
  if (FX.liveTab === 'guide') {
    if (groupsBox) groupsBox.innerHTML = '';
    fxRenderLiveGuide();
    return;
  }
  const issues = fxLiveIssuesHTML([...(res?.issues || []), ...(res?.epgIssues || [])]);
  if (!res || !res.total) {
    if (groupsBox) groupsBox.innerHTML = '';
    if (!fxIsAdminUser()) {
      body.innerHTML = `${issues}<div class="panel fx-guide">
        <h3>暂无直播源</h3>
        <p class="fx-sub">请联系管理员在「设置 → 资源 Skills」中添加 M3U / TXT 直播源。</p>
      </div>`;
      return;
    }
    body.innerHTML = `${issues}<div class="panel fx-guide">
      <h3>添加直播源</h3>
      <p class="fx-sub">QQTV 支持 M3U / TXT 直播源（可附带 XMLTV / gzip 节目单）与回看（catchup）。在「设置 → 资源 Skills」粘贴如下 JSON 即可加载：</p>
      <pre class="fx-code">${esc(JSON.stringify({
        id: 'live-myiptv', name: '我的直播源', type: 'live',
        url: 'https://example.com/playlist.m3u',
      }, null, 2))}</pre>
      <div class="help">M3U 支持 <code>#EXTINF</code> 的 <code>group-title</code>、<code>tvg-logo</code>、<code>tvg-id</code>、<code>catchup</code>、<code>catchup-source</code>、<code>catchup-days</code>；TXT 支持 <code>分组,#genre#</code> 格式；EPG 支持 XMLTV（可为 <code>.gz</code> 或 NAS 上的 <code>local:</code> 路径）。回看地址支持 <code>${'${(b)yyyyMMddHHmmss}'}</code> 等占位符。</div>
      <div class="row-btns"><a class="btn small" href="/admin">前往设置添加直播源</a></div>
    </div>`;
    return;
  }
  const groups = res.groups || [];
  const gSet = [];
  groups.forEach((g) => { if (gSet.indexOf(g.name) < 0) gSet.push(g.name); });
  if (groupsBox) {
    groupsBox.innerHTML = `<button type="button" class="fx-chip ${!FX.liveGroup ? 'active' : ''}" data-fx-live-group="" aria-pressed="${!FX.liveGroup}">全部（${res.total}）</button>` +
      gSet.map((g) => {
        const cnt = groups.filter((x) => x.name === g).reduce((n, x) => n + (x.channels || []).length, 0);
        return `<button type="button" class="fx-chip ${FX.liveGroup === g ? 'active' : ''}" data-fx-live-group="${esc(g)}" aria-pressed="${FX.liveGroup === g}">${esc(g)}（${cnt}）</button>`;
      }).join('') +
      `<span class="fx-live-search"><input class="input fx-live-q" id="fx-live-q" type="search" aria-label="筛选频道名称" placeholder="筛选频道名称…" value="${esc(FX.liveQuery)}">${FX.liveQuery ? `<button type="button" class="fx-live-q-clear" id="fx-live-q-clear" aria-label="清空频道筛选" title="清空筛选"><span class="ico-x" aria-hidden="true"></span></button>` : ''}</span>` +
      (FX.liveGroup || FX.liveQuery ? `<button type="button" class="btn small" id="fx-live-reset">重置筛选</button>` : '');
    groupsBox.querySelectorAll('[data-fx-live-group]').forEach((b) => {
      b.onclick = () => {
        FX.liveGroup = b.dataset.fxLiveGroup; FX.liveLimit = 48; fxRenderLive();
        $('#fx-live-groups')?.querySelectorAll('[data-fx-live-group]').forEach((group) => { if (group.dataset.fxLiveGroup === FX.liveGroup) group.focus(); });
      };
    });
    const resetLive = groupsBox.querySelector('#fx-live-reset');
    if (resetLive) resetLive.onclick = () => { FX.liveGroup = ''; FX.liveQuery = ''; FX.liveLimit = 48; fxRenderLive(); };
    const qClearLive = groupsBox.querySelector('#fx-live-q-clear');
    if (qClearLive) qClearLive.onclick = () => {
      FX.liveQuery = ''; FX.liveLimit = 48; fxRenderLive();
      const q3 = $('#fx-live-q'); if (q3) q3.focus();
    };
    const q = groupsBox.querySelector('#fx-live-q');
    if (q) {
      q.oninput = () => {
        FX.liveQuery = q.value; FX.liveLimit = 48;
        clearTimeout(FX._liveSearchTimer);
        FX._liveSearchTimer = setTimeout(() => {
          fxRenderLive();
          const q2 = $('#fx-live-q');
          if (q2) { q2.focus(); try { q2.setSelectionRange(q2.value.length, q2.value.length); } catch (e) {} }
        }, 120);
      };
    }
  }
  const allVisible = fxVisibleLiveChannels();
  const limit = Math.max(48, Number(FX.liveLimit) || 48);
  const visible = allVisible.slice(0, limit);
  const visibleSet = new Set(visible.map((ch) => ch.id));
  const favSet = new Set((FX.livePrefs.favorites || []).map((x) => x.channelId));
  const healthMap = fxLiveHealthMap();
  const cardCtx = { favorites: favSet, healthMap };
  let html = '';
  let shown = 0;
  const displayGroups = FX.liveRank || FX.liveTab === 'recent' ? [{ name: FX.liveRank ? '画质与速度排名' : '最近观看', channels: visible }] : groups;
  displayGroups.forEach((g) => {
    const chans = (g.channels || []).filter((ch) => visibleSet.has(ch.id));
    if (!chans.length) return;
    shown += chans.length;
    html += `<section class="fx-live-group"><div class="fx-live-group-head"><h3>${esc(g.name || '未分组')}</h3><span class="sub">${chans.length} 个频道</span></div>
      <div class="fx-live-grid">${chans.map((ch) => fxLiveChannelHTML(ch, cardCtx)).join('')}</div></section>`;
  });
  if (allVisible.length > visible.length) {
    html += `<div class="row-btns fx-live-more"><button type="button" class="btn" data-fx-live-more>加载更多频道（剩余 ${allVisible.length - visible.length} 个）</button></div>`;
  }
  body.innerHTML = issues + (shown ? html : `<div class="empty">${FX.liveTab === 'favorites' ? '还没有匹配的收藏频道' : FX.liveTab === 'recent' ? '还没有匹配的最近观看记录（实际播放后记录）' : '没有匹配的直播频道'}</div>`);
  body.onclick = fxLiveBodyClick;
}

async function fxLiveBodyClick(e) {
  const target = e && e.target;
  if (!target || typeof target.closest !== 'function') return;
  const jump = target.closest('[data-fx-live-jump]');
  if (jump) {
    FX.liveTab = jump.dataset.fxLiveJump || 'recent';
    FX.liveLimit = 48;
    fxRenderLive();
    return;
  }
  if (target.closest('[data-fx-live-more]')) {
    FX.liveLimit = (Number(FX.liveLimit) || 48) + 48;
    fxRenderLive();
    return;
  }
  const fav = target.closest('[data-fx-live-favorite]');
  if (fav) { fxChangeLivePreference('favorites', fav.dataset.fxLiveFavorite, fav); return; }
  const del = target.closest('[data-fx-live-delete]');
  if (del) { fxChangeLivePreference('recent', del.dataset.fxLiveDelete, del); return; }
  const compare = target.closest('[data-fx-live-compare]');
  if (compare) {
    const ch = fxFindLiveChannel(compare.dataset.fxLiveCompare);
    if (ch) fxOpenLiveCompareModal(ch);
    return;
  }
  const line = target.closest('[data-fx-live-line]');
  if (line) {
    const ch = fxFindLiveChannel(line.dataset.fxLiveChannel);
    if (ch) fxLivePlayButton(line, ch, 0, 0, line.dataset.fxLiveLine);
    return;
  }
  const epg = target.closest('[data-fx-live-epg]');
  if (epg) {
    const ch = fxFindLiveChannel(epg.dataset.fxLiveEpg);
    if (ch) fxOpenEpgModal(ch);
    return;
  }
  const play = target.closest('[data-fx-live-play]');
  if (play) {
    const ch = fxFindLiveChannel(play.dataset.fxLivePlay);
    if (ch) fxLivePlayButton(play, ch);
  }
}

function fxLiveHealthMap() {
  const now = Date.now();
  const latest = new Map();
  (FX.liveHealth || []).forEach((h) => {
    if (!h || !h.channelId || now - fxLiveTimeMs(h.at) >= 300000) return;
    const key = h.channelId + '|' + (h.lineId || '');
    const old = latest.get(key);
    if (!old || fxLiveTimeMs(h.at) >= fxLiveTimeMs(old.at)) latest.set(key, h);
  });
  const best = new Map();
  latest.forEach((raw) => {
    const h = fxLiveHealthWithQuality(raw, raw.channelId);
    const cur = best.get(h.channelId);
    if (!cur || fxCompareLiveHealth(h, cur) < 0) best.set(h.channelId, h);
  });
  return best;
}

function fxFindLiveChannel(id) {
  const groups = (FX.live && FX.live.groups) || [];
  for (const g of groups) {
    for (const ch of (g.channels || [])) if (ch.id === id) return ch;
  }
  return null;
}

function fxLiveChannelHTML(ch, ctx) {
  const now = ch.now, next = ch.next, lines = fxLiveLines(ch);
  const bestLine = fxLiveBestLine(ch), bestQuality = fxLiveBestQuality(ch);
  let prog = `<div class="fx-ch-noprog"><b>${esc(bestLine ? (bestLine.label || '线路 1') : '直播频道')}</b><span>${lines.length || 1} 条线路${bestQuality ? ' · ' + fxLiveQualityLabel(bestQuality) : ''} · 点击播放自动优选</span></div>`;
  let nextLine = '';
  if (now) {
    const cur = Date.now() / 1000;
    const total = Math.max(1, now.stop - now.start);
    const p = Math.max(0, Math.min(100, Math.round(((cur - now.start) / total) * 100)));
    prog = `<div class="fx-ch-now"><span class="fx-ch-now-label">正在播出</span><span class="fx-ch-now-title">${esc(now.title || '')}</span></div>
      <div class="fx-ch-time">${fxTimeHM(now.start)} - ${fxTimeHM(now.stop)}</div>
      <div class="progress-line fx-ch-bar"><i style="width:${p}%"></i></div>`;
    nextLine = next ? `<div class="fx-ch-next">下一档：${esc(next.title || '')}<span>${fxTimeHM(next.start)}</span></div>` : '';
  } else if (next) {
    prog = `<div class="fx-ch-now"><span class="fx-ch-now-label">即将播出</span><span class="fx-ch-now-title">${esc(next.title || '')}</span></div><div class="fx-ch-time">${fxTimeHM(next.start)} - ${fxTimeHM(next.stop)}</div>`;
  }
  const mono = esc(fxLiveMonogram(ch.name));
  const logo = `<span class="fx-ch-logo-tile"><span class="fx-ch-logo-ph" aria-hidden="true">${mono}</span>${ch.logo ? `<img class="fx-ch-logo" src="${esc(ch.logo)}" alt="" loading="lazy" decoding="async" referrerpolicy="no-referrer" data-hide-on-error="1">` : ''}</span>`;
  const favorite = ctx && ctx.favorites ? ctx.favorites.has(ch.id) : FX.livePrefs.favorites.some((x) => x.channelId === ch.id);
  const health = ctx && ctx.healthMap ? (ctx.healthMap.get(ch.id) || null) : fxBestLiveHealth(ch.id);
  const trend = fxLiveChannelSamples(ch.id);
  const spark = trend.length >= 2 ? `<div class="fx-ch-trend"><span class="fx-ch-trend-label">延迟趋势</span>${fxLiveSparklineSVG(trend.map((s) => s.ttfbMs), 108, 26)}<b class="fx-ch-trend-val lat-${fxLiveLatencyClass(trend[trend.length - 1].ttfbMs)}">${Math.round(trend[trend.length - 1].ttfbMs)}<small>ms</small></b></div>` : '';
  const qLabel = fxLiveQualityLabel(bestQuality);
  const qBadge = qLabel ? `<span class="fx-ch-quality q-${esc(String(bestQuality).toLowerCase())}">${qLabel}</span>` : '';
  const lineButtons = lines.map((line) => {
    const lq = fxLiveQualityLabel(line.quality);
    return `<button type="button" class="fx-ch-line" data-fx-live-channel="${esc(ch.id)}" data-fx-live-line="${esc(line.id)}" aria-label="播放 ${esc(ch.name)} · ${esc(line.label || line.id)}">${lq ? `<i class="q-${esc(String(line.quality).toLowerCase())}">${lq}</i>` : ''}<span>${esc(line.label || line.id)}</span></button>`;
  }).join('');
  return `<div class="fx-ch-card" data-quality="${esc(bestQuality || 'hd')}">
    <button type="button" class="fx-ch-stage" data-fx-live-play="${esc(ch.id)}" aria-label="播放 ${esc(ch.name)}">
      <span class="fx-ch-mono" aria-hidden="true">${mono}</span>
      <span class="fx-ch-top"><span class="fx-ch-live-dot"><i></i>LIVE</span>${qBadge}</span>
      <span class="fx-ch-brand">${logo}<span class="fx-ch-name-wrap"><span class="fx-ch-name">${esc(ch.name)}</span><span class="fx-ch-meta">${esc(ch.group || ch.skillName || '直播')} · ${lines.length || 1} 条线路${ch.catchup ? ' · 支持回看' : ''}</span></span></span>
    </button>
    <div class="fx-ch-body">
      <div class="fx-ch-prog">${prog}${nextLine}</div>
      ${spark}
      ${lineButtons ? `<div class="fx-ch-lines" aria-label="${esc(ch.name)} 播放线路"><span class="fx-ch-lines-label">线路</span>${lineButtons}</div>` : ''}
      <div class="fx-live-health ${health ? health.ok ? 'ok' : 'bad' : ''}">${fxLiveHealthHTML(health)}</div>
      <div class="fx-ch-actions">
        <button type="button" class="btn small primary" data-fx-live-play="${esc(ch.id)}" aria-label="播放 ${esc(ch.name)}">播放</button>
        <button type="button" class="btn small" data-fx-live-compare="${esc(ch.id)}" aria-label="对比 ${esc(ch.name)} 线路">对比</button>
        <button type="button" class="btn small" data-fx-live-epg="${esc(ch.id)}" aria-label="${esc(ch.name)} 节目单">节目单</button>
        <button type="button" class="btn small" data-fx-live-favorite="${esc(ch.id)}" aria-pressed="${favorite}" aria-label="${favorite ? '取消收藏' : '收藏'} ${esc(ch.name)}" ${FX.livePrefsError || FX.livePrefsLoading ? 'disabled' : ''}>${favorite ? '已收藏' : '收藏'}</button>
        ${FX.liveTab === 'recent' ? `<button type="button" class="btn small danger" data-fx-live-delete="${esc(ch.id)}" aria-label="删除 ${esc(ch.name)} 最近观看">删除</button>` : ''}
      </div>
    </div>
  </div>`;
}

async function fxLivePlayButton(button, ch, start, stop, lineId) {
  if (button?.disabled) return;
  if (button) button.disabled = true;
  try { await fxPlayLive(ch, start, stop, lineId); }
  catch (e) { if (button?.isConnected) toast('无法播放直播：' + ((e && e.message) || '播放失败'), 3600); }
  finally { if (button?.isConnected) button.disabled = false; }
}
function fxStopLivePlayback() {
  if (FX.livePlayback) FX.livePlayback.stopped = true;
  FX.livePlayback = null;
  FX.livePlayRequest = (FX.livePlayRequest || 0) + 1;
  fxCloseModal('fx-live-line-modal');
  fxCloseModal('fx-epg-modal');
  fxCloseModal('fx-live-compare-modal');
}
function fxLivePlaybackCurrent(ctx, generation) {
  return FX.livePlayback === ctx && !ctx.stopped && ctx.requestId === FX.livePlayRequest && ctx.hash === location.hash &&
    (fxLivePageCurrent(ctx.body) || (!!ctx.modal?.isConnected && ctx.modal === document.getElementById('fx-epg-modal'))) &&
    (generation == null || generation === P.generation) && (!ctx.opened || P.open);
}
async function fxPlayLive(ch, start, stop, lineId, keepSleepTimer = false) {
  if (!ch || !ch.id) return;
  if (FX.livePlayback) FX.livePlayback.stopped = true;
  const ctx = {
    ch, start: Number(start) || 0, stop: Number(stop) || 0, lines: fxLiveLines(ch), tried: new Set(), pending: false,
    requestId: FX.livePlayRequest = (FX.livePlayRequest || 0) + 1,
    body: $('#fx-live-body') || $('#fx-fav-body'), modal: document.getElementById('fx-epg-modal'), hash: location.hash,
    device: S.deviceId, opened: false, historyRecorded: false, stopped: false, attempt: 0,
  };
  FX.livePlayback = ctx;
  await fxAttemptLiveLine(ctx, lineId, keepSleepTimer);
}
function fxNextLiveLine(ctx) {
  if (ctx.attempt >= 8) return null;
  return ctx.lines.filter((l) => !ctx.tried.has(l.id)).sort((a, b) => {
    const health = (line) => { const h = fxLiveLatestHealth(ctx.ch.id, line.id); return h ? fxLiveHealthWithQuality(h, ctx.ch.id) : null; };
    return fxCompareLiveHealth(health(a), health(b));
  })[0];
}
async function fxAttemptLiveLine(ctx, lineId, keepSleepTimer) {
  const generation = P.generation;
  if (!fxLivePlaybackCurrent(ctx, generation) || ctx.pending || (lineId && ctx.tried.has(lineId))) return;
  if (lineId) ctx.tried.add(lineId);
  const attempt = ++ctx.attempt;
  ctx.pending = true;
  const body = { channelId: ctx.ch.id, start: ctx.start, stop: ctx.stop };
  if (lineId) body.lineId = lineId;
  const res = await fxLiveApi('/api/live/session', { method: 'POST', body });
  if (!fxLivePlaybackCurrent(ctx, generation) || attempt !== ctx.attempt) return;
  ctx.pending = false;
  if (res.error || !res.playUrl) {
    if (res.lineId) ctx.tried.add(res.lineId);
    // An unidentified server-selected failure cannot safely be retried by line.
    const next = lineId || res.lineId ? fxNextLiveLine(ctx) : null;
    if (next) { await fxAttemptLiveLine(ctx, next.id, true); return; }
    toast('无法播放直播：' + (res.error || '没有可用播放地址'), 3600);
    return;
  }
  // Session responses expose descriptors only: never fetch upstream URLs here.
  if (Array.isArray(res.lines)) ctx.lines = fxLiveLines({ lines: res.lines });
  ctx.lineId = res.lineId || lineId || ctx.lines[0]?.id || '';
  if (ctx.lineId) ctx.tried.add(ctx.lineId);
  fxCloseModal('fx-epg-modal');
  const onError = () => {
    if (!fxLivePlaybackCurrent(ctx, ctx.generation) || attempt !== ctx.activeAttempt) return false;
    if (ctx.pending) return true;
    const next = fxNextLiveLine(ctx);
    if (!next) return false;
    // Queue synchronously so the player's fatal-error handler knows we own recovery.
    void fxAttemptLiveLine(ctx, next.id, true);
    return true;
  };
  const onPlaying = () => {
    if (!fxLivePlaybackCurrent(ctx, ctx.generation) || attempt !== ctx.attempt || ctx.historyRecorded || ctx.device !== S.deviceId) return;
    ctx.historyRecorded = true;
    void fxRecordLiveHistory(ctx);
  };
  ctx.activeAttempt = attempt;
  openPlayer({
    titleId: '', titleName: ctx.ch.name,
    source: { id: 'live:' + ctx.ch.id, label: '直播 · ' + (ctx.ch.skillName || ctx.ch.group || '频道'), kind: res.kind || 'hls', episodes: [] },
    playUrl: res.playUrl, startSec: 0, episodeIndex: -1, episodeName: ctx.start ? '回看' : '直播',
    live: true, onPlaying, onError, onSwitch: () => fxOpenLiveLinePanel(ctx), keepSleepTimer: !!keepSleepTimer,
  });
  ctx.opened = true;
  ctx.generation = P.generation;
}
async function fxRecordLiveHistory(ctx) {
  const res = await fxLiveApi('/api/live/history', { method: 'POST', body: { deviceId: ctx.device, channelId: ctx.ch.id } });
  if (!fxLivePlaybackCurrent(ctx, ctx.generation) || ctx.device !== S.deviceId) return;
  if (res.error) { toast('最近观看记录保存失败：' + res.error, 3200); return; }
  FX.livePrefsRequest = (FX.livePrefsRequest || 0) + 1;
  FX.livePrefs.recent = [{ channelId: ctx.ch.id, at: Date.now() / 1000 }, ...FX.livePrefs.recent.filter((x) => x.channelId !== ctx.ch.id)];
  fxRenderLive();
  await fxLoadLivePreferences();
}
function fxOpenLiveLinePanel(ctx) {
  if (!fxLivePlaybackCurrent(ctx, ctx.generation)) return;
  const player = playerRoot.querySelector('.player');
  if (!player) return;
  const lineText = (l) => {
    const q = fxLiveQualityLabel(l.quality);
    const h = fxLiveHealthWithQuality(fxLiveLatestHealth(ctx.ch.id, l.id), ctx.ch.id);
    let extra = '';
    if (h) extra = h.ok ? ` · 首包 ${Math.round(Number(h.ttfbMs) || 0)} ms` : ' · 不可用';
    return `${q ? q + ' · ' : ''}${l.label || l.id}${extra}`;
  };
  const panel = fxOpenPlayerPanel(player, 'fx-live-line-modal', '直播线路', `<div role="group" aria-label="直播线路"><p class="help">${esc(ctx.ch.name)} · ${ctx.start ? '回看' : '直播'} · 故障时每条线路最多尝试一次；按画质与速度优选</p><div class="fx-live-lines">${ctx.lines.map((l) => `<button type="button" class="btn small" data-fx-player-line="${esc(l.id)}" aria-pressed="${ctx.lineId === l.id}" ${ctx.pending ? 'disabled' : ''}>${esc(lineText(l))}${ctx.lineId === l.id ? ' · 当前' : ''}</button>`).join('') || '<p class="help">该频道未提供可切换的线路</p>'}</div><div class="row-btns"><button type="button" class="btn small" data-fx-player-compare>线路对比与测速</button></div></div>`);
  if (!panel) return;
  panel.setAttribute('role', 'dialog'); panel.setAttribute('aria-label', '直播线路');
  const x = panel.querySelector('[data-fx-pp-close]');
  if (x) x.setAttribute('aria-label', '关闭直播线路');
  panel.onkeydown = (e) => { if (e.key === 'Escape') { e.stopPropagation(); panel.remove(); document.getElementById('p-switch')?.focus(); } };
  panel.querySelectorAll('[data-fx-player-line]').forEach((b) => { b.onclick = () => {
    if (!fxLivePlaybackCurrent(ctx, ctx.generation) || ctx.pending || b.dataset.fxPlayerLine === ctx.lineId) return;
    panel.remove();
    fxPlayLive({ ...ctx.ch, lines: ctx.lines }, ctx.start, ctx.stop, b.dataset.fxPlayerLine, true);
  }; });
  const compare = panel.querySelector('[data-fx-player-compare]');
  if (compare) compare.onclick = () => { panel.remove(); fxOpenLiveCompareModal({ ...ctx.ch, lines: ctx.lines }); };
  (panel.querySelector('[data-fx-player-line]') || x)?.focus();
}

function fxLiveCompareRows(ch) {
  const best = fxPickBestLiveLine(ch);
  const rows = fxLiveLines(ch).map((line, idx) => {
    const h = fxLiveLatestHealth(ch.id, line.id);
    return { line, idx, health: h ? fxLiveHealthWithQuality(h, ch.id) : null };
  });
  rows.sort((a, b) => fxLiveQualityRank(b.line.quality) - fxLiveQualityRank(a.line.quality) ||
    fxCompareLiveHealth(a.health, b.health) || a.idx - b.idx);
  return { rows, bestId: best ? best.id : '' };
}
function fxLiveCompareMetrics(h) {
  if (!h) return '<div class="fx-cmp-metrics muted">尚未测速 · 点击「测速对比」获取首包速度与采样码率</div>';
  const at = h.at ? new Date(fxLiveTimeMs(h.at)).toLocaleString() : '';
  const tail = at ? ' · ' + esc(at) : '';
  if (!h.ok) return `<div class="fx-cmp-metrics"><span class="fx-live-pill bad">不可用</span> <span class="fx-health-err">${esc(h.error || '检测失败')}</span>${tail}</div>`;
  const ms = Math.round(Number(h.ttfbMs) || 0);
  const kbps = Math.round(Number(h.kbps) || 0);
  return `<div class="fx-cmp-metrics"><span class="fx-live-pill ok">可用</span> <span class="fx-cmp-kv lat-${fxLiveLatencyClass(ms)}">首包 <b>${ms}</b> ms</span> <span class="fx-cmp-kv">采样 <b>${fxLiveFormatSpeed(kbps)}</b></span>${h.bytes ? ` <span class="fx-cmp-kv">样本 <b>${Math.round(Number(h.bytes) / 1024)} KB</b></span>` : ''}${tail}</div>`;
}
function fxRenderLiveCompareModal(ch, message) {
  if (!ch) return;
  const wrap = document.getElementById('fx-live-compare-modal');
  if (!wrap) return;
  const box = wrap.querySelector('#fx-live-compare-content');
  if (!box) return;
  const { rows, bestId } = fxLiveCompareRows(ch);
  const maxMs = Math.max(1, ...rows.map(({ health }) => health && health.ok ? Number(health.ttfbMs) || 0 : 0));
  const logo = ch.logo ? `<img class="fx-cmp-head-logo" src="${esc(ch.logo)}" alt="" loading="lazy" referrerpolicy="no-referrer" data-hide-on-error="1">` : '';
  const ready = rows.filter(({ health }) => health && health.ok).length;
  box.innerHTML = `<div class="fx-cmp-head">${logo}<div><h3>${esc(ch.name)} · 线路对比</h3><small>${esc(ch.group || '直播')} · ${rows.length} 条线路 · 画质与首包速度优先，自动优选最高画质中速度最快的可用线路</small></div></div>
    <div class="fx-cmp-summary"><span class="fx-cmp-sum"><b>${rows.length}</b> 条线路</span><span class="fx-cmp-sum c-green"><b>${ready}</b> 条已测可用</span><span class="fx-cmp-sum c-blue">自动优选：<b>${esc((rows.find((r) => r.line.id === bestId) || {}).line ? (rows.find((r) => r.line.id === bestId).line.label || '线路') : '—')}</b></span></div>
    <div class="fx-cmp-list" role="list">${rows.map(({ line, health }) => {
      const ql = fxLiveQualityLabel(line.quality);
      const best = line.id === bestId;
      const ms = health && health.ok ? Math.max(0, Number(health.ttfbMs) || 0) : 0;
      const meter = health && health.ok ? `<div class="fx-cmp-meter" aria-hidden="true"><i class="lat-${fxLiveLatencyClass(ms)}" style="width:${Math.max(8, Math.min(100, Math.round((ms / maxMs) * 100)))}%"></i></div>` : '';
      const samples = fxLiveLineSamples(ch.id, line.id);
      const spark = samples.length >= 2 ? `<div class="fx-cmp-spark">${fxLiveSparklineSVG(samples.map((s) => s.ttfbMs), 132, 30)}<span class="lat-${fxLiveLatencyClass(samples[samples.length - 1].ttfbMs)}">延迟趋势 · 最近 <b>${Math.round(samples[samples.length - 1].ttfbMs)}</b> ms</span></div>` : '';
      return `<div class="fx-cmp-row ${best ? 'best' : ''}" role="listitem" data-fx-cmp-channel="${esc(ch.id)}" data-fx-cmp-line="${esc(line.id)}">
        <div class="fx-cmp-main">
          <div class="fx-cmp-title">${ql ? `<span class="fx-cmp-badge q-${esc(String(line.quality).toLowerCase())}">${ql}</span>` : ''}<span>${esc(line.label || line.id)}</span>${best ? '<span class="fx-cmp-best">智能优选</span>' : ''}</div>
          ${fxLiveCompareMetrics(health)}
          ${meter}${spark}
        </div>
        <button type="button" class="btn small ${best ? 'primary' : ''}" data-fx-compare-play="${esc(line.id)}" aria-label="播放 ${esc(ch.name)} · ${esc(line.label || line.id)}">播放</button>
      </div>`;
    }).join('') || '<div class="empty">该频道暂无可用线路</div>'}</div>
    <div class="fx-cmp-status" id="fx-live-compare-status" role="status" aria-live="polite">${esc(message || '')}</div>
    <div class="fx-cmp-actions">
      <button type="button" class="btn small" id="fx-live-compare-probe">测速对比</button>
      <button type="button" class="btn primary" id="fx-live-compare-auto">自动优选播放</button>
      <button type="button" class="btn" id="fx-live-compare-close">关闭</button>
    </div>`;
  const liveChannel = () => fxFindLiveChannel(ch.id) || ch;
  box.querySelectorAll('[data-fx-compare-play]').forEach((b) => {
    b.onclick = () => {
      const lineId = b.dataset.fxComparePlay;
      fxCloseModal('fx-live-compare-modal');
      fxLivePlayButton(null, liveChannel(), 0, 0, lineId);
    };
  });
  const probe = box.querySelector('#fx-live-compare-probe');
  if (probe) probe.onclick = async () => {
    if (probe.disabled) return;
    probe.disabled = true;
    const status = box.querySelector('#fx-live-compare-status');
    if (status) status.textContent = `正在从 NAS 检测 ${ch.name} 的 ${fxLiveLines(ch).length} 条线路…`;
    const res = await fxLiveApi('/api/live/probe', { method: 'POST', body: { channelIds: [ch.id] }, timeoutMs: 95000 });
    if (document.getElementById('fx-live-compare-modal') !== wrap) return;
    if (res.error) {
      fxRenderLiveCompareModal(ch, '检测失败：' + res.error);
      return;
    }
    const results = (Array.isArray(res.results) ? res.results : []).filter((h) => h && h.channelId === ch.id).map((h) => fxLiveHealthWithQuality(h, ch.id));
    const keys = new Set(results.map((h) => h.channelId + ':' + h.lineId));
    FX.liveHealth = (Array.isArray(FX.liveHealth) ? FX.liveHealth : []).filter((h) => !keys.has(h.channelId + ':' + h.lineId)).concat(results);
    fxRenderLiveCompareModal(ch, `检测完成：${results.filter((h) => h.ok).length} / ${results.length} 条线路可用，已按画质与速度更新排序。`);
    if (fxLivePageCurrent($('#fx-live-body'))) fxRenderLive();
  };
  const auto = box.querySelector('#fx-live-compare-auto');
  if (auto) auto.onclick = () => {
    fxCloseModal('fx-live-compare-modal');
    fxLivePlayButton(null, liveChannel());
  };
  const close = box.querySelector('#fx-live-compare-close');
  if (close) close.onclick = () => fxCloseModal('fx-live-compare-modal');
}
function fxOpenLiveCompareModal(ch) {
  if (!ch) return;
  const wrap = fxModal('fx-live-compare-modal', `<div id="fx-live-compare-content"></div>`);
  fxRenderLiveCompareModal(ch, '点击「测速对比」从 NAS 实测各线路首包速度与采样码率；播放时默认按画质与速度自动优选。');
  const auto = wrap.querySelector('#fx-live-compare-auto');
  if (auto) auto.focus();
}

async function fxOpenEpgModal(ch) {
  const wrap = fxModal('fx-epg-modal', `<h3>${esc(ch.name)} · 节目单</h3><div id="fx-epg-body"><div class="loading"><span class="spinner"></span> 正在读取节目单…</div></div><div class="row-btns"><button type="button" class="btn small" id="fx-epg-play">播放直播</button><button type="button" class="btn small" id="fx-epg-close">关闭</button></div>`);
  fxPrepareLiveEpgModal(wrap, ch.name + ' · 节目单');
  wrap.querySelector('#fx-epg-play').onclick = () => fxLivePlayButton(wrap.querySelector('#fx-epg-play'), ch);
  const body = wrap.querySelector('#fx-epg-body');
  const page = $('#fx-live-body');
  const res = await fxLiveApi('/api/live/epg?channelId=' + encodeURIComponent(ch.id));
  if (!body?.isConnected || wrap !== document.getElementById('fx-epg-modal') || !fxLivePageCurrent(page)) return;
  if (res.error) { body.innerHTML = `<div class="status-box bad">读取节目单失败：${esc(res.error)}</div>`; return; }
  const programs = res.programs || [];
  if (!programs.length) { body.innerHTML = `<div class="empty" style="padding:16px 0">该频道暂无节目单数据</div>`; return; }
  const now = Number(res.now) || Math.floor(Date.now() / 1000);
  const days = [];
  programs.forEach((p) => { const ds = fxDateStr(p.start); if (days.indexOf(ds) < 0) days.push(ds); });
  let curDay = days[0];
  const render = () => {
    const list = programs.filter((p) => fxDateStr(p.start) === curDay);
    body.innerHTML = `<div class="fx-chips fx-epg-days">${days.map((d) => `<button type="button" class="fx-chip ${d === curDay ? 'active' : ''}" data-fx-epg-day="${esc(d)}">${esc(d)}</button>`).join('')}</div>
      <div class="fx-epg-list">${list.map((p) => {
        const isNow = p.start <= now && now < p.stop;
        const past = p.stop <= now;
        const canCatch = fxCanLiveCatchup({ catchup: res.catchup, catchupDays: res.catchupDays ?? ch.catchupDays }, p, now);
        return `<div class="fx-epg-row ${isNow ? 'now' : ''} ${past ? 'past' : ''}">
          <div class="fx-epg-time">${fxTimeHM(p.start)}<br><small>${fxTimeHM(p.stop)}</small></div>
          <div class="fx-epg-main"><div class="fx-epg-title">${isNow ? '<span class="tag rec">直播中</span> ' : ''}${esc(p.title || '')}</div>${p.desc ? `<div class="fx-epg-desc">${esc(p.desc)}</div>` : ''}</div>
          <div class="fx-epg-act">${canCatch ? `<button class="btn small" data-fx-epg-catch="${p.start}:${p.stop}">回看</button>` : ''}</div>
        </div>`;
      }).join('')}</div>`;
    body.querySelectorAll('[data-fx-epg-day]').forEach((b) => { b.onclick = () => { curDay = b.dataset.fxEpgDay; render(); }; });
    body.querySelectorAll('[data-fx-epg-catch]').forEach((b) => {
      b.onclick = () => {
        const parts = b.dataset.fxEpgCatch.split(':');
        fxLivePlayButton(b, ch, Number(parts[0]), Number(parts[1]));
      };
    });
  };
  render();
}

// ================= FAVORITES PAGE =================
async function showFavorites() {
  if (!fxFeatureOn('favorites')) { fxFeatureOffPage('favorites', '收藏'); return; }
  closePlayerIfOpen();
  window.scrollTo(0, 0);
  const sort = ['recent', 'title', 'rating'].includes(FX.favoritesSort) ? FX.favoritesSort : 'recent';
  FX.favoritesSort = sort;
  appEl.innerHTML = headerHTML('favorites') + `<main class="wrap">
    <div class="section-head fx-page-head"><h2>收藏</h2><span class="sub" id="fx-fav-sub">加载中…</span><button class="btn small" id="fx-fav-refresh">刷新</button></div>
    <div class="fx-controlbar">
      <div class="fx-search-field">
        <input class="input" id="fx-fav-q" type="search" value="${esc(FX.favoritesQuery || '')}" placeholder="搜索收藏影片或直播频道…" aria-label="搜索收藏" enterkeyhint="search">
        <button type="button" class="btn small" id="fx-fav-q-clear" ${String(FX.favoritesQuery || '').trim() ? '' : 'hidden'}>清空</button>
      </div>
      <label class="fx-sort-label">排序
        <select class="input fx-sort-select" id="fx-fav-sort" aria-label="收藏排序">
          <option value="recent" ${sort === 'recent' ? 'selected' : ''}>最近收藏</option>
          <option value="title" ${sort === 'title' ? 'selected' : ''}>按片名</option>
          <option value="rating" ${sort === 'rating' ? 'selected' : ''}>按评分</option>
        </select>
      </label>
    </div>
    <div id="fx-fav-body"><div class="loading"><span class="spinner"></span> 正在读取收藏…</div></div>
  </main>`;
  const rf = $('#fx-fav-refresh');
  if (rf) rf.onclick = fxLoadFavorites;
  const q = $('#fx-fav-q'), qClear = $('#fx-fav-q-clear'), sortSel = $('#fx-fav-sort');
  if (q) q.oninput = () => {
    FX.favoritesQuery = q.value || '';
    if (qClear) qClear.hidden = !String(FX.favoritesQuery).trim();
    fxRenderFavoritesView();
  };
  if (qClear) qClear.onclick = () => {
    FX.favoritesQuery = '';
    if (q) { q.value = ''; q.focus(); }
    qClear.hidden = true;
    fxRenderFavoritesView();
  };
  if (sortSel) sortSel.onchange = () => {
    FX.favoritesSort = ['recent', 'title', 'rating'].includes(sortSel.value) ? sortSel.value : 'recent';
    fxRenderFavoritesView();
  };
  const body = $('#fx-fav-body');
  if (body) body.onclick = async (e) => {
    const reset = e.target.closest('[data-fx-fav-reset]');
    if (reset) {
      FX.favoritesQuery = '';
      if (q) q.value = '';
      if (qClear) qClear.hidden = true;
      fxRenderFavoritesView();
      return;
    }
    const liveDel = e.target.closest('[data-fx-fav-live-del]');
    if (liveDel) {
      e.stopPropagation();
      liveDel.disabled = true;
      const id = liveDel.dataset.fxFavLiveDel;
      if (!confirm('取消收藏该直播频道？')) { liveDel.disabled = false; return; }
      const r = await api('/api/live/favorites?deviceId=' + encodeURIComponent(S.deviceId) + '&channelId=' + encodeURIComponent(id), { method: 'DELETE' });
      if (r.error) { toast('取消收藏直播频道失败：' + r.error, 3000); liveDel.disabled = false; return; }
      toast('已取消收藏直播频道', 1600);
      FX.livePrefs.favorites = (FX.livePrefs.favorites || []).filter((x) => x.channelId !== id);
      fxRenderFavoritesView();
      fxLoadFavorites();
      return;
    }
    const livePlay = e.target.closest('[data-fx-fav-live-play]');
    if (livePlay) {
      e.stopPropagation();
      const ch = fxFindLiveChannel(livePlay.dataset.fxFavLivePlay);
      if (ch) fxLivePlayButton(livePlay, ch);
      return;
    }
    const del = e.target.closest('[data-fx-fav-del]');
    if (del) {
      e.stopPropagation();
      del.disabled = true;
      const id = del.dataset.fxFavDel;
      if (!confirm('取消收藏该影片？')) { del.disabled = false; return; }
      const r = await api('/api/favorites/' + encodeURIComponent(id) + '?deviceId=' + encodeURIComponent(S.deviceId), { method: 'DELETE' });
      if (r.error) { toast('取消收藏失败：' + r.error, 3000); del.disabled = false; return; }
      toast('已取消收藏', 1600);
      FX.favItems = (FX.favItems || []).filter((it) => (it.titleId || '') !== id);
      fxRenderFavoritesView();
      fxLoadFavorites();
      return;
    }
    const card = e.target.closest('[data-fx-open-title]');
    if (card) openTitleFromCard(card.dataset.fxOpenTitle);
  };
  await fxLoadFavorites();
}

function fxFavFiltered() {
  const query = String(FX.favoritesQuery || '').trim().toLowerCase();
  const sort = FX.favoritesSort || 'recent';
  const items = (FX.favItems || []).filter((it) => !query || [it.title, it.titleId, it.year].filter(Boolean).join(' ').toLowerCase().includes(query));
  items.sort((a, b) => {
    if (sort === 'title') return String(a.title || a.titleId || '').localeCompare(String(b.title || b.titleId || ''), 'zh-CN');
    if (sort === 'rating') return (Number(b.rating) || 0) - (Number(a.rating) || 0);
    return (Date.parse(b.at) || 0) - (Date.parse(a.at) || 0);
  });
  return items;
}

function fxFavLiveItems() {
  if (!fxFeatureOn('live')) return [];
  const out = [];
  const seen = new Set();
  ((FX.livePrefs && FX.livePrefs.favorites) || []).forEach((item) => {
    if (!item || !item.channelId || seen.has(item.channelId)) return;
    const ch = fxFindLiveChannel(item.channelId);
    if (!ch) return;
    seen.add(item.channelId);
    out.push({ channelId: item.channelId, at: item.at, ch });
  });
  return out;
}

function fxFavLiveFiltered() {
  const query = String(FX.favoritesQuery || '').trim().toLowerCase();
  const sort = FX.favoritesSort || 'recent';
  const items = fxFavLiveItems().filter((it) => !query || [it.ch.name, it.ch.group, it.ch.skillName, it.ch.id, it.ch.now && it.ch.now.title].filter(Boolean).join(' ').toLowerCase().includes(query));
  items.sort((a, b) => {
    if (sort === 'title') return String(a.ch.name || a.channelId).localeCompare(String(b.ch.name || b.channelId), 'zh-CN');
    return (fxLiveTimeMs(b.at) || 0) - (fxLiveTimeMs(a.at) || 0);
  });
  return items;
}

function fxRenderFavoritesView() {
  const body = $('#fx-fav-body');
  const sub = $('#fx-fav-sub');
  if (!body) return;
  const all = Array.isArray(FX.favItems) ? FX.favItems : [];
  const view = fxFavFiltered();
  const allLive = fxFavLiveItems();
  const viewLive = fxFavLiveFiltered();
  const q = String(FX.favoritesQuery || '').trim();
  if (sub) {
    if (!all.length && !allLive.length) sub.textContent = '还没有收藏';
    else sub.textContent = `共 ${all.length} 部影片${allLive.length ? ` · ${allLive.length} 个直播频道` : ''}${q ? ` · 匹配 ${view.length + viewLive.length} 项` : ''}`;
  }
  const qClear = $('#fx-fav-q-clear');
  if (qClear) qClear.hidden = !q;
  const err = FX.favLiveError ? `<div class="status-box bad">读取直播收藏失败：${esc(FX.favLiveError)}</div>` : '';
  if (!all.length && !allLive.length) {
    body.innerHTML = `${err}<div class="panel"><div class="empty">还没有收藏任何内容。<br><br>在影片详情页点击「收藏」，或在直播页点击「收藏」，想看的影片和频道就会出现在这里。<br><br><a class="btn small primary" href="/#/">去首页找片</a> <a class="btn small" href="/#/live">去直播页</a></div></div>`;
    return;
  }
  if (!view.length && !viewLive.length) {
    body.innerHTML = `<div class="panel"><div class="empty">没有匹配“${esc(q)}”的收藏。<br><br><button type="button" class="btn small" data-fx-fav-reset>清空搜索</button></div></div>`;
    return;
  }
  const parts = [];
  if (view.length) {
    parts.push(`<section class="fx-fav-section"><div class="section-head fx-fav-sec-head"><h3>影片收藏</h3><span class="sub">${view.length} 部${q ? ' · 匹配' : ''}</span></div><div class="fx-card-grid">${view.map(fxFavCardHTML).join('')}</div></section>`);
  }
  if (viewLive.length) {
    parts.push(`<section class="fx-fav-section"><div class="section-head fx-fav-sec-head"><h3>直播收藏</h3><span class="sub">${viewLive.length} 个频道${q ? ' · 匹配' : ''}</span></div><div class="fx-fav-live-grid">${viewLive.map(fxFavLiveCardHTML).join('')}</div></section>`);
  }
  body.innerHTML = err + parts.join('');
}

async function fxLoadFavorites() {
  const body = $('#fx-fav-body');
  if (!body) return;
  body.innerHTML = `<div class="loading"><span class="spinner"></span> 正在读取收藏…</div>`;
  const dev = S.deviceId;
  const liveOn = fxFeatureOn('live');
  const safe = (promise) => Promise.resolve(promise).catch((e) => ({ error: String((e && e.message) || e) }));
  const [res, prefsRes] = await Promise.all([
    safe(api('/api/favorites?deviceId=' + encodeURIComponent(dev))),
    liveOn ? safe(api('/api/live/preferences?deviceId=' + encodeURIComponent(dev))) : Promise.resolve({ favorites: [], recent: [] }),
  ]);
  let chanRes = null;
  if (liveOn && prefsRes && !prefsRes.error && Array.isArray(prefsRes.favorites) && prefsRes.favorites.length) {
    chanRes = await safe(api('/api/live/channels'));
  }
  if (!document.getElementById('fx-fav-body')) return;
  if (res.error) { body.innerHTML = `<div class="panel"><div class="status-box bad">读取收藏失败：${esc(res.error)}</div></div>`; return; }
  FX.favItems = Array.isArray(res.items) ? res.items : [];
  FX.favLiveError = '';
  if (liveOn) {
    if (prefsRes && !prefsRes.error) {
      FX.livePrefs = { favorites: Array.isArray(prefsRes.favorites) ? prefsRes.favorites : [], recent: Array.isArray(prefsRes.recent) ? prefsRes.recent : [] };
    } else if (prefsRes && prefsRes.error) {
      FX.favLiveError = prefsRes.error;
    }
    if (chanRes) {
      if (!chanRes.error && chanRes.groups) {
        FX.live = chanRes;
        if (Array.isArray(chanRes.health)) FX.liveHealth = chanRes.health;
      } else if (chanRes.error) {
        FX.favLiveError = FX.favLiveError || chanRes.error;
      }
    }
  }
  fxRenderFavoritesView();
}

function fxFavCardHTML(it) {
  const id = it.titleId || '';
  const prog = it.progress && !it.progress.completed ? pct(it.progress) : 0;
  const bits = [];
  if (it.year) bits.push(String(it.year));
  if (it.rating > 0) bits.push('★ ' + Number(it.rating).toFixed(1));
  if (it.sourceCount > 0) bits.push(it.sourceCount + ' 个源');
  if (it.missing) bits.push('影片已下线');
  let progLine = '';
  if (it.progress) progLine = it.progress.completed ? `<div class="fx-card-prog done">已看完</div>` : `<div class="fx-card-prog">${esc(epContinueText(it.progress) || '继续播放')}${prog ? ` · 已看 ${prog}%` : ''}</div>`;
  const poster = it.poster ? coverImgHTML(it.poster) : coverImgHTML('');
  return `<div class="fx-pcard ${it.missing ? 'missing' : ''}" ${it.missing ? '' : `data-fx-open-title="${esc(id)}"`}>
    <div class="fx-pcard-cover" style="${coverStyle(id || it.title || 'x')}">
      ${poster}
      ${it.year ? `<span class="badge">${it.year}</span>` : ''}
      ${it.rating > 0 ? `<span class="badge right">★ ${Number(it.rating).toFixed(1)}</span>` : ''}
      <div class="cover-title">${esc(it.title || id)}</div>
      ${prog ? `<div class="progress-line"><i style="width:${prog}%"></i></div>` : ''}
    </div>
    <div class="fx-pcard-body">
      <div class="card-name">${esc(it.title || id)}</div>
      <div class="fx-card-meta">${esc(bits.join(' · ')) || '&nbsp;'}</div>
      ${progLine}
      <div class="fx-card-actions">
        ${it.missing ? '<span class="fx-inline-note">无法打开</span>' : `<button class="btn small" data-fx-open-title="${esc(id)}">查看</button>`}
        <button class="btn small danger" data-fx-fav-del="${esc(id)}">取消收藏</button>
      </div>
    </div>
  </div>`;
}

function fxFavLiveCardHTML(it) {
  const ch = it.ch || {};
  const id = ch.id || it.channelId || '';
  const name = ch.name || id;
  const group = ch.group || ch.skillName || '直播';
  const mono = esc(fxLiveMonogram(name));
  const logo = ch.logo ? `<img class="fx-fav-live-logo" src="${esc(ch.logo)}" alt="" loading="lazy" decoding="async" referrerpolicy="no-referrer" data-hide-on-error="1">` : '';
  const nowTitle = ch.now && ch.now.title ? ch.now.title : '';
  const whenMs = fxLiveTimeMs(it.at);
  const when = whenMs ? `收藏于 ${esc(fmtRel(new Date(whenMs).toISOString()))}` : '';
  const quality = fxLiveQualityLabel(fxLiveBestQuality(ch));
  return `<div class="fx-fav-live-card" data-fx-live-card="${esc(id)}">
    <button type="button" class="fx-fav-live-main" data-fx-fav-live-play="${esc(id)}" aria-label="播放直播 ${esc(name)}">
      <span class="fx-fav-live-thumb">
        <span class="fx-fav-live-mono" aria-hidden="true">${mono}</span>
        ${logo}
        <span class="fx-fav-live-live"><i></i>LIVE</span>
        ${quality ? `<span class="fx-fav-live-quality">${esc(quality)}</span>` : ''}
        <span class="fx-fav-live-play" aria-hidden="true"></span>
      </span>
      <span class="fx-fav-live-info">
        <b>${esc(name)}</b>
        <small>${esc(group)}${nowTitle ? ' · ' + esc(nowTitle) : ''}</small>
        ${when ? `<em>${when}</em>` : ''}
      </span>
    </button>
    <div class="fx-fav-live-actions"><button type="button" class="btn small danger" data-fx-fav-live-del="${esc(id)}">取消收藏</button></div>
  </div>`;
}

// ================= FOLLOWS PAGE =================
async function showFollows() {
  if (!fxFeatureOn('follows')) { fxFeatureOffPage('follows', '追更'); return; }
  closePlayerIfOpen();
  window.scrollTo(0, 0);
  appEl.innerHTML = headerHTML('follows') + `<main class="wrap">
    <div class="section-head fx-page-head"><h2>追更</h2><span class="sub" id="fx-follows-count">加载中…</span>
      <button class="btn small" id="fx-follows-refresh">刷新</button>
      <button class="btn small primary" id="fx-follows-check">检查更新</button>
      <button class="btn small" id="fx-follows-readall">全部标为已读</button>
    </div>
    <div class="fx-controlbar"><div id="fx-follow-filters" class="fx-chips fx-tabbar" role="tablist" aria-label="追更筛选"></div></div>
    <div id="fx-follows-body"><div class="loading"><span class="spinner"></span> 正在读取追更列表…</div></div>
  </main>`;
  const refresh = $('#fx-follows-refresh'), check = $('#fx-follows-check'), readall = $('#fx-follows-readall');
  if (refresh) refresh.onclick = fxLoadFollows;
  if (check) check.onclick = async () => {
    check.disabled = true;
    const res = await api('/api/tasks/run', { method: 'POST', body: { id: 'check-follows' } });
    check.disabled = false;
    if (res.error) { toast('检查更新失败：' + res.error, 3200); return; }
    toast((res.ok ? '检查完成：' : '检查结束：') + ((res.item && res.item.lastMessage) || ''), 3400);
    fxLoadFollows();
    fxRefreshFollowBadge(true);
  };
  if (readall) readall.onclick = async () => {
    const items = (FX.followItems || FX.follows || []).filter((it) => Number(it.unread) > 0);
    if (!items.length) { toast('没有未读更新'); return; }
    readall.disabled = true;
    for (const it of items) {
      await api('/api/follows', { method: 'POST', body: { deviceId: S.deviceId, titleId: it.titleId, read: true } });
    }
    readall.disabled = false;
    toast('已全部标为已读');
    fxLoadFollows();
    fxRefreshFollowBadge(true);
  };
  const body = $('#fx-follows-body');
  if (body) body.onclick = async (e) => {
    const cacheToggle = e.target.closest('[data-fx-follow-cache]');
    if (cacheToggle) {
      e.stopPropagation();
      if (cacheToggle.disabled) return;
      cacheToggle.disabled = true;
      const id = cacheToggle.dataset.fxFollowCache;
      const item = (FX.followItems || []).find((x) => x.titleId === id);
      const want = !(item && item.autoCache);
      const r = await api('/api/follows', { method: 'POST', body: { deviceId: S.deviceId, titleId: id, autoCache: want } });
      if (r.error) { toast('设置自动缓存失败：' + r.error, 3000); cacheToggle.disabled = false; return; }
      if (item) item.autoCache = want;
      toast(want ? '已开启自动缓存：追更发现新集会自动缓存到本地' : '已关闭自动缓存', 2000);
      fxRenderFollowsView();
      fxRefreshFollowBadge(true);
      return;
    }
    const read = e.target.closest('[data-fx-follow-read]');
    if (read) {
      e.stopPropagation();
      if (read.disabled) return;
      read.disabled = true;
      const id = read.dataset.fxFollowRead;
      const r = await api('/api/follows', { method: 'POST', body: { deviceId: S.deviceId, titleId: id, read: true } });
      if (r.error) { toast('标记已读失败：' + r.error, 3000); read.disabled = false; return; }
      toast('已标为已读', 1600);
      fxLoadFollows();
      fxRefreshFollowBadge(true);
      return;
    }
    const card = e.target.closest('[data-fx-follow-open]');
    if (card) {
      const id = card.dataset.fxFollowOpen;
      const f = (FX.followItems || []).find((x) => x.titleId === id);
      if (f && Number(f.unread) > 0) {
        api('/api/follows', { method: 'POST', body: { deviceId: S.deviceId, titleId: id, read: true } });
        fxRefreshFollowBadge(true);
      }
      openTitleFromCard(id);
      return;
    }
    const un = e.target.closest('[data-fx-follow-un]');
    if (un) {
      e.stopPropagation();
      un.disabled = true;
      const id = un.dataset.fxFollowUn;
      if (!confirm('取消追更该影片？')) { un.disabled = false; return; }
      const r = await api('/api/follows/' + encodeURIComponent(id) + '?deviceId=' + encodeURIComponent(S.deviceId), { method: 'DELETE' });
      if (r.error) { toast('取消追更失败：' + r.error, 3000); un.disabled = false; return; }
      toast('已取消追更');
      FX.followItems = (FX.followItems || []).filter((x) => x.titleId !== id);
      fxRenderFollowsView();
      fxLoadFollows();
      fxRefreshFollowBadge(true);
    }
  };
  await fxLoadFollows();
}

function fxRenderFollowsView() {
  const body = $('#fx-follows-body');
  const cnt = $('#fx-follows-count');
  const filters = $('#fx-follow-filters');
  if (!body) return;
  const items = Array.isArray(FX.followItems) ? FX.followItems : [];
  const unread = items.reduce((m, it) => m + (Number(it.unread) || 0), 0);
  const missing = items.filter((it) => it.missing).length;
  const unreadItems = items.filter((it) => Number(it.unread) > 0);
  const filter = ['all', 'unread', 'missing'].includes(FX.followsFilter) ? FX.followsFilter : 'all';
  FX.followsFilter = filter;
  if (cnt) cnt.textContent = `${items.length} 部追更中${unread > 0 ? ` · ${unread} 条未读更新` : ''}${missing ? ` · ${missing} 部已下线` : ''}`;
  if (filters) {
    const defs = [['all', `全部（${items.length}）`], ['unread', `有更新（${unreadItems.length}）`], ['missing', `已下线（${missing}）`]];
    filters.innerHTML = defs.map(([id, label]) => `<button type="button" class="fx-chip ${filter === id ? 'active' : ''}" role="tab" aria-selected="${filter === id}" data-fx-follow-filter="${id}">${label}</button>`).join('');
    filters.querySelectorAll('[data-fx-follow-filter]').forEach((b) => {
      b.onclick = () => { FX.followsFilter = b.dataset.fxFollowFilter || 'all'; fxRenderFollowsView(); };
    });
  }
  const view = items.filter((it) => filter === 'all' ? true : filter === 'unread' ? Number(it.unread) > 0 : !!it.missing);
  if (!items.length) {
    body.innerHTML = `<div class="panel"><div class="empty">还没有追更的影片。<br><br>观看过的多集剧集会从观看记录自动订阅更新；追更发现新集后会通过站内未读角标与 Webhook 提醒，开启「自动缓存」还会自动缓存新集到本地。<br><br><a class="btn small primary" href="/#/">去首页找片</a></div></div>`;
    return;
  }
  if (!view.length) {
    body.innerHTML = `<div class="panel"><div class="empty">${filter === 'unread' ? '暂时没有未读更新，说明追更影片都还是最新状态。' : '没有已下线的追更影片。'}<br><br><button type="button" class="btn small" data-fx-follow-reset>查看全部追更</button></div></div>`;
    return;
  }
  body.innerHTML = `<div class="fx-follow-list" role="list">${view.map(fxFollowRowHTML).join('')}</div>`;
  const reset = body.querySelector('[data-fx-follow-reset]');
  if (reset) reset.onclick = () => { FX.followsFilter = 'all'; fxRenderFollowsView(); };
}

async function fxLoadFollows() {
  const body = $('#fx-follows-body');
  if (!body) return;
  body.innerHTML = `<div class="loading"><span class="spinner"></span> 正在读取追更列表…</div>`;
  const res = await api('/api/follows?deviceId=' + encodeURIComponent(S.deviceId));
  if (!document.getElementById('fx-follows-body')) return;
  if (res.error) { body.innerHTML = `<div class="panel"><div class="status-box bad">读取追更失败：${esc(res.error)}</div></div>`; return; }
  FX.followItems = Array.isArray(res.items) ? res.items : [];
  FX.follows = FX.followItems;
  fxRenderFollowsView();
  fxRefreshFollowBadge();
}

function fxFollowRowHTML(it) {
  const id = it.titleId || '';
  const unread = Number(it.unread) || 0;
  const poster = coverImgHTML(it.poster || '');
  const rawUpdated = String(it.lastUpdateAt || '');
  const updated = rawUpdated && !/^0001-01-01/.test(rawUpdated) ? fmtRel(rawUpdated) : '';
  const cur = it.missing ? '影片已下线' : `共 ${it.currentEpisodeCount || 0} 集${it.currentEpisodeName ? ' · 最新：' + it.currentEpisodeName : ''} · ${it.sourceCount || 0} 个源`;
  const meta = [`<span class="fx-follow-cur">${esc(cur)}</span>`];
  if (it.lastMessage) meta.push(`<span>${esc(it.lastMessage)}</span>`);
  meta.push(`<span>${it.lastCheckedAt ? '上次检查 ' + esc(fmtRel(it.lastCheckedAt)) : '尚未检查'}</span>`);
  if (updated) meta.push(`<span>最近更新 ${esc(updated)}</span>`);
  return `<div class="fx-follow-row ${unread > 0 ? 'unread' : ''} ${it.missing ? 'missing' : ''}" role="listitem">
    <div class="fx-follow-poster" style="${coverStyle(id || it.title || 'x')}" data-fx-follow-open="${esc(id)}">${poster}${unread > 0 ? `<span class="fx-follow-dot">${unread}</span>` : ''}</div>
    <div class="fx-follow-main" data-fx-follow-open="${esc(id)}">
      <div class="fx-follow-title"><span class="fx-follow-name">${esc(it.title || id)}</span>${unread > 0 ? '<span class="tag rec">有新更新</span>' : ''}${it.missing ? '<span class="tag bad">已下线</span>' : ''}${it.autoCache ? '<span class="tag ok">自动缓存</span>' : ''}${it.autoSubscribed ? '<span class="tag">观看自动订阅</span>' : ''}</div>
      <div class="fx-follow-meta">${meta.join('<i>·</i>')}</div>
    </div>
    <div class="fx-follow-actions">
      <button class="btn small" data-fx-follow-open="${esc(id)}">查看</button>
      ${fxIsAdminUser() ? `<button class="btn small" data-fx-follow-cache="${esc(id)}" aria-pressed="${it.autoCache ? 'true' : 'false'}">${it.autoCache ? '自动缓存：开' : '自动缓存：关'}</button>` : ''}
      ${unread > 0 ? `<button class="btn small" data-fx-follow-read="${esc(id)}">标为已读</button>` : ''}
      <button class="btn small danger" data-fx-follow-un="${esc(id)}">取消追更</button>
    </div>
  </div>`;
}

// ================= RESOURCE & TASK MONITOR =================
const FX_MONITOR = { timer: null, seq: 0, auto: true, busy: false, load: null };

function fxMonitorStop() {
  if (FX_MONITOR.timer) { clearInterval(FX_MONITOR.timer); FX_MONITOR.timer = null; }
  FX_MONITOR.seq++;
  FX_MONITOR.busy = false;
  FX_MONITOR.load = null;
}

function fxMonitorUptime(sec) {
  sec = Math.max(0, Math.floor(Number(sec) || 0));
  const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d} 天 ${h} 小时`;
  if (h > 0) return `${h} 小时 ${m} 分`;
  return `${m} 分 ${sec % 60} 秒`;
}

function fxMonitorInterval(min) {
  min = Math.max(1, Number(min) || 0);
  if (min % 1440 === 0) return `${min / 1440} 天`;
  if (min % 60 === 0) return `${min / 60} 小时`;
  return `${min} 分钟`;
}

function fxMonitorNextText(nextAt, nowMs, enabled, running) {
  if (!enabled) return '已停用';
  if (running) return '运行中…';
  const t = Date.parse(String(nextAt || ''));
  if (!isFinite(t)) return '';
  const diff = t - nowMs;
  if (diff <= 5000) return '即将运行';
  if (diff < 3600000) return `约 ${Math.max(1, Math.round(diff / 60000))} 分钟后`;
  return `约 ${(diff / 3600000).toFixed(1).replace(/\.0$/, '')} 小时后`;
}

function fxMonitorBodyHTML(data) {
  const r = data.resources || {}, x = r.xptx || {}, live = r.live || {}, dl = r.downloads || {};
  const streams = r.streams || {}, ai = r.ai || {}, sites = data.sites || {};
  const cache = data.cache || {}, segCache = cache.segmentCache || {}, dlCache = cache.downloads || {};
  const cachedDone = Number(dlCache.done != null ? dlCache.done : ((dl.byStatus && dl.byStatus.done) || 0));
  const segBytes = Number(segCache.bytes || 0);
  const dlDiskBytes = Number(dlCache.diskBytes || dlCache.bytes || 0);
  const cacheActive = Number(dlCache.active != null ? dlCache.active : (dl.active || 0));
  const cacheTotal = Number(dlCache.total != null ? dlCache.total : (dl.total || 0));
  const segLimit = Number(segCache.limitMB || 0);
  const tasks = data.tasks || {}, items = Array.isArray(tasks.items) ? tasks.items : [];
  const runningSet = new Set(Array.isArray(tasks.running) ? tasks.running : []);
  const activeTasks = items.filter((it) => it.enabled);
  const runningCount = items.filter((it) => it.running || runningSet.has(it.id)).length;
  const failedTasks = activeTasks.filter((it) => it.lastRunAt && !it.lastOk).length;
  const nowMs = Date.parse(String(data.serverTime || '')) || Date.now();
  const stats = [
    ['影片 / 热播', fmtNum(r.titles || 0), `热播 ${fmtNum(r.hotTitles || 0)} 部 · ${fmtNum(r.skills || 0)} 个 Skills`],
    ['播放源', fmtNum(r.activeSources || 0), `启用 ${fmtNum(r.enabledSources || 0)} / 共 ${fmtNum(r.sources || 0)}`],
    ['XPTX 源站', `${fmtNum(x.healthySites || 0)}/${fmtNum(x.enabledSites || 0)}`, `可搜 ${fmtNum(x.searchableSites || 0)} · 异常 ${fmtNum(x.attentionSites || 0)} · CMS ${fmtNum(x.cmsSites || 0)} / JS ${fmtNum(x.jsSites || 0)}`],
    ['直播与节目单', fmtNum(live.channels || 0), `${fmtNum(live.lines || 0)} 条线路 · 节目单 ${fmtNum(live.epgPrograms || 0)}`],
    ['定时任务', `${activeTasks.length}/${items.length}`, `${runningCount} 运行中 · ${failedTasks} 异常 · 调度${tasks.enabled ? '开启' : '关闭'}`],
    ['视频缓存', fxBytes(dlDiskBytes + segBytes), `已缓存 ${fmtNum(cachedDone)} 集 · 任务 ${fmtNum(cacheActive)} 进行中 / 共 ${fmtNum(cacheTotal)} · 分片 ${fxBytes(segBytes)}`],
    ['并发播放', `${fmtNum(streams.active || 0)}/${fmtNum(streams.limit || 0)}`, `AI 调用 ${fmtNum(ai.calls || 0)} · Tokens ${fmtNum(ai.tokens || 0)}`],
  ];
  const siteRows = (sites.attention || []).map((s) => {
    const tags = [];
    if (s.skipped) tags.push(`<span class="tag bad">暂时跳过 ${Number(s.skipRemainSec) || 0}s</span>`);
    else if (s.blocked) tags.push('<span class="tag bad">已熔断</span>');
    else tags.push(`<span class="tag bad">失败 ${Number(s.fails) || 0} 次</span>`);
    const sub = [
      s.skillName || s.skillId || '',
      s.key || '',
      s.type === 3 ? 'JS' : 'CMS',
      `成功 ${Number(s.totalOk) || 0} / 失败 ${Number(s.totalFail) || 0}`,
      s.lastFail ? '最近失败 ' + fmtRel(s.lastFail) : '',
      s.lastOk ? '最近成功 ' + fmtRel(s.lastOk) : '',
    ].filter(Boolean).map(esc).join(' · ');
    return `<div class="monitor-site-row">
      <div class="monitor-site-tags">${tags.join('')}</div>
      <div class="monitor-site-main"><b>${esc(s.name || s.key || '源站')}</b><small>${sub}</small></div>
      ${s.pageUrl ? `<a class="btn small" href="${esc(s.pageUrl)}" target="_blank" rel="noopener noreferrer">查看页面</a>` : ''}
    </div>`;
  }).join('');
  const taskRows = items.map((it) => {
    const isRun = !!(it.running || runningSet.has(it.id));
    const dot = isRun ? 'run' : !it.enabled ? 'off' : it.lastRunAt ? (it.lastOk ? 'ok' : 'bad') : 'idle';
    const last = it.lastRunAt
      ? `上次 ${fmtRel(it.lastRunAt)} · <span class="${it.lastOk ? 'ok' : 'bad'}">${it.lastOk ? '成功' : '失败'}</span>${it.lastMessage ? ' · ' + esc(it.lastMessage) : ''}`
      : '尚未运行';
    const next = fxMonitorNextText(it.nextRunAt, nowMs, !!it.enabled, isRun);
    return `<div class="monitor-task-row ${it.enabled ? '' : 'off'}">
      <span class="monitor-dot ${dot}" aria-hidden="true"></span>
      <div class="monitor-task-main">
        <b>${esc(it.name || it.id)}${isRun ? ' <span class="tag rec">运行中</span>' : ''}${it.enabled ? '' : ' <span class="tag">已停用</span>'}${it.runs ? ` <span class="tag">已运行 ${Number(it.runs) || 0} 次</span>` : ''}</b>
        <small class="monitor-task-desc">${esc(it.description || '')}</small>
        <small>${last} · 每 ${fxMonitorInterval(it.intervalMin)}${next ? ' · ' + esc(next) : ''}</small>
      </div>
      <button type="button" class="btn small" data-monitor-task-run="${esc(it.id)}" ${isRun ? 'disabled' : ''}>立即执行</button>
    </div>`;
  }).join('');
  const dlStatus = { queued: ['排队中', ''], running: ['缓存中', 'ok'], done: ['已缓存', 'ok'], error: ['失败', 'bad'], canceled: ['已取消', ''] };
  const dlRows = (data.recentDownloads || []).map((d) => {
    const st = dlStatus[d.status] || [d.status || '未知', ''];
    return `<div class="monitor-dl-row">
      <div class="monitor-dl-main">
        <b>${esc(d.titleName || d.id)}${d.episodeName ? ' · ' + esc(d.episodeName) : ''}${d.auto ? ' <span class="tag ok">自动缓存</span>' : ''}</b>
        <small>${esc(d.sourceLabel || d.kind || '')}${d.error ? ' · ' + esc(d.error) : ''} · ${Number(d.progress) || 0}%</small>
        <div class="monitor-dl-bar"><i style="width:${Math.max(0, Math.min(100, Number(d.progress) || 0))}%"></i></div>
      </div>
      <span class="tag ${st[1]}">${esc(st[0])}</span>
    </div>`;
  }).join('');
  return `<div class="monitor-stat-grid">${stats.map(([label, value, sub]) => `<div class="monitor-stat"><span>${esc(label)}</span><b>${esc(value)}</b><small>${esc(sub)}</small></div>`).join('')}</div>
    <section class="panel monitor-panel">
      <div class="monitor-panel-head"><h3>源站健康</h3><span class="sub">共 ${fmtNum(sites.total || 0)} 站 · 启用 ${fmtNum(sites.enabled || 0)} · 可搜 ${fmtNum(sites.searchable || 0)} · 异常 ${fmtNum(sites.attentionCount || 0)}</span><a class="btn small" href="/admin">源站管理</a></div>
      ${siteRows ? `<div class="monitor-site-list">${siteRows}</div>` : `<div class="monitor-empty-ok">${sites.enabled ? '已记录健康状态的源站均正常。' : '尚未配置或启用 XPTX 源站。'}</div>`}
    </section>
    <section class="panel monitor-panel">
      <div class="monitor-panel-head"><h3>任务监控</h3><span class="sub">${activeTasks.length}/${items.length} 项启用 · ${runningCount} 运行中 · ${failedTasks} 异常 · 定时调度${tasks.enabled ? '已开启' : '已关闭'}</span><a class="btn small" href="/admin">任务设置</a></div>
      <div class="monitor-task-list">${taskRows || '<div class="monitor-empty-ok">暂无定时任务。</div>'}</div>
    </section>
    <section class="panel monitor-panel">
      <div class="monitor-panel-head"><h3>缓存管理</h3><span class="sub">已缓存 ${fmtNum(cachedDone)} 集 · ${fxBytes(dlDiskBytes)} · 边播分片 ${fxBytes(segBytes)}${segCache.enabled === false ? '（已关闭）' : ' / ' + fmtNum(segLimit) + ' MB'}</span></div>
      <div class="monitor-cache-actions">
        <span class="fx-inline-note">清理操作不会取消进行中的缓存任务</span>
        <button type="button" class="btn small" data-monitor-clear-cache="segments">清理分片缓存</button>
        <button type="button" class="btn small danger" data-monitor-clear-cache="downloads">清空已缓存视频</button>
      </div>
    </section>
    ${dlRows ? `<section class="panel monitor-panel">
      <div class="monitor-panel-head"><h3>缓存与下载任务</h3><span class="sub">进行中 ${fmtNum(cacheActive)} · 共 ${fmtNum(cacheTotal)}</span></div>
      <div class="monitor-dl-list">${dlRows}</div>
    </section>` : ''}`;
}

function fxRenderMonitor(data) {
  const body = $('#monitor-body');
  if (!body) return;
  body.innerHTML = fxMonitorBodyHTML(data);
  const meta = $('#monitor-meta');
  if (meta) {
    let clock = '';
    try { clock = new Date(data.serverTime).toLocaleTimeString('zh-CN', { hour12: false }); } catch (e) {}
    meta.textContent = `${clock ? '更新 ' + clock + ' · ' : ''}运行 ${fxMonitorUptime(data.uptimeSec)} · 版本 ${data.version || ''}`;
  }
}

async function showMonitor() {
  fxMonitorStop();
  closePlayerIfOpen();
  window.scrollTo(0, 0);
  const seq = FX_MONITOR.seq;
  appEl.innerHTML = headerHTML('monitor') + `<main class="wrap monitor-page">
    <div class="section-head fx-page-head monitor-head"><h2>资源与任务监控</h2><span class="sub" id="monitor-meta">加载中…</span>
      <button type="button" class="btn small" id="monitor-refresh">刷新</button>
      <label class="monitor-auto"><input type="checkbox" id="monitor-auto" ${FX_MONITOR.auto ? 'checked' : ''}> 自动刷新 5 秒</label>
    </div>
    <div id="monitor-body"><div class="loading"><span class="spinner"></span> 正在读取资源与任务监控…</div></div>
  </main>`;
  const body = $('#monitor-body');
  const autoEl = $('#monitor-auto');
  const load = async (manual) => {
    if (seq !== FX_MONITOR.seq) return;
    if (FX_MONITOR.busy && !manual) return;
    FX_MONITOR.busy = true;
    try {
      const res = await api('/api/monitor');
      if (seq !== FX_MONITOR.seq || location.hash !== '#/monitor' || !$('#monitor-body')) return;
      if (!res || res.error) {
        if (body) body.innerHTML = `<div class="panel"><div class="status-box bad">读取监控数据失败：${esc((res && res.error) || '未知错误')}</div></div>`;
        return;
      }
      fxRenderMonitor(res);
    } catch (e) {
      if (seq === FX_MONITOR.seq && body) body.innerHTML = `<div class="panel"><div class="status-box bad">读取监控数据失败：${esc((e && e.message) || e)}</div></div>`;
    } finally {
      if (seq === FX_MONITOR.seq) FX_MONITOR.busy = false;
    }
  };
  FX_MONITOR.load = load;
  const refresh = $('#monitor-refresh');
  if (refresh) refresh.onclick = () => load(true);
  const arm = () => {
    if (FX_MONITOR.timer) { clearInterval(FX_MONITOR.timer); FX_MONITOR.timer = null; }
    if (FX_MONITOR.auto && location.hash === '#/monitor') {
      FX_MONITOR.timer = setInterval(() => {
        if (location.hash === '#/monitor' && document.visibilityState !== 'hidden' && FX_MONITOR.auto && FX_MONITOR.load) FX_MONITOR.load(false);
      }, 5000);
    }
  };
  if (autoEl) autoEl.onchange = () => { FX_MONITOR.auto = !!autoEl.checked; arm(); };
  if (body) body.onclick = async (e) => {
    const clearBtn = e.target.closest('[data-monitor-clear-cache]');
    if (clearBtn) {
      e.preventDefault();
      if (clearBtn.disabled) return;
      const scope = clearBtn.dataset.monitorClearCache;
      const ask = scope === 'segments'
        ? '清理全部分片缓存？之后播放会重新从上游加载分片。'
        : '清空已缓存的视频与本地播放源？进行中的缓存任务会保留。';
      if (!confirm(ask)) return;
      clearBtn.disabled = true;
      const res = await api(scope === 'segments' ? '/api/cache/segments' : '/api/cache/downloads', { method: 'DELETE' });
      if (res && res.error) {
        toast('清理失败：' + res.error, 3400);
        if (clearBtn.isConnected) clearBtn.disabled = false;
        return;
      }
      const freed = (res && res.freedBytes) || 0;
      toast(scope === 'segments' ? `已清理分片缓存，释放 ${fxBytes(freed)}` : `已清空已缓存视频，释放 ${fxBytes(freed)}`, 3200);
      if (FX_MONITOR.load) await FX_MONITOR.load(true);
      return;
    }
    const runBtn = e.target.closest('[data-monitor-task-run]');
    if (!runBtn) return;
    e.preventDefault();
    if (runBtn.disabled) return;
    runBtn.disabled = true;
    const id = runBtn.dataset.monitorTaskRun;
    const res = await api('/api/tasks/run', { method: 'POST', body: { id } });
    if (res && res.error) {
      toast('执行失败：' + res.error, 3400);
      if (runBtn.isConnected) runBtn.disabled = false;
      return;
    }
    toast((res && res.ok ? '任务执行成功：' : '任务执行失败：') + ((res.item && res.item.name) || id) + (res.item && res.item.lastMessage ? ' · ' + res.item.lastMessage : ''), 4200);
    if (FX_MONITOR.load) await FX_MONITOR.load(true);
  };
  await load(true);
  arm();
}

// ================= TV MODE PAGE =================
async function showTV() {
  if (!fxFeatureOn('tv')) { fxFeatureOffPage('tv', 'TV 模式与遥控'); return; }
  closePlayerIfOpen();
  window.scrollTo(0, 0);
  FX.tvActive = false;
  appEl.innerHTML = headerHTML('tv') + `<main class="wrap">
    <div class="fx-tv-hero">
      <h1>TV 模式</h1>
      <p>把电视或平板作为播放终端：手机打开「设置 → TV 与投屏」即可远程搜索、打开影片并控制播放。</p>
      <div id="fx-tv-state"><div class="loading"><span class="spinner"></span> 正在注册电视端…</div></div>
    </div>
    <div class="fx-tv-tips">
      <div class="panel"><h3>如何使用</h3>
        <ol class="fx-ol">
          <li>保持本页面打开，电视会显示一个 4 位配对码。</li>
          <li>手机访问同一个 QQTV 地址，进入「设置 → TV 与投屏」。</li>
          <li>在电视设备列表中选择本设备，即可发送搜索、打开影片、播放/暂停、快进快退、静音与全屏等指令。</li>
        </ol>
        <div class="help">电视端通过长轮询接收指令，无需在电视上输入文字；也可以直接从手机浏览器投屏（详情页 / 播放器「投屏」按钮，DLNA）。</div>
      </div>
      <div class="panel"><h3>当前播放</h3><div id="fx-tv-now" class="fx-tv-now">未在播放</div>
        <div class="row-btns"><button class="btn small" id="fx-tv-home">回到首页</button><button class="btn small" id="fx-tv-closeplayer">关闭播放器</button><button class="btn small" id="fx-tv-reset">重新配对</button></div>
      </div>
    </div>
  </main>`;
  const homeBtn = $('#fx-tv-home');
  if (homeBtn) homeBtn.onclick = () => { location.hash = '#/'; };
  const cp = $('#fx-tv-closeplayer');
  if (cp) cp.onclick = () => { if (P.open) closePlayer(); };
  const rst = $('#fx-tv-reset');
  if (rst) rst.onclick = () => { qqtvStorageRemove('qqtv_tv'); showTV(); };
  await fxTVStart();
}

async function fxTVStart() {
  const state = $('#fx-tv-state');
  if (!state) return;
  let creds = {};
  try { creds = JSON.parse(qqtvStorageGet('qqtv_tv') || '{}'); } catch (e) {}
  let res = await api('/api/tv/register', { method: 'POST', body: { name: 'QQTV 电视端', tvCode: creds.code || '' } });
  if (!state.isConnected) return;
  if (res.error) {
    state.innerHTML = `<div class="status-box bad">注册电视端失败：${esc(res.error)}</div>`;
    return;
  }
  creds = { tvId: res.tvId, token: res.token, code: res.code };
  qqtvStorageSet('qqtv_tv', JSON.stringify(creds));
  FX.tvCreds = creds;
  FX.tvActive = true;
  FX.tvNowTitle = '';
  state.innerHTML = `<div class="fx-tv-code-box">
    <div class="fx-tv-code-label">配对码</div>
    <div class="fx-tv-code" id="fx-tv-code">${esc(creds.code || '')}</div>
    <div class="fx-tv-code-sub">${res.resumed ? '已恢复之前的电视端会话' : '已注册为新电视端'} · 设备 ID <code>${esc(creds.tvId)}</code></div>
    <div class="fx-tv-status" id="fx-tv-status"><span class="fx-tv-dot"></span>等待手机遥控…</div>
  </div>`;
  fxTVLoop();
  fxTVHeartbeat();
}

async function fxTVLoop() {
  const creds = FX.tvCreds;
  if (!creds) return;
  while (FX.tvActive && FX.tvCreds === creds) {
    let res = null;
    try {
      res = await api('/api/tv/poll?tvId=' + encodeURIComponent(creds.tvId) + '&token=' + encodeURIComponent(creds.token) + '&wait=20');
    } catch (e) { await new Promise((r) => setTimeout(r, 1500)); continue; }
    if (!FX.tvActive || FX.tvCreds !== creds) break;
    if (res && res.error) {
      const st = $('#fx-tv-status');
      if (st) st.innerHTML = `<span class="fx-tv-dot off"></span>${esc(res.error)}，3 秒后重试…`;
      await new Promise((r) => setTimeout(r, 3000));
      if (res.error.indexOf('未注册') >= 0 || res.error.indexOf('令牌') >= 0) {
        // Device entry was cleared server-side (e.g. reset or restored backup): re-pair automatically.
        qqtvStorageRemove('qqtv_tv');
        FX.tvCreds = null;
        const box = $('#fx-tv-state');
        if (box && FX.tvActive) box.innerHTML = `<div class="loading"><span class="spinner"></span> 配对信息已失效，正在重新配对…</div>`;
        if (FX.tvActive) await fxTVStart();
        break;
      }
      continue;
    }
    const cmds = (res && res.commands) || [];
    if (cmds.length) {
      if (!P.open) {
        const opened = cmds.find((c) => c.command === 'open' || c.command === 'search' || c.command === 'home' || c.command === 'back');
        if (opened) { fxTVExec(opened); cmds.forEach((c) => { if (c !== opened) setTimeout(() => fxTVExec(c), 700); }); }
        else cmds.forEach((c) => fxTVExec(c));
      } else cmds.forEach((c) => fxTVExec(c));
      const st = $('#fx-tv-status');
      if (st) st.innerHTML = `<span class="fx-tv-dot on"></span>已接收 ${cmds.length} 条指令：${esc(cmds.map((c) => c.command).join(' / '))}`;
    }
  }
}

async function fxTVHeartbeat() {
  const creds = FX.tvCreds;
  if (!creds) return;
  while (FX.tvActive && FX.tvCreds === creds) {
    let nowTitle = '';
    if (P.open) nowTitle = P.titleName + (P.episodeName ? ' · ' + P.episodeName : '');
    api('/api/tv/heartbeat', { method: 'POST', body: { tvId: creds.tvId, token: creds.token, nowTitle } });
    const el = $('#fx-tv-now');
    if (el) el.textContent = nowTitle || '未在播放';
    await new Promise((r) => setTimeout(r, 15000));
  }
}

function fxTVExec(cmd) {
  if (!cmd) return;
  const c = String(cmd.command || '');
  const p = cmd.payload || {};
  if (c === 'open') {
    const tid = p.titleId || p.id;
    if (tid) location.hash = '#/t/' + encodeURIComponent(String(tid));
    else if (p.query || p.q) location.hash = '#/search/' + encodeURIComponent(String(p.query || p.q));
    return;
  }
  if (c === 'search') { location.hash = '#/search/' + encodeURIComponent(String(p.q || p.query || p.keyword || '')); return; }
  if (c === 'home') { if (P.open) closePlayer(); location.hash = '#/'; return; }
  if (c === 'back') {
    if (P.open) { closePlayer(); return; }
    if (history.length > 1) { history.back(); setTimeout(() => { if (!location.hash) location.hash = '#/'; }, 200); }
    else location.hash = '#/';
    return;
  }
  const v = P.open ? P.video : null;
  if (!v) return;
  if (c === 'pause') { try { v.pause(); } catch (e) {} }
  else if (c === 'play') { try { const pr = v.play(); if (pr && pr.catch) pr.catch(() => {}); } catch (e) {} }
  else if (c === 'toggle') { try { if (v.paused) { const pr = v.play(); if (pr && pr.catch) pr.catch(() => {}); } else v.pause(); } catch (e) {} }
  else if (c === 'mute') { v.muted = !v.muted; try { if (typeof setPref === 'function') setPref('playerMuted', !!v.muted); } catch (e) {} }
  else if (c === 'seek') {
    const delta = Number(p.delta);
    if (isFinite(delta) && delta) {
      const dur = isFinite(v.duration) && v.duration > 0 ? v.duration : 1e9;
      try { v.currentTime = Math.max(0, Math.min(dur - 0.2, (v.currentTime || 0) + delta)); } catch (e) {}
    } else if (p.position != null) {
      try { v.currentTime = Math.max(0, Number(p.position) || 0); } catch (e) {}
    }
  } else if (c === 'fullscreen') {
    try {
      const el = playerRoot.firstElementChild || playerRoot;
      if (document.fullscreenElement) { (document.exitFullscreen || document.webkitExitFullscreen).call(document); }
      else if (v.webkitEnterFullscreen) v.webkitEnterFullscreen();
      else if (el.requestFullscreen) { const r = el.requestFullscreen(); if (r && r.catch) r.catch(() => {}); }
    } catch (e) {}
  }
  if (P.open) {
    toast('收到遥控指令：' + c, 1400);
    updateHUD();
  }
}

// ================= PLAYER ENHANCEMENTS =================
async function fxEnsurePlaybackCfg() {
  if (FX.playbackCfg) return FX.playbackCfg;
  const res = await api('/api/playback/config');
  if (res && !res.error) FX.playbackCfg = res;
  return FX.playbackCfg;
}
function fxAutoSkipOn() {
  if (FX.playbackCfg) return FX.playbackCfg.autoSkipIntro !== false;
  return getPrefs().autoSkipIntro !== false;
}
function fxPlayerPanelHTML(id, title, inner) {
  return `<div class="fx-pp-title">${esc(title)}<button type="button" class="fx-pp-x" data-fx-pp-close="${esc(id)}" aria-label="关闭面板"><span class="ico-x" aria-hidden="true"></span></button></div>${inner}`;
}
function fxOpenPlayerPanel(playerEl, id, title, innerHTML, onReady) {
  const old = document.getElementById(id);
  if (old) { old.remove(); return null; }
  const host = (playerEl && typeof playerEl.querySelector === 'function' && playerEl.querySelector('.player-stage')) || playerEl;
  playerEl.querySelectorAll('.fx-player-panel').forEach((p) => p.remove());
  const panel = document.createElement('div');
  panel.id = id;
  panel.className = 'fx-player-panel';
  panel.innerHTML = fxPlayerPanelHTML(id, title, innerHTML);
  panel.addEventListener('click', (e) => e.stopPropagation());
  const x = panel.querySelector('[data-fx-pp-close]');
  if (x) x.onclick = () => panel.remove();
  host.appendChild(panel);
  if (onReady) onReady(panel);
  return panel;
}

function fxOpenPlayerWrap(opts) {
  if (!opts?.live && FX.livePlayback) fxStopLivePlayback();
  FX_ORIG.openPlayer(opts);
  if (!P.open || !P.video) return;
  try { fxEnhancePlayer(opts); } catch (e) { console.warn('fxEnhancePlayer', e); }
  // The base player owns VOD switching. Only live opts replace its switch action.
  if (opts?.live && typeof opts.onSwitch === 'function') {
    const button = document.getElementById('p-switch');
    if (button) {
      button.textContent = '直播线路';
      button.setAttribute('aria-label', '切换直播线路');
      button.onclick = (e) => { e?.stopPropagation(); opts.onSwitch(); };
    }
  }
}

function fxEnhancePlayer(opts) {
  opts = opts || {};
  const v = P.video;
  const playerEl = playerRoot.querySelector('.player');
  if (!playerEl || !v) return;
  const stageEl = (typeof playerEl.querySelector === 'function' && playerEl.querySelector('.player-stage')) || playerEl;
  const sig = P._abort ? P._abort.signal : undefined;
  const sigOpts = sig ? { signal: sig } : {};
  const isLive = !!(P.isLive || (P.sourceId && String(P.sourceId).indexOf('live:') === 0));
  const on = (ev, fn, o) => v.addEventListener(ev, fn, Object.assign({}, sigOpts, o || {}));

  // ---- tools bar ----
  const rates = [1, 1.25, 1.5, 2, 0.75];
  let rate = Number(getPrefs().playbackRate) || 1;
  if (rates.indexOf(rate) < 0) rate = 1;
  const featDm = fxFeatureOn('danmaku');
  const featSubs = fxFeatureOn('subtitles');
  const featDl = fxFeatureOn('downloads') && fxIsAdminUser();
  const featCast = fxFeatureOn('cast');
  let layer = null;
  if (featDm) {
    layer = document.createElement('div');
    layer.className = 'fx-dm-layer';
    layer.id = 'fx-dm-layer';
    layer.hidden = true;
    stageEl.insertBefore(layer, v.nextSibling);
  }

  const tools = document.createElement('div');
  tools.className = 'fx-player-tools';
  tools.id = 'fx-player-tools';
  const pipSupported = !!(document.pictureInPictureEnabled && typeof v.requestPictureInPicture === 'function');
  const toolParts = [`<button type="button" class="fx-tool" id="fx-p-speed" title="切换倍速">${rate}x</button>`];
  if (featDm) {
    toolParts.push('<button type="button" class="fx-tool" id="fx-p-dm" title="显示 / 隐藏弹幕">弹幕</button>');
    toolParts.push('<button type="button" class="fx-tool" id="fx-p-dmsend" title="发送或拉取弹幕">发弹幕</button>');
  }
  if (pipSupported) toolParts.push('<button type="button" class="fx-tool" id="fx-p-pip" title="画中画">画中画</button>');
  const externalDrama = String(P.sourceId || '').indexOf('drama:') === 0;
  if (!isLive && featDl && P.sourceId !== 'quark' && !externalDrama) toolParts.push('<button type="button" class="fx-tool" id="fx-p-dl" title="缓存当前集到 NAS">缓存</button>');
  if (featCast && P.sourceId !== 'quark' && !externalDrama) toolParts.push('<button type="button" class="fx-tool" id="fx-p-cast" title="投屏到 DLNA 设备">投屏</button>');
  tools.innerHTML = toolParts.join('');
  tools.addEventListener('click', (e) => e.stopPropagation());
  stageEl.appendChild(tools);

  const applyRate = () => {
    try { v.playbackRate = rate; } catch (e) {}
    const b = document.getElementById('fx-p-speed');
    if (b) b.textContent = rate + 'x';
  };
  applyRate();
  on('loadedmetadata', applyRate, { once: true });
  on('play', applyRate);
  const speedBtn = document.getElementById('fx-p-speed');
  if (speedBtn) speedBtn.onclick = (e) => {
    e.stopPropagation();
    rate = rates[(rates.indexOf(rate) + 1) % rates.length];
    applyRate();
    setPref('playbackRate', rate);
    toast('播放倍速：' + rate + 'x', 1200);
  };

  // ---- PiP ----
  const pipBtn = document.getElementById('fx-p-pip');
  if (pipBtn) pipBtn.onclick = async (e) => {
    e.stopPropagation();
    try {
      if (document.pictureInPictureElement) { await document.exitPictureInPicture(); }
      else { await v.requestPictureInPicture(); }
    } catch (err) { toast('画中画不可用：' + ((err && err.message) || err), 2400); }
  };

  // ---- Cast ----
  const castBtn = document.getElementById('fx-p-cast');
  if (castBtn) castBtn.onclick = (e) => {
    e.stopPropagation();
    if (isLive && P.sourceId && P.sourceId.indexOf('live:') === 0) {
      fxOpenCastModal({ liveChannelId: P.sourceId.slice(5) });
    } else {
      fxOpenCastModal({ sourceId: P.sourceId, episodeIndex: P.episodeIndex });
    }
  };

  // ---- Cache current episode ----
  const dlBtn = document.getElementById('fx-p-dl');
  if (dlBtn) dlBtn.onclick = async (e) => {
    e.stopPropagation();
    if (dlBtn.disabled) return;
    dlBtn.disabled = true;
    const body = { sourceId: P.sourceId };
    if (P.episodeIndex >= 0) body.episodeIndex = P.episodeIndex;
    if (P.episodeName) body.episodeName = P.episodeName;
    const res = await api('/api/downloads', { method: 'POST', body });
    dlBtn.disabled = false;
    if (res.error) { toast('缓存失败：' + res.error, 3600); return; }
    if (res.existing) { toast('当前集已在缓存队列或已缓存', 2600); return; }
    toast('已加入缓存队列' + (res.task && res.task.episodeName ? '：' + res.task.episodeName : ''), 2600);
  };

  // ---- Subtitles tracks ----
  if (!isLive && featSubs && P.titleId) {
    api('/api/subtitles?titleId=' + encodeURIComponent(P.titleId)).then((res) => {
      if (!P.open || P.video !== v || !res || !res.items) return;
      (res.items || []).forEach((it, idx) => {
        if (playerEl.querySelector('track[data-sub-id="' + it.id + '"]')) return;
        const tr = document.createElement('track');
        tr.kind = 'subtitles';
        tr.label = it.label || ('字幕 ' + (idx + 1));
        if (it.lang) tr.srclang = it.lang;
        tr.src = it.url;
        tr.dataset.subId = it.id;
        v.appendChild(tr);
      });
    }).catch(() => {});
  }

  fxEnsurePlaybackCfg();

  // ---- Danmaku ----
  const dm = { on: featDm && !isLive && getPrefs().danmakuOn === true, items: [], loaded: false, loading: false, shown: {}, spawned: 0 };
  P._fxDm = dm;
  const dmLayer = layer || null;
  const dmBtn = document.getElementById('fx-p-dm');
  const dmLoad = async (force) => {
    if (dm.loading || (dm.loaded && !force)) return;
    dm.loading = true;
    let res = await api('/api/danmaku?titleId=' + encodeURIComponent(P.titleId));
    if (res && !res.error && (!res.items || !res.items.length) && !force) {
      const cfg = await fxEnsurePlaybackCfg();
      if (cfg && String(cfg.danmakuApi || '').trim()) {
        const r2 = await api('/api/danmaku', { method: 'POST', body: { titleId: P.titleId, episode: P.episodeName || '', fetch: true } });
        if (r2 && !r2.error && r2.items) res = r2;
      }
    }
    dm.loading = false;
    if (!P.open || P.video !== v) return;
    if (res && !res.error) {
      dm.items = (res.items || []).slice().sort((a, b) => (Number(a.time) || 0) - (Number(b.time) || 0));
      dm.loaded = true;
      if (dmBtn) dmBtn.textContent = dm.items.length ? `弹幕 ${dm.items.length}` : '弹幕';
      fxDmDensityDraw(v, dm);
    }
  };
  if (dm.on && dmLayer) {
    dmLayer.hidden = false;
    if (dmBtn) dmBtn.classList.add('active');
    dmLoad(false).catch(() => {});
  }
  if (dmBtn) dmBtn.onclick = (e) => {
    e.stopPropagation();
    if (isLive) { toast('直播暂不支持弹幕'); return; }
    dm.on = !dm.on;
    try { setPref('danmakuOn', dm.on); } catch (err) {}
    dmLayer.hidden = !dm.on;
    dmBtn.classList.toggle('active', dm.on);
    if (dm.on) {
      if (!dm.loaded) {
        toast('正在加载弹幕…', 1400);
        dmLoad(false).then(() => { if (dm.on && dm.loaded && !dm.items.length) toast('暂无弹幕，可点「发弹幕」粘贴或拉取', 2600); });
      } else if (!dm.items.length) toast('暂无弹幕，可点「发弹幕」粘贴或拉取', 2600);
    } else {
      dmLayer.innerHTML = '';
    }
  };
  const fxDmSpawn = (item) => {
    if (!dmLayer || !dm.on || dmLayer.childElementCount > 80) return;
    const el = document.createElement('span');
    el.className = 'fx-dm-item';
    el.textContent = item.text || '';
    el.style.color = item.color || '#ffffff';
    el.style.top = (4 + Math.random() * 72).toFixed(1) + '%';
    const dur = 7 + Math.random() * 3.5;
    el.style.animationDuration = dur.toFixed(1) + 's';
    dmLayer.appendChild(el);
    setTimeout(() => { try { el.remove(); } catch (e) {} }, dur * 1000 + 300);
  };
  const dmTick = (t) => {
    if (!dm.on || !dm.items.length) return;
    for (let i = 0; i < dm.items.length; i++) {
      if (dm.shown[i]) continue;
      const it = dm.items[i];
      const tt = Number(it.time) || 0;
      if (tt > t + 0.05) break;
      if (tt < t - 0.8) { dm.shown[i] = true; continue; }
      dm.shown[i] = true;
      fxDmSpawn(it);
    }
  };
  const dmText = (note) => { const n = document.getElementById('fx-dm-panel-note'); if (n) n.textContent = note || ''; };

  // ---- 弹幕密度曲线（小幕式：时间轴弹幕分布柱状图）----
  const dmDensityEl = (() => {
    if (!layer) return null;
    const wrap = document.createElement('div');
    wrap.className = 'fx-dm-density';
    wrap.id = 'fx-dm-density';
    wrap.hidden = true;
    const cv = document.createElement('canvas');
    cv.height = 40; // 2x 高分屏
    wrap.appendChild(cv);
    stageEl.insertBefore(wrap, layer.nextSibling);
    return wrap;
  })();
  function fxDmDensityDraw(v, dm) {
    if (!dmDensityEl || !dm.on || !dm.items || !dm.items.length) { if (dmDensityEl) dmDensityEl.hidden = true; return; }
    const dur = Number(v.duration);
    if (!(dur > 0)) return;
    const bins = 120;
    const counts = new Array(bins).fill(0);
    let max = 0;
    for (const it of dm.items) {
      const t = Number(it.time) || 0;
      const b = Math.min(bins - 1, Math.max(0, Math.floor(t / dur * bins)));
      counts[b]++;
      if (counts[b] > max) max = counts[b];
    }
    if (!max) { dmDensityEl.hidden = true; return; }
    dm._density = { counts, max, bins, dur };
    dmDensityEl.hidden = false;
    fxDmDensityRender(v, dm);
  }
  function fxDmDensityRender(v, dm) {
    const d = dm && dm._density;
    if (!dmDensityEl || !d || dmDensityEl.hidden) return;
    const cv = dmDensityEl.querySelector('canvas');
    const w = dmDensityEl.clientWidth || 1;
    if (!cv || w <= 0) return;
    cv.width = Math.max(1, Math.floor(w * 2));
    const h = cv.height;
    const ctx = cv.getContext('2d');
    if (!ctx) return;
    ctx.clearRect(0, 0, cv.width, h);
    const bw = cv.width / d.bins;
    const color = getComputedStyle(document.body).getPropertyValue('--viz-series-1') || '#3b82f6';
    for (let i = 0; i < d.bins; i++) {
      const bh = (d.counts[i] / d.max) * (h - 6);
      if (bh <= 0) continue;
      ctx.fillStyle = color;
      ctx.globalAlpha = 0.35 + 0.65 * (d.counts[i] / d.max);
      ctx.fillRect(i * bw + 0.5, h - bh - 3, Math.max(1, bw - 1), bh);
    }
    ctx.globalAlpha = 1;
    const t = Number(v.currentTime) || 0;
    const ratio = Math.min(1, Math.max(0, t / d.dur));
    ctx.fillStyle = '#ffffff';
    ctx.fillRect(ratio * cv.width - 1, 0, 2, h);
  }
  function fxDmDensityHighlight(v, dm) {
    if (!dmDensityEl || dmDensityEl.hidden) return;
    fxDmDensityRender(v, dm);
  }
  const dmPanelBtn = document.getElementById('fx-p-dmsend');
  if (dmPanelBtn) dmPanelBtn.onclick = (e) => {
    e.stopPropagation();
    if (isLive) { toast('直播暂不支持弹幕'); return; }
    fxOpenPlayerPanel(playerEl, 'fx-dm-panel', '弹幕', `
      <div class="fx-pp-row"><input class="input" id="fx-dm-input" placeholder="发一条弹幕…" maxlength="60"></div>
      <div class="fx-pp-btns"><button type="button" class="fx-tool" id="fx-dm-send">发送弹幕</button><button type="button" class="fx-tool" id="fx-dm-reload">刷新缓存</button></div>
      <div class="fx-pp-row"><input class="input" id="fx-dm-src" placeholder="弹幕 XML/JSON 地址（留空使用模板接口）"></div>
      <div class="fx-pp-btns"><button type="button" class="fx-tool" id="fx-dm-pull">拉取弹幕</button></div>
      <div class="fx-pp-row"><textarea class="input" id="fx-dm-paste" rows="3" placeholder="粘贴 B 站 XML 或 JSON 数组…"></textarea></div>
      <div class="fx-pp-btns"><button type="button" class="fx-tool" id="fx-dm-paste-save">保存粘贴弹幕</button></div>
      <div class="fx-pp-hint" id="fx-dm-panel-note">${dm.loaded ? `当前缓存 ${dm.items.length} 条` : '尚未加载弹幕缓存'}</div>`, (panel) => {
      const sendBtn = panel.querySelector('#fx-dm-send');
      if (sendBtn) sendBtn.onclick = async () => {
        const input = panel.querySelector('#fx-dm-input');
        const text = ((input && input.value) || '').trim();
        if (!text) { toast('请输入弹幕内容'); return; }
        if (!dm.loaded) await dmLoad(false);
        const t = Math.round((v.currentTime || 0) * 10) / 10;
        const item = { time: t, text, color: '#ffffff', mode: 1 };
        const merged = dm.items.concat([item]);
        sendBtn.disabled = true;
        const res = await api('/api/danmaku', { method: 'POST', body: { titleId: P.titleId, episode: P.episodeName || '', items: merged.slice(-5000) } });
        sendBtn.disabled = false;
        if (res.error) { toast('发送失败：' + res.error, 3000); return; }
        dm.items = merged.slice(-5000).sort((a, b) => (Number(a.time) || 0) - (Number(b.time) || 0));
        dm.shown = {};
        dm.loaded = true;
        if (input) input.value = '';
        if (dmBtn) dmBtn.textContent = `弹幕 ${dm.items.length}`;
        dmText(`已保存并合并弹幕，共 ${dm.items.length} 条`);
      };
      const reloadBtn = panel.querySelector('#fx-dm-reload');
      if (reloadBtn) reloadBtn.onclick = async () => { dm.loaded = false; dm.shown = {}; await dmLoad(true); dmText(`已刷新缓存：${dm.items.length} 条`); };
      const pullBtn = panel.querySelector('#fx-dm-pull');
      if (pullBtn) pullBtn.onclick = async () => {
        const u = ((panel.querySelector('#fx-dm-src') || {}).value || '').trim();
        pullBtn.disabled = true;
        const res = await api('/api/danmaku', { method: 'POST', body: { titleId: P.titleId, episode: P.episodeName || '', url: u, fetch: !u } });
        pullBtn.disabled = false;
        if (res.error) { dmText('拉取失败：' + res.error); return; }
        dm.items = ((res.items || []).slice()).sort((a, b) => (Number(a.time) || 0) - (Number(b.time) || 0));
        dm.shown = {}; dm.loaded = true;
        if (dmBtn) dmBtn.textContent = `弹幕 ${dm.items.length}`;
        dmText(`已拉取 ${dm.items.length} 条弹幕`);
      };
      const pasteBtn = panel.querySelector('#fx-dm-paste-save');
      if (pasteBtn) pasteBtn.onclick = async () => {
        const raw = (((panel.querySelector('#fx-dm-paste') || {}).value) || '').trim();
        if (!raw) { toast('请先粘贴弹幕内容'); return; }
        const body = { titleId: P.titleId, episode: P.episodeName || '' };
        if (raw[0] === '[' || raw[0] === '{') {
          try { const arr = JSON.parse(raw); body.items = Array.isArray(arr) ? arr : (arr.items || arr.danmaku || arr.data || []); }
          catch (err) { dmText('JSON 解析失败：' + err.message); return; }
        } else body.xml = raw;
        const res = await api('/api/danmaku', { method: 'POST', body });
        if (res.error) { dmText('保存失败：' + res.error); return; }
        dm.items = ((res.items || []).slice()).sort((a, b) => (Number(a.time) || 0) - (Number(b.time) || 0));
        dm.shown = {}; dm.loaded = true;
        if (dmBtn) dmBtn.textContent = `弹幕 ${dm.items.length}`;
        dmText(`已保存 ${dm.items.length} 条弹幕`);
      };
    });
  };

  // ---- timeupdate: danmaku ----
  on('timeupdate', () => {
    if (!P.open || P.video !== v) return;
    if (dm.on && !isLive) dmTick(v.currentTime || 0);
    fxDmDensityHighlight(v, dm);
  });
}

// ================= ADMIN EXTRA PANELS =================
function fxAdminMeta(tab) {
  return FX_ADMIN_TABS.find((t) => t.id === tab) || { label: tab, desc: '' };
}
function fxReloadTab(tab) {
  delete FX.adminData[tab];
  if (S.adminTab === tab) renderAdmin();
}
function fxHealthText(h) {
  if (!h) return '暂无健康记录';
  const bits = [];
  if (h.lastMs > 0) bits.push(h.lastMs + ' ms');
  bits.push(`成功 ${h.totalOk || 0} / 失败 ${h.totalFail || 0}`);
  if (h.lastOk) bits.push('最近成功 ' + fmtRel(h.lastOk));
  if (h.lastFail) bits.push('最近失败 ' + fmtRel(h.lastFail) + (h.fails ? `（连续 ${h.fails} 次）` : ''));
  if (h.blocked) bits.push('已熔断');
  if (h.skipped) bits.push(`暂时跳过 ${h.skipRemainSec || 0}s`);
  if (h.lastCount) bits.push(`上次 ${h.lastCount} 条`);
  return bits.join(' · ');
}

async function fxLoadAdminTab(tab) {
  FX.adminData[tab] = 'loading';
  // Yield once so the caller's loading placeholder is committed before data arrives.
  await new Promise((r) => setTimeout(r, 0));
  let data = {};
  try {
    if (tab === 'features') {
      const res = await api('/api/features');
      data = res && !res.error ? res : { error: (res && res.error) || '读取功能开关失败' };
    } else if (tab === 'users') {
      const res = await api('/api/users');
      data = res && !res.error ? res : { error: (res && res.error) || '读取用户列表失败' };
    } else if (tab === 'security') {
      const [st, sec] = await Promise.all([api('/api/auth/status'), api('/api/security')]);
      data = { status: st && !st.error ? st : null, sec: sec && !sec.error ? sec : null };
      if (!data.sec) data.error = (sec && sec.error) || '无法读取安全配置';
    } else if (tab === 'sites') {
      const res = await api('/api/sites?ts=' + Date.now());
      data = res && !res.error ? res : { error: (res && res.error) || '读取源站列表失败' };
    } else if (tab === 'adblock') {
      const res = await api('/api/playback/config');
      data = res && !res.error ? res : { error: (res && res.error) || '读取播放净化配置失败' };
    } else if (tab === 'dns') {
      const res = await api('/api/dns/config?ts=' + Date.now());
      data = res && !res.error ? res : { error: (res && res.error) || '读取 DNS 配置失败' };
    } else if (tab === 'meta') {
      const res = await api('/api/meta/config');
      data = res && !res.error ? res : { error: (res && res.error) || '读取刮削配置失败' };
    } else if (tab === 'notify') {
      const res = await api('/api/notify/config');
      data = res && !res.error ? res : { error: (res && res.error) || '读取通知配置失败' };
    } else if (tab === 'ops') {
      const wantDl = fxFeatureOn('downloads');
      const [logs, dls, cache] = await Promise.all([
        api('/api/logs?limit=200'),
        wantDl ? api('/api/downloads') : Promise.resolve({ items: [], disabled: true }),
        wantDl ? api('/api/cache') : Promise.resolve({}),
      ]);
      data = {
        logs: logs && !logs.error ? logs : { error: (logs && logs.error) || '读取日志失败' },
        downloads: dls && !dls.error ? dls : { error: (dls && dls.error) || '读取下载任务失败', items: [], disabled: !wantDl },
        cache: cache && !cache.error ? cache : {},
        downloadsEnabled: wantDl,
      };
    } else if (tab === 'interop') {
      data = { ok: true };
    } else if (tab === 'tv') {
      const wantTV = fxFeatureOn('tv');
      const wantCast = fxFeatureOn('cast');
      const [tv, cast] = await Promise.all([
        wantTV ? api('/api/tv/devices') : Promise.resolve({ devices: [], disabled: true }),
        wantCast ? api('/api/cast/devices') : Promise.resolve({ devices: [], disabled: true }),
      ]);
      data = {
        tv: (tv && !tv.error && tv.devices) || [],
        cast: (cast && !cast.error && cast.devices) || [],
        tvEnabled: wantTV,
        castEnabled: wantCast,
        err: (wantTV && tv && tv.error ? 'TV：' + tv.error + ' ' : '') + (wantCast && cast && cast.error ? 'DLNA：' + cast.error : ''),
      };
    }
  } catch (e) {
    data = { error: String((e && e.message) || e) };
  }
  FX.adminData[tab] = data;
  const adminHere = typeof isAdminRoute === 'function' ? isAdminRoute() : true;
  if (S.adminTab === tab && adminHere) { try { renderAdmin(); } catch (e) {} }
}

function fxAdminError(title, msg) {
  return `<section class="panel" style="margin-top:0"><h3>${esc(title)}</h3><div class="status-box bad">${esc(msg || '加载失败')}</div><div class="row-btns"><button class="btn small" data-fx-admin="reload-tab">重试</button></div></section>`;
}

function fxFeaturesPanelHTML(data) {
  if (!data || !data.defs) return fxAdminError('功能开关', (data && data.error) || '读取失败');
  const features = FX.features || data.features || {};
  const defs = (data.defs || []).filter((d) => d.key !== 'playlists');
  const groups = data.groups || [{ id: 'ai', label: 'AI 功能' }, { id: 'content', label: '内容与播放' }];
  const rowHTML = (d) => {
    const on = features[d.key] !== false;
    const blocked = !!(d.parent && features[d.parent] === false);
    return `<label class="fx-feat-row ${blocked ? 'blocked' : ''}" data-fx-feat-key="${esc(d.key)}">
      <span class="fx-feat-text">
        <b>${esc(d.label)}${d.parent ? ' <small class="fx-feat-parent">依赖总开关</small>' : ''}</b>
        <small>${esc(d.desc || '')}</small>
      </span>
      <span class="fx-switch"><input type="checkbox" data-fx-feature="${esc(d.key)}" ${on ? 'checked' : ''} aria-label="${esc(d.label)}"><i></i></span>
    </label>`;
  };
  const secs = groups.map((g) => {
    const list = defs.filter((d) => d.group === g.id);
    if (!list.length) return '';
    const onCnt = list.filter((d) => features[d.key] !== false).length;
    return `<section class="panel fx-feat-panel">
      <h3>${esc(g.label)} <small class="fx-inline-note">${onCnt} / ${list.length} 已开启</small></h3>
      <div class="fx-feat-list">${list.map(rowHTML).join('')}</div>
    </section>`;
  }).join('');
  const tops = defs.filter((d) => !d.parent);
  const onTop = tops.filter((d) => features[d.key] !== false).length;
  return `<section class="panel" style="margin-top:0">
    <h3>功能开关 <small class="fx-inline-note">已开启 ${onTop} / ${tops.length} 组</small></h3>
    <p class="help" style="margin-top:0">关闭后对应入口会从导航与页面隐藏，相关接口也会拒绝请求；正在使用中的页面会在下次切换后生效。数据不会删除，随时可重新开启。AI 子功能还受「AI 功能总开关」约束。</p>
    <div class="row-btns">
      <button class="btn small" data-fx-admin="feat-all-on">全部开启</button>
      <button class="btn small" data-fx-admin="feat-ai-off">关闭全部 AI</button>
      <button class="btn small" data-fx-admin="reload-tab">刷新</button>
    </div>
  </section>${secs}`;
}

function fxAdminPanelHTML(tab, data) {
  data = data || {};
  if (tab === 'features') return fxFeaturesPanelHTML(data);
  if (tab === 'users') return fxUsersPanelHTML(data);
  if (tab === 'security') return fxSecurityPanelHTML(data);
  if (tab === 'sites') return fxSitesPanelHTML(data);
  if (tab === 'adblock') return fxAdblockPanelHTML(data);
  if (tab === 'dns') return fxDNSPanelHTML(data);
  if (tab === 'meta') return fxMetaPanelHTML(data);
  if (tab === 'notify') return fxNotifyPanelHTML(data);
  if (tab === 'ops') return fxOpsPanelHTML(data);
  if (tab === 'interop') return fxInteropPanelHTML(data);
  if (tab === 'tv') return fxTVPanelHTML(data);
  return '';
}

function fxDNSRecordRowHTML(rec) {
  rec = rec || {};
  return `<div class="fx-dns-row">
    <input class="input" data-dns-domain placeholder="域名，如 qqtv.qqtv.local 或 *.example.com" value="${esc(rec.domain || '')}" spellcheck="false" autocomplete="off" aria-label="域名">
    <input class="input" data-dns-ip placeholder="IPv4，如 192.168.1.10" value="${esc(rec.ip || '')}" spellcheck="false" autocomplete="off" aria-label="IPv4 地址">
    <button type="button" class="btn small danger" data-fx-admin="dns-del-row" aria-label="删除这条记录">删除</button>
  </div>`;
}

function fxDNSPanelHTML(data) {
  data = data || {};
  if (data.error) return fxAdminError('内网 DNS', data.error);
  const cfg = data.config || {};
  const records = Array.isArray(cfg.records) ? cfg.records : [];
  const upstreams = Array.isArray(cfg.upstreams) ? cfg.upstreams : [];
  const running = !!data.running;
  const applied = !!data.applied;
  const status = data.status || {};
  const stats = status.stats || {};
  const listenAddr = data.listenAddress || '192.168.1.10';
  const listenPort = data.listenPort || 53;
  const tcpPort = data.tcpPort || 15353;
  const rows = records.map((rec) => fxDNSRecordRowHTML(rec)).join('');
  const statusClass = running && applied ? 'ok' : (running ? 'pending' : 'bad');
  const statusText = running
    ? (applied ? 'DNS 助手运行中，配置已生效。' : 'DNS 助手运行中，配置已保存，等待自动重载（约 1 秒）。')
    : '未检测到 DNS 助手心跳；请确认 NAS 的 qqtv-lan-dns 容器正在运行。';
  const configNote = data.configError ? ` 配置文件提示：${data.configError}` : '';
  return `<section class="panel" style="margin-top:0">
    <h3>内网 DNS <small class="fx-inline-note">${running ? '运行中' : '未运行 / 心跳过期'}</small></h3>
    <p class="help" style="margin-top:0">内网 DNS 统一监听 <b>${esc(listenAddr)}:${esc(String(listenPort))}</b>（UDP，TCP 53 自动转发到 ${esc(String(tcpPort))}），把自定义域名解析到内网 IP。把路由器 / DHCP 的 DNS 设置为 <b>${esc(listenAddr)}</b> 后，局域网设备即可使用这里配置的记录；未命中的域名转发到下方上游 DNS。</p>
    <div class="status-box ${statusClass}">${esc(statusText + configNote)}</div>
    <div class="fx-info-grid">
      <div><span>监听地址</span><b>${esc(listenAddr)}:${esc(String(listenPort))}</b></div>
      <div><span>TCP 转发端口</span><b>${esc(String(tcpPort))}</b></div>
      <div><span>当前记录</span><b>${fmtNum(records.length)} 条</b></div>
      <div><span>当前上游</span><b>${fmtNum(upstreams.length)} 个</b></div>
      <div><span>最近心跳</span><b>${status.updatedAt ? esc(fmtRel(status.updatedAt)) : '—'}</b></div>
      <div><span>累计查询 / 命中</span><b>${fmtNum(stats.queries || 0)} / ${fmtNum(stats.localHits || 0)}</b></div>
    </div>
  </section>
  <section class="panel">
    <h3>自定义解析记录</h3>
    <p class="help" style="margin-top:0">支持精确域名（如 <code>qqtv.qqtv.local</code>）和通配子域名（如 <code>*.qqtv.local</code>）。自定义记录优先于上游 DNS，修改保存后约 1 秒生效。</p>
    <div class="fx-dns-rows" id="fx-dns-rows">${rows || '<div class="fx-inline-note" id="fx-dns-empty">暂无自定义记录，所有域名都会转发到上游。</div>'}</div>
    <div class="row-btns"><button type="button" class="btn small" data-fx-admin="dns-add-row">添加记录</button></div>
  </section>
  <section class="panel">
    <h3>上游 DNS 与 TTL</h3>
    <p class="help" style="margin-top:0">每行一个上游，格式 <code>host:port</code> 或 <code>host#port</code>，按顺序尝试。默认 <code>127.0.0.1:53</code> 使用 NAS 现有的 dnsmasq（保留去广告与分流），可再填写公共 DNS 作为备用；不能填写 ${esc(listenAddr)} 避免自循环。</p>
    <div class="field"><label for="fx-dns-upstreams">上游 DNS（每行一个）</label><textarea class="input" id="fx-dns-upstreams" rows="4" spellcheck="false">${esc(upstreams.join('\n'))}</textarea></div>
    <div class="field"><label for="fx-dns-ttl">记录 TTL（秒，10-3600）</label><input class="input" id="fx-dns-ttl" type="number" min="10" max="3600" value="${esc(String(cfg.ttl || 60))}"></div>
    <div class="row-btns"><button type="button" class="btn primary" data-fx-admin="dns-save">保存并应用</button><button type="button" class="btn small" data-fx-admin="reload-tab">刷新状态</button></div>
  </section>
  <section class="panel">
    <h3>测试解析</h3>
    <p class="help" style="margin-top:0">向内网 DNS 发送一次真实查询，便于确认域名的解析结果。</p>
    <div class="fx-dns-test-row">
      <input class="input" id="fx-dns-test-domain" placeholder="例如 qqtv.qqtv.local" spellcheck="false" autocomplete="off">
      <button type="button" class="btn small" data-fx-admin="dns-test">测试解析</button>
    </div>
    <div class="fx-inline-note" id="fx-dns-test-result">输入域名后点击测试，结果会显示解析记录与耗时。</div>
  </section>`;
}

function fxUserPasswordModalHTML(username) {
  return `<h3>重置密码</h3>
    <p class="fx-sub">为账号「${esc(username)}」设置新密码（至少 4 位）。重置后该账号在所有设备上的现有登录会话都会失效，需要重新登录。</p>
    <form id="fx-user-pw-form" autocomplete="off">
      <div class="fx-two">
        <div class="field"><label for="fx-user-pw-new">新密码</label><input class="input" id="fx-user-pw-new" type="password" autocomplete="new-password"></div>
        <div class="field"><label for="fx-user-pw-new2">确认新密码</label><input class="input" id="fx-user-pw-new2" type="password" autocomplete="new-password"></div>
      </div>
      <div class="status-box bad" id="fx-user-pw-err" style="display:none"></div>
      <div class="row-btns"><button class="btn primary" type="submit" id="fx-user-pw-save">保存新密码</button><button class="btn" type="button" id="fx-user-pw-cancel">取消</button></div>
    </form>`;
}

function fxOpenUserPasswordModal(username) {
  username = String(username || '');
  if (!username) return;
  const wrap = fxModal('fx-user-pw-modal', fxUserPasswordModalHTML(username));
  if (!wrap) return;
  const q = (sel) => { try { return wrap.querySelector(sel); } catch (e) { return null; } };
  const form = q('#fx-user-pw-form');
  const errEl = q('#fx-user-pw-err');
  const saveBtn = q('#fx-user-pw-save');
  const showErr = (m) => { if (!errEl) return; errEl.style.display = 'block'; errEl.textContent = m; };
  const cancel = q('#fx-user-pw-cancel');
  if (cancel) cancel.onclick = () => fxCloseModal('fx-user-pw-modal');
  if (form) form.onsubmit = async (ev) => {
    ev.preventDefault();
    if (saveBtn && saveBtn.disabled) return;
    const pw = String((q('#fx-user-pw-new') || {}).value || '');
    const pw2 = String((q('#fx-user-pw-new2') || {}).value || '');
    if (pw.length < 4) { showErr('新密码至少 4 位'); return; }
    if (pw !== pw2) { showErr('两次输入的新密码不一致'); return; }
    if (saveBtn) saveBtn.disabled = true;
    if (errEl) errEl.style.display = 'none';
    const res = await api('/api/users/' + encodeURIComponent(username), { method: 'POST', body: { password: pw } });
    if (saveBtn) saveBtn.disabled = false;
    if (!res || res.error) { showErr((res && res.error) || '重置密码失败'); return; }
    fxCloseModal('fx-user-pw-modal');
    toast('已重置「' + username + '」的密码，其旧会话已失效', 3000);
    fxReloadTab('users');
  };
}

function fxUsersPanelHTML(data) {
  if (data.error) return fxAdminError('用户管理', data.error);
  const items = Array.isArray(data.items) ? data.items : [];
  const me = (FX.auth && FX.auth.username) || '';
  const rows = items.map((u) => {
    const name = String(u.username || '');
    const self = name === me;
    const admin = !!u.isAdmin || u.role === 'admin';
    return `<div class="fx-user-row ${u.disabled ? 'off' : ''}">
      <div class="fx-user-main">
        <div class="fx-user-name">${esc(name)} ${admin ? '<span class="tag rec">管理员</span>' : '<span class="tag">普通用户</span>'}${u.disabled ? ' <span class="tag bad">已停用</span>' : ''}${self ? ' <span class="tag ok">当前账号</span>' : ''}</div>
        <div class="fx-site-sub">${u.updatedAt ? '更新于 ' + esc(fmtRel(u.updatedAt)) : '账号已创建'}</div>
      </div>
      <div class="fx-user-actions">
        <button class="btn small" type="button" data-fx-admin="user-toggle-role" data-user="${esc(name)}" data-role="${admin ? 'user' : 'admin'}" ${self ? 'disabled' : ''}>${admin ? '降为普通用户' : '设为管理员'}</button>
        <button class="btn small" type="button" data-fx-admin="user-reset-pw" data-user="${esc(name)}" ${self ? 'disabled' : ''}>重置密码</button>
        <button class="btn small ${u.disabled ? '' : 'danger'}" type="button" data-fx-admin="user-toggle-disable" data-user="${esc(name)}" data-disable="${u.disabled ? '0' : '1'}" ${self ? 'disabled' : ''}>${u.disabled ? '启用账号' : '停用账号'}</button>
        <button class="btn small danger" type="button" data-fx-admin="user-delete" data-user="${esc(name)}" ${self ? 'disabled' : ''}>删除</button>
      </div>
    </div>`;
  }).join('');
  return `<section class="panel" style="margin-top:0">
    <h3>用户管理 <small class="fx-inline-note">共 ${items.length} 个账号</small></h3>
    <p class="help" style="margin-top:0">管理员与普通用户分离：普通用户只能使用搜索、播放、收藏、追更、历史、自建列表、直播与个人夸克网盘，无法进入设置、监控、缓存下载与用户管理。每个账号的收藏、追更、观看历史、自建列表、直播偏好、夸克登录与浏览器本地记录互相隔离。</p>
    <div class="fx-user-create">
      <div class="field"><label for="fx-user-new-name">新用户名</label><input class="input" id="fx-user-new-name" placeholder="不能包含空格、控制字符或 |" autocomplete="off" spellcheck="false" maxlength="128"></div>
      <div class="field"><label for="fx-user-new-pass">初始密码（至少 4 位）</label><input class="input" id="fx-user-new-pass" type="password" autocomplete="new-password" maxlength="128"></div>
      <div class="field"><label for="fx-user-new-role">角色</label><select class="input" id="fx-user-new-role"><option value="user">普通用户</option><option value="admin">管理员</option></select></div>
      <button class="btn primary" type="button" data-fx-admin="user-create">创建账号</button>
    </div>
    <div class="fx-user-list" id="fx-user-list">${rows || '<div class="empty" style="padding:14px 0">暂无账号</div>'}</div>
    <p class="help">每个账号首次登录后可在右上角账号菜单修改自己的密码。至少保留一个可用的管理员账号；不能停用、降级或删除当前登录账号。</p>
  </section>`;
}

function fxSecurityPanelHTML(data) {
  if (!data.sec) return fxAdminError('安全与访问控制', data.error);
  const sec = data.sec, st = data.status || {};
  const hasPw = !!sec.hasPassword;
  const roleText = st.role === 'admin' || (FX.auth && FX.auth.isAdmin) ? '管理员' : '普通用户';
  const origins = (sec.allowedOrigins || []).join('\n');
  const loginMaxFails = Number(sec.loginMaxFails) > 0 ? Number(sec.loginMaxFails) : 2;
  const loginBanDays = Number(sec.loginBanDays) > 0 ? Number(sec.loginBanDays) : 365;
  const loginBans = Array.isArray(sec.loginBans) ? sec.loginBans : [];
  const banRows = loginBans.length
    ? `<div class="fx-ban-list">${loginBans.map((b) => `<div class="fx-ban-row">
        <div class="fx-ban-main"><code>${esc(b.ip || '')}</code><span>剩余约 ${Number(b.remainingDays) || 1} 天${b.bannedUntil ? ' · 至 ' + esc(fmtDate(b.bannedUntil)) : ''}</span></div>
        <button class="btn small" type="button" data-fx-admin="sec-unban-ip" data-ip="${esc(b.ip || '')}">解除封禁</button>
      </div>`).join('')}</div>`
    : '<div class="fx-inline-note">当前没有被封禁的 IP。</div>';
  const tokenBox = data.newToken
    ? `<div class="fx-token-once"><b>新 API Token（仅本次显示，请立即复制保存）：</b><code>${esc(data.newToken)}</code><div class="help">请求时携带请求头 <code>Authorization: Bearer &lt;token&gt;</code> 或 <code>X-Auth-Token: &lt;token&gt;</code>（也可用 <code>?token=</code>）。</div></div>`
    : '';
  const tokenState = sec.apiTokenHint ? `<span class="tag ok">已生成（尾号 ${esc(sec.apiTokenHint)}）</span>` : '<span class="tag">未生成</span>';
  return `<section class="panel" style="margin-top:0">
    <h3>安全与访问控制</h3>
    <div class="kv"><span>访问模式</span><span><span class="tag ok">多用户登录已启用</span></span></div>
    <div class="kv"><span>当前账号</span><span>${esc(st.username || sec.username || '—')} · ${esc(roleText)} ${st.authenticated ? '<span class="tag ok">已登录</span>' : ''}</span></div>
    <div class="kv"><span>账号同步设备 ID</span><code>${esc(st.syncDeviceId || '—')}</code></div>
    <p class="help">多用户模式下访问控制不能关闭；普通用户与管理员账号在「用户管理」中创建、停用或重置密码。每个浏览器使用 HttpOnly 会话 Cookie 登录，同一账号的设备共享同步设备 ID，收藏、追更、观看记录与夸克登录按账号隔离。</p>

    <h3 style="margin-top:18px">修改当前账号密码</h3>
    ${hasPw ? '<div class="field"><label for="fx-sec-old">原密码</label><input class="input" id="fx-sec-old" type="password" autocomplete="current-password"></div>' : ''}
    <div class="fx-two">
      <div class="field"><label for="fx-sec-new">新密码（至少 4 位）</label><input class="input" id="fx-sec-new" type="password" autocomplete="new-password"></div>
      <div class="field"><label for="fx-sec-new2">确认新密码</label><input class="input" id="fx-sec-new2" type="password" autocomplete="new-password"></div>
    </div>
    <div class="row-btns">
      <button class="btn primary" data-fx-admin="sec-save-pw">修改我的密码</button>
      <button class="btn" data-fx-admin="sec-logout">退出当前登录</button>
    </div>

    <h3 style="margin-top:20px">API Token</h3>
    <div class="kv"><span>当前 Token</span><span>${tokenState}</span></div>
    ${tokenBox}
    <div class="row-btns">
      <button class="btn" data-fx-admin="sec-gen-token">生成 / 重置 API Token</button>
      ${sec.apiTokenHint ? '<button class="btn danger" data-fx-admin="sec-clear-token">清除 API Token</button>' : ''}
    </div>
    <p class="help">用于脚本、TVBox 导入或第三方客户端访问受保护接口；该 Token 以主管理员身份拥有完整 API 权限，请妥善保管。</p>

    <h3 style="margin-top:20px">登录失败封禁</h3>
    <div class="fx-two">
      <div class="field"><label for="fx-sec-login-max">连续错误次数（默认 2 次）</label><input class="input" id="fx-sec-login-max" type="number" min="1" max="20" value="${esc(String(loginMaxFails))}"></div>
      <div class="field"><label for="fx-sec-login-days">封禁天数（默认 365 天 = 一年）</label><input class="input" id="fx-sec-login-days" type="number" min="1" max="3650" value="${esc(String(loginBanDays))}"></div>
    </div>
    <p class="help">同一 IP 连续输错密码达到设定次数后自动封禁指定天数；封禁记录会持久化保存，重启后仍生效。成功登录会清零该 IP 的失败次数，管理员可在此手动解除封禁。</p>
    <div class="kv"><span>已封禁 IP</span><span>${loginBans.length ? loginBans.length + ' 个' : '暂无'}</span></div>
    ${banRows}
    ${loginBans.length ? '<div class="row-btns"><button class="btn small danger" type="button" data-fx-admin="sec-clear-bans">解除全部封禁</button></div>' : ''}

    <h3 style="margin-top:20px">网关、CORS 与请求限制</h3>
    <label class="fx-check"><input type="checkbox" id="fx-sec-priv" ${sec.allowPrivateUpstream ? 'checked' : ''}> 允许代理上游访问内网 / 回环地址（SSRF 防护开关）</label>
    <div class="help">默认拒绝上游指向 127.0.0.1、10.x、172.16-31.x、192.168.x 等内网地址，防止服务端请求伪造。仅当你信任所配置的源站且确实需要访问内网媒体服务时开启。</div>
    <label class="fx-check"><input type="checkbox" id="fx-sec-trustproxy" ${sec.trustProxy ? 'checked' : ''}> 信任反向代理的 X-Forwarded-For / X-Forwarded-Proto 头</label>
    <div class="help">仅在 QQTV 只通过你控制的反向代理访问时开启：登录限流会按 X-Forwarded-For 首个有效 IP 区分客户端，代理终止 HTTPS 时 Cookie 自动启用 Secure。直接暴露到公网或局域网时请勿开启，否则客户端可伪造来源 IP。</div>
    <div class="field" style="margin-top:12px"><label for="fx-sec-origins">CORS 允许来源（每行一个完整 Origin，如 <code>https://app.example.com</code>；不支持 <code>*</code>，留空表示只允许同源）</label><textarea class="input" id="fx-sec-origins" rows="3" spellcheck="false" placeholder="https://example.com">${esc(origins)}</textarea></div>
    <div class="field"><label for="fx-sec-streams">最大并发播放流（4 - 2048）</label><input class="input" id="fx-sec-streams" type="number" min="4" max="2048" value="${Number(sec.maxStreams) || 64}"></div>
    <div class="row-btns"><button class="btn primary" data-fx-admin="sec-save-cfg">保存安全配置</button><button class="btn small" data-fx-admin="reload-tab">刷新状态</button></div>
    <p class="help">超过最大并发播放流时，网关 <code>/g/</code> 会返回 429。登录接口按 IP 封禁：同一 IP 连续失败达到设定次数后封禁设定天数（默认错误 2 次封禁 365 天），封禁期间登录返回 429。</p>
  </section>`;
}

function fxSitesPanelHTML(data) {
  if (data.error) return fxAdminError('源站管理', data.error);
  const sites = data.sites || [];
  const counts = data.skills || {};
  const total = sites.length;
  const enabledCount = sites.filter((s) => s.enabled).length;
  const adsSites = sites.filter((s) => s.ads);
  const adsEnabled = adsSites.filter((s) => s.enabled).length;
  const rows = sites.map((s) => {
    const search = ((s.name || '') + ' ' + (s.skillName || '') + ' ' + (s.skillId || '') + ' ' + (s.key || '') + (s.ads ? ' 含广告' : '')).toLowerCase();
    return `<div class="fx-site-row ${s.enabled ? '' : 'off'}" data-search="${esc(search)}" data-key="${esc(s.key)}" data-ads="${s.ads ? '1' : '0'}">
      <label class="fx-check" title="启用 / 禁用该站点"><input type="checkbox" data-fx-site-en="${esc(s.key)}" ${s.enabled ? 'checked' : ''}></label>
      <div class="fx-site-main">
        <div class="fx-site-name">${esc(s.name)}
          ${s.pinned ? '<span class="tag rec">置顶</span>' : ''}
          ${s.ads ? '<span class="tag rec" title="该资源可能包含广告，可一键关闭全部含广告资源">含广告</span>' : ''}
          ${s.type === 3 ? '<span class="tag hls">JS</span>' : '<span class="tag local">CMS</span>'}
          ${s.adult ? '<span class="tag bad">成人</span>' : ''}
          ${s.searchable ? '' : '<span class="tag">不参与搜索</span>'}
          ${s.supported ? '' : '<span class="tag bad">不支持</span>'}
        </div>
        <div class="fx-site-sub">${esc(s.skillName || '')} <code>${esc(s.skillId || '')}</code> · key <code>${esc(s.key || '')}</code>${s.timeoutSec ? ' · 超时 ' + s.timeoutSec + 's' : ''}</div>
        <div class="fx-site-sub">${esc(fxHealthText(s.health))}</div>
      </div>
      <div class="fx-site-ctl">
        <div class="fx-inline">
          <label class="fx-check"><input type="checkbox" data-fx-site-pin="${esc(s.key)}" ${s.pinned ? 'checked' : ''}> 置顶</label>
          <label class="fx-inline-note">权重 <input class="input fx-weight" type="number" min="-100" max="100" step="5" value="${Number(s.weight) || 0}" data-fx-site-weight="${esc(s.key)}" title="搜索排序权重（-100 到 100）"></label>
        </div>
        <div class="fx-inline">
          ${s.pageUrl ? `<a class="btn small" href="${esc(s.pageUrl)}" target="_blank" rel="noopener noreferrer">查看页面</a>` : ''}
          <button class="btn small" data-fx-admin="site-reset" data-key="${esc(s.key)}">重置健康</button>
          <button class="btn small" data-fx-admin="site-default" data-key="${esc(s.key)}">恢复默认</button>
        </div>
      </div>
    </div>`;
  }).join('');
  return `<section class="panel" style="margin-top:0">
    <h3>源站管理</h3>
    <div class="kv"><span>站点总数</span><span>${total} 个 · 启用 ${enabledCount} 个 · 置顶 ${sites.filter((s) => s.pinned).length} 个 · 含广告 ${adsSites.length} 个（已启用 ${adsEnabled}）</span></div>
    <div class="fx-toolbar">
      <input class="input fx-site-q" id="fx-site-q" type="search" placeholder="筛选站点名称 / Skill / Key / 含广告…">
      <button class="btn small danger" data-fx-admin="sites-ads-off" ${adsEnabled ? '' : 'disabled'}>一键关闭广告资源（${adsEnabled}/${adsSites.length}）</button>
      <button class="btn small" data-fx-admin="sites-ads-on" ${adsSites.length && adsEnabled < adsSites.length ? '' : 'disabled'}>一键开启广告资源</button>
      <button class="btn small" data-fx-admin="sites-reset-all">重置全部健康与搜索缓存</button>
      <button class="btn small" data-fx-admin="reload-tab">刷新列表</button>
    </div>
    <p class="help">置顶站点会在搜片结果中优先展示；权重越高排序越靠前（-100 到 100）。禁用的站点不参与搜索；连续失败的站点会被短暂跳过，可点「重置健康」立即解封。带「含广告」标记的资源可一键全部关闭或重新开启，不会删除源配置。</p>
    <div class="fx-site-list" id="fx-site-list">${rows || '<div class="empty">还没有可管理的源站。请先在「资源与源站」中添加 XPTX 资源。</div>'}</div>
  </section>`;
}

function fxAdblockPanelHTML(data) {
  if (data.error) return fxAdminError('广告净化与播放', data.error);
  const rules = (data.adBlockRules || []).join('\n');
  const white = (data.adBlockWhitelist || []).join('\n');
  const on = data.adBlock !== false;
  return `<section class="panel" style="margin-top:0">
    <h3>HLS 广告净化与分片缓存</h3>
    <label class="fx-check"><input type="checkbox" id="fx-pb-adblock" ${on ? 'checked' : ''}> 启用 HLS 广告分片过滤</label>
    <label class="fx-check"><input type="checkbox" id="fx-pb-strict" ${data.adBlockStrict ? 'checked' : ''}> 严格模式（更激进地剔除低占比域名分片）</label>
    <label class="fx-check"><input type="checkbox" id="fx-pb-skip" ${data.autoSkipIntro !== false ? 'checked' : ''}> 播放器自动跳过片头 / 片尾（需在播放器「跳过片头尾」中设置标记）</label>
    <div class="fx-two">
      <div class="field"><label for="fx-pb-groups">分析分组窗口（2 - 20）</label><input class="input" id="fx-pb-groups" type="number" min="2" max="20" value="${Number(data.adBlockGroups) || 4}"></div>
      <div class="field"><label for="fx-pb-minkeep">保留阈值（0.5 - 1.0，占比低于阈值的域名视为广告）</label><input class="input" id="fx-pb-minkeep" type="number" min="0.5" max="1" step="0.05" value="${Number(data.adBlockMinKeep) || 0.8}"></div>
    </div>
    <div class="fx-two">
      <div class="field"><label for="fx-pb-cache">网关分片磁盘缓存上限（MB，0 = 关闭；默认 128）</label><input class="input" id="fx-pb-cache" type="number" min="0" max="8192" value="${Number(data.segmentCacheMB) || 0}"></div>
      <div class="field"><label for="fx-pb-danmaku">弹幕接口模板（可选，支持 <code>{title}</code> 与 <code>{episode}</code> 占位符）</label><input class="input" id="fx-pb-danmaku" value="${esc(data.danmakuApi || '')}" placeholder="https://example.com/danmaku?title={title}&ep={episode}" spellcheck="false"></div>
    </div>
    <div class="field"><label for="fx-pb-rules">自定义广告分片规则（每行一个正则，匹配分片 URL 即剔除）</label><textarea class="input" id="fx-pb-rules" rows="3" spellcheck="false" placeholder="ad\\.example\\.com\n/ads?/|/advert/|/promo/">${esc(rules)}</textarea></div>
    <div class="field"><label for="fx-pb-whitelist">域名白名单（每行一个主机名，命中则不做广告过滤，如 <code>cdn.example.com</code>）</label><textarea class="input" id="fx-pb-whitelist" rows="2" spellcheck="false" placeholder="cdn.example.com">${esc(white)}</textarea></div>
    <div class="row-btns"><button class="btn primary" data-fx-admin="pb-save">保存播放净化配置</button><button class="btn small" data-fx-admin="reload-tab">刷新</button></div>
    <p class="help">广告过滤会在改写 HLS 主清单/媒体清单时按域名分组统计，剔除占比明显偏低的分片域名，并同步调整 <code>#EXT-X-MEDIA-SEQUENCE</code> 与 <code>#EXT-X-DISCONTINUITY</code>。开启分片缓存后，网关会把 ≤8MB 的分片缓存到磁盘以加速重复播放与多端观看。</p>
  </section>`;
}

function fxMetaPanelHTML(data) {
  if (data.error) return fxAdminError('元数据刮削', data.error);
  return `<section class="panel" style="margin-top:0">
    <h3>TMDB 元数据刮削</h3>
    <div class="kv"><span>TMDB API Key</span><span>${data.hasKey ? `<span class="tag ok">已配置 ${esc(data.keyHint || '')}</span>` : '<span class="tag">未配置</span>'}</span></div>
    <div class="field"><label for="fx-meta-key">TMDB API Key（v3 Key；留空表示不修改）</label><input class="input" id="fx-meta-key" type="password" autocomplete="off" spellcheck="false" placeholder="${data.hasKey ? '已保存 ' + esc(data.keyHint || '') + '（留空不修改）' : '填写 TMDB API Key'}"></div>
    <div class="fx-two">
      <div class="field"><label for="fx-meta-lang">刮削语言</label><input class="input" id="fx-meta-lang" value="${esc(data.language || 'zh-CN')}" placeholder="zh-CN" spellcheck="false"></div>
      <div class="field"><label>自动刮削</label><label class="fx-check" style="padding-top:8px"><input type="checkbox" id="fx-meta-auto" ${data.autoEnrich !== false ? 'checked' : ''}> 打开影片详情时自动刮削缺失的元数据</label></div>
    </div>
    <div class="row-btns">
      <button class="btn primary" data-fx-admin="meta-save">保存刮削配置</button>
      ${data.hasKey ? '<button class="btn danger" data-fx-admin="meta-clear">清除 API Key</button>' : ''}
    </div>
    <p class="help">配置后，打开影片详情页会在后台从 TMDB 拉取原名、评分、类型、地区、海报与简介并同步到影片信息，同时增强中文/外文模糊搜索。影片接口支持 <code>genre</code>、<code>region</code>、<code>year</code>、<code>minRating</code>、<code>sort</code> 与 <code>q</code> 筛选。</p>

    <h3 style="margin-top:20px">单部影片立即刮削</h3>
    <div class="fx-inline">
      <input class="input" id="fx-meta-titleid" placeholder="影片 ID（如 seed-wandering-earth）" spellcheck="false">
      <button class="btn small" data-fx-admin="meta-enrich">立即刮削</button>
    </div>
    <div class="status-box" id="fx-meta-result" style="display:none;margin-top:10px"></div>
  </section>`;
}

function fxNotifyPanelHTML(data) {
  if (data.error) return fxAdminError('通知 Webhook', data.error);
  const fmt = data.format || 'json';
  const fmtOpts = [['json', '通用 JSON（POST JSON 载荷）'], ['wecom', '企业微信群机器人'], ['telegram', 'Telegram Bot'], ['ntfy', 'ntfy 推送']];
  return `<section class="panel" style="margin-top:0">
    <h3>通知 Webhook</h3>
    <label class="fx-check"><input type="checkbox" id="fx-nt-enabled" ${data.enabled ? 'checked' : ''}> 启用 Webhook 通知</label>
    <div class="field" style="margin-top:10px"><label for="fx-nt-format">通知格式</label><select class="input" id="fx-nt-format">${fmtOpts.map(([v, l]) => `<option value="${v}" ${fmt === v ? 'selected' : ''}>${esc(l)}</option>`).join('')}</select></div>
    <div class="field"><label for="fx-nt-url">Webhook 地址（http:// 或 https://）</label><input class="input" id="fx-nt-url" value="${esc(data.webhookUrl || '')}" placeholder="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…" spellcheck="false"></div>
    <div class="row-btns">
      <button class="btn primary" data-fx-admin="nt-save">保存通知配置</button>
      <button class="btn" data-fx-admin="nt-test">保存并发送测试通知</button>
    </div>
    <p class="help">追更任务发现新集、视频缓存完成、定时任务执行与自动备份时会推送到此 Webhook。企业微信机器人格式直接用群机器人地址即可；Telegram 可选 <code>json</code> 格式自行转发；ntfy 填入 <code>https://ntfy.sh/你的主题</code>。</p>
  </section>`;
}

function fxOpsPanelHTML(data) {
  const logs = data.logs || {};
  const dls = data.downloads || {};
  const cache = data.cache || {};
  const rawLines = logs.lines || [];
  const lines = rawLines.map((l) => {
    if (typeof l === 'string') return l;
    if (l && l.msg) {
      let at = '';
      try { const d = new Date(l.at); at = isNaN(d.getTime()) ? '' : '[' + d.toLocaleTimeString('zh-CN', { hour12: false }) + '] '; } catch (e) {}
      return at + l.msg;
    }
    return String(l);
  });
  const tasks = dls.items || [];
  const dlRows = tasks.length ? tasks.map((t) => {
    const active = t.status === 'running' || t.status === 'queued';
    let prog = '';
    if (t.status === 'running') {
      if (t.totalSegments > 0) prog = `${t.doneSegments || 0}/${t.totalSegments} 个分片`;
      else if (t.totalBytes > 0) prog = `${fxBytes(t.bytes || 0)} / ${fxBytes(t.totalBytes)}`;
      else if (t.bytes > 0) prog = fxBytes(t.bytes);
    } else if (t.status === 'done') {
      prog = t.bytes > 0 ? fxBytes(t.bytes) : '';
    }
    const pctVal = t.totalSegments > 0 && t.status === 'running' ? Math.round(((t.doneSegments || 0) * 100) / t.totalSegments) : (t.totalBytes > 0 && t.status === 'running' ? Math.round(((t.bytes || 0) * 100) / t.totalBytes) : 0);
    return `<div class="fx-dl-row">
      <div class="fx-dl-main">
        <div class="fx-dl-name">${esc(t.titleName || t.titleId || '缓存任务')}${t.episodeName ? ' · ' + esc(t.episodeName) : ''} ${t.auto ? '<span class="tag">自动缓存</span> ' : ''}<span class="tag ${t.status === 'done' ? 'ok' : t.status === 'error' ? 'bad' : ''}">${esc(fxStatusLabel(t.status))}</span></div>
        <div class="fx-dl-sub">${esc(t.sourceLabel || '')}${t.kind ? ' · ' + esc(kindLabel(t.kind)) : ''}${prog ? ' · ' + esc(prog) : ''}${t.createdAt ? ' · ' + esc(fmtRel(t.createdAt)) : ''}${t.error ? ' · ' + esc(t.error) : ''}</div>
        ${pctVal ? `<div class="score-bar" style="margin-top:6px"><i style="width:${pctVal}%"></i></div>` : ''}
      </div>
      <div class="fx-dl-act"><button class="btn small danger" data-fx-admin="dl-del" data-id="${esc(t.id)}">${active ? '取消' : '删除'}</button></div>
    </div>`;
  }).join('') : (dls.disabled ? '<div class="empty" style="padding:14px 0">视频缓存已在「功能开关」中关闭。</div>' : '<div class="empty" style="padding:14px 0">暂无缓存或下载任务。可在影片详情页或播放器中点击「缓存」创建。</div>');
  return `<section class="panel" style="margin-top:0">
    <h3>备份与恢复</h3>
    <p class="help" style="margin-top:0">备份包含核心数据、观看进度、AI 记录、用户数据（收藏/追更/字幕/下载/弹幕缓存）与 Skills 配置。系统也会按「定时任务 → 自动备份数据」每天自动备份到 NAS 的 <code>backups/</code> 目录并保留最近 7 份。</p>
    <div class="row-btns">
      <a class="btn primary" href="/api/backup" download>下载完整备份（zip）</a>
      <button class="btn small" data-fx-admin="ops-run-backup">立即执行自动备份任务</button>
      <a class="btn small" href="/metrics" target="_blank" rel="noopener">查看 Prometheus 指标</a>
      <a class="btn small" href="/api/metrics" target="_blank" rel="noopener">API 指标 JSON</a>
    </div>
    <div class="fx-restore-box">
      <div class="field" style="margin:0"><label for="fx-restore-file">从备份 zip 恢复（会先自动创建当前数据的安全备份）</label><input class="input" id="fx-restore-file" type="file" accept=".zip,application/zip"></div>
      <button class="btn danger small" data-fx-admin="ops-restore">上传并恢复</button>
    </div>
    <p class="help">恢复操作会用备份内容覆盖当前数据与 Skills，并重新加载配置；恢复前会自动在 <code>backups/</code> 生成安全备份。</p>
  </section>
  <section class="panel">
    <h3>缓存与下载任务</h3>
    <div class="fx-cache-sum" id="fx-ops-cache-sum">${fxCacheSummaryHTML(cache)}</div>
    <div class="row-btns" style="margin-bottom:8px">
      <button class="btn small" data-fx-admin="reload-tab">刷新任务与日志</button>
      <button class="btn small" data-fx-admin="cache-clear-segments">清理分片缓存</button>
      <button class="btn small danger" data-fx-admin="cache-clear-downloads">清空已缓存视频</button>
      <span class="fx-inline-note">最多同时缓存 ${Number(dls.maxConcurrent) || 2} 个任务</span>
    </div>
    <div class="fx-dl-list" id="fx-dl-list">${dlRows}</div>
  </section>
  <section class="panel">
    <h3>运行日志（最近 ${lines.length} 行）</h3>
    ${logs.error ? `<div class="status-box bad">${esc(logs.error)}</div>` : `<pre class="fx-log" id="fx-log-box">${esc(lines.join('\n') || '暂无日志')}</pre>`}
    <div class="row-btns"><button class="btn small" data-fx-admin="reload-tab">刷新日志</button><button class="btn small" data-fx-admin="ops-copy-log">复制日志</button></div>
  </section>`;
}

function fxInteropPanelHTML() {
  return `<section class="panel" style="margin-top:0">
    <h3>导入 TVBox 配置</h3>
    <div class="field"><label for="fx-tvb-name">名称（可选，默认「TVBox 导入」）</label><input class="input" id="fx-tvb-name" placeholder="如：TVBox 客厅配置"></div>
    <div class="field"><label for="fx-tvb-url">TVBox 配置地址（与下方 JSON 二选一）</label><input class="input" id="fx-tvb-url" placeholder="https://example.com/tvbox.json" spellcheck="false"></div>
    <div class="field"><label for="fx-tvb-content">或直接粘贴 TVBox / 影视仓配置 JSON（包含 sites 数组）</label><textarea class="input" id="fx-tvb-content" rows="4" spellcheck="false" placeholder='{"sites":[{"key":"csp_xxx","name":"示例源","type":3,"api":"csp_xxx","ext":"https://..."}]}'></textarea></div>
    <div class="row-btns"><button class="btn primary" data-fx-admin="tvb-import">导入为 XPTX 资源 Skill</button></div>
    <p class="help">仅导入支持的站点类型：<code>type 1</code>（macCMS JSON API）与 <code>type 3</code>（XPTX / TVBox JS 扩展，自动转换为 <code>api: csp_名称</code> + <code>ext</code>）。导入后会生成一个 <code>skills/tvbox-*.json</code> 资源并立即加载，可在「资源与源站」中查看与管理。</p>
  </section>
  <section class="panel">
    <h3>导出 / 互通</h3>
    <p class="help" style="margin-top:0">把当前启用中的 XPTX 站点（不含成人站）导出为 TVBox 配置或 XPTX 订阅 JSON，可在其他播放器或自行搭建的订阅中使用。</p>
    <div class="row-btns">
      <a class="btn" href="/api/export/tvbox?format=tvbox&download=1">下载 TVBox 配置 JSON</a>
      <a class="btn" href="/api/export/tvbox?format=xptx&download=1">下载 XPTX 订阅 JSON</a>
      <button class="btn small" data-fx-admin="interop-preview" data-format="tvbox">预览 TVBox 配置</button>
      <button class="btn small" data-fx-admin="interop-preview" data-format="xptx">预览 XPTX 订阅</button>
    </div>
    <div class="field" style="margin-top:12px"><label>预览结果</label><pre class="fx-code fx-preview" id="fx-interop-preview">点击上方「预览」查看导出 JSON。</pre></div>
    <p class="help">XPTX 订阅会记录配置版本（内容哈希）；当远程订阅文件变化时，重新加载 Skills 会记录日志并通过 Webhook 通知「订阅已更新」。</p>
  </section>`;
}

function fxTVPanelHTML(data) {
  const tv = data.tv || [];
  const cast = data.cast || [];
  const tvRows = tv.length ? tv.map((d, i) => `<div class="fx-tv-row">
      <label class="fx-check"><input type="radio" name="fx-tv-sel" value="${esc(d.id)}" ${i === 0 ? 'checked' : ''}></label>
      <div class="fx-site-main">
        <div class="fx-site-name">${esc(d.name || d.id)} <span class="tag ${d.online ? 'ok' : ''}">${d.online ? '在线' : '离线'}</span> <span class="tag">配对码 ${esc(d.code || '')}</span></div>
        <div class="fx-site-sub">设备 <code>${esc(d.id)}</code>${d.nowTitle ? ' · 正在播放：' + esc(d.nowTitle) : ''}${d.lastSeen ? ' · 最近心跳 ' + esc(fmtRel(d.lastSeen)) : ''}</div>
      </div>
    </div>`).join('') : (data.tvEnabled === false ? '<div class="empty" style="padding:14px 0">TV 模式已在「功能开关」中关闭。</div>' : '<div class="empty" style="padding:14px 0">还没有已注册的电视端。在电视浏览器打开 <code>/#/tv</code> 即可注册并显示配对码。</div>');
  const castRows = cast.length ? cast.map((d) => `<div class="fx-tv-row">
      <div class="fx-site-main">
        <div class="fx-site-name">${esc(d.name || d.id)} ${d.model ? `<span class="tag">${esc(d.model)}</span>` : ''}</div>
        <div class="fx-site-sub">${esc(d.host || '')} ${d.udn ? '· ' + esc(d.udn) : ''}</div>
      </div>
      <span class="tag ok">DLNA</span>
    </div>`).join('') : (data.castEnabled === false ? '<div class="empty" style="padding:14px 0">DLNA 投屏已在「功能开关」中关闭。</div>' : '<div class="empty" style="padding:14px 0">未发现 DLNA 投屏设备。请确认电视/音箱支持 DLNA 且与 NAS 在同一局域网。</div>');
  const disabled = tv.length ? '' : 'disabled';
  return `<section class="panel" style="margin-top:0">
    <h3>TV 遥控</h3>
    <p class="help" style="margin-top:0">在电视浏览器打开 <code>${esc(location.origin)}/#/tv</code> 进入 TV 模式并显示配对码；在下方选择该设备后即可用手机遥控。遥控器与电视端使用同一个 QQTV 地址。</p>
    <div class="row-btns" style="margin-bottom:8px"><button class="btn small" data-fx-admin="reload-tab">刷新设备</button></div>
    <div class="fx-tv-list" id="fx-tv-list">${tvRows}</div>
    <div class="fx-remote">
      <button class="btn small" data-fx-admin="tv-cmd" data-cmd="home" ${disabled}>首页</button>
      <button class="btn small" data-fx-admin="tv-cmd" data-cmd="back" ${disabled}>返回</button>
      <button class="btn small" data-fx-admin="tv-cmd" data-cmd="toggle" ${disabled}>播放 / 暂停</button>
      <button class="btn small" data-fx-admin="tv-cmd" data-cmd="mute" ${disabled}>静音</button>
      <button class="btn small" data-fx-admin="tv-cmd" data-cmd="fullscreen" ${disabled}>全屏</button>
      <button class="btn small" data-fx-admin="tv-cmd" data-cmd="seek" data-delta="-10" ${disabled}>后退 10s</button>
      <button class="btn small" data-fx-admin="tv-cmd" data-cmd="seek" data-delta="10" ${disabled}>前进 10s</button>
    </div>
    <div class="fx-inline" style="margin-top:10px">
      <input class="input" id="fx-tv-q" placeholder="输入片名并发送到电视搜索…" ${disabled}>
      <button class="btn small" data-fx-admin="tv-cmd" data-cmd="search" ${disabled}>发送搜索</button>
      <input class="input" id="fx-tv-open" placeholder="影片 ID（打开详情）" ${disabled}>
      <button class="btn small" data-fx-admin="tv-cmd" data-cmd="open" ${disabled}>打开影片</button>
    </div>
    <p class="help">遥控指令会进入电视端队列，最长等待 20 秒实时送达；电视端页面需保持打开。未在播放时，播放/暂停/快进等指令会被忽略。</p>
  </section>
  <section class="panel">
    <h3>DLNA 投屏设备</h3>
    <div class="row-btns" style="margin-bottom:8px"><button class="btn small" data-fx-admin="cast-refresh">重新搜索 DLNA 设备</button></div>
    <div class="fx-tv-list" id="fx-cast-list">${castRows}</div>
    <p class="help">在影片详情页点击「投屏到电视」或在播放器中点击「投屏」，选择设备即可通过 DLNA 的 AVTransport 协议推送播放地址。</p>
  </section>`;
}

// ---- admin click / change handlers ----
async function fxAdminClick(e) {
  const el = e.target.closest('[data-fx-admin]');
  if (!el) return false;
  const act = el.dataset.fxAdmin;
  const tab = S.adminTab;
  const toastErr = (m) => toast(m, 3600);

  if (act === 'reload-tab') { fxReloadTab(tab); return true; }

  if (act === 'dns-add-row') {
    const box = $('#fx-dns-rows');
    if (!box) return true;
    const empty = $('#fx-dns-empty');
    if (empty) empty.remove();
    if (typeof box.insertAdjacentHTML === 'function') box.insertAdjacentHTML('beforeend', fxDNSRecordRowHTML({}));
    const rowEls = box.querySelectorAll ? Array.from(box.querySelectorAll('.fx-dns-row')) : [];
    const last = rowEls[rowEls.length - 1];
    const input = last ? $('[data-dns-domain]', last) : null;
    if (input && typeof input.focus === 'function') { try { input.focus(); } catch (err) {} }
    return true;
  }
  if (act === 'dns-del-row') {
    const row = el.closest ? el.closest('.fx-dns-row') : null;
    if (row && typeof row.remove === 'function') row.remove();
    return true;
  }
  if (act === 'dns-save') {
    const rowsBox = $('#fx-dns-rows');
    const rowEls = rowsBox && rowsBox.querySelectorAll ? Array.from(rowsBox.querySelectorAll('.fx-dns-row')) : [];
    const records = [];
    for (const row of rowEls) {
      const domain = ((($('[data-dns-domain]', row) || {}).value) || '').trim();
      const ip = ((($('[data-dns-ip]', row) || {}).value) || '').trim();
      if (!domain && !ip) continue;
      if (!domain) { toastErr('请填写完整的域名与 IPv4 地址'); return true; }
      if (!ip) { toastErr('请填写域名 ' + domain + ' 对应的 IPv4 地址'); return true; }
      records.push({ domain, ip });
    }
    const upstreams = ((($('#fx-dns-upstreams') || {}).value || '')).split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
    if (!upstreams.length) { toastErr('至少保留一个上游 DNS'); return true; }
    const ttl = Number((($('#fx-dns-ttl') || {}).value || 60));
    if (!Number.isFinite(ttl) || ttl < 10 || ttl > 3600) { toastErr('TTL 需在 10 到 3600 秒之间'); return true; }
    el.disabled = true;
    const res = await api('/api/dns/config', { method: 'POST', body: { records, upstreams, ttl } });
    el.disabled = false;
    if (res.error) { toastErr('保存失败：' + res.error); return true; }
    toast('DNS 配置已保存，约 1 秒内自动生效', 2800);
    fxReloadTab('dns');
    return true;
  }
  if (act === 'dns-test') {
    const domain = ((($('#fx-dns-test-domain') || {}).value) || '').trim();
    if (!domain) { toastErr('请先输入要测试的域名'); return true; }
    const out = $('#fx-dns-test-result');
    el.disabled = true;
    if (out) out.textContent = '正在解析 ' + domain + '…';
    let res = {};
    try { res = await api('/api/dns/test', { method: 'POST', body: { domain } }); }
    catch (err) { res = { error: String((err && err.message) || err) }; }
    el.disabled = false;
    if (out) {
      if (res.error) out.textContent = '测试失败：' + res.error;
      else {
        const answers = Array.isArray(res.answers) && res.answers.length ? res.answers.join(', ') : '无 A/AAAA 记录';
        const rcode = res.rcodeText || (res.rcode != null ? 'RCODE ' + res.rcode : '');
        out.textContent = (res.domain || domain) + ' → ' + answers + (rcode ? ' · ' + rcode : '') + (res.ms != null ? ' · ' + res.ms + 'ms' : '');
      }
    }
    return true;
  }

  if (act === 'sec-save-pw') {
    const oldPw = (($('#fx-sec-old') || {}).value || '');
    const newPw = (($('#fx-sec-new') || {}).value || '');
    const newPw2 = (($('#fx-sec-new2') || {}).value || '');
    if (!oldPw) { toastErr('请输入原密码'); return true; }
    if (newPw.length < 4) { toastErr('新密码至少 4 位'); return true; }
    if (newPw !== newPw2) { toastErr('两次输入的新密码不一致'); return true; }
    el.disabled = true;
    const res = await api('/api/auth/password', { method: 'POST', body: { oldPassword: oldPw, newPassword: newPw } });
    el.disabled = false;
    if (res.error) { toastErr('保存密码失败：' + res.error); return true; }
    toast('密码已保存，当前登录保持有效，其他设备需重新登录', 2800);
    fxReloadTab('security');
    return true;
  }
  if (act === 'sec-logout') {
    FX.auth = null;
    await fxLogoutToAuth();
    return true;
  }
  if (act === 'sec-gen-token') {
    if (!confirm('生成新的 API Token？旧 Token 会立即失效。')) return true;
    const res = await api('/api/auth/token', { method: 'POST', body: {} });
    if (res.error) { toastErr('生成失败：' + res.error); return true; }
    const d = FX.adminData.security || (FX.adminData.security = {});
    d.newToken = res.token || '';
    renderAdmin();
    toast('已生成新的 API Token', 2200);
    return true;
  }
  if (act === 'sec-clear-token') {
    if (!confirm('清除 API Token？使用该 Token 的客户端将无法访问。')) return true;
    const res = await api('/api/auth/token', { method: 'DELETE' });
    if (res.error) { toastErr('清除失败：' + res.error); return true; }
    toast('已清除 API Token');
    fxReloadTab('security');
    return true;
  }
  if (act === 'sec-save-cfg') {
    const loginMaxFails = Number((($('#fx-sec-login-max') || {}).value) || 2);
    const loginBanDays = Number((($('#fx-sec-login-days') || {}).value) || 365);
    if (!Number.isFinite(loginMaxFails) || loginMaxFails < 1 || loginMaxFails > 20) { toastErr('登录失败封禁次数需为 1-20'); return true; }
    if (!Number.isFinite(loginBanDays) || loginBanDays < 1 || loginBanDays > 3650) { toastErr('封禁天数需为 1-3650 天'); return true; }
    const body = {
      allowPrivateUpstream: !!(($('#fx-sec-priv') || {}).checked),
      trustProxy: !!(($('#fx-sec-trustproxy') || {}).checked),
      loginMaxFails: Math.floor(loginMaxFails),
      loginBanDays: Math.floor(loginBanDays),
      maxStreams: Number(($('#fx-sec-streams') || {}).value) || 64,
      allowedOrigins: ((($('#fx-sec-origins') || {}).value) || '').split(/\r?\n/).map((s) => s.trim()).filter(Boolean),
    };
    el.disabled = true;
    const res = await api('/api/security', { method: 'POST', body });
    el.disabled = false;
    if (res.error) { toastErr('保存失败：' + res.error); return true; }
    toast('安全配置已保存', 2200);
    fxReloadTab('security');
    return true;
  }
  if (act === 'sec-unban-ip') {
    const ip = el.dataset.ip || '';
    if (!ip) return true;
    if (!confirm('解除 IP ' + ip + ' 的登录封禁？')) return true;
    el.disabled = true;
    const res = await api('/api/security', { method: 'POST', body: { unbanIp: ip } });
    el.disabled = false;
    if (res.error) { toastErr('解除封禁失败：' + res.error); return true; }
    toast('已解除 IP 封禁：' + ip, 2400);
    fxReloadTab('security');
    return true;
  }
  if (act === 'sec-clear-bans') {
    if (!confirm('解除全部 IP 的登录封禁？')) return true;
    el.disabled = true;
    const res = await api('/api/security', { method: 'POST', body: { clearLoginBans: true } });
    el.disabled = false;
    if (res.error) { toastErr('清除封禁失败：' + res.error); return true; }
    toast('已解除全部登录封禁', 2200);
    fxReloadTab('security');
    return true;
  }
  if (act === 'user-create') {
    const username = (($('#fx-user-new-name') || {}).value || '').trim();
    const password = (($('#fx-user-new-pass') || {}).value || '');
    const role = (($('#fx-user-new-role') || {}).value || 'user') === 'admin' ? 'admin' : 'user';
    if (!username) { toastErr('请输入新用户名'); return true; }
    if (/\s/.test(username) || username.indexOf('|') >= 0) { toastErr('用户名不能包含空白或 |'); return true; }
    if (password.length < 4) { toastErr('初始密码至少 4 位'); return true; }
    el.disabled = true;
    const res = await api('/api/users', { method: 'POST', body: { username, password, role } });
    el.disabled = false;
    if (res.error) { toastErr('创建失败：' + res.error); return true; }
    toast('已创建账号：' + username + '（' + (role === 'admin' ? '管理员' : '普通用户') + '）', 2600);
    fxReloadTab('users');
    return true;
  }
  if (act === 'user-toggle-role') {
    const user = el.dataset.user || '';
    const role = el.dataset.role === 'admin' ? 'admin' : 'user';
    if (!user) return true;
    if (!confirm('将账号「' + user + '」' + (role === 'admin' ? '设为管理员？其将获得全部管理与设置权限。' : '降为普通用户？其将失去管理与设置权限。'))) return true;
    el.disabled = true;
    const res = await api('/api/users/' + encodeURIComponent(user), { method: 'POST', body: { role } });
    el.disabled = false;
    if (res.error) { toastErr('修改角色失败：' + res.error); return true; }
    toast('已更新账号角色：' + user, 2200);
    fxReloadTab('users');
    return true;
  }
  if (act === 'user-reset-pw') {
    const user = el.dataset.user || '';
    if (!user) return true;
    fxOpenUserPasswordModal(user);
    return true;
  }
  if (act === 'user-toggle-disable') {
    const user = el.dataset.user || '';
    const disable = el.dataset.disable === '1';
    if (!user) return true;
    if (!confirm(disable ? '停用账号「' + user + '」？其现有登录会话会立即失效，且无法再登录。' : '重新启用账号「' + user + '」？')) return true;
    el.disabled = true;
    const res = await api('/api/users/' + encodeURIComponent(user), { method: 'POST', body: { disabled: disable } });
    el.disabled = false;
    if (res.error) { toastErr((disable ? '停用' : '启用') + '失败：' + res.error); return true; }
    toast('已' + (disable ? '停用' : '启用') + '账号：' + user, 2200);
    fxReloadTab('users');
    return true;
  }
  if (act === 'user-delete') {
    const user = el.dataset.user || '';
    if (!user) return true;
    if (!confirm('删除账号「' + user + '」？该账号将无法登录，其收藏、追更、观看历史、自建列表、直播偏好与夸克登录会一并清除，且无法恢复。')) return true;
    el.disabled = true;
    const res = await api('/api/users/' + encodeURIComponent(user), { method: 'DELETE' });
    el.disabled = false;
    if (res.error) { toastErr('删除失败：' + res.error); return true; }
    toast('已删除账号：' + user, 2200);
    fxReloadTab('users');
    return true;
  }
  if (act === 'sites-ads-on' || act === 'sites-ads-off') {
    const enabled = act === 'sites-ads-on';
    const data = FX.adminData.sites || {};
    const ads = (data.sites || []).filter((s) => s.ads);
    const n = ads.length;
    if (!n) { toast('当前没有标记为含广告的资源', 2400); return true; }
    if (!confirm((enabled ? '一键开启' : '一键关闭') + '全部 ' + n + ' 个含广告资源？其他资源不受影响。')) return true;
    el.disabled = true;
    const res = await api('/api/sites/ads-toggle', { method: 'POST', body: { enabled } });
    el.disabled = false;
    if (res.error) { toastErr('操作失败：' + res.error); return true; }
    toast((enabled ? '已开启 ' : '已关闭 ') + n + ' 个含广告资源' + (res.changed ? `（变更 ${res.changed} 个）` : ''), 2800);
    fxReloadTab('sites');
    return true;
  }
  if (act === 'sites-reset-all') {
    if (!confirm('重置全部源站的健康状态与搜索缓存？')) return true;
    el.disabled = true;
    const res = await api('/api/sites/reset-health', { method: 'POST', body: {} });
    el.disabled = false;
    if (res.error) { toastErr('重置失败：' + res.error); return true; }
    toast(res.message || '已重置全部源站健康状态与搜索缓存', 2600);
    fxReloadTab('sites');
    return true;
  }
  if (act === 'site-reset' || act === 'site-default') {
    const key = el.dataset.key;
    el.disabled = true;
    const res = act === 'site-reset'
      ? await api('/api/sites/reset-health', { method: 'POST', body: { key } })
      : await api('/api/sites/config', { method: 'POST', body: { key, reset: true } });
    el.disabled = false;
    if (res.error) { toastErr('操作失败：' + res.error); return true; }
    toast(act === 'site-reset' ? '已重置该站点健康状态与缓存' : '已恢复该站点默认配置', 2200);
    fxReloadTab('sites');
    return true;
  }
  if (act === 'pb-save') {
    const lines = (id) => ((($(id) || {}).value) || '').split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
    const body = {
      adBlock: !!(($('#fx-pb-adblock') || {}).checked),
      adBlockStrict: !!(($('#fx-pb-strict') || {}).checked),
      adBlockGroups: Number(($('#fx-pb-groups') || {}).value) || 4,
      adBlockMinKeep: Number(($('#fx-pb-minkeep') || {}).value) || 0.8,
      adBlockRules: lines('#fx-pb-rules'),
      adBlockWhitelist: lines('#fx-pb-whitelist'),
      segmentCacheMB: Number(($('#fx-pb-cache') || {}).value) || 0,
      autoSkipIntro: !!(($('#fx-pb-skip') || {}).checked),
      danmakuApi: (($('#fx-pb-danmaku') || {}).value || '').trim(),
    };
    el.disabled = true;
    const res = await api('/api/playback/config', { method: 'POST', body });
    el.disabled = false;
    if (res.error) { toastErr('保存失败：' + res.error); return true; }
    FX.playbackCfg = res;
    toast('播放净化配置已保存', 2200);
    fxReloadTab('adblock');
    return true;
  }
  if (act === 'meta-save' || act === 'meta-clear') {
    const body = { language: (($('#fx-meta-lang') || {}).value || 'zh-CN').trim() || 'zh-CN', autoEnrich: !!(($('#fx-meta-auto') || {}).checked) };
    const keyVal = (($('#fx-meta-key') || {}).value || '').trim();
    if (act === 'meta-clear') body.clearKey = true;
    else if (keyVal) body.tmdbKey = keyVal;
    el.disabled = true;
    const res = await api('/api/meta/config', { method: 'POST', body });
    el.disabled = false;
    if (res.error) { toastErr('保存失败：' + res.error); return true; }
    toast(act === 'meta-clear' ? '已清除 TMDB API Key' : '刮削配置已保存', 2200);
    fxReloadTab('meta');
    return true;
  }
  if (act === 'meta-enrich') {
    const titleId = (($('#fx-meta-titleid') || {}).value || '').trim();
    const box = $('#fx-meta-result');
    const show = (text, cls) => { if (!box) return; box.style.display = 'block'; box.className = 'status-box ' + (cls || ''); box.textContent = text; };
    if (!titleId) { show('请填写影片 ID', 'bad'); return true; }
    el.disabled = true;
    show('正在刮削…', 'pending');
    const res = await api('/api/meta/enrich', { method: 'POST', body: { titleId } });
    el.disabled = false;
    if (res.error) { show('刮削失败：' + res.error, 'bad'); return true; }
    if (!res.found) { show('未匹配到元数据（请检查 TMDB Key 或尝试更精确的片名）', 'bad'); return true; }
    const m = res.meta || {};
    show(`匹配成功：${m.originalTitle || m.title || titleId}（${m.mediaType === 'tv' ? '剧集' : '电影'}${m.tmdbId ? ' #' + m.tmdbId : ''}）` +
      (m.rating ? ` · 评分 ${Number(m.rating).toFixed(1)}` : '') +
      ((m.genres || []).length ? ` · ${m.genres.join('/')}` : '') +
      ((m.regions || []).length ? ` · ${m.regions.join('/')}` : '') +
      (m.releaseDate ? ` · ${m.releaseDate}` : ''), 'ok');
    return true;
  }
  if (act === 'nt-save' || act === 'nt-test') {
    const body = {
      enabled: !!(($('#fx-nt-enabled') || {}).checked),
      webhookUrl: (($('#fx-nt-url') || {}).value || '').trim(),
      format: (($('#fx-nt-format') || {}).value || 'json'),
    };
    if (act === 'nt-test') body.test = true;
    el.disabled = true;
    const res = await api('/api/notify/config', { method: 'POST', body });
    el.disabled = false;
    if (res.error) { toastErr('保存失败：' + res.error); return true; }
    toast(act === 'nt-test' ? '已保存并发送测试通知（如未收到请检查地址与格式）' : '通知配置已保存', 3000);
    fxReloadTab('notify');
    return true;
  }
  if (act === 'ops-run-backup') {
    el.disabled = true;
    const res = await api('/api/tasks/run', { method: 'POST', body: { id: 'backup-auto' } });
    el.disabled = false;
    if (res.error) { toastErr('执行失败：' + res.error); return true; }
    toast('备份任务：' + ((res.item && res.item.lastMessage) || (res.ok ? '成功' : '失败')), 3200);
    fxReloadTab('ops');
    return true;
  }
  if (act === 'ops-restore') {
    const fi = $('#fx-restore-file');
    if (!fi || !fi.files || !fi.files[0]) { toastErr('请先选择备份 zip 文件'); return true; }
    if (!confirm('确定从备份恢复？当前数据会被备份内容覆盖（恢复前会自动创建安全备份）。')) return true;
    el.disabled = true;
    try {
      const res = await fetch('/api/restore', { method: 'POST', body: fi.files[0], headers: { 'Content-Type': 'application/zip' } });
      const data = await res.json().catch(() => ({}));
      fxHandle401(res, data);
      el.disabled = false;
      if (!res.ok || data.error) { toastErr('恢复失败：' + (data.error || ('HTTP ' + res.status))); return true; }
      toast('恢复完成，已写入 ' + (data.restored || 0) + ' 个数据文件' + (data.safetyBackup ? '（安全备份：' + data.safetyBackup + '）' : ''), 4200);
      setTimeout(() => { try { showAdmin(); } catch (err) {} }, 800);
    } catch (err) {
      el.disabled = false;
      toastErr('恢复失败：' + ((err && err.message) || err));
    }
    return true;
  }
  if (act === 'ops-copy-log') {
    const box = $('#fx-log-box');
    const text = box ? box.textContent : '';
    try { await navigator.clipboard.writeText(text); toast('日志已复制到剪贴板'); }
    catch (err) { toast('复制失败，请手动选择日志文本', 2600); }
    return true;
  }
  if (act === 'cache-clear-segments' || act === 'cache-clear-downloads') {
    const isSeg = act === 'cache-clear-segments';
    const ask = isSeg ? '清理全部分片缓存？之后播放会重新从上游加载分片。' : '清空已缓存的视频与本地播放源？进行中的缓存任务会保留。';
    if (!confirm(ask)) return true;
    el.disabled = true;
    const res = await api(isSeg ? '/api/cache/segments' : '/api/cache/downloads', { method: 'DELETE' });
    el.disabled = false;
    if (res.error) { toastErr('清理失败：' + res.error); return true; }
    toast(isSeg ? `已清理分片缓存，释放 ${fxBytes(res.freedBytes)}` : `已清空已缓存视频，释放 ${fxBytes(res.freedBytes)}`, 2800);
    fxReloadTab('ops');
    return true;
  }
  if (act === 'dl-del') {
    const id = el.dataset.id;
    const running = /取消/.test(el.textContent || '');
    if (!confirm(running ? '取消该缓存任务并清理已下载的分片？' : '删除该缓存任务及已缓存的本地文件？')) return true;
    el.disabled = true;
    const res = await api('/api/downloads/' + encodeURIComponent(id), { method: 'DELETE' });
    el.disabled = false;
    if (res.error) { toastErr('操作失败：' + res.error); return true; }
    toast(res.canceled ? '已请求取消缓存' : '已删除缓存任务', 2200);
    fxReloadTab('ops');
    return true;
  }
  if (act === 'tvb-import') {
    const name = (($('#fx-tvb-name') || {}).value || '').trim();
    const u = (($('#fx-tvb-url') || {}).value || '').trim();
    const content = (($('#fx-tvb-content') || {}).value || '').trim();
    if (!u && !content) { toastErr('请填写配置地址或粘贴配置 JSON'); return true; }
    if (u && content) { toastErr('配置地址与粘贴 JSON 请二选一'); return true; }
    if (content) { try { JSON.parse(content); } catch (err) { toastErr('配置 JSON 格式错误：' + err.message); return true; } }
    el.disabled = true;
    const body = { name };
    if (u) body.url = u; else body.content = content;
    const res = await api('/api/import/tvbox', { method: 'POST', body });
    el.disabled = false;
    if (res.error) { toastErr('导入失败：' + res.error); return true; }
    toast(`导入成功：${res.name || res.skillId} · ${res.imported} 个站点（跳过 ${res.skipped || 0} 个）`, 4200);
    const pre = $('#fx-interop-preview');
    if (pre) pre.textContent = JSON.stringify(res, null, 2);
    return true;
  }
  if (act === 'interop-preview') {
    const fmt = el.dataset.format || 'tvbox';
    const pre = $('#fx-interop-preview');
    if (pre) pre.textContent = '加载中…';
    const res = await api('/api/export/tvbox?format=' + encodeURIComponent(fmt));
    if (pre) pre.textContent = res.error ? ('导出失败：' + res.error) : JSON.stringify(res.data || res, null, 2);
    return true;
  }
  if (act === 'tv-cmd') {
    const sel = appEl.querySelector('input[name="fx-tv-sel"]:checked');
    if (!sel) { toastErr('请先选择一台电视设备'); return true; }
    const cmd = el.dataset.cmd || '';
    const payload = {};
    if (cmd === 'seek') payload.delta = Number(el.dataset.delta) || 0;
    if (cmd === 'search') {
      const q = (($('#fx-tv-q') || {}).value || '').trim();
      if (!q) { toastErr('请输入要搜索的片名'); return true; }
      payload.q = q;
    }
    if (cmd === 'open') {
      const tid = (($('#fx-tv-open') || {}).value || '').trim();
      if (!tid) { toastErr('请输入影片 ID'); return true; }
      payload.titleId = tid;
    }
    el.disabled = true;
    const res = await api('/api/tv/command', { method: 'POST', body: { tvId: sel.value, command: cmd, payload } });
    el.disabled = false;
    if (res.error) { toastErr('发送失败：' + res.error); return true; }
    toast('已发送遥控指令：' + cmd, 1600);
    return true;
  }
  if (act === 'feat-all-on' || act === 'feat-ai-off') {
    const patch = {};
    (FX.featureDefs || []).forEach((d) => {
      if (act === 'feat-all-on') patch[d.key] = true;
      else if (d.group === 'ai') patch[d.key] = false;
    });
    if (!Object.keys(patch).length) { toastErr('尚未加载功能列表，请刷新后重试'); return true; }
    el.disabled = true;
    const res = await api('/api/features', { method: 'POST', body: { features: patch } });
    el.disabled = false;
    if (res.error) { toastErr('保存失败：' + res.error); return true; }
    FX.features = res.features || FX.features;
    if (res.defs) FX.featureDefs = res.defs;
    fxApplyFeatureUI();
    renderAdmin();
    toast(act === 'feat-all-on' ? '已开启全部功能' : '已关闭全部 AI 功能', 2000);
    return true;
  }
  if (act === 'cast-refresh') {
    el.disabled = true;
    const res = await api('/api/cast/devices?refresh=1');
    el.disabled = false;
    const d = FX.adminData.tv || (FX.adminData.tv = { tv: [], cast: [] });
    if (res.error) { toastErr('搜索失败：' + res.error); return true; }
    d.cast = res.devices || [];
    renderAdmin();
    toast((res.devices || []).length ? `发现 ${res.devices.length} 台 DLNA 设备` : '未发现 DLNA 设备', 2400);
    return true;
  }
  return false;
}

async function fxAdminChange(e) {
  const t = e.target;
  if (!t || !t.matches) return false;
  if (t.dataset && t.dataset.fxFeature) {
    const key = t.dataset.fxFeature;
    const on = !!t.checked;
    t.disabled = true;
    const res = await api('/api/features', { method: 'POST', body: { key, value: on } });
    if (!res || res.error) {
      t.disabled = false;
      t.checked = !on;
      toast('保存失败：' + ((res && res.error) || '网络错误'), 3200);
      return true;
    }
    t.disabled = false;
    FX.features = res.features || FX.features;
    if (res.defs) FX.featureDefs = res.defs;
    fxApplyFeatureUI();
    try { renderAdmin(); } catch (err) {}
    toast((on ? '已开启：' : '已关闭：') + fxFeatureLabel(key), 1900);
    return true;
  }
  const siteKey = t.dataset && (t.dataset.fxSiteEn || t.dataset.fxSitePin || t.dataset.fxSiteWeight);
  if (!siteKey) return false;
  const data = FX.adminData.sites;
  if (!data || !data.sites) return true;
  const site = data.sites.find((s) => s.key === siteKey);
  if (!site) return true;
  let body = { key: siteKey };
  if (t.dataset.fxSiteEn !== undefined) body.enabled = !!t.checked;
  else if (t.dataset.fxSitePin !== undefined) body.pinned = !!t.checked;
  else if (t.dataset.fxSiteWeight !== undefined) body.weight = Math.max(-100, Math.min(100, Number(t.value) || 0));
  t.disabled = true;
  const res = await api('/api/sites/config', { method: 'POST', body });
  t.disabled = false;
  if (res.error) {
    toast('保存站点设置失败：' + res.error, 3200);
    if (t.dataset.fxSiteEn !== undefined) t.checked = !t.checked;
    else if (t.dataset.fxSitePin !== undefined) t.checked = !t.checked;
    else t.value = site.weight || 0;
    return true;
  }
  const ov = res.override || {};
  site.enabled = ov.enabled !== undefined ? !!ov.enabled : site.enabled;
  site.pinned = ov.pinned !== undefined ? !!ov.pinned : site.pinned;
  site.weight = ov.weight !== undefined ? Number(ov.weight) || 0 : site.weight;
  const row = t.closest('.fx-site-row');
  if (row) {
    row.classList.toggle('off', !site.enabled);
    const tag = row.querySelector('.fx-site-name .tag.rec');
    if (site.pinned && !tag) {
      const nameEl = row.querySelector('.fx-site-name');
      if (nameEl) nameEl.insertAdjacentHTML('afterbegin', '');
    }
  }
  toast('已保存站点设置', 1500);
  return true;
}

function fxRenderAdmin() {
  const tab = ADMIN_TABS.some((t) => t.id === S.adminTab) ? S.adminTab : 'overview';
  S.adminTab = tab;
  let content = '';
  const isFx = FX_ADMIN_TABS.some((t) => t.id === tab);
  if (isFx) {
    const meta = fxAdminMeta(tab);
    if (!FX.adminData[tab]) {
      fxLoadAdminTab(tab);
      content = `<section class="panel" style="margin-top:0"><h3>${esc(meta.label)}</h3><div class="loading"><span class="spinner"></span> 正在加载…</div></section>`;
    } else if (FX.adminData[tab] === 'loading') {
      content = `<section class="panel" style="margin-top:0"><h3>${esc(meta.label)}</h3><div class="loading"><span class="spinner"></span> 正在加载…</div></section>`;
    } else {
      try { content = fxAdminPanelHTML(tab, FX.adminData[tab]); }
      catch (e) { content = `<section class="panel"><div class="status-box bad">渲染面板失败：${esc((e && e.message) || e)}</div></section>`; }
    }
  } else content = baseAdminPanelHTML(tab);
  const tabDef = ADMIN_TABS.find((t) => t.id === tab) || ADMIN_TABS[0];
  const side = ADMIN_TABS.map((t) => `<button type="button" class="admin-nav-item ${t.id === tab ? 'active' : ''}" data-admin-tab="${t.id}"><span class="admin-nav-label">${esc(t.label)}</span><small>${esc(t.desc)}</small></button>`).join('');
  const mobileNav = typeof adminMobileNavHTML === 'function' ? adminMobileNavHTML(tab, tabDef) : '';
  appEl.innerHTML = headerHTML('admin') + `<main class="wrap">
    <div class="hero admin-hero" style="padding-bottom:2px"><h1>设置</h1><p><b>${esc(tabDef.label)}</b> · ${esc(tabDef.desc)}。仅接入你有权使用的内容源。</p></div>
    <div class="admin-layout">
      <aside class="admin-side">${mobileNav}<nav class="admin-nav" aria-label="设置分页">${side}</nav></aside>
      <div class="admin-content">${content}</div>
    </div>
  </main>`;
  bindAdmin();
  fxPwaSyncUI();
}

function fxBindAdmin() {
  FX_ORIG.bindAdmin();
  const baseClick = appEl.onclick;
  appEl.onclick = async (e) => {
    try {
      if (await fxAdminClick(e)) return;
    } catch (err) {
      toast('操作失败：' + ((err && err.message) || err), 3400);
      return;
    }
    if (typeof baseClick === 'function') return baseClick(e);
  };
  const baseChange = appEl.onchange;
  appEl.onchange = async (e) => {
    try {
      if (await fxAdminChange(e)) return;
    } catch (err) {
      toast('操作失败：' + ((err && err.message) || err), 3400);
      return;
    }
    if (typeof baseChange === 'function') return baseChange(e);
  };
  const q = appEl.querySelector('#fx-site-q');
  if (q) {
    q.addEventListener('input', () => {
      const kw = (q.value || '').trim().toLowerCase();
      appEl.querySelectorAll('.fx-site-row').forEach((row) => {
        row.hidden = !!kw && (row.dataset.search || '').indexOf(kw) < 0;
      });
    });
  }
}

// ================= CONTEXT MENU (VOD / LIVE / PLAYER) =================
const FX_CTX_ICONS = {
  play: '<path d="M6.8 5.4v13.2L17.2 12z"/>',
  pause: '<path d="M8 5v14M16 5v14"/>',
  info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v6M12 7.5h.01"/>',
  heart: '<path d="M12 20.5s-7.5-4.6-7.5-10.2A4.3 4.3 0 0 1 12 7.4a4.3 4.3 0 0 1 7.5 2.9C19.5 15.9 12 20.5 12 20.5Z"/>',
  bell: '<path d="M18 9a6 6 0 0 0-12 0c0 6-2.2 7-2.2 7h16.4S18 15 18 9Z"/><path d="M10 20a2.2 2.2 0 0 0 4 0"/>',
  list: '<path d="M8 6h12M8 12h12M8 18h9"/><path d="M4 6h.01M4 12h.01M4 18h.01"/>',
  clock: '<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 1.8"/>',
  copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/>',
  compare: '<path d="M7 7v10M17 7v10M4 10l3-3 3 3M14 14l3 3 3-3"/>',
  calendar: '<rect x="3" y="5" width="18" height="16" rx="3"/><path d="M8 3v4M16 3v4M3 10h18"/>',
  signal: '<path d="M5 18v-4M10 18V9M15 18V6M20 18V3"/>',
  back: '<path d="M11 7l-5 5 5 5"/><path d="M6 12h12"/>',
  forward: '<path d="M13 7l5 5-5 5"/><path d="M18 12H6"/>',
  volume: '<path d="M4 10v4h4l5 4V6l-5 4H4Z"/><path d="M16 9a4 4 0 0 1 0 6"/>',
  mute: '<path d="M4 10v4h4l5 4V6l-5 4H4Z"/><path d="M16 9l5 6M21 9l-5 6"/>',
  pip: '<rect x="3" y="5" width="18" height="14" rx="2"/><rect x="12" y="11" width="7" height="5" rx="1"/>',
  fs: '<path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5"/>',
  close: '<path d="M6 6l12 12M18 6L6 18"/>',
  trash: '<path d="M4 7h16M9 7V4h6v3M7 7l1 13h8l1-13"/>',
  edit: '<path d="M4 20h4L19 9l-4-4L4 16v4z"/>',
  export: '<path d="M12 3v12M7 8l5-5 5 5M5 21h14"/>',
  search: '<circle cx="11" cy="11" r="7"/><path d="M20 20l-4-4"/>',
  refresh: '<path d="M20 11a8 8 0 1 0-2 6"/><path d="M20 5v6h-6"/>',
};
function fxCtxIcon(name) {
  return `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">${FX_CTX_ICONS[name] || ''}</svg>`;
}
async function fxCtxCopy(text, label) {
  text = String(text || '');
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      await navigator.clipboard.writeText(text);
    } else if (typeof document !== 'undefined' && document.createElement) {
      const ta = document.createElement('textarea');
      ta.value = text; ta.setAttribute('readonly', ''); ta.style.position = 'fixed'; ta.style.opacity = '0';
      document.body.appendChild(ta);
      if (ta.select) ta.select();
      if (typeof document.execCommand !== 'function' || !document.execCommand('copy')) throw new Error('浏览器不支持复制');
      ta.remove();
    } else throw new Error('无法访问剪贴板');
    toast('已复制' + (label ? '：' + label : ''), 1800);
  } catch (e) {
    toast('复制失败：' + ((e && e.message) || e), 2800);
  }
}
function fxCtxText(root, selector) {
  try {
    const el = root && root.querySelector ? root.querySelector(selector) : null;
    return el ? String(el.textContent || '').trim() : '';
  } catch (e) { return ''; }
}
function fxCtxTitleInfo(target) {
  if (!target || !target.closest) return null;
  const detail = target.closest('.detail-hero');
  if (detail && typeof S !== 'undefined' && S.title && S.title.title) {
    return { kind: 'detail', id: S.title.title.id, name: S.title.title.title || S.title.title.id, detail: true };
  }
  const followRow = target.closest('.fx-follow-row');
  if (followRow) {
    const openEl = followRow.querySelector('[data-fx-follow-open]');
    const id = openEl ? openEl.dataset.fxFollowOpen : '';
    if (!id) return null;
    const known = (FX.followItems || FX.follows || []).find((f) => f.titleId === id);
    return { kind: 'title', id, name: (known && known.title) || fxCtxText(followRow, '.fx-follow-title') || id, followRow: true };
  }
  const favOpen = target.closest('[data-fx-open-title]');
  if (favOpen) {
    const id = favOpen.dataset.fxOpenTitle || '';
    if (!id) return null;
    const root = favOpen.closest('.fx-pcard') || favOpen;
    const known = (FX.favItems || []).find((f) => f.titleId === id);
    return { kind: 'title', id, name: (known && known.title) || fxCtxText(root, '.card-name') || fxCtxText(root, '.cover-title') || id, favoriteCard: true };
  }
  const open = target.closest('[data-open]');
  if (open) {
    const id = open.dataset.open || '';
    if (!id) return null;
    const root = open.closest('.card, .hist-card, .fx-pcard') || open;
    const hist = (typeof S !== 'undefined' && S.history ? S.history : []).find((h) => h.titleId === id);
    const cat = (typeof S !== 'undefined' && S.catalog ? S.catalog : []).find((t) => t.id === id);
    const hot = (typeof S !== 'undefined' && S.hot ? S.hot : []).find((t) => t.id === id);
    const name = (hist && hist.title) || (cat && cat.title) || (hot && hot.title) || fxCtxText(root, '.card-name') || fxCtxText(root, '.hist-name') || fxCtxText(root, '.cover-title') || id;
    return { kind: 'title', id, name, hasHistoryMarker: open.hasAttribute('data-lp-delhist') || !!fxCtxText(root, '.card-ep') };
  }
  return null;
}
function fxCtxKnownState(info) {
  let favorite = false, following = false, history = !!(info && info.hasHistoryMarker);
  if (typeof S !== 'undefined' && S.title && S.title.title && S.title.title.id === info.id) {
    favorite = !!S.title.favorite;
    following = !!S.title.following;
    history = history || !!S.title.progress;
  }
  if ((FX.favItems || []).some((x) => x.titleId === info.id)) favorite = true;
  if ((FX.followItems || FX.follows || []).some((x) => x.titleId === info.id)) following = true;
  if (typeof S !== 'undefined' && (S.history || []).some((h) => h.titleId === info.id)) history = true;
  return { favorite, following, history };
}
async function fxCtxToggleFavorite(id, name, current) {
  const res = current
    ? await api('/api/favorites/' + encodeURIComponent(id) + '?deviceId=' + encodeURIComponent(S.deviceId), { method: 'DELETE' })
    : await api('/api/favorites', { method: 'POST', body: { deviceId: S.deviceId, titleId: id } });
  if (res && res.error) { toast('收藏操作失败：' + res.error, 3200); return; }
  if (current) FX.favItems = (FX.favItems || []).filter((x) => x.titleId !== id);
  else {
    if (!Array.isArray(FX.favItems)) FX.favItems = [];
    if (!FX.favItems.some((x) => x.titleId === id)) FX.favItems.unshift({ titleId: id, title: name });
  }
  if (S.title && S.title.title && S.title.title.id === id) {
    S.title.favorite = !current;
    if (typeof fxEnhanceDetail === 'function') fxEnhanceDetail();
  }
  if (typeof location !== 'undefined' && location.hash === '#/favorites' && typeof fxLoadFavorites === 'function') fxLoadFavorites();
  toast(current ? '已取消收藏' : '已加入收藏', 1800);
  if (typeof fxRefreshFollowBadge === 'function') fxRefreshFollowBadge();
}
async function fxCtxToggleFollow(id, name, current) {
  const res = current
    ? await api('/api/follows/' + encodeURIComponent(id) + '?deviceId=' + encodeURIComponent(S.deviceId), { method: 'DELETE' })
    : await api('/api/follows', { method: 'POST', body: { deviceId: S.deviceId, titleId: id } });
  if (res && res.error) { toast('追更操作失败：' + res.error, 3200); return; }
  if (current) FX.followItems = (FX.followItems || []).filter((x) => x.titleId !== id);
  else {
    if (!Array.isArray(FX.followItems)) FX.followItems = [];
    if (!FX.followItems.some((x) => x.titleId === id)) FX.followItems.unshift({ titleId: id, title: name, unread: 0 });
  }
  if (S.title && S.title.title && S.title.title.id === id) {
    S.title.following = !current;
    if (typeof fxEnhanceDetail === 'function') fxEnhanceDetail();
  }
  if (typeof location !== 'undefined' && location.hash === '#/follows' && typeof fxLoadFollows === 'function') fxLoadFollows();
  toast(current ? '已取消追更' : '已追更', 1900);
  if (typeof fxRefreshFollowBadge === 'function') fxRefreshFollowBadge(true);
}
function fxCtxVodMenu(info) {
  const state = fxCtxKnownState(info);
  const items = [];
  if (info.detail) {
    items.push({ label: '继续播放 / 重新测速', hint: '自动选择最优源', icon: 'play', primary: true, run: () => { const b = document.getElementById('btn-resume') || document.getElementById('btn-compare'); if (b) b.click(); } });
  } else {
    items.push({ label: '播放', hint: '打开并自动选源播放', icon: 'play', primary: true, run: () => openTitleFromCard(info.id) });
    items.push({ label: '查看详情', hint: '不自动播放', icon: 'info', run: () => openTitleFromCard(info.id, { autoPlay: false }) });
  }
  items.push({ type: 'sep' });
  if (fxFeatureOn('favorites')) items.push({ label: state.favorite ? '取消收藏' : '收藏', hint: state.favorite ? '已收藏' : '加入收藏列表', icon: 'heart', active: state.favorite, run: () => fxCtxToggleFavorite(info.id, info.name, state.favorite) });
  if (fxFeatureOn('follows')) items.push({ label: state.following ? '取消追更' : '追更', hint: state.following ? '已追更' : '有更新时提醒', icon: 'bell', active: state.following, run: () => fxCtxToggleFollow(info.id, info.name, state.following) });
  if (state.history) items.push({ label: '删除观看记录', hint: '同时移出继续观看', icon: 'clock', danger: true, run: () => { if (confirm('删除「' + info.name + '」的观看记录？')) deleteHistoryEntry(info.id, info.name); } });
  items.push({ type: 'sep' });
  items.push({ label: '复制片名', icon: 'copy', run: () => fxCtxCopy(info.name, '片名') });
  return { title: info.name || info.id, sub: info.detail ? '影片详情' : '视频操作', items };
}
function fxCtxLiveMenu(ch, opts) {
  opts = opts || {};
  const lines = fxLiveLines(ch);
  const clickedLine = opts.lineId || '';
  const fav = (FX.livePrefs.favorites || []).some((x) => x.channelId === ch.id);
  const recent = (FX.livePrefs.recent || []).some((x) => x.channelId === ch.id);
  const bestLine = fxPickBestLiveLine(ch);
  const items = [];
  items.push({
    label: clickedLine ? '播放所选线路' : '播放频道',
    hint: clickedLine ? String((lines.find((l) => l.id === clickedLine) || {}).label || '') : '自动优选画质与速度',
    icon: 'play', primary: true,
    run: () => fxLivePlayButton(null, ch, 0, 0, clickedLine || undefined),
  });
  if (lines.length) {
    items.push({ type: 'sep' }, { type: 'heading', label: '播放线路（' + lines.length + ' 条）' });
    lines.slice(0, 8).forEach((line) => {
      const q = String(line.quality || '');
      const ql = fxLiveQualityLabel(q);
      const h = fxLiveHealthWithQuality(fxLiveLatestHealth(ch.id, line.id), ch.id);
      const hint = h ? (h.ok ? '首包 ' + Math.round(Number(h.ttfbMs) || 0) + ' ms' : '不可用') : '尚未测速';
      const active = clickedLine ? line.id === clickedLine : !!(bestLine && line.id === bestLine.id);
      items.push({
        label: line.label || line.id, hint, icon: 'signal', badge: ql, badgeClass: q, active,
        run: () => fxLivePlayButton(null, ch, 0, 0, line.id),
      });
    });
  }
  items.push({ type: 'sep' });
  items.push({ label: '线路对比与测速', hint: '画质 / 速度 / 延迟趋势', icon: 'compare', run: () => fxOpenLiveCompareModal(ch) });
  items.push({ label: '节目单', hint: '查看今日节目与回看', icon: 'calendar', run: () => fxOpenEpgModal(ch) });
  items.push({ label: fav ? '取消收藏频道' : '收藏频道', hint: fav ? '已收藏' : '出现在直播收藏', icon: 'heart', active: fav, run: () => fxChangeLivePreference('favorites', ch.id) });
  if (recent) items.push({ label: '从最近观看移除', icon: 'trash', danger: true, run: () => fxChangeLivePreference('recent', ch.id) });
  items.push({ type: 'sep' });
  items.push({ label: '复制频道名称', icon: 'copy', run: () => fxCtxCopy(ch.name, '频道名称') });
  return { title: ch.name || ch.id, sub: (ch.group || '直播频道') + ' · ' + (lines.length || 1) + ' 条线路', items };
}
function fxCtxSearchMenu(q) {
  return {
    title: '搜索历史', sub: q,
    items: [
      { label: '再次搜索', icon: 'search', primary: true, run: () => { if (typeof location !== 'undefined') location.hash = '#/search/' + encodeURIComponent(q); } },
      { label: '删除这条搜索历史', icon: 'trash', danger: true, run: () => { if (typeof removeSearchHistory === 'function') removeSearchHistory(q); if (typeof renderSearchHistory === 'function') renderSearchHistory(); toast('已删除搜索历史', 1600); } },
    ],
  };
}
function fxCtxPlayerMenu() {
  if (typeof P === 'undefined' || !P || !P.open || !P.video) return null;
  const v = P.video;
  const isLive = !!(P.isLive || (P.sourceId && String(P.sourceId).indexOf('live:') === 0));
  const items = [];
  items.push({ label: v.paused ? '播放' : '暂停', icon: v.paused ? 'play' : 'pause', primary: true, run: () => { if (v.paused) { const r = v.play(); if (r && r.catch) r.catch(() => {}); } else { try { v.pause(); } catch (e) {} } } });
  if (!isLive) {
    const seekBy = (delta) => {
      const dur = Number.isFinite(v.duration) && v.duration > 0 ? v.duration : Infinity;
      const next = Math.max(0, Math.min(dur === Infinity ? (Number(v.currentTime) || 0) + delta : dur - 0.2, (Number(v.currentTime) || 0) + delta));
      try { v.currentTime = next; } catch (e) {}
    };
    items.push({ label: '后退 10 秒', icon: 'back', run: () => seekBy(-10) });
    items.push({ label: '前进 10 秒', icon: 'forward', run: () => seekBy(10) });
  }
  items.push({ label: v.muted ? '取消静音' : '静音', icon: v.muted ? 'volume' : 'mute', run: () => {
    v.muted = !v.muted;
    try { if (typeof setPref === 'function') setPref('playerMuted', !!v.muted); } catch (e) {}
  } });
  const rates = [0.75, 1, 1.25, 1.5, 2];
  const curRate = Number(v.playbackRate) || 1;
  items.push({ type: 'sep' }, { type: 'heading', label: '播放倍速' });
  rates.forEach((r) => {
    items.push({ label: r + 'x', icon: 'forward', active: Math.abs(curRate - r) < 0.01, run: () => {
      try { v.playbackRate = r; } catch (e) {}
      try { if (typeof setPref === 'function') setPref('playbackRate', r); } catch (e) {}
      const b = document.getElementById('fx-p-speed'); if (b) b.textContent = r + 'x';
      toast('播放倍速：' + r + 'x', 1200);
    } });
  });
  items.push({ type: 'sep' });
  const pipSupported = typeof document !== 'undefined' && document.pictureInPictureEnabled && typeof v.requestPictureInPicture === 'function';
  if (pipSupported) items.push({ label: document.pictureInPictureElement ? '退出画中画' : '画中画', icon: 'pip', run: async () => { try { if (document.pictureInPictureElement) await document.exitPictureInPicture(); else await v.requestPictureInPicture(); } catch (e) { toast('画中画不可用：' + ((e && e.message) || e), 2400); } } });
  const fullscreen = !!(document.fullscreenElement || document.webkitFullscreenElement || v.webkitDisplayingFullscreen);
  items.push({ label: fullscreen ? '退出全屏' : '全屏', icon: 'fs', run: () => { const b = document.getElementById('p-fs'); if (b) b.click(); } });
  if (!isLive && Array.isArray(P.episodes) && P.episodes.length > 1) items.push({ label: '选集', hint: '共 ' + P.episodes.length + ' 集', icon: 'list', run: () => { const b = document.getElementById('p-eps'); if (b) b.click(); } });
  if (!isLive && Array.isArray(P.episodes) && P.episodes.length > 1) {
    const prevIdx = P.episodeIndex > 0 ? P.episodeIndex - 1 : -1;
    const nextIdx = P.episodeIndex >= 0 && P.episodeIndex < P.episodes.length - 1 ? P.episodeIndex + 1 : -1;
    if (prevIdx >= 0) items.push({ label: '上一集', hint: (P.episodes[prevIdx] && P.episodes[prevIdx].name) || ('第 ' + (prevIdx + 1) + ' 集'), icon: 'back', run: () => { const b = document.getElementById('p-prev'); if (b && !b.disabled) b.click(); } });
    if (nextIdx >= 0) items.push({ label: '下一集', hint: (P.episodes[nextIdx] && P.episodes[nextIdx].name) || ('第 ' + (nextIdx + 1) + ' 集'), icon: 'forward', run: () => { const b = document.getElementById('p-next'); if (b && !b.disabled) b.click(); } });
  }
  if (isLive) items.push({ label: '线路对比与测速', hint: '切换直播线路', icon: 'compare', run: () => { let ch = FX.livePlayback && FX.livePlayback.ch; if (!ch && P.sourceId && P.sourceId.indexOf('live:') === 0) ch = fxFindLiveChannel(P.sourceId.slice(5)); if (ch) fxOpenLiveCompareModal(ch); } });
  items.push({ type: 'sep' });
  items.push({ label: '复制标题', icon: 'copy', run: () => fxCtxCopy(P.titleName + (P.episodeName ? ' · ' + P.episodeName : ''), '标题') });
  items.push({ label: '关闭播放器', icon: 'close', danger: true, run: () => { const b = document.getElementById('p-close'); if (b) b.click(); } });
  const subBits = [isLive ? '直播' : '视频'];
  if (P.episodeName && P.episodeName !== '直播') subBits.push(P.episodeName);
  const srcLabel = P.source && P.source.label ? String(P.source.label).replace(/^直播\s*·\s*/, '') : '';
  if (srcLabel) subBits.push(srcLabel);
  return { title: P.titleName || (isLive ? '直播播放' : '视频播放'), sub: subBits.join(' · '), items };
}
function fxCtxBuildMenu(target) {
  if (!target || typeof target.closest !== 'function') return null;
  if (typeof P !== 'undefined' && P && P.open && P.video && target.closest('#player-root')) return fxCtxPlayerMenu();
  if (typeof fxLivePageCurrent === 'function' && document.querySelector && document.querySelector('.fx-live-page')) {
    const cmpRow = target.closest('[data-fx-cmp-channel]');
    if (cmpRow) {
      const ch = fxFindLiveChannel(cmpRow.dataset.fxCmpChannel);
      if (ch) return fxCtxLiveMenu(ch, { lineId: cmpRow.dataset.fxCmpLine || '' });
    }
    const card = target.closest('.fx-ch-card');
    if (card) {
      const playEl = card.querySelector('[data-fx-live-play]');
      const ch = playEl ? fxFindLiveChannel(playEl.dataset.fxLivePlay) : null;
      const lineEl = target.closest('[data-fx-live-line]');
      if (ch) return fxCtxLiveMenu(ch, { lineId: lineEl ? lineEl.dataset.fxLiveLine || '' : '' });
    }
    const liveBtn = target.closest('[data-fx-live-play],[data-fx-live-compare],[data-fx-live-epg],[data-fx-live-line],[data-fx-live-favorite]');
    if (liveBtn) {
      const id = liveBtn.dataset.fxLivePlay || liveBtn.dataset.fxLiveCompare || liveBtn.dataset.fxLiveEpg || liveBtn.dataset.fxLiveFavorite || liveBtn.dataset.fxLiveChannel || '';
      const ch = fxFindLiveChannel(id);
      if (ch) return fxCtxLiveMenu(ch, { lineId: liveBtn.dataset.fxLiveLine || '' });
    }
  }
  const searchChip = target.closest('[data-lp-delsearch]');
  if (searchChip) return fxCtxSearchMenu(searchChip.getAttribute('data-lp-delsearch') || '');
  const info = fxCtxTitleInfo(target);
  if (info) return fxCtxVodMenu(info);
  return null;
}
function fxCtxMenuHTML(menu) {
  const items = Array.isArray(menu && menu.items) ? menu.items : [];
  const rows = items.map((it, i) => {
    if (!it) return '';
    if (it.type === 'sep') return '<div class="fx-ctx-sep" role="separator"></div>';
    if (it.type === 'heading') return `<div class="fx-ctx-heading" role="presentation">${esc(it.label || '')}</div>`;
    const classes = 'fx-ctx-item' + (it.danger ? ' danger' : '') + (it.primary ? ' primary' : '') + (it.active ? ' active' : '');
    return `<button type="button" class="${classes}" role="menuitem" data-fx-ctx-idx="${i}"><span class="fx-ctx-ico" aria-hidden="true">${fxCtxIcon(it.icon)}</span><span class="fx-ctx-label-wrap"><span class="fx-ctx-label">${esc(it.label || '')}</span>${it.hint ? `<small class="fx-ctx-hint">${esc(it.hint)}</small>` : ''}</span>${it.badge ? `<span class="fx-ctx-badge q-${esc(it.badgeClass || '')}">${esc(it.badge)}</span>` : ''}${it.active ? `<span class="fx-ctx-mark">${it.badge ? '优选' : '当前'}</span>` : ''}</button>`;
  }).join('');
  return `<div class="fx-ctx-head"><div class="fx-ctx-title">${esc(menu.title || '')}</div>${menu.sub ? `<div class="fx-ctx-sub">${esc(menu.sub)}</div>` : ''}</div><div class="fx-ctx-list">${rows}</div>`;
}
function fxCtxCloseMenu(restoreFocus) {
  const menu = FX._ctxMenu;
  if (!menu) return;
  FX._ctxMenu = null;
  try { menu.remove(); } catch (e) {}
  const prev = FX._ctxPrevFocus;
  FX._ctxPrevFocus = null;
  if (restoreFocus !== false && prev && prev.isConnected !== false && typeof prev.focus === 'function') {
    try { prev.focus({ preventScroll: true }); } catch (e) {}
  }
}
function fxCtxOpenMenuAt(menuData, x, y, opts) {
  if (!menuData || typeof document === 'undefined' || !document.createElement) return;
  fxCtxCloseMenu(false);
  opts = opts || {};
  FX._ctxPrevFocus = opts.trigger || document.activeElement || null;
  const menu = document.createElement('div');
  menu.className = 'fx-ctx-menu';
  menu.id = 'fx-ctx-menu';
  menu.setAttribute('role', 'menu');
  menu.setAttribute('aria-label', (menuData.title || '操作') + ' 菜单');
  menu.innerHTML = fxCtxMenuHTML(menuData);
  menu.addEventListener('contextmenu', (e) => { e.preventDefault(); e.stopPropagation(); });
  document.body.appendChild(menu);
  FX._ctxMenu = menu;
  const vw = (typeof window !== 'undefined' && window.innerWidth) || 1024;
  const vh = (typeof window !== 'undefined' && window.innerHeight) || 768;
  let rect = { width: 250, height: 300 };
  try { if (menu.getBoundingClientRect) { const r = menu.getBoundingClientRect(); if (r && r.width) rect = r; } } catch (e) {}
  const px = Number(x) || 12, py = Number(y) || 12;
  const left = Math.max(8, Math.min(px, vw - rect.width - 8));
  const top = py + rect.height > vh - 8 ? Math.max(8, py - rect.height) : py;
  menu.style.left = Math.round(left) + 'px';
  menu.style.top = Math.round(top) + 'px';
  const buttons = [...menu.querySelectorAll('.fx-ctx-item')];
  buttons.forEach((btn) => {
    btn.onclick = (e) => {
      e.preventDefault();
      e.stopPropagation();
      const item = menuData.items[Number(btn.dataset.fxCtxIdx)];
      fxCtxCloseMenu(true);
      if (!item || typeof item.run !== 'function') return;
      try {
        const result = item.run();
        if (result && typeof result.catch === 'function') result.catch((err) => toast('操作失败：' + ((err && err.message) || err), 3200));
      } catch (err) { toast('操作失败：' + ((err && err.message) || err), 3200); }
    };
  });
  const first = menu.querySelector('.fx-ctx-item.primary') || buttons[0];
  if (first && typeof first.focus === 'function') { try { first.focus({ preventScroll: true }); } catch (e) {} }
}
function fxCtxOnContextMenu(e) {
  const target = e && e.target;
  if (typeof P !== 'undefined' && P && P._gestureLongPress) {
    if (e && e.preventDefault) e.preventDefault();
    if (e && e.stopPropagation) e.stopPropagation();
    return;
  }
  if (target && typeof target.closest === 'function' && target.closest('.fx-ctx-menu')) {
    if (e.preventDefault) e.preventDefault();
    return;
  }
  const menuData = fxCtxBuildMenu(target);
  if (!menuData) { if (FX._ctxMenu) fxCtxCloseMenu(false); return; }
  e.preventDefault();
  if (typeof e.stopPropagation === 'function') e.stopPropagation();
  if (typeof e.stopImmediatePropagation === 'function') e.stopImmediatePropagation();
  let x = Number(e.clientX) || 0, y = Number(e.clientY) || 0;
  if (!x && !y && target && typeof target.getBoundingClientRect === 'function') {
    const r = target.getBoundingClientRect();
    x = r.left + Math.min(r.width / 2, 120);
    y = r.top + Math.min(r.height / 2, 80);
  }
  fxCtxOpenMenuAt(menuData, x, y, { trigger: target });
}
function fxCtxOnPointerDown(e) {
  if (FX._ctxMenu) {
    if (!FX._ctxMenu.contains || !FX._ctxMenu.contains(e.target)) fxCtxCloseMenu(false);
    return;
  }
  if (!e || e.pointerType === 'mouse') return;
  const target = e.target;
  if (!target || !target.closest) return;
  if (target.closest('[data-lp-delsearch],[data-lp-delhist]')) return;
  if (target.closest('#player-root')) return;
  if (!target.closest('.fx-ch-card, .fx-cmp-row, .card, .fx-pcard, .hist-card, .fx-follow-row, .detail-hero, #player-root')) return;
  fxCtxClearLongPress();
  FX._ctxTouch = { sx: Number(e.clientX) || 0, sy: Number(e.clientY) || 0, target };
  FX._ctxTimer = setTimeout(() => {
    FX._ctxTimer = null;
    const t = FX._ctxTouch;
    if (!t) return;
    FX._ctxTouch = null;
    if (typeof suppressNextClick === 'function') suppressNextClick();
    try { if (typeof navigator !== 'undefined' && navigator.vibrate) navigator.vibrate(18); } catch (err) {}
    const menuData = fxCtxBuildMenu(t.target);
    if (menuData) fxCtxOpenMenuAt(menuData, t.sx, t.sy, { trigger: t.target });
  }, 520);
}
function fxCtxClearLongPress() {
  if (FX._ctxTimer) { clearTimeout(FX._ctxTimer); FX._ctxTimer = null; }
  FX._ctxTouch = null;
}
function fxCtxOnPointerMove(e) {
  if (!FX._ctxTimer || !FX._ctxTouch) return;
  if (Math.abs((Number(e.clientX) || 0) - FX._ctxTouch.sx) > 10 || Math.abs((Number(e.clientY) || 0) - FX._ctxTouch.sy) > 10) fxCtxClearLongPress();
}
function fxCtxOnPointerEnd() { fxCtxClearLongPress(); }
function fxCtxOnScroll(e) {
  fxCtxClearLongPress();
  const t = e && e.target;
  if (FX._ctxMenu && !(FX._ctxMenu.contains && t && FX._ctxMenu.contains(t))) fxCtxCloseMenu(false);
}
function fxCtxOnKeyDown(e) {
  if (!FX._ctxMenu) return;
  const items = [...FX._ctxMenu.querySelectorAll('.fx-ctx-item:not([disabled])')];
  if (!items.length) return;
  const active = document.activeElement;
  let idx = items.indexOf(active);
  if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); fxCtxCloseMenu(true); }
  else if (e.key === 'ArrowDown') { e.preventDefault(); e.stopPropagation(); items[(idx + 1 + items.length) % items.length].focus(); }
  else if (e.key === 'ArrowUp') { e.preventDefault(); e.stopPropagation(); items[(idx - 1 + items.length) % items.length].focus(); }
  else if (e.key === 'Home') { e.preventDefault(); e.stopPropagation(); items[0].focus(); }
  else if (e.key === 'End') { e.preventDefault(); e.stopPropagation(); items[items.length - 1].focus(); }
  else if (e.key === 'Tab') { e.preventDefault(); e.stopPropagation(); fxCtxCloseMenu(true); }
}
function fxCtxOpenFor(target, opts) {
  opts = opts || {};
  const menuData = fxCtxBuildMenu(target);
  if (!menuData) return false;
  let x = opts.clientX, y = opts.clientY;
  if (typeof x !== 'number' || typeof y !== 'number') {
    let r = { left: 16, top: 16, width: 0, height: 0 };
    try { if (target && typeof target.getBoundingClientRect === 'function') r = target.getBoundingClientRect(); } catch (e) {}
    x = r.left + Math.min(r.width / 2, 120);
    y = r.top + Math.min(r.height / 2, 80);
  }
  fxCtxOpenMenuAt(menuData, x, y, { trigger: target });
  return true;
}
function fxCtxInit() {
  if (typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
  document.addEventListener('contextmenu', fxCtxOnContextMenu, true);
  document.addEventListener('pointerdown', fxCtxOnPointerDown, true);
  document.addEventListener('pointermove', fxCtxOnPointerMove, { passive: true });
  document.addEventListener('pointerup', fxCtxOnPointerEnd, { passive: true });
  document.addEventListener('pointercancel', fxCtxOnPointerEnd, { passive: true });
  document.addEventListener('keydown', fxCtxOnKeyDown, true);
  document.addEventListener('scroll', fxCtxOnScroll, true);
  if (typeof window !== 'undefined' && window && typeof window.addEventListener === 'function') {
    window.addEventListener('resize', () => { fxCtxClearLongPress(); if (FX._ctxMenu) fxCtxCloseMenu(false); });
  }
}

// ================= QUARK PAN =================
function fxQuarkStore() {
  if (!FX.quark) {
    FX.quark = {
      status: null, statusLoading: false, statusError: '',
      qr: null, qrLoading: false, qrStatus: '', qrError: '', qrTimer: null, qrPolling: false,
      cookieBusy: false, cookieError: '',
      tab: 'search',
      resQuery: '', resItems: [], resLoading: false, resError: '',
      share: null, shareLoading: false, shareSaving: false, shareError: '', shareSavedMsg: '',
      folders: [], foldersLoaded: false,
      files: { dir: '0', path: [{ fid: '0', name: '我的网盘' }], items: [], total: 0, query: '', loading: false, error: '', loaded: false },
      playingFid: '',
    };
  }
  return FX.quark;
}
function fxQuarkPageCurrent() { return location.hash === '#/quark' && !!$('#fx-quark-body'); }
function fxQuarkStopQR(clear) {
  const Q = FX.quark;
  if (!Q) return;
  if (Q.qrTimer) { clearTimeout(Q.qrTimer); Q.qrTimer = null; }
  Q.qrPolling = false;
  if (clear) { Q.qr = null; Q.qrLoading = false; Q.qrError = ''; Q.qrStatus = ''; }
}
function fxQuarkAuthLost() {
  const Q = fxQuarkStore();
  Q.status = Object.assign({}, Q.status || {}, { loggedIn: false, lastError: '夸克登录已失效，请重新登录' });
  Q.folders = []; Q.foldersLoaded = false;
  Q.files = { dir: '0', path: [{ fid: '0', name: '我的网盘' }], items: [], total: 0, query: '', loading: false, error: '', loaded: false };
  Q.share = null; Q.shareLoading = false;
  fxQuarkStopQR(true);
}
function fxQuarkLoginHTML() {
  const Q = fxQuarkStore();
  const qrHTML = Q.qr
    ? `<div class="fx-quark-qr-box"><img class="fx-quark-qr" src="${esc(Q.qr.qrImage)}" alt="夸克登录二维码" width="240" height="240"><div class="fx-inline-note" id="fx-quark-qr-status">${esc(Q.qrStatus || '请使用夸克 App 扫码并确认登录')}</div>${Q.qrError ? `<div class="status-box bad">${esc(Q.qrError)}</div>` : ''}<div class="row-btns"><button type="button" class="btn small" data-fx-quark="qr-start">刷新二维码</button></div></div>`
    : `<div class="fx-quark-qr-empty"><p class="help">点击生成二维码，用手机夸克 App 扫码并确认登录。二维码约 3 分钟内有效。</p>${Q.qrError ? `<div class="status-box bad">${esc(Q.qrError)}</div>` : ''}<button type="button" class="btn primary" data-fx-quark="qr-start" ${Q.qrLoading ? 'disabled' : ''}>${Q.qrLoading ? '生成中…' : '生成登录二维码'}</button></div>`;
  return `<div class="fx-quark-login-grid">
    <section class="panel"><h3>扫码登录夸克网盘</h3>${qrHTML}</section>
    <section class="panel"><h3>Cookie 登录</h3><p class="help" style="margin-top:0">在浏览器登录 pan.quark.cn 后，从开发者工具复制 Cookie（至少包含 <code>__pus</code> 或 <code>__puus</code>）。Cookie 仅保存在 NAS 本机，不会回传给前端。</p><div class="field"><label for="fx-quark-cookie">夸克 Cookie</label><textarea class="input" id="fx-quark-cookie" rows="5" placeholder="__pus=...; __puus=...; ..." spellcheck="false" autocomplete="off"></textarea></div>${Q.cookieError ? `<div class="status-box bad">${esc(Q.cookieError)}</div>` : ''}<div class="row-btns"><button type="button" class="btn primary" data-fx-quark="cookie-login" ${Q.cookieBusy ? 'disabled' : ''}>${Q.cookieBusy ? '验证中…' : '使用 Cookie 登录'}</button></div></section>
  </div>
  <section class="panel"><h3>功能说明</h3><p class="help" style="margin-top:0">登录后可搜索 PanSou 聚合的夸克分享资源，查看分享文件并一键转存到自己的夸克网盘，再直接在线播放（优先使用夸克转码流，失败时回退原始下载直链）。</p></section>`;
}
function fxQuarkAccountHTML(st) {
  const u = st.user || {};
  const used = Number(u.useCapacity) || 0, total = Number(u.totalCapacity) || 0;
  const pct = total > 0 ? Math.max(0, Math.min(100, used / total * 100)) : 0;
  const name = u.nickname || '已登录夸克账号';
  return `<section class="panel fx-quark-account">
    <div class="fx-quark-account-head">
      <div><h3>${esc(name)} <small class="fx-inline-note">夸克网盘</small></h3><div class="fx-inline-note">容量：${total > 0 ? esc(fxBytes(used) + ' / ' + fxBytes(total) + '（' + pct.toFixed(1) + '%）') : '—'}${u.memberType ? ' · 会员类型 ' + esc(u.memberType) : ''}${st.verifiedAt ? ' · 验证于 ' + esc(fmtRel(st.verifiedAt)) : ''}</div></div>
      <div class="row-btns"><button type="button" class="btn small" data-fx-quark="refresh">刷新状态</button><button type="button" class="btn small danger" data-fx-quark="logout">退出登录</button></div>
    </div>
    ${total > 0 ? `<div class="fx-quark-cap-bar"><i style="width:${pct.toFixed(1)}%"></i></div>` : ''}
    ${st.lastError ? `<div class="status-box bad" style="margin-top:8px">${esc(st.lastError)}</div>` : ''}
  </section>`;
}
function fxQuarkResourceHTML(it, idx) {
  const bits = [];
  if (it.source) bits.push(it.source);
  if (it.datetime) bits.push(fmtRel(it.datetime));
  if (it.password) bits.push('提取码 ' + it.password);
  return `<div class="fx-quark-res">
    <div class="fx-quark-res-main"><b>${esc(it.note || '夸克分享资源')}</b><div class="fx-inline-note">${esc(bits.join(' · ') || '夸克网盘分享')}</div><div class="fx-quark-res-url">${esc(it.url)}</div></div>
    <div class="fx-quark-res-actions"><button type="button" class="btn small" data-fx-quark="copy-res" data-index="${idx}">复制链接</button><button type="button" class="btn small primary" data-fx-quark="resolve" data-index="${idx}">解析 / 转存</button></div>
  </div>`;
}
function fxQuarkShareHTML() {
  const Q = fxQuarkStore();
  const s = Q.share;
  if (!s) return '';
  if (Q.shareLoading && !s.files) {
    return `<section class="fx-quark-share" id="fx-quark-share"><div class="loading"><span class="spinner"></span> 正在解析夸克分享链接…</div></section>`;
  }
  const files = Array.isArray(s.files) ? s.files : [];
  const folders = Array.isArray(Q.folders) ? Q.folders : [];
  const rows = files.map((f, i) => `<label class="fx-quark-share-row">
    <input type="checkbox" checked data-share-index="${i}" data-fid="${esc(f.fid || '')}" data-fid-token="${esc(f.fidToken || '')}" data-name="${esc(f.name || '')}">
    <span class="fx-quark-share-name">${esc(f.name || '未命名')}</span>
    <small>${f.folder ? '文件夹' : fxBytes(f.size || 0)}</small>
  </label>`).join('');
  const shareTitle = (s.share && s.share.title) || s.note || '分享文件';
  return `<section class="fx-quark-share" id="fx-quark-share">
    <div class="section-head fx-quark-share-head"><h3>${esc(shareTitle)}</h3><span class="sub">${files.length} 项${s.total > files.length ? ' / 共 ' + fmtNum(s.total) : ''}</span><button type="button" class="btn small" data-fx-quark="share-close">关闭</button></div>
    ${Q.shareError ? `<div class="status-box bad">${esc(Q.shareError)}</div>` : ''}
    <div class="fx-quark-share-list" id="fx-quark-share-files">${rows || '<div class="empty">分享内没有可转存的文件</div>'}</div>
    <div class="fx-quark-save-row">
      <label>保存到 <select class="input" id="fx-quark-save-folder"><option value="0">我的网盘（根目录）</option>${folders.map((f) => `<option value="${esc(f.fid)}">${esc(f.name)}</option>`).join('')}</select></label>
      <button type="button" class="btn primary" data-fx-quark="share-save" ${Q.shareSaving ? 'disabled' : ''}>${Q.shareSaving ? '转存中…' : '保存选中到我的夸克'}</button>
    </div>
  </section>`;
}
function fxQuarkSearchHTML() {
  const Q = fxQuarkStore();
  const items = Array.isArray(Q.resItems) ? Q.resItems : [];
  const listHTML = Q.resLoading
    ? `<div class="loading"><span class="spinner"></span> 正在通过 PanSou 搜索夸克资源…</div>`
    : (items.length
      ? `<div class="fx-quark-res-list">${items.map(fxQuarkResourceHTML).join('')}</div>`
      : (Q.resQuery ? `<div class="empty">没有找到夸克资源，请尝试其他关键词。</div>` : `<p class="help">输入片名或关键词，搜索 PanSou 聚合的夸克网盘分享资源；解析后可选择文件转存到自己的夸克网盘。</p>`));
  return `<section class="panel">
    <h3>资源搜索 <small class="fx-inline-note">PanSou · 仅夸克链接</small></h3>
    <div class="fx-quark-search-row">
      <input class="input" id="fx-quark-q" type="search" value="${esc(Q.resQuery || '')}" placeholder="输入片名或关键词，例如：庆余年" autocomplete="off" enterkeyhint="search">
      <button type="button" class="btn primary" data-fx-quark="search" ${Q.resLoading ? 'disabled' : ''}>${Q.resLoading ? '搜索中…' : '搜索资源'}</button>
    </div>
    <div class="fx-quark-direct-row">
      <input class="input" id="fx-quark-direct-url" type="url" placeholder="或直接粘贴夸克分享链接：https://pan.quark.cn/s/..." autocomplete="off" spellcheck="false">
      <input class="input" id="fx-quark-direct-pwd" type="text" placeholder="提取码（可选）" maxlength="16" autocomplete="off" spellcheck="false">
      <button type="button" class="btn small" data-fx-quark="resolve-link">解析链接</button>
    </div>
    ${Q.resError ? `<div class="status-box bad">${esc(Q.resError)}</div>` : ''}
    ${fxQuarkShareHTML()}
    ${listHTML}
  </section>`;
}
function fxQuarkFileRowHTML(f, idx) {
  const Q = fxQuarkStore();
  if (f.folder) {
    return `<div class="fx-quark-file-row"><button type="button" class="fx-quark-file-name fx-quark-dir" data-fx-quark="open-dir" data-index="${idx}"><span class="fx-quark-badge">目录</span>${esc(f.name || '未命名文件夹')}</button><div class="fx-quark-file-meta">${f.updatedAt ? esc(fmtRel(f.updatedAt)) : ''}</div></div>`;
  }
  return `<div class="fx-quark-file-row"><div class="fx-quark-file-name"><span class="fx-quark-badge">${f.playable ? '视频' : '文件'}</span>${esc(f.name || '未命名文件')}</div><div class="fx-quark-file-meta">${esc(fxBytes(f.size || 0))}${f.updatedAt ? ' · ' + esc(fmtRel(f.updatedAt)) : ''}</div>${f.playable ? `<button type="button" class="btn small primary" data-fx-quark="play" data-index="${idx}" ${Q.playingFid === f.fid ? 'disabled' : ''}>${Q.playingFid === f.fid ? '解析中…' : '播放'}</button>` : ''}</div>`;
}
function fxQuarkFilesHTML() {
  const Q = fxQuarkStore();
  const F = Q.files;
  const path = Array.isArray(F.path) && F.path.length ? F.path : [{ fid: '0', name: '我的网盘' }];
  const crumbs = path.map((p, i) => `${i ? '<span>/</span>' : ''}<button type="button" class="fx-quark-crumb${i === path.length - 1 ? ' active' : ''}" data-fx-quark="crumb" data-index="${i}">${esc(p.name || '我的网盘')}</button>`).join('');
  const body = F.loading
    ? `<div class="loading"><span class="spinner"></span> 正在读取夸克文件…</div>`
    : `<div class="fx-quark-file-list">${(F.items || []).map(fxQuarkFileRowHTML).join('') || '<div class="empty">这里还没有文件。可以在「资源搜索」中转存夸克资源，或刷新查看。</div>'}</div>`;
  return `<section class="panel">
    <h3>我的夸克文件 <small class="fx-inline-note">${F.query ? '搜索：' + esc(F.query) : '共 ' + fmtNum(F.total || 0) + ' 项'}</small></h3>
    <div class="fx-quark-files-toolbar">
      <div class="fx-quark-crumbs">${crumbs}</div>
      <div class="fx-quark-file-search">
        <input class="input" id="fx-quark-file-q" type="search" value="${esc(F.query || '')}" placeholder="在我的夸克里搜索文件…" aria-label="搜索我的夸克文件" autocomplete="off">
        <button type="button" class="btn small" data-fx-quark="file-search">搜索</button>
      </div>
    </div>
    ${Q.shareSavedMsg ? `<div class="status-box ok">${esc(Q.shareSavedMsg)}</div>` : ''}
    ${F.error ? `<div class="status-box bad">${esc(F.error)}</div>` : ''}
    ${body}
    <div class="row-btns"><button type="button" class="btn small" data-fx-quark="files-refresh">刷新文件</button>${F.query ? '<button type="button" class="btn small" data-fx-quark="file-search-clear">清除搜索</button>' : ''}</div>
  </section>`;
}
function fxRenderQuarkPage() {
  const body = $('#fx-quark-body');
  if (!body) return;
  const Q = fxQuarkStore();
  if (!Q.status) {
    if (Q.statusLoading) { body.innerHTML = `<div class="loading"><span class="spinner"></span> 正在检查夸克登录状态…</div>`; return; }
    body.innerHTML = `<div class="panel"><div class="status-box bad">${esc(Q.statusError || '读取夸克状态失败')}</div><div class="row-btns"><button type="button" class="btn small" data-fx-quark="refresh">重试</button></div></div>`;
    return;
  }
  if (!Q.status.loggedIn) { body.innerHTML = fxQuarkLoginHTML(); return; }
  const tabs = `<div class="fx-chips fx-tabbar fx-quark-tabs" role="tablist" aria-label="夸克功能">
    <button type="button" class="fx-chip${Q.tab === 'search' ? ' active' : ''}" role="tab" aria-selected="${Q.tab === 'search'}" data-fx-quark="tab" data-tab="search">资源搜索</button>
    <button type="button" class="fx-chip${Q.tab === 'files' ? ' active' : ''}" role="tab" aria-selected="${Q.tab === 'files'}" data-fx-quark="tab" data-tab="files">我的夸克</button>
  </div>`;
  body.innerHTML = fxQuarkAccountHTML(Q.status) + tabs + (Q.tab === 'files' ? fxQuarkFilesHTML() : fxQuarkSearchHTML());
}
async function fxQuarkEnsureFolders(force) {
  const Q = fxQuarkStore();
  if (Q.foldersLoaded && !force) return;
  const res = await api('/api/quark/folders');
  if (!fxQuarkPageCurrent()) return;
  if (res && !res.error) { Q.folders = Array.isArray(res.folders) ? res.folders : []; Q.foldersLoaded = true; }
}
async function fxQuarkLoadFiles(dir, path, query, silent) {
  const Q = fxQuarkStore();
  const F = Q.files;
  F.loading = true; F.error = '';
  if (!silent) fxRenderQuarkPage();
  let url = '/api/quark/files?dir=' + encodeURIComponent(dir || '0') + '&size=100';
  if (query) url += '&q=' + encodeURIComponent(query);
  const res = await api(url);
  if (!fxQuarkPageCurrent()) return;
  F.loading = false;
  if (!res || res.error) {
    if (res && res.quarkAuthRequired) { fxQuarkAuthLost(); fxRenderQuarkPage(); return; }
    F.error = (res && res.error) || '读取夸克文件失败';
    fxRenderQuarkPage();
    return;
  }
  F.dir = query ? '0' : (dir || '0');
  F.path = path && path.length ? path : [{ fid: '0', name: '我的网盘' }];
  F.query = query || '';
  F.items = Array.isArray(res.items) ? res.items : [];
  F.total = Number(res.total) || F.items.length;
  F.loaded = true;
  fxRenderQuarkPage();
}
async function fxLoadQuarkStatus(refresh) {
  const Q = fxQuarkStore();
  Q.statusLoading = true; Q.statusError = '';
  if (Q.status) fxRenderQuarkPage();
  const res = await api('/api/quark/status' + (refresh ? '?refresh=1' : ''));
  if (!fxQuarkPageCurrent()) return;
  Q.statusLoading = false;
  if (!res || res.error) {
    Q.statusError = (res && res.error) || '读取夸克状态失败';
    if (Q.status) Q.status.lastError = Q.statusError;
    fxRenderQuarkPage();
    return;
  }
  Q.status = res;
  if (!res.loggedIn) { fxRenderQuarkPage(); return; }
  fxRenderQuarkPage();
  await fxQuarkEnsureFolders();
  if (!Q.files.loaded) await fxQuarkLoadFiles('0', [{ fid: '0', name: '我的网盘' }], '', true);
  else fxRenderQuarkPage();
}
async function fxQuarkStartQR() {
  const Q = fxQuarkStore();
  fxQuarkStopQR(true);
  Q.qrLoading = true; Q.qrError = '';
  fxRenderQuarkPage();
  const res = await api('/api/quark/qr/start', { method: 'POST', body: {}, timeoutMs: 25000 });
  if (!fxQuarkPageCurrent()) return;
  Q.qrLoading = false;
  if (!res || res.error || !res.sessionId || !res.qrImage) {
    Q.qrError = (res && res.error) || '生成夸克登录二维码失败';
    fxRenderQuarkPage();
    return;
  }
  Q.qr = { sessionId: res.sessionId, qrImage: res.qrImage, expiresAt: Date.now() + (Number(res.expiresIn) || 180) * 1000 };
  Q.qrStatus = '等待扫码确认…'; Q.qrPolling = true; Q.qrError = '';
  fxRenderQuarkPage();
  fxQuarkScheduleQRPoll();
}
function fxQuarkScheduleQRPoll() {
  const Q = fxQuarkStore();
  if (!Q.qr || !Q.qrPolling) return;
  if (Q.qrTimer) clearTimeout(Q.qrTimer);
  Q.qrTimer = setTimeout(fxQuarkPollQR, 2000);
}
async function fxQuarkPollQR() {
  const Q = fxQuarkStore();
  if (!Q.qr || !Q.qrPolling) return;
  if (!fxQuarkPageCurrent()) { fxQuarkStopQR(true); return; }
  const sid = Q.qr.sessionId;
  const res = await api('/api/quark/qr/poll', { method: 'POST', body: { sessionId: sid }, timeoutMs: 20000 });
  if (!fxQuarkPageCurrent()) return;
  if (!Q.qr || Q.qr.sessionId !== sid) return;
  if (!res || res.error) {
    Q.qrError = (res && res.error) || '查询扫码状态失败';
    Q.qrPolling = false;
    fxRenderQuarkPage();
    return;
  }
  if (res.status === 'authorized') {
    fxQuarkStopQR(true);
    toast('夸克登录成功', 2200);
    Q.status = res.statusView || Q.status;
    Q.folders = []; Q.foldersLoaded = false;
    Q.files = { dir: '0', path: [{ fid: '0', name: '我的网盘' }], items: [], total: 0, query: '', loading: false, error: '', loaded: false };
    await fxLoadQuarkStatus(true);
    return;
  }
  if (res.status === 'expired') {
    Q.qrPolling = false;
    Q.qrStatus = '二维码已过期，请刷新二维码';
    fxRenderQuarkPage();
    return;
  }
  if (res.status === 'waiting') {
    if (res.error && Q.qrStatus !== res.error) { Q.qrStatus = res.error; fxRenderQuarkPage(); }
    fxQuarkScheduleQRPoll();
    return;
  }
  Q.qrPolling = false; Q.qrError = '未知的扫码状态'; fxRenderQuarkPage();
}
async function fxQuarkCookieLogin() {
  const Q = fxQuarkStore();
  const input = $('#fx-quark-cookie');
  const cookie = ((input && input.value) || '').trim();
  if (!cookie) { Q.cookieError = '请粘贴夸克 Cookie'; fxRenderQuarkPage(); return; }
  Q.cookieBusy = true; Q.cookieError = '';
  const res = await api('/api/quark/cookie', { method: 'POST', body: { cookie }, timeoutMs: 25000 });
  if (!fxQuarkPageCurrent()) return;
  Q.cookieBusy = false;
  if (!res || res.error) { Q.cookieError = (res && res.error) || 'Cookie 登录失败'; fxRenderQuarkPage(); return; }
  toast('夸克登录成功', 2200);
  Q.folders = []; Q.foldersLoaded = false;
  Q.files = { dir: '0', path: [{ fid: '0', name: '我的网盘' }], items: [], total: 0, query: '', loading: false, error: '', loaded: false };
  if (res.status) Q.status = res.status;
  await fxLoadQuarkStatus(true);
}
async function fxQuarkLogout() {
  if (!confirm('退出夸克网盘登录？保存在 NAS 的夸克 Cookie 会被清除。')) return;
  fxQuarkStopQR(true);
  const res = await api('/api/quark/logout', { method: 'POST', body: {} });
  if (res && res.error) { toast('退出失败：' + res.error, 2800); return; }
  const Q = fxQuarkStore();
  Q.status = { ok: true, loggedIn: false };
  Q.folders = []; Q.foldersLoaded = false; Q.share = null; Q.shareLoading = false;
  Q.resItems = []; Q.resError = ''; Q.shareSavedMsg = '';
  Q.files = { dir: '0', path: [{ fid: '0', name: '我的网盘' }], items: [], total: 0, query: '', loading: false, error: '', loaded: false };
  toast('已退出夸克登录');
  fxRenderQuarkPage();
}
async function fxQuarkSearch() {
  const Q = fxQuarkStore();
  const input = $('#fx-quark-q');
  const q = ((input && input.value) || Q.resQuery || '').trim();
  if (!q) { toast('请输入搜索关键词', 1800); return; }
  Q.resQuery = q; Q.resLoading = true; Q.resError = ''; Q.resItems = [];
  Q.share = null; Q.shareError = ''; Q.shareSavedMsg = '';
  fxRenderQuarkPage();
  const res = await api('/api/quark/resources?q=' + encodeURIComponent(q), { timeoutMs: 45000 });
  if (!fxQuarkPageCurrent()) return;
  Q.resLoading = false;
  if (!res || res.error) Q.resError = (res && res.error) || '资源搜索失败';
  else Q.resItems = Array.isArray(res.items) ? res.items : [];
  fxRenderQuarkPage();
}
async function fxQuarkResolveItem(item) {
  if (!item || !item.url) return;
  const Q = fxQuarkStore();
  Q.shareLoading = true; Q.shareError = ''; Q.shareSavedMsg = '';
  Q.share = { url: item.url, password: item.password || '', note: item.note || '', files: null };
  fxRenderQuarkPage();
  const [res] = await Promise.all([
    api('/api/quark/share/resolve', { method: 'POST', body: { url: item.url, password: item.password || '' }, timeoutMs: 25000 }),
    fxQuarkEnsureFolders(true),
  ]);
  if (!fxQuarkPageCurrent()) return;
  Q.shareLoading = false;
  if (!res || res.error) {
    if (res && res.quarkAuthRequired) { fxQuarkAuthLost(); fxRenderQuarkPage(); return; }
    Q.shareError = (res && res.error) || '解析分享链接失败';
    Q.share = Object.assign({}, Q.share, { files: [] });
    fxRenderQuarkPage();
    return;
  }
  Q.share = Object.assign({ url: item.url, password: item.password || '', note: item.note || '' }, res);
  fxRenderQuarkPage();
}
async function fxQuarkResolve(idx) {
  const Q = fxQuarkStore();
  await fxQuarkResolveItem((Q.resItems || [])[idx]);
}
async function fxQuarkSaveShare() {
  const Q = fxQuarkStore();
  const s = Q.share;
  if (!s || !s.stoken) return;
  const fileBox = $('#fx-quark-share-files');
  const boxes = fileBox && fileBox.querySelectorAll ? Array.from(fileBox.querySelectorAll('input[type="checkbox"]:checked')) : [];
  if (!boxes.length) { toast('请至少选择一个文件', 2000); return; }
  const files = boxes.map((b) => ({ fid: b.dataset.fid || '', fidToken: b.dataset.fidToken || '' })).filter((f) => f.fid);
  if (!files.length) { toast('所选文件缺少有效 ID', 2200); return; }
  const targetSel = $('#fx-quark-save-folder');
  const target = (targetSel && targetSel.value) || '0';
  Q.shareSaving = true; Q.shareError = '';
  fxRenderQuarkPage();
  const res = await api('/api/quark/share/save', { method: 'POST', body: { pwdId: s.pwdId, stoken: s.stoken, toPdirFid: target, files }, timeoutMs: 40000 });
  if (!fxQuarkPageCurrent()) return;
  Q.shareSaving = false;
  if (!res || res.error) {
    if (res && res.quarkAuthRequired) { fxQuarkAuthLost(); fxRenderQuarkPage(); return; }
    Q.shareError = (res && res.error) || '转存失败';
    fxRenderQuarkPage();
    return;
  }
  Q.share = null; Q.shareError = '';
  Q.shareSavedMsg = res.message || '已转存到夸克网盘';
  Q.tab = 'files';
  toast(Q.shareSavedMsg, 2800);
  const folder = target === '0' ? null : (Q.folders || []).find((f) => f.fid === target);
  const path = target === '0' ? [{ fid: '0', name: '我的网盘' }] : [{ fid: '0', name: '我的网盘' }, { fid: target, name: (folder && folder.name) || '目标文件夹' }];
  await fxQuarkEnsureFolders(true);
  await fxQuarkLoadFiles(target, path, '', false);
}
async function fxQuarkPlayFile(idx) {
  const Q = fxQuarkStore();
  const F = Q.files;
  const f = (F.items || [])[idx];
  if (!f || !f.fid) return;
  Q.playingFid = f.fid;
  fxRenderQuarkPage();
  const res = await api('/api/quark/play', { method: 'POST', body: { fid: f.fid, name: f.name || '' }, timeoutMs: 50000 });
  if (!fxQuarkPageCurrent()) return;
  Q.playingFid = '';
  if (!res || res.error) {
    if (res && res.quarkAuthRequired) { fxQuarkAuthLost(); fxRenderQuarkPage(); return; }
    toast('播放失败：' + ((res && res.error) || '未知错误'), 3800);
    fxRenderQuarkPage();
    return;
  }
  fxRenderQuarkPage();
  try {
    openPlayer({
      titleId: '', titleName: res.name || f.name || '夸克视频',
      source: { id: 'quark', label: '夸克网盘', kind: res.kind || 'mp4', episodes: [], url: '' },
      playUrl: res.playUrl, episodeIndex: -1, episodeName: res.name || f.name || '',
    });
  } catch (e) { toast('打开播放器失败：' + ((e && e.message) || e), 3200); }
}
async function fxQuarkClick(e) {
  const el = e.target && e.target.closest ? e.target.closest('[data-fx-quark]') : null;
  if (!el) return;
  const act = el.dataset.fxQuark;
  const Q = fxQuarkStore();
  if (act === 'refresh') { fxQuarkStopQR(true); await fxLoadQuarkStatus(true); return; }
  if (act === 'qr-start') { await fxQuarkStartQR(); return; }
  if (act === 'cookie-login') { await fxQuarkCookieLogin(); return; }
  if (act === 'logout') { await fxQuarkLogout(); return; }
  if (act === 'tab') {
    const tab = el.dataset.tab === 'files' ? 'files' : 'search';
    Q.tab = tab; fxRenderQuarkPage();
    if (tab === 'files') {
      await fxQuarkEnsureFolders();
      if (!Q.files.loaded) await fxQuarkLoadFiles('0', [{ fid: '0', name: '我的网盘' }], '', false);
    }
    return;
  }
  if (act === 'search') { await fxQuarkSearch(); return; }
  if (act === 'resolve') { await fxQuarkResolve(Number(el.dataset.index)); return; }
  if (act === 'resolve-link') {
    const url = ((($('#fx-quark-direct-url') || {}).value) || '').trim();
    const password = ((($('#fx-quark-direct-pwd') || {}).value) || '').trim();
    if (!url) { toast('请粘贴夸克分享链接', 2000); return; }
    await fxQuarkResolveItem({ url, password, note: '手动粘贴的夸克分享' });
    return;
  }
  if (act === 'copy-res') {
    const it = (Q.resItems || [])[Number(el.dataset.index)];
    if (!it || !it.url) return;
    const text = it.url + (it.password ? ' 密码：' + it.password : '');
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) await navigator.clipboard.writeText(text);
      else throw new Error('no clipboard');
      toast('已复制夸克链接' + (it.password ? '和提取码' : ''), 1800);
    } catch (err) {
      toast('复制失败，请手动选择链接复制', 2400);
    }
    return;
  }
  if (act === 'share-close') { Q.share = null; Q.shareError = ''; Q.shareLoading = false; fxRenderQuarkPage(); return; }
  if (act === 'share-save') { await fxQuarkSaveShare(); return; }
  if (act === 'open-dir') {
    const f = (Q.files.items || [])[Number(el.dataset.index)];
    if (!f || !f.folder) return;
    const base = Q.files.query ? [{ fid: '0', name: '我的网盘' }] : (Q.files.path || [{ fid: '0', name: '我的网盘' }]).slice();
    base.push({ fid: f.fid, name: f.name || '文件夹' });
    await fxQuarkLoadFiles(f.fid, base, '', false);
    return;
  }
  if (act === 'crumb') {
    const path = (Q.files.path || []).slice(0, Number(el.dataset.index) + 1);
    if (!path.length) return;
    await fxQuarkLoadFiles(path[path.length - 1].fid, path, '', false);
    return;
  }
  if (act === 'file-search') {
    const input = $('#fx-quark-file-q');
    const q = ((input && input.value) || '').trim();
    if (!q) { await fxQuarkLoadFiles(Q.files.dir, Q.files.path, '', false); return; }
    await fxQuarkLoadFiles('0', [{ fid: '0', name: '我的网盘' }], q, false);
    return;
  }
  if (act === 'file-search-clear') { await fxQuarkLoadFiles('0', [{ fid: '0', name: '我的网盘' }], '', false); return; }
  if (act === 'files-refresh') {
    await fxQuarkEnsureFolders(true);
    if (Q.files.query) await fxQuarkLoadFiles('0', [{ fid: '0', name: '我的网盘' }], Q.files.query, false);
    else await fxQuarkLoadFiles(Q.files.dir, Q.files.path, '', false);
    return;
  }
  if (act === 'play') { await fxQuarkPlayFile(Number(el.dataset.index)); return; }
}
function fxQuarkKeydown(e) {
  if (!e || e.key !== 'Enter' || !e.target) return;
  if (e.target.id === 'fx-quark-q') { e.preventDefault(); fxQuarkSearch().catch(() => {}); }
  else if (e.target.id === 'fx-quark-file-q') { e.preventDefault(); const btn = $('[data-fx-quark="file-search"]'); if (btn && btn.click) btn.click(); }
}
async function showQuark() {
  fxQuarkStopQR(true);
  if (!fxFeatureOn('quark')) { fxFeatureOffPage('quark', '夸克网盘'); return; }
  closePlayerIfOpen();
  window.scrollTo(0, 0);
  const Q = fxQuarkStore();
  Q.qr = null; Q.qrError = ''; Q.qrStatus = ''; Q.qrPolling = false;
  appEl.innerHTML = headerHTML('quark') + `<main class="wrap fx-quark-page" id="fx-quark-page">
    <div class="section-head fx-page-head"><h2>夸克网盘</h2><span class="sub">PanSou 资源搜索 · 转存 · 在线播放</span><button type="button" class="btn small" data-fx-quark="refresh">刷新</button></div>
    <div id="fx-quark-body"><div class="loading"><span class="spinner"></span> 正在检查夸克登录状态…</div></div>
  </main>`;
  const page = $('#fx-quark-page');
  if (page) {
    page.onclick = (e) => { fxQuarkClick(e).catch((err) => toast('操作失败：' + ((err && err.message) || err), 3200)); };
    page.onkeydown = fxQuarkKeydown;
  }
  await fxLoadQuarkStatus(false);
}

// ================= SHORT DRAMA =================
const FX_DRAMA_WATCH_KEY = 'qqtv_drama_watch';
const FX_DRAMA_WATCH_MAX = 40;
const FX_DRAMA_DETAIL_PAGE_SIZE = 50;
const FX_DRAMA_SOURCE_KEY = 'qqtv_drama_source';

function fxDramaSavedSource() {
  try {
    const saved = qqtvStorageGet(FX_DRAMA_SOURCE_KEY);
    return saved === 'hongguo' || saved === 'fedi' ? saved : 'fedi';
  } catch (e) { return 'fedi'; }
}
function fxDramaLockedText(detail) {
  const id = String((detail && detail.drama && detail.drama.id) || '');
  if (id.indexOf('hongguo:') === 0) return '该集在红果短剧网页公开源中已锁定，需在红果短剧 App 登录观看';
  return '该集暂不可播放';
}

function fxDramaState() {
  if (!FX.drama) {
    FX.drama = {
      source: fxDramaSavedSource(),
      sources: [], categories: [], categoriesLoaded: false, categoriesError: '',
      defaultCategory: 'featured', category: 'featured', query: '',
      items: [], page: 1, pageSize: 20, total: 0, hasMore: false,
      loading: false, loadingMore: false, error: '', listReq: 0,
      detailId: '', detail: null, detailLoading: false, detailError: '', detailReq: 0, detailPage: 0,
      playing: '',
    };
  }
  return FX.drama;
}
function fxDramaRouteId() {
  const h = (typeof location !== 'undefined' && location.hash) || '';
  if (h === '#/drama' || h === '#/drama/') return '';
  if (h.indexOf('#/drama/') === 0) {
    try { return decodeURIComponent(h.slice(8).split('?')[0]); } catch (e) { return h.slice(8).split('?')[0]; }
  }
  return null;
}
function fxDramaWatchMap() {
  try {
    const raw = JSON.parse(qqtvStorageGet(FX_DRAMA_WATCH_KEY) || '{}');
    return raw && typeof raw === 'object' && !Array.isArray(raw) ? raw : {};
  } catch (e) { return {}; }
}
function fxDramaWatchRecord(dramaId) {
  if (!dramaId) return null;
  const rec = fxDramaWatchMap()[dramaId];
  return rec && typeof rec === 'object' ? rec : null;
}
function fxDramaWatchList() {
  return Object.values(fxDramaWatchMap()).filter((r) => r && r.dramaId).sort((a, b) => (Number(b.updatedAt) || 0) - (Number(a.updatedAt) || 0));
}
function fxSaveDramaWatch(rec) {
  if (!rec || !rec.dramaId) return;
  const map = fxDramaWatchMap();
  const old = map[rec.dramaId] || {};
  const next = Object.assign({}, old, rec);
  if (!next.title && old.title) next.title = old.title;
  if (!next.cover && old.cover) next.cover = old.cover;
  next.dramaId = String(next.dramaId);
  next.updatedAt = Number(rec.updatedAt) || Date.now();
  map[next.dramaId] = next;
  const list = Object.values(map).filter((x) => x && x.dramaId).sort((a, b) => (Number(b.updatedAt) || 0) - (Number(a.updatedAt) || 0));
  list.slice(FX_DRAMA_WATCH_MAX).forEach((x) => { delete map[x.dramaId]; });
  qqtvStorageSet(FX_DRAMA_WATCH_KEY, JSON.stringify(map));
}
window.fxSaveDramaWatch = fxSaveDramaWatch;
function fxRemoveDramaWatch(dramaId) {
  const map = fxDramaWatchMap();
  if (!map[dramaId]) return;
  delete map[dramaId];
  qqtvStorageSet(FX_DRAMA_WATCH_KEY, JSON.stringify(map));
}
function fxDramaEpisodeText(rec) {
  const ep = String((rec && rec.episodeName) || '').trim() || ('第 ' + ((Number(rec && rec.episodeIndex) || 0) + 1) + ' 集');
  return ep;
}
function fxDramaWatchLabel(rec) {
  if (!rec) return '';
  const ep = fxDramaEpisodeText(rec);
  if (rec.completed) return '已看完 · ' + ep;
  const dur = Number(rec.durationSec) || 0, pos = Number(rec.positionSec) || 0;
  const p = dur > 0 && pos > 0 ? Math.max(1, Math.min(99, Math.round((pos / dur) * 100))) : 0;
  return '看到 ' + ep + (p ? ' · 已看 ' + p + '%' : '');
}
function fxDramaShort(s, n) {
  s = String(s || '').trim();
  const runes = Array.from(s);
  return runes.length > n ? runes.slice(0, n).join('') + '…' : s;
}
function fxDramaPosterHTML(item) {
  const d = item || {};
  if (d.cover) return coverImgHTML(d.cover);
  return `<span class="fx-drama-poster-fb" style="${coverStyle(d.id || d.title || 'drama')}">${esc(fxDramaShort(d.title || '短剧', 6))}</span>`;
}
function fxDramaCardHTML(d) {
  d = d || {};
  const tags = [];
  if (d.score) tags.push('★ ' + d.score);
  for (const t of (d.tags || []).slice(0, 2)) tags.push(t);
  const bits = [];
  if (d.category) bits.push(d.category);
  if (d.episodes) bits.push(d.episodes + ' 集');
  if (d.region) bits.push(d.region);
  return `<a class="fx-drama-card" href="#/drama/${encodeURIComponent(d.id || '')}" aria-label="${esc(d.title || '短剧')}">
    <span class="fx-drama-poster">
      ${fxDramaPosterHTML(d)}
      ${d.score ? `<span class="fx-drama-score">★ ${esc(d.score)}</span>` : ''}
      ${d.statusLabel ? `<span class="fx-drama-status">${esc(d.statusLabel)}</span>` : ''}
    </span>
    <span class="fx-drama-card-body">
      <b>${esc(d.title || '短剧')}</b>
      <small>${esc(bits.join(' · '))}</small>
      ${d.tags && d.tags.length ? `<span class="fx-drama-card-tags">${d.tags.slice(0, 2).map((t) => `<em>${esc(t)}</em>`).join('')}</span>` : ''}
    </span>
  </a>`;
}
function fxDramaWatchCardHTML(rec) {
  rec = rec || {};
  return `<div class="fx-drama-watch-card">
    <button type="button" class="fx-drama-watch-main" data-drama-continue="${esc(rec.dramaId || '')}" aria-label="继续播放 ${esc(rec.title || '短剧')}">
      <span class="fx-drama-watch-thumb">${rec.cover ? coverImgHTML(rec.cover) : `<span class="fx-drama-poster-fb" style="${coverStyle(rec.dramaId || 'drama')}">${esc(fxDramaShort(rec.title || '短剧', 4))}</span>`}<i aria-hidden="true">▶</i></span>
      <span class="fx-drama-watch-info"><b>${esc(rec.title || '短剧')}</b><small>${esc(fxDramaWatchLabel(rec))}</small></span>
    </button>
    <button type="button" class="fx-drama-watch-x" data-drama-watch-del="${esc(rec.dramaId || '')}" aria-label="移除观看记录"><span class="ico-x" aria-hidden="true"></span></button>
  </div>`;
}
function fxDramaBrowseLoadingHTML() {
  return `<section class="panel fx-drama-state"><div class="loading"><span class="spinner"></span> 正在加载短剧…</div></section>`;
}
function fxDramaBrowseErrorHTML(msg) {
  return `<section class="panel fx-drama-state">
    <div class="status-box bad">${esc(msg || '读取短剧失败')}</div>
    <div class="row-btns"><button type="button" class="btn primary" data-drama-retry>重试</button><a class="btn" href="/#/">返回首页</a></div>
  </section>`;
}
function fxDramaBrowseHTML() {
  const st = fxDramaState();
  const watch = fxDramaWatchList();
  const sources = Array.isArray(st.sources) && st.sources.length
    ? st.sources
    : [{ id: 'fedi', name: '开放剧库', description: '公版 / CC 授权 · 影片与网络剧集' }, { id: 'hongguo', name: '红果短剧', description: '官方剧库' }];
  const source = sources.find((s) => s.id === st.source) || sources[0] || { name: '开放剧库', description: '' };
  const sourceId = source.id || st.source || 'fedi';
  const sourceButtons = sources.map((s) => `<button type="button" class="fx-drama-source-chip${s.id === sourceId ? ' active' : ''}" data-drama-source="${esc(s.id || '')}" title="${esc(s.description || '')}" role="tab" aria-selected="${s.id === sourceId}"><span>${esc(s.name || '短剧')}</span><small>${esc(s.description || '')}</small></button>`).join('');
  const cats = Array.isArray(st.categories) ? st.categories : [];
  const activeCat = cats.find((c) => c.id === st.category);
  const catButtons = cats.map((c) => `<button type="button" class="fx-drama-cat${!st.query && st.category === c.id ? ' active' : ''}" role="tab" aria-selected="${!st.query && st.category === c.id}" data-drama-cat="${esc(c.id)}">${esc(c.name)}${c.count ? `<small>${c.count}</small>` : ''}</button>`).join('');
  const watchRow = watch.length ? `<section class="fx-drama-section">
    <div class="section-head fx-drama-sec-head"><h2>继续观看</h2><span class="sub">${watch.length} 部</span></div>
    <div class="fx-drama-watch-row">${watch.slice(0, 12).map(fxDramaWatchCardHTML).join('')}</div>
  </section>` : '';
  const footNote = sourceId === 'hongguo'
    ? '站源：红果短剧。搜索范围为已收录的热门短剧库；可直接播放官方公开的免费剧集，其余受平台限制的剧集暂不提供。'
    : '站源：开放剧库（Fedi.Video / TV Cultura Viva）。收录公版 / CC 授权的完整影片、纪录片、动画与网络剧集；播放时自动优先最高画质，带宽不足时自动降档。';
  let body = '';
  if (st.loading && !st.items.length) body = fxDramaBrowseLoadingHTML();
  else if (st.error && !st.items.length) body = fxDramaBrowseErrorHTML(st.error);
  else if (!st.items.length) body = `<section class="panel fx-drama-state"><div class="empty" style="padding:28px 0">${st.query ? `没有找到与“${esc(st.query)}”相关的短剧` : '这个分类暂时没有可展示的短剧'}</div></section>`;
  else body = `<div class="fx-drama-grid">${st.items.map(fxDramaCardHTML).join('')}</div>
    ${st.error ? `<div class="status-box bad" style="margin-top:12px">${esc(st.error)}</div>` : ''}
    ${st.hasMore ? `<div class="row-btns fx-drama-more"><button type="button" class="btn" data-drama-more ${st.loadingMore ? 'disabled' : ''}>${st.loadingMore ? '正在加载…' : '加载更多'}</button></div>` : ''}`;
  return `<section class="fx-drama-head">
    <div class="fx-drama-head-row">
      <div>
        <div class="fx-drama-kicker">短剧频道</div>
        <h1>短剧</h1>
        <p>按分类浏览、搜索短剧，查看详情选集并在线播放；自动记住每部剧的观看进度。</p>
      </div>
      <div class="fx-drama-source-switch" role="tablist" aria-label="短剧站源">${sourceButtons}</div>
    </div>
    <form class="fx-drama-search" id="fx-drama-search" autocomplete="off" role="search">
      <input id="fx-drama-q" type="search" placeholder="搜索短剧名称、标签或简介" value="${esc(st.query || '')}" enterkeyhint="search" aria-label="搜索短剧">
      <button type="submit" class="btn primary">搜索</button>
      ${st.query ? '<button type="button" class="btn small" data-drama-clear-search>清除</button>' : ''}
    </form>
    ${cats.length ? `<div class="fx-drama-cats" role="tablist" aria-label="短剧分类">${catButtons}</div>` : (st.categoriesError ? `<div class="help">${esc(st.categoriesError)}</div>` : '')}
    ${st.query ? `<div class="fx-drama-result-hint"><span>搜索“${esc(st.query)}”${st.total ? ` · 约 ${st.total} 部` : ''}</span><button type="button" class="btn small" data-drama-clear-search>返回分类</button></div>` : ''}
  </section>
  ${watchRow}
  <section class="fx-drama-section">
    <div class="section-head fx-drama-sec-head">
      <h2>${st.query ? '搜索结果' : esc((activeCat && activeCat.name) || '短剧')}</h2>
      <span class="sub">${st.items.length ? `已显示 ${st.items.length}${st.total ? ' / 约 ' + st.total : ''} 部` : ''}</span>
      ${!st.loading ? '<button type="button" class="btn small" data-drama-refresh>刷新</button>' : ''}
    </div>
    ${body}
    <p class="fx-drama-foot">${esc(footNote)}</p>
  </section>`;
}
function fxDramaEpisodeIndexForRecord(eps, rec) {
  eps = Array.isArray(eps) ? eps : [];
  if (!rec) return -1;
  if (rec.episodeId) {
    const byId = eps.findIndex((e) => String(e.id) === String(rec.episodeId));
    if (byId >= 0) return byId;
  }
  const idx = Number(rec.episodeIndex);
  if (Number.isFinite(idx) && idx >= 0 && idx < eps.length) return idx;
  return -1;
}
function fxDramaDetailHTML() {
  const st = fxDramaState();
  const back = '<div class="fx-drama-detail-top"><a class="back-link" href="#/drama">← 返回短剧</a></div>';
  if (st.detailLoading && !st.detail) {
    return `${back}<section class="panel fx-drama-state"><div class="loading"><span class="spinner"></span> 正在读取短剧详情…</div></section>`;
  }
  if (st.detailError && !st.detail) {
    return `${back}<section class="panel fx-drama-state"><div class="status-box bad">${esc(st.detailError)}</div><div class="row-btns"><button type="button" class="btn primary" data-drama-retry>重试</button><a class="btn" href="#/drama">返回列表</a></div></section>`;
  }
  const res = st.detail || {};
  const d = res.drama || {};
  const eps = Array.isArray(res.episodes) ? res.episodes : [];
  const rec = fxDramaWatchRecord(d.id);
  const previewOnly = !!res.previewOnly;
  const isOpenSource = String(d.id || '').indexOf('fedi:') === 0;
  const lockedText = fxDramaLockedText({ drama: d });
  const sourceUrl = /^https?:\/\//i.test(String(d.sourceUrl || '')) ? String(d.sourceUrl) : '';
  const previewNote = res.previewNote || '当前站源仅提供官方试看片段，完整剧集请在对应短剧 App 中观看。';
  const watchedIdx = fxDramaEpisodeIndexForRecord(eps, rec);
  const resumeIdx = watchedIdx >= 0 ? watchedIdx : 0;
  const epLabel = (i) => {
    const ep = eps[i] || {};
    return String(ep.title || '').trim() || ('第 ' + (Number(ep.no) || i + 1) + ' 集');
  };
  let primaryLabel = previewOnly ? '试看第 1 集' : '从第 1 集开始播放';
  let primaryStart = 0;
  if (eps.length && rec) {
    if (rec.completed) primaryLabel = (previewOnly ? '重新试看 ' : '重新播放 ') + epLabel(resumeIdx);
    else {
      primaryLabel = (previewOnly ? '继续试看 ' : '继续播放 ') + epLabel(resumeIdx);
      primaryStart = Number(rec.positionSec) || 0;
    }
  }
  const meta = [];
  if (d.score) meta.push(`<span class="tag rec">★ ${esc(d.score)}</span>`);
  if (d.statusLabel) meta.push(`<span class="tag ok">${esc(d.statusLabel)}</span>`);
  if (d.category) meta.push(`<span class="tag">${esc(d.category)}</span>`);
  if (d.region) meta.push(`<span class="tag">${esc(d.region)}</span>`);
  if (d.year) meta.push(`<span class="tag">${esc(String(d.year))}</span>`);
  if (res.totalEpisodes || eps.length) meta.push(`<span class="tag">共 ${esc(String(res.totalEpisodes || eps.length))} 集</span>`);
  for (const tag of (d.tags || []).slice(0, 8)) if (tag && tag !== d.category) meta.push(`<span class="tag">${esc(tag)}</span>`);
  const pages = Math.max(1, Math.ceil(eps.length / FX_DRAMA_DETAIL_PAGE_SIZE));
  const pageNow = Math.max(0, Math.min(pages - 1, Number(st.detailPage) || 0));
  const pageStart = pageNow * FX_DRAMA_DETAIL_PAGE_SIZE;
  const pageEps = eps.slice(pageStart, pageStart + FX_DRAMA_DETAIL_PAGE_SIZE);
  const playableCount = eps.filter((e) => e && e.playable !== false && e.id).length;
  const totalEp = Number(res.totalEpisodes) || eps.length;
  const pageButtons = pages > 1 ? `<div class="fx-drama-ep-pages" role="tablist" aria-label="选集分组">${Array.from({ length: pages }, (_, p) => {
    const a = p * FX_DRAMA_DETAIL_PAGE_SIZE + 1, b = Math.min(eps.length, (p + 1) * FX_DRAMA_DETAIL_PAGE_SIZE);
    return `<button type="button" class="fx-drama-ep-page${p === pageNow ? ' active' : ''}" data-drama-ep-page="${p}" aria-selected="${p === pageNow}">${a}-${b}</button>`;
  }).join('')}</div>` : '';
  const epButtons = pageEps.map((ep, i) => {
    const abs = pageStart + i;
    const current = abs === watchedIdx;
    const locked = ep.playable === false || !ep.id;
    const label = ep.title || ('第 ' + (Number(ep.no) || abs + 1) + ' 集');
    const quality = String(ep.quality || '').trim();
    const tip = locked ? lockedText : (quality ? label + ' · 画质 ' + quality : label);
    return `<button type="button" class="fx-drama-ep${current ? ' current' : ''}${locked ? ' locked' : ''}" data-drama-play-ep="${abs}" data-drama-start-sec="0"${locked ? ' data-drama-locked="1" aria-disabled="true"' : ''} title="${esc(tip)}">${esc(label)}${locked ? '<i>锁定</i>' : (current ? '<i>上次</i>' : '')}</button>`;
  }).join('');
  const desc = String(d.description || '').trim();
  const attribution = sourceUrl
    ? `<div class="fx-drama-attribution"><span>${esc(d.sourceName || '开放剧库')}${d.credit ? ' · ' + esc(d.credit) : ''}${d.license ? ' · 授权：' + esc(d.license) : ''}</span><a class="btn small" href="${esc(sourceUrl)}" target="_blank" rel="noopener noreferrer">查看原始条目与授权 ↗</a></div>`
    : '';
  const qualityNote = isOpenSource && playableCount ? '<div class="help">已自动选择最高画质视频源；播放时优先最高画质，带宽不足时自动降档。</div>' : '';
  return `${back}
  <article class="fx-drama-detail">
    <section class="fx-drama-detail-hero">
      <div class="fx-drama-detail-poster">${fxDramaPosterHTML(d)}</div>
      <div class="fx-drama-detail-info">
        <div class="fx-drama-kicker">${esc(d.sourceName || '短剧')}${d.category ? ' · ' + esc(d.category) : ''}</div>
        <h1>${esc(d.title || '短剧')}</h1>
        <div class="fx-drama-meta-tags">${meta.join('')}</div>
        <div class="fx-drama-actions">
          <button type="button" class="btn primary" data-drama-play-ep="${resumeIdx}" data-drama-start-sec="${primaryStart}" data-drama-resume="1" ${playableCount ? '' : 'disabled'}>▶ ${esc(primaryLabel)}</button>
          ${rec ? `<span class="fx-drama-watch-note">${esc(fxDramaWatchLabel(rec))}</span>` : ''}
        </div>
      </div>
      <div class="fx-drama-detail-extra">
        ${desc ? `<p class="fx-drama-desc">${esc(desc)}</p>` : ''}
        ${attribution}
        ${qualityNote}
        ${previewOnly && playableCount ? `<div class="status-box pending" style="margin-top:10px">${esc(previewNote)}</div>` : ''}
        ${playableCount ? '' : '<div class="status-box bad" style="margin-top:12px">该剧暂无可播放剧集，可能受平台或版权限制。</div>'}
        ${!previewOnly && playableCount > 0 && playableCount < totalEp ? `<div class="help">共 ${totalEp} 集，网页公开源可直接播放 ${playableCount} 集完整正片，其余 ${totalEp - playableCount} 集在公开网页源中已锁定${isOpenSource ? '。' : '，需在红果短剧 App 登录观看。'}</div>` : ''}
        ${previewOnly && playableCount > 0 && playableCount < totalEp ? `<div class="help">共 ${totalEp} 集，其中提供 ${playableCount} 集${res.previewNote ? '官方试看' : '可播放'}片段。</div>` : ''}
      </div>
    </section>
    <section class="panel fx-drama-eps-panel">
      <div class="fx-drama-eps-head">
        <h3>选集 <small>${playableCount ? (previewOnly ? `提供 ${playableCount} 集试看片段 / 共 ${eps.length} 集` : `可直接播放 ${playableCount} 集 / 共 ${eps.length} 集`) : '暂无可播放剧集'}</small></h3>
        ${pageButtons}
      </div>
      ${eps.length ? `<div class="fx-drama-ep-grid">${epButtons}</div>` : ''}
      ${st.detailError ? `<div class="status-box bad" style="margin-top:10px">${esc(st.detailError)}</div>` : ''}
    </section>
  </article>`;
}
function fxDramaRender() {
  const box = document.getElementById('fx-drama-body');
  const routeId = fxDramaRouteId();
  if (!box || routeId === null) return;
  box.innerHTML = routeId ? fxDramaDetailHTML() : fxDramaBrowseHTML();
  fxDramaBind();
}
async function fxDramaLoadCategories(force) {
  const st = fxDramaState();
  if (st.categoriesLoaded && !force) return;
  const source = st.source || 'fedi';
  const res = await api('/api/drama/categories?source=' + encodeURIComponent(source));
  if (st.source !== source) return;
  if (res && !res.error) {
    st.sources = Array.isArray(res.sources) ? res.sources : [];
    st.categories = Array.isArray(res.categories) ? res.categories : [];
    st.defaultCategory = res.defaultCategory || (st.categories[0] && st.categories[0].id) || (source === 'hongguo' ? 'real-drama' : 'featured');
    st.categoriesLoaded = true;
    st.categoriesError = '';
    if (!st.query && !st.categories.some((c) => c.id === st.category)) st.category = st.defaultCategory;
  } else {
    st.categoriesError = (res && res.error) || '读取短剧分类失败';
  }
}
async function fxDramaSetSource(source) {
  const st = fxDramaState();
  if (!source || source === st.source) return;
  st.source = source;
  try { qqtvStorageSet(FX_DRAMA_SOURCE_KEY, source); } catch (e) {}
  st.categories = []; st.categoriesLoaded = false; st.categoriesError = '';
  st.defaultCategory = source === 'hongguo' ? 'real-drama' : 'featured';
  st.category = st.defaultCategory;
  st.query = ''; st.items = []; st.page = 1; st.total = 0; st.hasMore = false; st.error = '';
  st.detailId = ''; st.detail = null; st.detailError = ''; st.detailPage = 0;
  st.loading = true;
  fxDramaRender();
  await fxDramaLoadCategories(true);
  if (fxDramaRouteId() !== '') return;
  await fxDramaLoadList({ reset: true });
  window.scrollTo(0, 0);
}
async function fxDramaLoadList(opts) {
  opts = opts || {};
  const st = fxDramaState();
  const more = !!opts.more;
  if (more && (!st.hasMore || st.loadingMore || st.loading)) return;
  const page = more ? Math.max(1, Number(st.page) || 1) + 1 : 1;
  const seq = ++st.listReq;
  if (more) st.loadingMore = true;
  else { st.loading = true; st.loadingMore = false; st.error = ''; }
  if (!more) fxDramaRender();
  else {
    const btn = document.querySelector('[data-drama-more]');
    if (btn) { btn.disabled = true; btn.textContent = '正在加载…'; }
  }
  let params = 'source=' + encodeURIComponent(st.source || 'fedi') + '&page=' + page;
  if (st.query) params += '&q=' + encodeURIComponent(st.query);
  else params += '&category=' + encodeURIComponent(st.category || st.defaultCategory || (st.source === 'hongguo' ? 'real-drama' : 'featured'));
  const res = await api('/api/drama/list?' + params);
  if (seq !== st.listReq || fxDramaRouteId() !== '') return;
  st.loading = false; st.loadingMore = false;
  if (!res || res.error) {
    st.error = (res && res.error) || '读取短剧列表失败';
    fxDramaRender();
    return;
  }
  const items = Array.isArray(res.items) ? res.items : [];
  st.items = more ? st.items.concat(items) : items;
  st.page = Number(res.page) || page;
  st.pageSize = Number(res.pageSize) || 20;
  st.total = Number(res.total) || 0;
  st.hasMore = !!res.hasMore;
  st.error = '';
  fxDramaRender();
}
async function fxDramaLoadDetail(id, force) {
  const st = fxDramaState();
  if (!id) return;
  const seq = ++st.detailReq;
  st.detailId = id;
  if (force || !st.detail || !st.detail.drama || st.detail.drama.id !== id) {
    st.detail = null;
    st.detailLoading = true;
    st.detailError = '';
    st.detailPage = 0;
    fxDramaRender();
  }
  const res = await api('/api/drama/detail?id=' + encodeURIComponent(id));
  if (seq !== st.detailReq || fxDramaRouteId() !== id) return;
  st.detailLoading = false;
  if (!res || res.error) {
    st.detailError = (res && res.error) || '读取短剧详情失败';
    fxDramaRender();
    return;
  }
  st.detail = res;
  st.detailError = '';
  const rec = fxDramaWatchRecord(id);
  const eps = Array.isArray(res.episodes) ? res.episodes : [];
  const idx = fxDramaEpisodeIndexForRecord(eps, rec);
  st.detailPage = idx >= 0 ? Math.floor(idx / FX_DRAMA_DETAIL_PAGE_SIZE) : 0;
  if (res.drama && rec) {
    fxSaveDramaWatch({
      dramaId: res.drama.id, title: res.drama.title, cover: res.drama.cover || '',
      episodeCount: eps.length, episodeIndex: rec.episodeIndex,
    });
  }
  fxDramaRender();
  const cur = document.querySelector('.fx-drama-ep.current');
  if (cur && typeof cur.scrollIntoView === 'function') { try { cur.scrollIntoView({ block: 'nearest', inline: 'nearest' }); } catch (e) {} }
}
async function fxDramaShow(detailId) {
  if (typeof closePlayerIfOpen === 'function') closePlayerIfOpen();
  if (typeof hideSug === 'function') hideSug();
  window.scrollTo(0, 0);
  const st = fxDramaState();
  appEl.innerHTML = headerHTML('drama') + `<main class="wrap fx-drama-page"><div id="fx-drama-body"><section class="panel fx-drama-state"><div class="loading"><span class="spinner"></span> 正在加载短剧…</div></section></div></main>`;
  if (detailId) {
    const pref = String(detailId).split(':')[0];
    if (pref === 'fedi' || pref === 'hongguo') st.source = pref;
    st.detailId = detailId;
    await Promise.all([fxDramaLoadCategories(false), fxDramaLoadDetail(detailId, true)]);
  } else {
    st.detailId = ''; st.detail = null; st.detailError = '';
    await fxDramaLoadCategories(false);
    if (fxDramaRouteId() !== '') return;
    await fxDramaLoadList({ reset: true });
  }
}
function fxDramaFindEpisode(detail, idx) {
  const eps = Array.isArray(detail && detail.episodes) ? detail.episodes : [];
  return { eps, ep: eps[idx] || null };
}
async function fxDramaPlayEpisode(detail, idx, startSec) {
  if (!detail || !detail.drama) return;
  const st = fxDramaState();
  const { eps, ep } = fxDramaFindEpisode(detail, idx);
  if (!ep) { toast('该集暂不可播放', 2600); return; }
  if (ep.playable === false || !ep.id) { toast(fxDramaLockedText(detail), 3800); return; }
  if (st.playing) return;
  const d = detail.drama;
  const playableEps = eps.filter((e) => e && e.playable !== false && e.id);
  const sourceIndex = Math.max(0, playableEps.indexOf(ep));
  const epTitle = String(ep.title || '').trim() || ('第 ' + (Number(ep.no) || idx + 1) + ' 集');
  const epQuality = String(ep.quality || '').trim();
  const isOpenSource = String(d.id || '').indexOf('fedi:') === 0;
  const source = {
    id: 'drama:' + d.id, label: (d.sourceName || '短剧') + (epQuality ? ' · ' + epQuality : ' · 短剧'), kind: 'mp4',
    dramaId: d.id, dramaTitle: d.title || '短剧', dramaCover: d.cover || '',
    episodes: playableEps.map((e, i) => ({
      name: String(e.title || '').trim() || ('第 ' + (Number(e.no) || i + 1) + ' 集'),
      episodeId: e.id, epNo: e.no, index: i, quality: e.quality || '',
    })),
  };
  const previewOnly = !!detail.previewOnly;
  st.playing = d.id + ':' + ep.id;
  try {
    const loadingMsg = isOpenSource
      ? (epQuality ? '正在解析最高画质（' + epQuality + '）：' : '正在解析最高画质：') + epTitle
      : (previewOnly ? '正在解析官方试看片段：' : '正在解析播放地址：') + epTitle;
    toast(loadingMsg, 2000);
    const se = await createSessionFor(source, { index: sourceIndex });
    if (!se || se.error || !se.playUrl) {
      toast('播放失败：' + ((se && se.error) || '无法解析播放地址'), 4200);
      return;
    }
    const prev = fxDramaWatchRecord(d.id);
    const sameEp = prev && String(prev.episodeId || '') === String(ep.id || '');
    const pos = Number(startSec) || 0;
    fxSaveDramaWatch({
      dramaId: d.id, title: d.title || '短剧', cover: d.cover || '',
      episodeIndex: idx, episodeId: ep.id, episodeName: epTitle, episodeCount: eps.length,
      positionSec: pos, durationSec: sameEp ? (Number(prev.durationSec) || 0) : 0, completed: false,
      updatedAt: Date.now(),
    });
    const routeId = fxDramaRouteId();
    const box = document.getElementById('fx-drama-body');
    if (box && (routeId === '' || routeId === d.id)) fxDramaRender();
    if (se.kind) source.kind = se.kind;
    openPlayer({
      titleId: '', titleName: d.title || '短剧', source, playUrl: se.playUrl, startSec: pos,
      episodeIndex: sourceIndex, episodeName: epTitle,
    });
    if (previewOnly) toast('当前为官方试看片段（约 10 秒），完整剧集请在红果短剧 App 观看', 4200);
  } finally {
    st.playing = '';
  }
}
async function fxDramaContinue(dramaId) {
  if (!dramaId) return;
  const st = fxDramaState();
  if (st.playing) return;
  let detail = st.detail && st.detail.drama && st.detail.drama.id === dramaId ? st.detail : null;
  if (!detail) {
    const res = await api('/api/drama/detail?id=' + encodeURIComponent(dramaId));
    if (!res || res.error) { toast('读取短剧详情失败：' + ((res && res.error) || '未知错误'), 3800); return; }
    detail = res;
  }
  const rec = fxDramaWatchRecord(dramaId);
  const eps = Array.isArray(detail.episodes) ? detail.episodes : [];
  let idx = fxDramaEpisodeIndexForRecord(eps, rec);
  if (idx < 0) idx = 0;
  if (!eps[idx]) { toast('该剧暂无可播放剧集', 3200); return; }
  const start = rec && !rec.completed ? Math.max(0, Number(rec.positionSec) || 0) : 0;
  await fxDramaPlayEpisode(detail, idx, start);
}
async function fxDramaHandleClick(e) {
  const target = e.target && e.target.closest ? e.target : null;
  if (!target) return;
  const st = fxDramaState();
  const del = target.closest('[data-drama-watch-del]');
  if (del) {
    e.preventDefault();
    fxRemoveDramaWatch(del.dataset.dramaWatchDel || '');
    fxDramaRender();
    return;
  }
  const cont = target.closest('[data-drama-continue]');
  if (cont) {
    e.preventDefault();
    await fxDramaContinue(cont.dataset.dramaContinue || '');
    return;
  }
  const srcBtn = target.closest('[data-drama-source]');
  if (srcBtn) {
    e.preventDefault();
    await fxDramaSetSource(srcBtn.dataset.dramaSource || '');
    return;
  }
  const cat = target.closest('[data-drama-cat]');
  if (cat) {
    const next = cat.dataset.dramaCat || '';
    if (!next) return;
    if (!st.query && st.category === next) return;
    st.query = '';
    st.category = next;
    st.items = [];
    st.hasMore = false;
    st.page = 1;
    await fxDramaLoadList({ reset: true });
    window.scrollTo(0, 0);
    return;
  }
  if (target.closest('[data-drama-clear-search]')) {
    e.preventDefault();
    st.query = '';
    st.items = []; st.page = 1; st.hasMore = false;
    await fxDramaLoadList({ reset: true });
    return;
  }
  if (target.closest('[data-drama-more]')) {
    e.preventDefault();
    await fxDramaLoadList({ more: true });
    return;
  }
  if (target.closest('[data-drama-refresh]')) {
    e.preventDefault();
    await fxDramaLoadList({ reset: true });
    return;
  }
  if (target.closest('[data-drama-retry]')) {
    e.preventDefault();
    const routeId = fxDramaRouteId();
    if (routeId) await fxDramaLoadDetail(routeId, true);
    else { await fxDramaLoadCategories(true); await fxDramaLoadList({ reset: true }); }
    return;
  }
  const epPage = target.closest('[data-drama-ep-page]');
  if (epPage) {
    e.preventDefault();
    const p = Number(epPage.dataset.dramaEpPage);
    if (!Number.isFinite(p)) return;
    st.detailPage = Math.max(0, p);
    fxDramaRender();
    const panel = document.querySelector('.fx-drama-eps-panel');
    if (panel && typeof panel.scrollIntoView === 'function') { try { panel.scrollIntoView({ block: 'start', behavior: 'smooth' }); } catch (err) {} }
    return;
  }
  const play = target.closest('[data-drama-play-ep]');
  if (play) {
    e.preventDefault();
    const detail = st.detail;
    if (!detail) return;
    if (play.dataset.dramaLocked === '1') {
      toast(fxDramaLockedText(detail), 3800);
      return;
    }
    const idx = Number(play.dataset.dramaPlayEp);
    if (!Number.isFinite(idx)) return;
    let start = Number(play.dataset.dramaStartSec) || 0;
    if (play.dataset.dramaResume === '1') {
      const rec = fxDramaWatchRecord(detail.drama && detail.drama.id);
      if (rec && !rec.completed) start = Math.max(0, Number(rec.positionSec) || 0);
    }
    await fxDramaPlayEpisode(detail, idx, start);
  }
}
function fxDramaBind() {
  const box = document.getElementById('fx-drama-body');
  if (!box) return;
  const form = box.querySelector('#fx-drama-search');
  if (form) {
    form.onsubmit = async (ev) => {
      ev.preventDefault();
      const inp = box.querySelector('#fx-drama-q');
      const q = String((inp && inp.value) || '').trim();
      const st = fxDramaState();
      st.query = q;
      if (q) { st.items = []; st.page = 1; st.hasMore = false; }
      await fxDramaLoadList({ reset: true });
      if (!q) return;
      window.scrollTo(0, 0);
    };
  }
  box.onclick = (e) => {
    fxDramaHandleClick(e).catch((err) => toast('短剧操作失败：' + ((err && err.message) || err), 3400));
  };
}

// ================= VIP 解析与站点导航（集成 iodefog/VipVideo） =================
function fxVipRoute() { return location.hash === '#/vip'; }
const VIP_SEARCH_HIST_KEY = 'qqtv_vip_search_history';
const VIP_PLAY_HIST_KEY = 'qqtv_vip_play_history';
function fxVipReadStored(key, max) {
  try {
    const raw = typeof qqtvStorageGet === 'function' ? qqtvStorageGet(key) : (localStorage.getItem(key) || '');
    const arr = JSON.parse(raw || '[]');
    return Array.isArray(arr) ? arr.filter(Boolean).slice(0, max) : [];
  } catch (e) { return []; }
}
function fxVipWriteStored(key, val) {
  try {
    const raw = JSON.stringify(val || []);
    if (typeof qqtvStorageSet === 'function') qqtvStorageSet(key, raw);
    else localStorage.setItem(key, raw);
  } catch (e) {}
}
function fxVipNormTitle(s) {
  return String(s == null ? '' : s).toLowerCase().replace(/[\s《》【】\[\]()（）:：·.,，。!！?？\-_"'“”‘’]/g, '');
}
function fxVipAddSearchHist(q) {
  const val = String(q == null ? '' : q).trim();
  if (!val) return;
  const st = fxVipState();
  const list = [val, ...(st.searchHist || []).filter((x) => String(x).toLowerCase() !== val.toLowerCase())].slice(0, 12);
  st.searchHist = list;
  fxVipWriteStored(VIP_SEARCH_HIST_KEY, list);
}
function fxVipRemoveSearchHist(q) {
  const st = fxVipState();
  const val = String(q || '');
  st.searchHist = (st.searchHist || []).filter((x) => String(x) !== val);
  fxVipWriteStored(VIP_SEARCH_HIST_KEY, st.searchHist);
}
function fxVipClearSearchHist() {
  const st = fxVipState();
  st.searchHist = [];
  fxVipWriteStored(VIP_SEARCH_HIST_KEY, []);
}
function fxVipRecordPlay(entry) {
  const e = entry || {};
  const url = fxVipNormalizeUrl(e.targetUrl || '');
  if (!url) return;
  const st = fxVipState();
  const rec = {
    targetUrl: url, title: String(e.title || '').trim() || ('VIP 解析 · ' + fxVipHost(url)),
    poster: fxVipSafeHttpUrl(e.poster || ''),
    platform: e.platform || '', platformName: e.platformName || (e.platform ? fxVipPlatformName(e.platform) : ''),
    type: e.type || '', year: e.year || '', episodes: Number(e.episodes) || 0,
    lineName: e.lineName || '', lineIndex: Number(e.lineIndex) || 0, at: Date.now(),
  };
  const list = [rec, ...(st.playHist || []).filter((x) => x && x.targetUrl !== url)].slice(0, 24);
  st.playHist = list;
  fxVipWriteStored(VIP_PLAY_HIST_KEY, list);
}
function fxVipDeletePlayHist(idx) {
  const st = fxVipState();
  const i = Number(idx);
  if (!Number.isInteger(i) || i < 0 || i >= (st.playHist || []).length) return;
  st.playHist = st.playHist.slice(0, i).concat(st.playHist.slice(i + 1));
  fxVipWriteStored(VIP_PLAY_HIST_KEY, st.playHist);
}
function fxVipClearPlayHist() {
  const st = fxVipState();
  st.playHist = [];
  fxVipWriteStored(VIP_PLAY_HIST_KEY, []);
}
function fxVipPickBestResult(items, q) {
  const list = Array.isArray(items) ? items : [];
  const nq = fxVipNormTitle(q);
  if (!nq) return null;
  let best = null, bestScore = -1;
  list.forEach((r) => {
    if (!r || !r.url) return;
    const nt = fxVipNormTitle(r.title);
    if (!nt) return;
    let sc = 0;
    if (nt === nq) sc = 100;
    else if (nt.indexOf(nq) >= 0) sc = 60 - Math.min(20, nt.length - nq.length);
    else if (nq.indexOf(nt) >= 0) sc = 40 - Math.min(20, nq.length - nt.length);
    else return;
    if (Number(r.episodes) > 1) sc += 3;
    if (r.year) sc += 1;
    if (sc > bestScore) { bestScore = sc; best = r; }
  });
  return best;
}
function fxVipState() {
  if (!FX.vip) {
    FX.vip = {
      loading: false, loaded: false, error: '',
      config: null, draft: [],
      cat: 'all',
      query: '', platform: 'all', searched: false,
      searchLoading: false, searchError: '', searchItems: [], searchErrors: null, searchReq: 0,
      searchHist: fxVipReadStored(VIP_SEARCH_HIST_KEY, 12),
      playHist: fxVipReadStored(VIP_PLAY_HIST_KEY, 24).filter((x) => x && x.targetUrl),
      historyItems: [], historyLoading: false,
      hotItems: [], hotLoading: false,
      manualUrl: '',
      comparing: false, compareReq: 0, compare: null,
      saving: false, loadReq: 0,
      embed: null, autoBusy: '',
    };
  }
  return FX.vip;
}
function fxVipNormalizeUrl(raw) {
  let s = String(raw == null ? '' : raw).trim();
  if (!s) return '';
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(s)) s = 'https://' + s;
  try {
    const u = new URL(s);
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return '';
    if (!u.hostname) return '';
    return u.href;
  } catch (e) { return ''; }
}
function fxVipHost(raw) {
  try { return new URL(String(raw || '')).hostname.replace(/^www\./, ''); } catch (e) { return ''; }
}
function fxVipSafeHttpUrl(raw) {
  const s = String(raw == null ? '' : raw).trim();
  return /^https?:\/\//i.test(s) ? s : '';
}
function fxVipPlatformName(p) {
  return ({ tencent: '腾讯视频', iqiyi: '爱奇艺', youku: '优酷', mango: '芒果TV' })[p] || p || '平台';
}
function fxVipLinesHTML(draft) {
  const list = Array.isArray(draft) ? draft : [];
  if (!list.length) return '<div class="empty" style="padding:16px 0">暂无解析线路，请点击「添加线路」或「恢复默认」。</div>';
  return list.map((l, i) => `<div class="fx-vip-line-item" data-vip-line-row="${i}">
    <span class="fx-vip-line-no" aria-hidden="true">${i + 1}</span>
    <input class="input fx-vip-line-name" data-vip-line-name value="${esc(l.name || '')}" placeholder="线路名称" aria-label="第 ${i + 1} 条线路名称" maxlength="60">
    <input class="input fx-vip-line-url" data-vip-line-url value="${esc(l.url || '')}" placeholder="解析地址前缀，如 https://jx.example.com/?url=" aria-label="第 ${i + 1} 条线路地址" maxlength="500" spellcheck="false">
    <button type="button" class="btn small danger" data-fx-vip-del-line="${i}" aria-label="删除第 ${i + 1} 条线路">删除</button>
  </div>`).join('');
}
function fxVipSearchResultsHTML() {
  const st = fxVipState();
  if (st.searchLoading) return '<div class="loading" style="padding:20px 0"><span class="spinner"></span> 正在搜索 腾讯视频 / 爱奇艺 / 优酷…</div>';
  if (st.searchError) return `<div class="status-box bad">${esc(st.searchError)}</div>`;
  const items = Array.isArray(st.searchItems) ? st.searchItems : [];
  const errs = st.searchErrors || {};
  const errKeys = Object.keys(errs);
  const errLine = errKeys.length ? `<div class="fx-vip-search-errs">${errKeys.map((k) => `<span class="tag bad">${esc(fxVipPlatformName(k))}：${esc(errs[k])}</span>`).join(' ')}</div>` : '';
  if (!st.searched) return '<div class="fx-vip-hint">输入剧名搜索，点击任意结果将自动测试全部解析线路的速度与可用性，并播放最优线路。</div>';
  if (!items.length) return `${errLine}<div class="empty" style="padding:18px 0">没有找到与“${esc(st.query || '')}”相关的剧集</div>`;
  const cards = items.map((r, i) => {
    const poster = fxVipSafeHttpUrl(r.poster || '');
    const meta = [r.year, r.type, r.episodes ? ('共 ' + r.episodes + ' 集') : ''].filter(Boolean).join(' · ');
    const pcls = r.platform === 'iqiyi' ? 'hls' : (r.platform === 'youku' ? 'local' : 'mp4');
    return `<button type="button" class="fx-vip-result" data-fx-vip-result="${i}" aria-label="解析播放 ${esc(r.title || '')}">
      <span class="fx-vip-result-poster">${poster ? `<img src="${esc(poster)}" alt="" loading="lazy" referrerpolicy="no-referrer" data-hide-on-error="1">` : '<span class="fx-vip-poster-fb">VIP</span>'}<i class="fx-vip-result-play" aria-hidden="true">▶</i></span>
      <span class="fx-vip-result-info"><b>${esc(r.title || '')}</b><small>${esc(meta || fxVipHost(r.url))}</small><em class="tag ${pcls}">${esc(r.platformName || fxVipPlatformName(r.platform))}</em></span>
    </button>`;
  }).join('');
  return `${errLine}<div class="fx-vip-results">${cards}</div><p class="fx-inline-note">结果来自各平台公开搜索接口；点击后自动对比全部解析线路速度并播放最优。</p>`;
}
function fxVipCompareHTML() {
  const st = fxVipState();
  const c = st.compare;
  if (!c) return '';
  const target = c.target || {};
  const results = Array.isArray(c.results) ? c.results : [];
  const rows = results.map((r, i) => {
    const ok = !!(r && r.ok);
    const best = ok && c.bestLineIndex != null && Number(r.lineIndex) === Number(c.bestLineIndex);
    const modeLabel = r.mode === 'stream' ? (r.kind === 'hls' ? '直连 HLS' : '直连 MP4') : (ok ? '内嵌播放' : '');
    const speedBits = [];
    if (ok) {
      if (r.qualityLabel) speedBits.push('画质 ' + r.qualityLabel);
      speedBits.push('响应 ' + (Number(r.ttfbMs) || Number(r.ms) || 0) + ' ms');
      if (r.totalMs) speedBits.push('总计 ' + Number(r.totalMs) + ' ms');
      if (r.kbps) speedBits.push(Number(r.kbps) + ' kbps');
      if (r.bandwidthKbps) speedBits.push('档位 ' + Number(r.bandwidthKbps) + ' kbps');
    }
    return `<button type="button" class="fx-vip-cmp-row${best ? ' best' : ''}${ok ? '' : ' fail'}" data-fx-vip-cmp-line="${i}" ${ok ? '' : 'disabled'}>
      <span class="fx-vip-cmp-no">${i + 1}</span>
      <span class="fx-vip-cmp-main"><b>${esc((r && r.name) || ('线路 ' + (Number(r && r.lineIndex) + 1)))}${r.qualityLabel ? ` <span class="tag">${esc(r.qualityLabel)}</span>` : ''}${ok ? ` <span class="tag ok">${esc(modeLabel)}</span>` : ''}${best ? ' <span class="tag rec">最优 · 自动播放</span>' : ''}</b>
        <small>${ok ? esc(speedBits.join(' · ')) : esc((r && r.error) || '不可用')}</small></span>
      <span class="fx-vip-cmp-ms">${ok ? (Number(r.ms) || 0) + ' ms' : '不可用'}</span>
    </button>`;
  }).join('');
  const sub = [target.title || '', target.url ? fxVipHost(target.url) : '', c.loading ? '测速中…' : ''].filter(Boolean).join(' · ');
  return `<section class="panel fx-vip-panel fx-vip-cmp-panel">
    <div class="section-head fx-vip-head"><h2>线路画质与速度对比</h2><span class="sub">${esc(sub)}</span></div>
    ${c.loading ? '<div class="loading" style="padding:14px 0"><span class="spinner"></span> 正在并行测试各条解析线路的画质、速度与可用性…</div>' : ''}
    ${c.errors ? `<div class="status-box bad">${esc(c.errors)}</div>` : ''}
    ${rows ? `<div class="fx-vip-cmp-list">${rows}</div>` : ''}
    ${!c.loading && rows ? '<p class="fx-inline-note">按画质与速度综合排序：直连流优先更高分辨率（HLS 档位 / MP4 尺寸），同画质下按速度与码率；内嵌线路按解析页响应速度优先；已自动打开最优线路，也可点击其它可用线路重试。</p>' : ''}
  </section>`;
}
function fxVipMiniCardHTML(o) {
  o = o || {};
  const poster = fxVipSafeHttpUrl(o.poster || '');
  const meta = [o.year ? String(o.year) : '', o.sub || o.type || '', o.episodes ? '共 ' + Number(o.episodes) + ' 集' : ''].filter(Boolean).join(' · ');
  return `<button type="button" class="fx-vip-mini${o.mainClass ? ' ' + o.mainClass : ''}" ${o.attrs || ''} aria-label="${esc(o.aria || o.title || '')}">
    <span class="fx-vip-mini-poster">${poster ? `<img src="${esc(poster)}" alt="" loading="lazy" referrerpolicy="no-referrer" data-hide-on-error="1">` : '<span class="fx-vip-poster-fb">VIP</span>'}<i class="fx-vip-result-play" aria-hidden="true">▶</i></span>
    <span class="fx-vip-mini-info"><b>${esc(o.title || '')}</b><small>${esc(meta)}</small>${o.badge ? `<em class="tag ${o.badgeClass || ''}">${esc(o.badge)}</em>` : ''}</span>
  </button>`;
}
function fxVipHistorySectionHTML() {
  const st = fxVipState();
  const items = Array.isArray(st.historyItems) ? st.historyItems : [];
  if (!items.length && !st.historyLoading) return '';
  const cards = items.slice(0, 12).map((h) => fxVipMiniCardHTML({
    title: h.title || h.titleId || '', poster: h.poster || '',
    sub: h.episodeName || (h.completed ? '已看完' : (h.sourceLabel || '')),
    year: h.year ? String(h.year) : '',
    attrs: `data-fx-vip-auto-title="${esc(h.title || '')}"`,
    aria: '自动搜索并比较最优资源 ' + (h.title || ''),
    badge: '观看历史', badgeClass: 'ok',
  })).join('');
  const first = items[0] && items[0].title ? items[0].title : '';
  return `<section class="panel fx-vip-panel fx-vip-rec-panel">
    <div class="section-head fx-vip-head"><h2>根据观看历史优选</h2><span class="sub">来自首页观看历史 · 点击自动搜索并对比最优资源</span>
      ${first ? `<div class="fx-vip-line-actions"><button type="button" class="btn small primary" data-fx-vip-auto-title="${esc(first)}">自动播放最近观看</button></div>` : ''}
    </div>
    ${st.historyLoading && !items.length ? '<div class="loading" style="padding:12px 0"><span class="spinner"></span> 正在读取观看历史…</div>' : `<div class="fx-vip-mini-row">${cards}</div>`}
  </section>`;
}
function fxVipPlayHistSectionHTML() {
  const st = fxVipState();
  const items = (Array.isArray(st.playHist) ? st.playHist : []).filter((x) => x && x.targetUrl);
  if (!items.length) return '';
  const cards = items.slice(0, 12).map((p, i) => {
    const when = p.at ? fmtRel(new Date(p.at).toISOString()) : '';
    const sub = [p.lineName, when].filter(Boolean).join(' · ');
    const card = fxVipMiniCardHTML({
      title: p.title || '', poster: p.poster || '', sub,
      attrs: `data-fx-vip-replay="${i}"`, aria: '重新对比并播放 ' + (p.title || ''),
      badge: p.platformName || 'VIP', badgeClass: '',
    });
    return `<div class="fx-vip-playcard">${card}<button type="button" class="fx-vip-playcard-x" data-fx-vip-play-del="${i}" aria-label="移除播放历史 ${esc(p.title || '')}"><span class="ico-x" aria-hidden="true"></span></button></div>`;
  }).join('');
  return `<section class="panel fx-vip-panel fx-vip-rec-panel">
    <div class="section-head fx-vip-head"><h2>最近播放</h2><span class="sub">共 ${items.length} 条 VIP 播放记录 · 点击重新自动对比最优线路</span>
      <div class="fx-vip-line-actions"><button type="button" class="btn small" data-fx-vip-play-clear>清空记录</button></div>
    </div>
    <div class="fx-vip-mini-row">${cards}</div>
  </section>`;
}
function fxVipHotSectionHTML() {
  const st = fxVipState();
  const items = Array.isArray(st.hotItems) ? st.hotItems : [];
  const cards = items.slice(0, 12).map((h) => fxVipMiniCardHTML({
    title: h.title || '', poster: h.poster || '',
    year: h.year ? String(h.year) : '',
    sub: h.latestEpisode || h.typeName || '',
    attrs: `data-fx-vip-auto-title="${esc(h.title || '')}"`,
    aria: '搜索并比较热播资源 ' + (h.title || ''),
    badge: '热播', badgeClass: 'rec',
  })).join('');
  return `<section class="panel fx-vip-panel fx-vip-rec-panel">
    <div class="section-head fx-vip-head"><h2>推荐热播</h2><span class="sub">来自首页在线热播 · 点击自动搜索并对比最优资源</span></div>
    ${st.hotLoading && !items.length ? '<div class="loading" style="padding:12px 0"><span class="spinner"></span> 正在获取热播…</div>' : (cards ? `<div class="fx-vip-mini-row">${cards}</div>` : '<div class="empty" style="padding:14px 0">暂无热播数据</div>')}
  </section>`;
}
function fxVipPageHTML() {
  const st = fxVipState();
  const cfg = st.config || {};
  const platforms = Array.isArray(cfg.platforms) ? cfg.platforms : [];
  const draft = Array.isArray(st.draft) ? st.draft : [];
  const cats = Array.isArray(cfg.categories) ? cfg.categories : [];
  const activeCat = st.cat || 'all';
  const visible = platforms.filter((p) => p && fxVipSafeHttpUrl(p.url) && (activeCat === 'all' || p.category === activeCat));
  const catBtns = cats.map((c) => {
    const id = (c && c.id) || 'all';
    const active = activeCat === id;
    return `<button type="button" class="fx-chip${active ? ' active' : ''}" role="tab" aria-selected="${active}" data-fx-vip-cat="${esc(id)}">${esc(id === 'all' ? '全部' : ((c && c.name) || id))}</button>`;
  }).join('');
  const siteCards = visible.map((p) => {
    const host = fxVipHost(p.url);
    return `<a class="fx-vip-site" href="${esc(fxVipSafeHttpUrl(p.url))}" target="_blank" rel="noopener noreferrer" title="${esc(p.name || '')}">
      <span class="fx-vip-site-top"><b>${esc(p.name || '')}</b>${p.canvip === 1 ? '<span class="tag rec">VIP</span>' : ''}</span>
      <small>${esc(host)}</small>
    </a>`;
  }).join('');
  const platformTabs = [['all', '全部'], ['tencent', '腾讯视频'], ['iqiyi', '爱奇艺'], ['youku', '优酷']].map(([id, name]) =>
    `<button type="button" class="fx-chip${st.platform === id ? ' active' : ''}" role="tab" aria-selected="${st.platform === id}" data-fx-vip-platform="${id}">${name}</button>`).join('');
  const updated = cfg.updatedAt ? ' · 更新于 ' + esc(fmtRel(cfg.updatedAt)) : '';
  return `<section class="fx-vip-hero">
    <div class="fx-vip-kicker">VIP 解析 · 站点导航</div>
    <h1>VIP 解析</h1>
    <p>搜索剧集后自动对比各条解析线路的画质、速度与可用性，优先自动播放画质最高且速度最快的线路；支持腾讯视频、爱奇艺、优酷平台搜索，也可粘贴影片页链接或维护自有解析线路。</p>
  </section>
  <section class="panel fx-vip-panel fx-vip-search-panel">
    <div class="section-head fx-vip-head"><h2>搜索剧集自动解析</h2><span class="sub">搜索 → 画质与速度对比 → 自动播放最优</span></div>
    <form class="fx-vip-search-form" id="fx-vip-search-form" autocomplete="off" role="search">
      <div class="fx-vip-url-row">
        <input class="input" id="fx-vip-q" type="search" enterkeyhint="search" placeholder="输入剧名，例如：三体 / 狂飙 / 庆余年" value="${esc(st.query || '')}" aria-label="搜索剧集">
        <button type="submit" class="btn primary" id="fx-vip-search-btn" ${st.searchLoading ? 'disabled' : ''}>${st.searchLoading ? '搜索中…' : '搜索剧集'}</button>
      </div>
      <div class="fx-chips fx-vip-platforms" role="tablist" aria-label="搜索平台">${platformTabs}</div>
    </form>
    ${st.searchHist && st.searchHist.length ? `<div class="fx-vip-shist"><span class="fx-vip-shist-label">搜索历史</span>${st.searchHist.map((q) => `<span class="fx-vip-shist-item"><button type="button" class="fx-chip" data-fx-vip-shist-q="${esc(q)}">${esc(q)}</button><button type="button" class="fx-vip-shist-x" data-fx-vip-shist-del="${esc(q)}" aria-label="删除搜索历史 ${esc(q)}"><span class="ico-x" aria-hidden="true"></span></button></span>`).join('')}<button type="button" class="fx-vip-shist-clear" data-fx-vip-shist-clear>清空</button></div>` : ''}
    <div id="fx-vip-search-results" class="fx-vip-search-results">${fxVipSearchResultsHTML()}</div>
    <details class="fx-vip-paste">
      <summary>直接粘贴视频页面链接</summary>
      <div class="fx-vip-paste-row">
        <input class="input" id="fx-vip-url" type="url" inputmode="url" spellcheck="false" placeholder="https://v.qq.com/x/cover/… .html 或任意视频页面链接" value="${esc(st.manualUrl || '')}" aria-label="视频页面链接">
        <button type="button" class="btn" data-fx-vip-manual-go>对比速度并播放</button>
      </div>
      <p class="fx-inline-note">适用于芒果等暂不支持搜索的平台，或直接粘贴单集/直链地址；同样会自动对比全部线路并播放最优。</p>
    </details>
    <p class="fx-inline-note">仅做入口聚合与第三方解析地址拼接，不破解、不绕过鉴权、不托管影视资源；默认线路已清理为可用线路，第三方线路可能随时失效或带广告。</p>
  </section>
  <div id="fx-vip-compare">${fxVipCompareHTML()}</div>
  ${fxVipHistorySectionHTML()}
  ${fxVipPlayHistSectionHTML()}
  ${fxVipHotSectionHTML()}
  <section class="panel fx-vip-panel">
    <div class="section-head fx-vip-head"><h2>站点导航</h2><span class="sub">共 ${platforms.length} 个站点 · 来自 VipVideo 内置列表</span></div>
    <div class="fx-chips fx-vip-cats" role="tablist" aria-label="站点分类">${catBtns}</div>
    <div class="fx-vip-sites">${siteCards || '<div class="empty" style="padding:16px 0">该分类下暂无站点</div>'}</div>
  </section>
  <section class="panel fx-vip-panel">
    <div class="section-head fx-vip-head"><h2>解析线路</h2><span class="sub">${draft.length} 条 · ${cfg.custom ? '已自定义' : 'VipVideo 默认（已清理）'}${updated}</span>
      <div class="fx-vip-line-actions">
        <button type="button" class="btn small" data-fx-vip-add-line>+ 添加线路</button>
        <button type="button" class="btn small primary" data-fx-vip-save ${st.saving ? 'disabled' : ''}>${st.saving ? '保存中…' : '保存线路'}</button>
        <button type="button" class="btn small" data-fx-vip-reset>恢复默认</button>
      </div>
    </div>
    <div class="fx-vip-lines" id="fx-vip-lines">${fxVipLinesHTML(draft)}</div>
    <p class="fx-inline-note">解析地址前缀会与影片链接直接拼接（与 VipVideo 一致）。修改后请点击「保存线路」生效；默认线路已移除「原地址」与失效线路。</p>
  </section>
  <p class="fx-vip-foot">站点与内置解析线路来自 <a href="https://github.com/iodefog/VipVideo" target="_blank" rel="noopener noreferrer">iodefog/VipVideo</a>（MIT License）。</p>`;
}
function fxVipApplyConfig(cfg) {
  const st = fxVipState();
  st.config = cfg || { categories: [], platforms: [], lines: [] };
  st.draft = (Array.isArray(st.config.lines) ? st.config.lines : []).map((l) => ({ name: (l && l.name) || '', url: (l && l.url) || '' }));
}
function fxVipRenderBody() {
  if (!fxVipRoute()) return;
  const box = document.getElementById('fx-vip-body');
  if (!box) return;
  const st = fxVipState();
  if (!st.config) {
    if (st.error) {
      box.innerHTML = `<section class="panel fx-vip-state"><div class="status-box bad">${esc(st.error)}</div><div class="row-btns"><button type="button" class="btn primary" data-fx-vip-retry>重试</button><a class="btn" href="/#/">返回首页</a></div></section>`;
    } else {
      box.innerHTML = '<section class="panel fx-vip-state"><div class="loading"><span class="spinner"></span> 正在加载 VIP 解析配置…</div></section>';
    }
    return;
  }
  box.innerHTML = fxVipPageHTML();
}
async function fxVipLoad() {
  const st = fxVipState();
  const req = ++st.loadReq;
  st.loading = true; st.error = '';
  if (!st.config) fxVipRenderBody();
  const res = await api('/api/vip/config');
  if (!fxVipRoute() || req !== st.loadReq) return;
  st.loading = false;
  if (!res || res.error) {
    st.error = (res && res.error) || '读取 VIP 配置失败';
    if (!st.config) fxVipRenderBody();
    else toast('读取 VIP 配置失败：' + st.error, 3400);
    return;
  }
  st.loaded = true;
  fxVipApplyConfig(res.config);
  fxVipRenderBody();
}
async function fxVipLoadRecs() {
  const st = fxVipState();
  st.historyLoading = true; st.hotLoading = true;
  const dev = (typeof S !== 'undefined' && S && S.deviceId) ? S.deviceId : '';
  const [histRes, hotRes] = await Promise.all([
    api('/api/history?deviceId=' + encodeURIComponent(dev)).catch(() => null),
    api('/api/hot?deviceId=' + encodeURIComponent(dev) + '&limit=24').catch(() => null),
  ]);
  if (!fxVipRoute()) return;
  st.historyLoading = false; st.hotLoading = false;
  st.historyItems = ((histRes && histRes.items) || []).filter((h) => h && h.title).slice(0, 12);
  st.hotItems = ((hotRes && hotRes.items) || []).filter((h) => h && h.title).slice(0, 12);
  fxVipRenderBody();
}
function fxVipCollectDraft() {
  const st = fxVipState();
  const rows = document.querySelectorAll('#fx-vip-lines [data-vip-line-row]');
  if (rows && rows.length) {
    const out = [];
    rows.forEach((row) => {
      const nameEl = row.querySelector('[data-vip-line-name]');
      const urlEl = row.querySelector('[data-vip-line-url]');
      out.push({ name: String((nameEl && nameEl.value) || '').trim(), url: String((urlEl && urlEl.value) || '').trim() });
    });
    st.draft = out;
  }
  return st.draft;
}
function fxVipSyncInput(e) {
  const t = e && e.target;
  if (!t) return;
  const st = fxVipState();
  if (t.id === 'fx-vip-q') { st.query = String(t.value || ''); return; }
  if (t.id === 'fx-vip-url') { st.manualUrl = String(t.value || ''); return; }
  const ds = t.dataset || {};
  if (ds.vipLineName !== undefined || ds.vipLineUrl !== undefined) {
    const row = typeof t.closest === 'function' ? t.closest('[data-vip-line-row]') : null;
    const idx = row ? Number(row.dataset.vipLineRow) : -1;
    if (Number.isInteger(idx) && idx >= 0 && st.draft[idx]) {
      if (ds.vipLineName !== undefined) st.draft[idx].name = String(t.value || '');
      if (ds.vipLineUrl !== undefined) st.draft[idx].url = String(t.value || '');
    }
  }
}
async function fxVipSearch(qOverride) {
  const st = fxVipState();
  const inp = document.getElementById('fx-vip-q');
  const q = String(qOverride != null ? qOverride : ((inp && inp.value) || st.query || '')).trim();
  if (!q) { toast('请输入要搜索的剧名', 2600); return; }
  st.query = q;
  fxVipAddSearchHist(q);
  const seq = ++st.searchReq;
  st.searchLoading = true; st.searched = true; st.searchError = ''; st.searchItems = []; st.searchErrors = null;
  fxVipRenderBody();
  let res = null;
  try {
    res = await api('/api/vip/search?q=' + encodeURIComponent(q) + '&platform=' + encodeURIComponent(st.platform || 'all'));
  } catch (e) {
    res = { error: String((e && e.message) || e) };
  }
  if (seq !== st.searchReq || !fxVipRoute()) return;
  st.searchLoading = false;
  if (!res || res.error) { st.searchError = (res && res.error) || '搜索失败，请稍后重试'; fxVipRenderBody(); return; }
  st.searchItems = Array.isArray(res.results) ? res.results : [];
  st.searchErrors = res.errors || null;
  fxVipRenderBody();
}
async function fxVipCompareAndPlay(targetUrl, title, meta) {
  const st = fxVipState();
  const url = fxVipNormalizeUrl(targetUrl);
  if (!url) { toast('链接不合法，请检查后重试', 2800); return; }
  const seq = ++st.compareReq;
  const targetTitle = title || ('VIP 解析 · ' + fxVipHost(url));
  const targetMeta = (meta && typeof meta === 'object') ? meta : {};
  st.comparing = true;
  st.compare = { target: { url, title: targetTitle, meta: targetMeta }, loading: true, results: [], errors: '' };
  fxVipRenderBody();
  let res = null;
  try {
    res = await api('/api/vip/compare', { method: 'POST', body: { url, title: title || '' }, timeoutMs: 25000 });
  } catch (e) {
    res = { error: String((e && e.message) || e) };
  }
  if (seq !== st.compareReq || !fxVipRoute()) return;
  st.comparing = false;
  if (!res || res.error) {
    st.compare = { target: { url, title: targetTitle, meta: targetMeta }, loading: false, results: (res && res.results) || [], errors: (res && res.error) || '线路对比失败' };
    fxVipRenderBody();
    return;
  }
  const results = Array.isArray(res.results) ? res.results : [];
  st.compare = { target: { url, title: targetTitle, meta: targetMeta }, loading: false, results, bestLineIndex: res.bestLineIndex, errors: '' };
  fxVipRenderBody();
  const best = results.find((r) => r && r.ok && Number(r.lineIndex) === Number(res.bestLineIndex)) || results.find((r) => r && r.ok);
  if (!best) { toast('所有线路当前都不可用，请稍后重试或更换自定义线路', 3600); return; }
  fxVipPlayCompareLine(best);
}
function fxVipPlayCompareLine(r) {
  const st = fxVipState();
  if (!r || !r.ok) return;
  const c = st.compare || {};
  const target = c.target || {};
  const targetUrl = target.url || '';
  const title = target.title || ('VIP 解析 · ' + fxVipHost(targetUrl));
  const lineName = r.name || ('线路 ' + (Number(r.lineIndex) + 1));
  const meta = target.meta || {};
  fxVipRecordPlay({
    targetUrl, title, poster: meta.poster || target.poster || '',
    platform: meta.platform || target.platform || '', platformName: meta.platformName || target.platformName || '',
    type: meta.type || target.type || '', year: meta.year || target.year || '', episodes: meta.episodes || target.episodes || 0,
    lineName, lineIndex: r.lineIndex,
  });
  if (r.mode === 'stream' && r.playUrl) {
    const source = {
      id: 'vip:' + r.lineIndex, label: 'VIP解析 · ' + lineName, kind: r.kind === 'hls' ? 'hls' : 'mp4',
      episodes: [], vipTarget: targetUrl, vipLineIndex: r.lineIndex,
    };
    fxVipRenderBody();
    openPlayer({ titleId: '', titleName: title, source, playUrl: r.playUrl, startSec: 0, episodeIndex: -1, episodeName: '' });
    return;
  }
  if (r.parseUrl) {
    fxVipRenderBody();
    fxVipOpenEmbed({ title, parseUrl: r.parseUrl, lineName, lineIndex: r.lineIndex, results: c.results || [], targetUrl });
    return;
  }
  toast('该线路未返回可播放地址', 2800);
}
async function fxVipAutoPlayByTitle(title) {
  const st = fxVipState();
  const q = String(title || '').trim();
  if (!q) return;
  if (st.autoBusy) { toast('正在自动优选：' + st.autoBusy, 1800); return; }
  st.autoBusy = q;
  try {
    st.query = q;
    fxVipAddSearchHist(q);
    const seq = ++st.searchReq;
    st.searchLoading = true; st.searched = true; st.searchError = ''; st.searchItems = []; st.searchErrors = null;
    st.comparing = false; st.compare = null; st.compareReq++;
    fxVipRenderBody();
    let res = null;
    try {
      res = await api('/api/vip/search?q=' + encodeURIComponent(q) + '&platform=all');
    } catch (e) {
      res = { error: String((e && e.message) || e) };
    }
    if (seq !== st.searchReq || !fxVipRoute()) return;
    st.searchLoading = false;
    if (!res || res.error) { st.searchError = (res && res.error) || '搜索失败，请稍后重试'; fxVipRenderBody(); return; }
    const items = Array.isArray(res.results) ? res.results : [];
    st.searchItems = items; st.searchErrors = res.errors || null;
    fxVipRenderBody();
    const best = fxVipPickBestResult(items, q);
    if (!best) { toast('未找到与“' + q + '”匹配的 VIP 剧集，请手动确认或粘贴链接', 3400); return; }
    toast('已自动匹配：' + (best.title || q) + ' · ' + (best.platformName || fxVipPlatformName(best.platform)) + '，正在对比最优资源…', 2600);
    await fxVipCompareAndPlay(best.url, best.title || q, best);
  } finally {
    if (st.autoBusy === q) st.autoBusy = '';
  }
}
function fxVipOpenEmbed(o) {
  fxVipCloseEmbed();
  const st = fxVipState();
  st.embed = { title: o.title || 'VIP 解析', parseUrl: o.parseUrl || '', lineName: o.lineName || '', lineIndex: o.lineIndex, results: o.results || [], targetUrl: o.targetUrl || '' };
  if (!st.embed.parseUrl) { toast('解析地址为空', 2400); return; }
  const overlay = document.createElement('div');
  overlay.id = 'fx-vip-embed';
  overlay.className = 'fx-vip-embed';
  const okLines = (st.embed.results || []).filter((r) => r && r.ok);
  const tools = okLines.map((r) => {
    const active = Number(r.lineIndex) === Number(st.embed.lineIndex);
    return `<button type="button" class="fx-vip-embed-line${active ? ' active' : ''}" data-fx-vip-embed-line="${Number(r.lineIndex)}" aria-pressed="${active}">${esc(r.name || ('线路 ' + (Number(r.lineIndex) + 1)))}${r.ms ? ' · ' + esc(String(r.ms)) + 'ms' : ''}</button>`;
  }).join('');
  overlay.innerHTML = `<div class="fx-vip-embed-bar">
      <button type="button" class="fx-vip-embed-close" data-fx-vip-embed-close aria-label="返回 VIP 解析">‹ 返回</button>
      <div class="fx-vip-embed-title"><strong>${esc(st.embed.title)}</strong><span id="fx-vip-embed-sub">${esc(st.embed.lineName)}${okLines.length > 1 ? ' · 已自动优选最高画质最快线路' : ''}</span></div>
      <div class="fx-vip-embed-tools">${tools}<button type="button" class="fx-vip-embed-btn" data-fx-vip-embed-ext>浏览器打开</button><button type="button" class="fx-vip-embed-btn" data-fx-vip-embed-fs>全屏</button></div>
    </div>
    <iframe class="fx-vip-embed-frame" id="fx-vip-embed-frame" src="${esc(st.embed.parseUrl)}" title="${esc(st.embed.title + ' · ' + st.embed.lineName)}" allow="autoplay; fullscreen; encrypted-media; picture-in-picture" allowfullscreen referrerpolicy="no-referrer-when-downgrade"></iframe>`;
  document.body.appendChild(overlay);
  overlay.addEventListener('click', (e) => {
    const t = e.target;
    if (!t || typeof t.closest !== 'function') return;
    if (t.closest('[data-fx-vip-embed-close]')) { fxVipCloseEmbed(); return; }
    const lb = t.closest('[data-fx-vip-embed-line]');
    if (lb) {
      const idx = Number(lb.dataset.fxVipEmbedLine);
      const r = (st.embed.results || []).find((x) => x && x.ok && Number(x.lineIndex) === idx);
      if (r && r.parseUrl && r.parseUrl !== st.embed.parseUrl) fxVipSwitchEmbed(r);
      return;
    }
    if (t.closest('[data-fx-vip-embed-ext]')) {
      try { window.open(st.embed.parseUrl, '_blank', 'noopener'); } catch (err) {}
      return;
    }
    if (t.closest('[data-fx-vip-embed-fs]')) fxVipToggleEmbedFs(overlay);
  });
  if (!FX._vipEmbedKey && typeof document.addEventListener === 'function') {
    FX._vipEmbedKey = true;
    document.addEventListener('keydown', (e) => {
      if (!e || e.key !== 'Escape' || !FX.vip || !FX.vip.embed) return;
      if (document.fullscreenElement || document.webkitFullscreenElement) return;
      if (e.preventDefault) e.preventDefault();
      fxVipCloseEmbed();
    });
  }
}
function fxVipSwitchEmbed(r) {
  const st = fxVipState();
  if (!st.embed || !r || !r.parseUrl) return;
  st.embed.parseUrl = r.parseUrl;
  st.embed.lineIndex = r.lineIndex;
  st.embed.lineName = r.name || st.embed.lineName;
  const frame = document.getElementById('fx-vip-embed-frame');
  if (frame) frame.src = st.embed.parseUrl;
  const sub = document.getElementById('fx-vip-embed-sub');
  if (sub) sub.textContent = st.embed.lineName + ' · 手动切换';
  const overlay = document.getElementById('fx-vip-embed');
  if (overlay && overlay.querySelectorAll) {
    overlay.querySelectorAll('[data-fx-vip-embed-line]').forEach((b) => {
      const on = Number(b.dataset.fxVipEmbedLine) === Number(st.embed.lineIndex);
      b.classList.toggle('active', on);
      b.setAttribute('aria-pressed', String(on));
    });
  }
}
function fxVipCloseEmbed() {
  const overlay = document.getElementById('fx-vip-embed');
  if (overlay && overlay.remove) overlay.remove();
  try {
    const fsEl = document.fullscreenElement || document.webkitFullscreenElement;
    if (fsEl && overlay && (fsEl === overlay || (overlay.contains && overlay.contains(fsEl)))) {
      const ex = document.exitFullscreen || document.webkitExitFullscreen;
      if (ex) { const p = ex.call(document); if (p && p.catch) p.catch(() => {}); }
    }
  } catch (e) {}
  if (FX.vip) FX.vip.embed = null;
}
function fxVipToggleEmbedFs(overlay) {
  if (!overlay) return;
  const fsEl = document.fullscreenElement || document.webkitFullscreenElement;
  if (fsEl) {
    const ex = document.exitFullscreen || document.webkitExitFullscreen;
    if (ex) { try { const p = ex.call(document); if (p && p.catch) p.catch(() => {}); } catch (e) {} }
    return;
  }
  const req = overlay.requestFullscreen || overlay.webkitRequestFullscreen;
  if (req) {
    try { const p = req.call(overlay); if (p && p.catch) p.catch(() => toast('当前浏览器不支持全屏', 2200)); } catch (e) { toast('当前浏览器不支持全屏', 2200); }
  } else {
    toast('当前浏览器不支持全屏', 2200);
  }
}
async function fxVipSaveLines() {
  const st = fxVipState();
  if (st.saving) return;
  const draft = fxVipCollectDraft().map((l) => ({ name: String(l.name || '').trim(), url: String(l.url || '').trim() }));
  if (!draft.length) { toast('至少保留一条解析线路', 2800); return; }
  const platforms = (st.config && Array.isArray(st.config.platforms)) ? st.config.platforms : [];
  st.saving = true;
  fxVipRenderBody();
  const res = await api('/api/vip/config', { method: 'POST', body: { platforms, lines: draft } });
  if (!fxVipRoute()) return;
  st.saving = false;
  if (!res || res.error) {
    toast('保存失败：' + ((res && res.error) || '未知错误'), 3600);
    fxVipRenderBody();
    return;
  }
  fxVipApplyConfig(res.config);
  fxVipRenderBody();
  toast('已保存解析线路', 2000);
}
async function fxVipHandleClick(e) {
  const target = e.target && typeof e.target.closest === 'function' ? e.target : null;
  if (!target) return;
  const st = fxVipState();
  if (target.closest('[data-fx-vip-retry]')) { e.preventDefault(); await fxVipLoad(); return; }
  const shQ = target.closest('[data-fx-vip-shist-q]');
  if (shQ) { e.preventDefault(); await fxVipSearch(shQ.dataset.fxVipShistQ || ''); return; }
  const shDel = target.closest('[data-fx-vip-shist-del]');
  if (shDel) { e.preventDefault(); fxVipRemoveSearchHist(shDel.dataset.fxVipShistDel || ''); fxVipRenderBody(); return; }
  if (target.closest('[data-fx-vip-shist-clear]')) { e.preventDefault(); fxVipClearSearchHist(); fxVipRenderBody(); return; }
  const autoBtn = target.closest('[data-fx-vip-auto-title]');
  if (autoBtn) { e.preventDefault(); await fxVipAutoPlayByTitle(autoBtn.dataset.fxVipAutoTitle || ''); return; }
  const replayBtn = target.closest('[data-fx-vip-replay]');
  if (replayBtn) {
    e.preventDefault();
    const idx = Number(replayBtn.dataset.fxVipReplay);
    const rec = (st.playHist || [])[idx];
    if (rec && rec.targetUrl) await fxVipCompareAndPlay(rec.targetUrl, rec.title || '', rec);
    return;
  }
  const playDel = target.closest('[data-fx-vip-play-del]');
  if (playDel) { e.preventDefault(); fxVipDeletePlayHist(Number(playDel.dataset.fxVipPlayDel)); fxVipRenderBody(); return; }
  if (target.closest('[data-fx-vip-play-clear]')) { e.preventDefault(); fxVipClearPlayHist(); fxVipRenderBody(); return; }
  const platformBtn = target.closest('[data-fx-vip-platform]');
  if (platformBtn) {
    e.preventDefault();
    st.platform = platformBtn.dataset.fxVipPlatform || 'all';
    if (st.query.trim() && st.searched) { await fxVipSearch(st.query); } else { fxVipRenderBody(); }
    return;
  }
  const resultBtn = target.closest('[data-fx-vip-result]');
  if (resultBtn) {
    e.preventDefault();
    const idx = Number(resultBtn.dataset.fxVipResult);
    const item = (st.searchItems || [])[idx];
    if (item && item.url) await fxVipCompareAndPlay(item.url, item.title || '', item);
    return;
  }
  if (target.closest('[data-fx-vip-manual-go]')) {
    e.preventDefault();
    const inp = document.getElementById('fx-vip-url');
    const raw = (inp && inp.value) || st.manualUrl || '';
    const url = fxVipNormalizeUrl(raw);
    if (!url) { toast('请填写合法的视频页面链接（http/https）', 2800); return; }
    await fxVipCompareAndPlay(url, 'VIP 解析 · ' + fxVipHost(url), { platformName: fxVipHost(url), poster: '' });
    return;
  }
  const cmpBtn = target.closest('[data-fx-vip-cmp-line]');
  if (cmpBtn) {
    e.preventDefault();
    const c = st.compare || {};
    const r = (c.results || [])[Number(cmpBtn.dataset.fxVipCmpLine)];
    if (r && r.ok) fxVipPlayCompareLine(r);
    return;
  }
  const catBtn = target.closest('[data-fx-vip-cat]');
  if (catBtn) { e.preventDefault(); st.cat = catBtn.dataset.fxVipCat || 'all'; fxVipRenderBody(); return; }
  if (target.closest('[data-fx-vip-add-line]')) {
    e.preventDefault();
    fxVipCollectDraft();
    st.draft.push({ name: '', url: '' });
    fxVipRenderBody();
    const rows = document.querySelectorAll('#fx-vip-lines [data-vip-line-row]');
    const lastRow = rows && rows[rows.length - 1];
    const nameInput = lastRow && lastRow.querySelector('[data-vip-line-name]');
    if (nameInput && typeof nameInput.focus === 'function') { try { nameInput.focus(); } catch (err) {} }
    return;
  }
  const delBtn = target.closest('[data-fx-vip-del-line]');
  if (delBtn) {
    e.preventDefault();
    fxVipCollectDraft();
    const idx = Number(delBtn.dataset.fxVipDelLine);
    if (Number.isInteger(idx) && idx >= 0 && idx < st.draft.length) {
      st.draft.splice(idx, 1);
      fxVipRenderBody();
    }
    return;
  }
  if (target.closest('[data-fx-vip-save]')) { e.preventDefault(); await fxVipSaveLines(); return; }
  if (target.closest('[data-fx-vip-reset]')) {
    e.preventDefault();
    const ok = typeof confirm !== 'function' || confirm('恢复内置清理后的默认解析线路？自定义线路将被覆盖。');
    if (!ok) return;
    const res = await api('/api/vip/config/reset', { method: 'POST', body: {} });
    if (!fxVipRoute()) return;
    if (!res || res.error) { toast('恢复默认失败：' + ((res && res.error) || '未知错误'), 3600); return; }
    fxVipApplyConfig(res.config);
    fxVipRenderBody();
    toast('已恢复默认配置', 2000);
  }
}
async function fxVipShow() {
  if (typeof closePlayerIfOpen === 'function') closePlayerIfOpen();
  if (typeof hideSug === 'function') hideSug();
  if (!fxFeatureOn('vip')) { fxFeatureOffPage('vip', 'VIP 解析与导航'); return; }
  window.scrollTo(0, 0);
  const st = fxVipState();
  st.searchReq = (st.searchReq || 0) + 1;
  st.compareReq = (st.compareReq || 0) + 1;
  st.searchLoading = false;
  st.comparing = false;
  st.compare = null;
  st.autoBusy = '';
  fxVipCloseEmbed();
  appEl.innerHTML = headerHTML('vip') + `<main class="wrap fx-vip-page"><div id="fx-vip-body"><section class="panel fx-vip-state"><div class="loading"><span class="spinner"></span> 正在加载 VIP 解析配置…</div></section></div></main>`;
  const box = document.getElementById('fx-vip-body');
  if (box) {
    box.onclick = (e) => { fxVipHandleClick(e).catch((err) => toast('VIP 操作失败：' + ((err && err.message) || err), 3400)); };
    box.onsubmit = (e) => {
      if (e && e.preventDefault) e.preventDefault();
      const t = e && e.target;
      if (t && t.id === 'fx-vip-search-form') {
        fxVipSearch().catch((err) => {
          const s = fxVipState();
          s.searchLoading = false;
          toast('搜索失败：' + ((err && err.message) || err), 3400);
          fxVipRenderBody();
        });
      }
    };
    box.oninput = (e) => fxVipSyncInput(e);
    box.onchange = (e) => fxVipSyncInput(e);
  }
  await Promise.all([fxVipLoad(), fxVipLoadRecs()]);
}

// ================= INSTALL OVERRIDES & BOOT =================
window.headerHTML = fxHeaderHTMLWrap;
window.fxOpenAIRecModal = fxOpenAIRecModal;
window.fxShowAIInsight = fxShowAIInsight;
window.fxLoadFeatures = fxLoadFeatures;
window.runSearch = fxRunSearch;
window.renderSearchPage = fxRenderSearchPage;
window.renderHomeExtras = fxRenderHomeExtras;
window.renderDetail = fxRenderDetailWrap;
window.openPlayer = fxOpenPlayerWrap;
window.renderAdmin = fxRenderAdmin;
window.bindAdmin = fxBindAdmin;
window.showLoginOverlay = showLoginOverlay;
window.showLive = showLive;
window.showDrama = fxDramaShow;
window.showVip = fxVipShow;
window.showQuark = showQuark;
window.showFavorites = showFavorites;
window.showFollows = showFollows;
window.showMonitor = showMonitor;
window.showTV = showTV;
window.fxCloseModal = fxCloseModal;
window.fxOpenContextMenuFor = fxCtxOpenFor;
window.fxCtxBuildMenu = fxCtxBuildMenu;
window.fxCtxCloseMenu = fxCtxCloseMenu;

window.addEventListener('hashchange', fxAfterRoute);
window.addEventListener('pagehide', () => {
  FX.tvActive = false;
  fxStopLivePlayback();
  fxMonitorStop();
  ['liveLoadRequest', 'liveGuideRequest', 'liveProbeRequest', 'livePrefsRequest', 'liveEpgRequest'].forEach((key) => { FX[key] = (FX[key] || 0) + 1; });
  FX.liveProbeBusy = false;
  FX.livePrefsLoading = false;
  FX.liveGuide = null;
});

fxCtxInit();
fxPwaInit();
fxSetAuthBlocked(true);
fxBootAuth('boot');


// ================= 全局搜索命令栏（⌘K / Ctrl+K）=================
// 借鉴 Velan / 小幕 的全局命令栏：一处入口搜片库 / 在线库，回车直达搜索。
(function () {
  function fxCmdPaletteHTML() {
    return `<div id="fx-cmd" class="fx-cmd" hidden>
      <div class="fx-cmd-mask" data-fx-cmd-close></div>
      <div class="fx-cmd-panel" role="dialog" aria-modal="true" aria-label="全局搜索">
        <div class="fx-cmd-head"><input class="input fx-cmd-q" id="fx-cmd-q" type="search" placeholder="搜索片名 / 拼音 / 首字母，回车直达…" autocomplete="off" enterkeyhint="search"></div>
        <div class="fx-cmd-hint">回车搜索 · Esc 关闭 · ↑↓ 浏览建议</div>
        <div class="fx-cmd-body" id="fx-cmd-body"></div>
      </div>
    </div>`;
  }
  let init = false, open = false;
  function ensure() {
    if (init) return;
    init = true;
    const host = document.createElement('div');
    host.innerHTML = fxCmdPaletteHTML();
    document.body.appendChild(host.firstChild);
    const el = document.getElementById('fx-cmd');
    const q = document.getElementById('fx-cmd-q');
    const body = document.getElementById('fx-cmd-body');
    const close = () => { el.hidden = true; open = false; };
    el.querySelector('[data-fx-cmd-close]').addEventListener('click', close);
    q.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') { close(); return; }
      if (e.key === 'Enter') {
        e.preventDefault();
        const v = String(q.value || '').trim();
        if (v) { close(); if (typeof goSearch === 'function') goSearch(v); }
        return;
      }
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { return; }
      // 输入时拉取建议
      clearTimeout(q._t);
      q._t = setTimeout(async () => {
        const v = String(q.value || '').trim();
        if (!v) { body.innerHTML = ''; return; }
        const res = await api('/api/search/suggest?q=' + encodeURIComponent(v));
        const items = res && Array.isArray(res.items) ? res.items : [];
        if (items.length) {
          body.innerHTML = items.slice(0, 8).map((it) => `<div class="fx-cmd-item" data-fx-cmd-id="${esc(it.titleId || '')}" data-fx-cmd-open="${esc(it.title || '')}">${esc(it.title || it.titleId || '')}${it.year ? ' <span style="opacity:.6">' + esc(it.year) + '</span>' : ''}</div>`).join('');
        } else {
          body.innerHTML = '<div class="fx-cmd-empty">无匹配建议，回车直接搜索</div>';
        }
      }, 200);
    });
    body.addEventListener('click', (e) => {
      const it = e.target.closest('[data-fx-cmd-open]');
      if (!it) return;
      const id = it.getAttribute('data-fx-cmd-id');
      const v = it.getAttribute('data-fx-cmd-open');
      close();
      if (id) {
        try { location.hash = '#/t/' + encodeURIComponent(id); } catch (err) { if (typeof goSearch === 'function') goSearch(v); }
      } else if (typeof goSearch === 'function') {
        goSearch(v);
      }
    });
  }
  function toggle() {
    ensure();
    const el = document.getElementById('fx-cmd');
    const q = document.getElementById('fx-cmd-q');
    if (el.hidden) { el.hidden = false; open = true; setTimeout(() => q.focus(), 30); }
    else { el.hidden = true; open = false; }
  }
  document.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && String(e.key || '').toLowerCase() === 'k') {
      // 输入框聚焦时让出默认行为，仅全局唤起。
      const ae = document.activeElement;
      if (ae && (ae.isContentEditable || (ae.closest && ae.closest('input, textarea, select')))) return;
      e.preventDefault();
      toggle();
    }
  });
})();
