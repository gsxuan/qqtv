// QQTV 画质增强（锐化）：用 WebGL 对 <video> 做实时锐化后处理（FSR 思路）。
// 独立、可开关、低侵入：默认关闭，仅在「画质增强」开关打开且浏览器支持 WebGL 时生效。
// 通过叠加一个透明的锐化 canvas 显示层实现，不影响原生 video 控件、字幕与弹幕层。
(function () {
  if (typeof window === 'undefined') return;
  var SHARP_KEY = 'qqtv_sharpen';

  function featureOn() {
    try {
      var f = window.FX && window.FX.features;
      if (f && typeof f === 'object' && 'sharpen' in f) return !!f.sharpen;
      return window.qqtvStorageGet && window.qqtvStorageGet(SHARP_KEY) === '1';
    } catch (e) { return false; }
  }
  function setOn(v) {
    try {
      if (window.qqtvStorageSet) window.qqtvStorageSet(SHARP_KEY, v ? '1' : '0');
    } catch (e) {}
  }
  function webglOK() {
    try {
      var c = document.createElement('canvas');
      return !!(c.getContext('webgl') || c.getContext('experimental-webgl'));
    } catch (e) { return false; }
  }

  var VERT = 'attribute vec2 a;varying vec2 vUv;void main(){vUv=a*0.5+0.5;gl_Position=vec4(a,0.,1.);}';
  var FRAG = [
    'precision mediump float;',
    'varying vec2 vUv;',
    'uniform sampler2D tex;',
    'uniform vec2 res;',
    'uniform float strength;',
    'void main(){',
    '  vec2 one = 1.0 / res;',
    '  vec4 c = texture2D(tex, vUv);',
    '  vec4 l = texture2D(tex, vUv - vec2(one.x, 0.0));',
    '  vec4 r = texture2D(tex, vUv + vec2(one.x, 0.0));',
    '  vec4 u = texture2D(tex, vUv - vec2(0.0, one.y));',
    '  vec4 d = texture2D(tex, vUv + vec2(0.0, one.y));',
    '  float s = strength;',
    '  vec3 sharp = c.rgb + s * (4.0 * c.rgb - l.rgb - r.rgb - u.rgb - d.rgb);',
    '  gl_FragColor = vec4(clamp(sharp, 0.0, 1.0), c.a);',
    '}'
  ].join('\n');

  function init(gl) {
    var prog = gl.createProgram();
    function sh(type, src) {
      var s = gl.createShader(type);
      gl.shaderSource(s, src); gl.compileShader(s);
      gl.attachShader(prog, s);
    }
    sh(gl.VERTEX_SHADER, VERT);
    sh(gl.FRAGMENT_SHADER, FRAG);
    gl.linkProgram(prog);
    gl.useProgram(prog);
    var buf = gl.createBuffer();
    gl.bindBuffer(gl.ARRAY_BUFFER, buf);
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
    var loc = gl.getAttribLocation(prog, 'a');
    gl.enableVertexAttribArray(loc);
    gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);
    var tex = gl.createTexture();
    gl.bindTexture(gl.TEXTURE_2D, tex);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
    return {
      prog: prog, tex: tex,
      uRes: gl.getUniformLocation(prog, 'res'),
      uStr: gl.getUniformLocation(prog, 'strength')
    };
  }

  var raf = 0, gl = null, res = null, overlay = null;

  function render(video) {
    if (!gl || !video || video.readyState < 2) return;
    var vw = video.videoWidth, vh = video.videoHeight;
    if (!vw || !vh) return;
    var rect = video.getBoundingClientRect();
    if (!rect.width || !rect.height) return;
    if (overlay && (overlay.width !== rect.width || overlay.height !== rect.height)) {
      overlay.width = rect.width; overlay.height = rect.height;
    }
    if (!overlay) {
      overlay = document.createElement('canvas');
      overlay.width = rect.width; overlay.height = rect.height;
      overlay.style.cssText = 'position:absolute;inset:0;width:100%;height:100%;pointer-events:none;z-index:5;';
      gl = overlay.getContext('webgl') || overlay.getContext('experimental-webgl');
      if (!gl) { overlay = null; return; }
      res = init(gl);
    }
    gl.viewport(0, 0, overlay.width, overlay.height);
    gl.useProgram(res.prog);
    gl.bindTexture(gl.TEXTURE_2D, res.tex);
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, video);
    gl.uniform2f(res.uRes, vw, vh);
    gl.uniform1f(res.uStr, 0.35);
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
  }

  function loop(video) {
    var tick = function () {
      if (video !== (window.P && window.P.video) || !featureOn()) { stop(); return; }
      render(video);
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
  }

  function stop() {
    if (raf) { cancelAnimationFrame(raf); raf = 0; }
    if (overlay && overlay.parentNode) overlay.parentNode.removeChild(overlay);
    overlay = null; gl = null; res = null;
  }

  function attach(video) {
    if (!featureOn() || !webglOK()) return;
    if (!video || !video.parentNode) return;
    // 将 overlay 挂到 video 的父容器（绝对定位在 video 之上）。
    if (getComputedStyle(video.parentNode).position === 'static') {
      video.parentNode.style.position = 'relative';
    }
    loop(video);
  }

  // 暴露给 features.js 调用的钩子。
  window.QQTVSharpen = {
    enabled: featureOn,
    toggle: function (v) {
      setOn(v);
      if (v) {
        var vv = window.P && window.P.video;
        if (vv) attach(vv);
      } else {
        stop();
      }
    },
    attach: attach,
    stop: stop
  };
})();
