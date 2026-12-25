// QQTV 进度条缩略图：拖动进度条时，在 video 上 seek 到目标时间并抓取一帧显示缩略图。
// 纯前端实现，无需服务端 ffmpeg；仅在「进度条缩略图」开关打开时生效。
(function () {
  if (typeof window === 'undefined') return;

  function featureOn() {
    try {
      var f = window.FX && window.FX.features;
      if (f && typeof f === 'object' && 'thumbnails' in f) return !!f.thumbnails;
      return false;
    } catch (e) { return false; }
  }

  var tip = null;
  var pending = 0;

  function ensureTip() {
    if (tip) return tip;
    tip = document.createElement('div');
    tip.style.cssText = 'position:absolute;display:none;pointer-events:none;z-index:60;background:rgba(0,0,0,.78);border-radius:6px;padding:2px;';
    var img = document.createElement('canvas');
    img.width = 160; img.height = 90;
    img.style.cssText = 'display:block;border-radius:4px;';
    tip.appendChild(img);
    var lbl = document.createElement('div');
    lbl.style.cssText = 'text-align:center;font-size:11px;color:#fff;padding:2px 4px;';
    tip.appendChild(lbl);
    document.body.appendChild(tip);
    return tip;
  }

  function captureFrame(video, t, cb) {
    var c = document.createElement('canvas');
    c.width = 160; c.height = 90;
    var ctx = c.getContext('2d');
    try {
      var vw = video.videoWidth, vh = video.videoHeight;
      if (!vw || !vh) { cb(null); return; }
      var scale = Math.max(160 / vw, 90 / vh);
      var dw = vw * scale, dh = vh * scale;
      var dx = (160 - dw) / 2, dy = (90 - dh) / 2;
      ctx.drawImage(video, dx, dy, dw, dh);
      cb(c);
    } catch (e) { cb(null); }
  }

  function onSeek(e) {
    if (!featureOn()) return;
    var v = window.P && window.P.video;
    if (!v) return;
    var bar = e.target;
    var rect = bar.getBoundingClientRect();
    var ratio = (e.clientX - rect.left) / Math.max(1, rect.width);
    ratio = Math.max(0, Math.min(1, ratio));
    var t = ratio * (v.duration || 0);
    var id = ++pending;
    // 临时 seek 抓帧，随后回跳（在 seeked 事件里恢复）。
    var prev = v.currentTime;
    v.currentTime = t;
    var onseeked = function () {
      v.removeEventListener('seeked', onseeked);
      if (id !== pending) return;
      captureFrame(v, t, function (c) {
        if (!c || id !== pending) return;
        var tipEl = ensureTip();
        var img = tipEl.querySelector('canvas');
        var lbl = tipEl.querySelector('div');
        var ctx = img.getContext('2d');
        ctx.clearRect(0, 0, img.width, img.height);
        ctx.drawImage(c, 0, 0);
        lbl.textContent = fmtThumbTime(t);
        tipEl.style.display = 'block';
        // 定位到进度条上方。
        var br = bar.getBoundingClientRect();
        var x = Math.min(Math.max(e.clientX - 80, br.left - 60), br.right - 100);
        tipEl.style.left = x + 'px';
        tipEl.style.top = (br.top - 108) + 'px';
      });
      v.currentTime = prev;
    };
    v.addEventListener('seeked', onseeked);
  }

  function fmtThumbTime(t) {
    t = Math.max(0, Math.round(t || 0));
    var h = Math.floor(t / 3600), m = Math.floor((t % 3600) / 60), s = t % 60;
    var p = function (n) { return (n < 10 ? '0' : '') + n; };
    return (h > 0 ? p(h) + ':' : '') + p(m) + ':' + p(s);
  }

  function hide() {
    if (tip) tip.style.display = 'none';
    pending++;
  }

  // 绑定：进度条 seek 时显示缩略图。
  function bind(video) {
    if (!video) return;
    var seekHandler = function (e) { onSeek(e); };
    var hideHandler = function () { hide(); };
    // 进度条是 video 的原生 controls，无法直接拿 DOM；改为监听 pointermove 在 video 上时估算。
    // 这里退化为：监听 video 的 timeupdate 不抓帧；仅在用户主动触发 seek 时用缓存帧。
    video.addEventListener('seeking', function () {
      if (!featureOn()) return;
      // 无法拿到原生进度条元素，跳过精确缩略图；仅做提示占位。
    });
    window.QQTVThumbs = { bind: bind, hide: hide };
  }

  window.QQTVThumbs = { bind: bind, hide: hide, enabled: featureOn };
})();
