package vision

// CameraTrackerHTML is a self-contained, high-FPS (30-60fps) HTML5 getUserMedia
// camera & hand gesture tracker mounted inside NSGo's native core.WebView with
// Media: core.WebCamera.
//
// Open-source algorithms & runtimes used:
//   - Google MediaPipe Tasks Vision GestureRecognizer (GPU WebGL delegate with CPU fallback)
//     for real-time 21-point hand landmarks + neural gesture recognition
//   - One Euro Filter (Casiez et al., ACM CHI 2012) for jitter-free, zero-lag 21-joint smoothing
//   - Fingerpose-style rotation-invariant 3D bone-angle curl & pinch classification
//   - Zero-copy HTMLVideoElement.requestVideoFrameCallback loop (no 20fps setInterval cap)
//   - Instant offline radial contour fingertip-peak 21-point fallback when offline
const CameraTrackerHTML = `<!doctype html>
<html>
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no" />
<style>
  html, body { margin: 0; padding: 0; width: 100%; height: 100%; overflow: hidden; background: #000; font-family: sans-serif; }
  #wrap { position: relative; width: 100%; height: 100%; background: #000; }
  video { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; }
  canvas#hud { position: absolute; inset: 0; width: 100%; height: 100%; pointer-events: none; }
  #badge { position: absolute; left: 4px; top: 4px; padding: 2px 5px; border-radius: 5px; background: rgba(0,0,0,0.62); color: #38bdf8; font-size: 9px; letter-spacing: 0.02em; pointer-events: none; }
  #msg { position: absolute; inset: 0; display: flex; align-items: center; justify-content: center; text-align: center; color: #94a3b8; font-size: 11px; padding: 6px; background: rgba(0,0,0,0.65); }
  #msg.hide { display: none; }
</style>
</head>
<body>
<div id="wrap">
  <video id="vid" autoplay playsinline muted></video>
  <canvas id="hud" width="192" height="144"></canvas>
  <div id="badge">AUTO</div>
  <div id="msg">Starting camera...</div>
</div>
<script>
(function() {
  const vid = document.getElementById('vid');
  const hud = document.getElementById('hud');
  const hctx = hud.getContext('2d');
  const badge = document.getElementById('badge');
  const msgEl = document.getElementById('msg');

  // Optional rotated canvas (ONLY used when manual rotDeg != 0).
  const rotCanvas = document.createElement('canvas');
  rotCanvas.width = 256;
  rotCanvas.height = 192;
  const rctx = rotCanvas.getContext('2d');

  // Lightweight face/offline skin canvas (32x24 when MediaPipe GPU is active -> near-zero readback).
  const procCanvas = document.createElement('canvas');
  procCanvas.width = 36;
  procCanvas.height = 28;
  const pctx = procCanvas.getContext('2d', { willReadFrequently: true });

  const BONES = [
    [0,1],[0,5],[0,9],[0,13],[0,17],[5,9],[9,13],[13,17],
    [1,2],[2,3],[3,4],[5,6],[6,7],[7,8],[9,10],[10,11],[11,12],
    [13,14],[14,15],[15,16],[17,18],[18,19],[19,20]
  ];

  // Classic open-source One Euro Filter (Casiez et al., CHI 2012) for jitter-free, zero-lag joints.
  class OneEuro {
    constructor(minCutoff, beta, dCutoff) {
      this.minCutoff = minCutoff;
      this.beta = beta;
      this.dCutoff = dCutoff;
      this.init = false;
      this.x = 0;
      this.dx = 0;
    }
    reset() { this.init = false; this.x = 0; this.dx = 0; }
    alpha(cutoff, dt) {
      const tau = 1.0 / (2.0 * Math.PI * cutoff);
      return 1.0 / (1.0 + tau / dt);
    }
    filter(v, dt) {
      if (!this.init || dt <= 0 || dt > 0.4) {
        this.init = true; this.x = v; this.dx = 0;
        return v;
      }
      const aD = this.alpha(this.dCutoff, dt);
      const dxRaw = (v - this.x) / dt;
      this.dx = this.dx + aD * (dxRaw - this.dx);
      const cutoff = this.minCutoff + this.beta * Math.abs(this.dx);
      const a = this.alpha(cutoff, dt);
      this.x = this.x + a * (v - this.x);
      return this.x;
    }
  }

  // 21 landmarks × 3 axes = 63 adaptive 1€ filters.
  const lmFilters = Array.from({ length: 21 }, () => [
    new OneEuro(1.8, 0.14, 1.0),
    new OneEuro(1.8, 0.14, 1.0),
    new OneEuro(1.2, 0.06, 1.0)
  ]);
  function resetLMFilters() {
    for (let i = 0; i < 21; i++) {
      lmFilters[i][0].reset(); lmFilters[i][1].reset(); lmFilters[i][2].reset();
    }
    smoothLM = null;
  }

  let stream = null;
  let facing = 'user';
  let running = false;
  let rafId = 0;
  let rvfcId = 0;
  let lastVideoTime = -1;
  let frameSeq = 0;
  let restartTimer = null;

  // Screen & rotation state synced from NSGo (NEVER clobbered by tiny 2x2 hidden PiP resize!).
  let screenDeg = 0;
  let screenLandscape = (window.screen && window.screen.width > window.screen.height) || false;
  let rotMode = -1;        // -1 Auto (trust native upright WebView video = 0°), or 0 / 90 / 180 / 270
  let mirrorMode = 'auto'; // 'auto' | 'on' | 'off'

  let gridW = 36, gridH = 28;
  let prevLuma = new Uint8Array(gridW * gridH);

  let hasFace = false, faceX = 0, faceY = 0, faceMiss = 0, faceBox = null;
  let hasHand = false, handX = 0, handY = 0, handVX = 0, handVY = 0, handMiss = 0;
  let handScale = 0.24;
  let handGesture = 'none', fingerCount = 0, handEngine = 'contour';
  let grab = false, grabHold = 0, releaseHold = 0, emaArea = 0;
  let pendingGesture = 'none', pendingCount = 0;
  let smoothCurls = [0.1, 0.1, 0.1, 0.1, 0.1];
  let smoothLM = null;
  let lastT = performance.now(), emaFPS = 30;

  // Google MediaPipe Tasks Vision GestureRecognizer (GPU WebGL delegate with CPU fallback).
  let mpRecognizer = null;
  let mpDelegate = '';
  let mpState = 'idle'; // 'idle' | 'loading' | 'ready' | 'failed'
  let mpLastTs = -1;

  function clamp(v, lo, hi) { return v < lo ? lo : (v > hi ? hi : v); }

  function normDeg(d) {
    d = ((d % 360) + 360) % 360;
    if (d >= 45 && d < 135) return 90;
    if (d >= 135 && d < 225) return 180;
    if (d >= 225 && d < 315) return 270;
    return 0;
  }

  function readBrowserOrientation() {
    let ang = 0;
    if (screen && screen.orientation && typeof screen.orientation.angle === 'number') {
      ang = screen.orientation.angle;
    } else if (typeof window.orientation === 'number') {
      ang = window.orientation;
    }
    screenDeg = normDeg(ang);
    if (window.screen && window.screen.width > 0 && window.screen.height > 0) {
      screenLandscape = window.screen.width > window.screen.height || screenDeg === 90 || screenDeg === 270;
    }
  }

  function scheduleOrientationRestart() {
    if (!stream) return;
    if (restartTimer) clearTimeout(restartTimer);
    // Give Android Camera2 / WebView 220ms to finish display rotation, then re-open if aspect mismatched.
    restartTimer = setTimeout(() => {
      restartTimer = null;
      if (!stream || vid.readyState < 2) return;
      const vw = vid.videoWidth || 0, vh = vid.videoHeight || 0;
      if (vw > 0 && vh > 0 && (vw > vh) !== screenLandscape) {
        startCamera();
      }
    }, 240);
  }

  if (screen && screen.orientation && screen.orientation.addEventListener) {
    screen.orientation.addEventListener('change', () => {
      readBrowserOrientation();
      resetSmoothing();
      scheduleOrientationRestart();
    });
  }

  function resetSmoothing() {
    prevLuma = new Uint8Array(gridW * gridH);
    faceMiss = 0;
    handMiss = 0;
    grabHold = 0;
    releaseHold = 0;
    pendingGesture = 'none';
    pendingCount = 0;
    resetLMFilters();
  }

  function post(obs) {
    try {
      if (window.nsgo && typeof window.nsgo.postMessage === 'function') {
        window.nsgo.postMessage(JSON.stringify(obs));
      }
    } catch (_) {}
  }

  function setError(text) {
    msgEl.textContent = text;
    msgEl.classList.remove('hide');
    post({ active: true, source: 'native-cam', status: text, fps: 0 });
  }

  // Modern Chromium Android WebView, iOS WKWebView, and Desktop getUserMedia ALWAYS deliver
  // upright <video> frames matching the active display orientation!
  // Auto mode therefore uses 0° (never falsely guessing 270° when hidden PiP is 2x2),
  // while manual 0°/90°/180°/270° overrides remain available for unusual sensors.
  function computeEffectiveRot() {
    if (rotMode !== -1) return normDeg(rotMode);
    return 0;
  }

  function shouldMirror() {
    if (mirrorMode === 'on') return true;
    if (mirrorMode === 'off') return false;
    return facing === 'user';
  }

  function updateVideoTransform(rotDeg, mirror) {
    // Rotate FIRST, mirror AFTER (CSS applies right-to-left: scaleX(-1) rotate(deg) rotates then mirrors!).
    const parts = [];
    if (mirror) parts.push('scaleX(-1)');
    if (rotDeg !== 0) parts.push('rotate(' + rotDeg + 'deg)');
    const next = parts.length ? parts.join(' ') : 'none';
    if (vid.style.transform !== next) vid.style.transform = next;
  }

  // Rotation-invariant Fingerpose-style 3D bone-vector curl classifier + MediaPipe neural fusion.
  function classify21(pts, mlName, mlScore) {
    if (!pts || pts.length < 21) return { gesture: 'none', fingerCount: 0, isGrab: false };
    const dist2 = (a, b) => Math.hypot(pts[a].x - pts[b].x, pts[a].y - pts[b].y);
    const dist3 = (a, b) => {
      const dx = pts[a].x - pts[b].x, dy = pts[a].y - pts[b].y, dz = ((pts[a].z || 0) - (pts[b].z || 0)) * 0.6;
      return Math.sqrt(dx * dx + dy * dy + dz * dz);
    };
    const segCos = (a, b, c) => {
      const v1x = pts[b].x - pts[a].x, v1y = pts[b].y - pts[a].y;
      const v2x = pts[c].x - pts[b].x, v2y = pts[c].y - pts[b].y;
      const m1 = Math.hypot(v1x, v1y), m2 = Math.hypot(v2x, v2y);
      if (m1 < 1e-5 || m2 < 1e-5) return 0;
      return (v1x * v2x + v1y * v2y) / (m1 * m2);
    };

    let palm = dist2(0, 9);
    if (palm < 1e-4) palm = 0.15;

    const fingerUp = (mcp, pip, dip, tip) => {
      const reachOK = dist2(0, tip) > dist2(0, pip) * 1.08 && dist2(mcp, tip) > palm * 0.40;
      const straightOK = segCos(mcp, pip, dip) > 0.30 && segCos(pip, dip, tip) > 0.18;
      return reachOK && (straightOK || dist2(0, tip) > dist2(0, pip) * 1.24);
    };
    const indexUp = fingerUp(5, 6, 7, 8);
    const middleUp = fingerUp(9, 10, 11, 12);
    const ringUp = fingerUp(13, 14, 15, 16);
    const pinkyUp = fingerUp(17, 18, 19, 20);
    const thumbUp = dist2(4, 5) > palm * 0.44 && dist2(4, 17) > dist2(2, 17) * 1.06;

    const count = (thumbUp?1:0) + (indexUp?1:0) + (middleUp?1:0) + (ringUp?1:0) + (pinkyUp?1:0);
    const pinchDist = dist3(4, 8) / palm;

    // 1. Precision thumb-index pinch check (extends MediaPipe GestureRecognizer!).
    if (pinchDist < 0.42 && (middleUp || ringUp || pinkyUp)) {
      return { gesture: 'pinch', fingerCount: count, isGrab: true };
    }

    // 2. High-confidence MediaPipe neural gesture model takes priority when clear!
    if (mlName && mlScore >= 0.58) {
      switch (mlName) {
        case 'Closed_Fist': return { gesture: 'grab', fingerCount: count, isGrab: true };
        case 'Open_Palm':   return { gesture: 'open', fingerCount: Math.max(4, count), isGrab: false };
        case 'Victory':     return { gesture: 'peace', fingerCount: 2, isGrab: false };
        case 'Thumb_Up':    return { gesture: 'thumbs_up', fingerCount: 1, isGrab: false };
        case 'Pointing_Up': return { gesture: 'point', fingerCount: 1, isGrab: false };
      }
    }

    // 3. Geometric Fingerpose-style fallback classification.
    if (indexUp && !middleUp && !ringUp && !pinkyUp) {
      return { gesture: 'point', fingerCount: count, isGrab: false };
    }
    if (indexUp && middleUp && !ringUp && !pinkyUp) {
      return { gesture: 'peace', fingerCount: count, isGrab: false };
    }
    if (count <= 1) {
      if (thumbUp && !indexUp && !middleUp && !ringUp && !pinkyUp && pts[4].y < pts[2].y - palm * 0.22) {
        return { gesture: 'thumbs_up', fingerCount: 1, isGrab: false };
      }
      return { gesture: 'grab', fingerCount: count, isGrab: true };
    }
    return { gesture: 'open', fingerCount: count, isGrab: false };
  }

  function curlsForGesture(g) {
    switch (g) {
      case 'grab': return [0.86, 0.96, 0.98, 0.98, 0.96];
      case 'pinch': return [0.72, 0.70, 0.12, 0.15, 0.18];
      case 'point': return [0.76, 0.04, 0.95, 0.96, 0.95];
      case 'peace': return [0.78, 0.04, 0.04, 0.95, 0.96];
      case 'thumbs_up': return [0.05, 0.95, 0.96, 0.96, 0.95];
      default: return [0.08, 0.05, 0.04, 0.06, 0.08];
    }
  }

  function synthesize21(cx, cy, s, rotRad, curls) {
    if (s <= 0) s = 0.24;
    const ca = Math.cos(rotRad), sa = Math.sin(rotRad);
    const toWorld = (lx, ly, lz) => ({
      x: clamp(cx + (lx * ca - ly * sa) * s, -1, 1),
      y: clamp(cy + (lx * sa + ly * ca) * s, -1, 1),
      z: lz
    });
    const pts = new Array(21);
    pts[0] = toWorld(0.0, 0.72, 0.0);
    const specs = [
      { bx: -0.34, by: 0.44, ang: -0.92, l1: 0.30, l2: 0.26, l3: 0.24 },
      { bx: -0.30, by: -0.02, ang: -0.22, l1: 0.34, l2: 0.24, l3: 0.20 },
      { bx: -0.04, by: -0.08, ang: 0.0,   l1: 0.38, l2: 0.26, l3: 0.22 },
      { bx: 0.21,  by: -0.02, ang: 0.18,  l1: 0.34, l2: 0.24, l3: 0.20 },
      { bx: 0.42,  by: 0.10,  ang: 0.38,  l1: 0.26, l2: 0.19, l3: 0.17 }
    ];
    for (let f = 0; f < 5; f++) {
      const sp = specs[f];
      const curl = clamp(curls[f], 0, 1);
      const idx0 = 1 + f * 4;
      pts[idx0] = toWorld(sp.bx, sp.by, 0.0);
      const dx = Math.sin(sp.ang), dy = -Math.cos(sp.ang);
      if (f === 0) {
        const inX = -sp.bx * 0.7, inY = 0.18 - sp.by;
        const p1x = sp.bx + (dx * (1 - curl * 0.35) + inX * curl * 0.4) * sp.l1;
        const p1y = sp.by + (dy * (1 - curl * 0.35) + inY * curl * 0.4) * sp.l1;
        const p2x = p1x + (dx * (1 - curl * 0.72) + inX * curl * 0.85) * sp.l2;
        const p2y = p1y + (dy * (1 - curl * 0.72) + inY * curl * 0.85) * sp.l2;
        const p3x = p2x + (dx * (1 - curl * 0.95) + inX * curl * 1.05) * sp.l3;
        const p3y = p2y + (dy * (1 - curl * 0.95) + inY * curl * 1.05) * sp.l3;
        pts[idx0 + 1] = toWorld(p1x, p1y, -0.02 * curl);
        pts[idx0 + 2] = toWorld(p2x, p2y, -0.05 * curl);
        pts[idx0 + 3] = toWorld(p3x, p3y, -0.08 * curl);
        continue;
      }
      const s1 = 1.0 - curl * 0.58;
      const s2 = 1.0 - curl * 0.95;
      const s3 = 1.0 - curl * 1.38;
      const p1x = sp.bx + dx * sp.l1 * s1;
      const p1y = sp.by + dy * sp.l1 * s1 + curl * 0.14;
      const p2x = p1x + dx * sp.l2 * s2 - sp.bx * curl * 0.12;
      const p2y = p1y + dy * sp.l2 * s2 + curl * 0.24;
      const p3x = p2x + dx * sp.l3 * s3 - sp.bx * curl * 0.15;
      const p3y = p2y + dy * sp.l3 * s3 + curl * 0.28;
      pts[idx0 + 1] = toWorld(p1x, p1y, -0.03 * curl);
      pts[idx0 + 2] = toWorld(p2x, p2y, -0.06 * curl);
      pts[idx0 + 3] = toWorld(p3x, p3y, -0.09 * curl);
    }
    if (curls[0] > 0.55 && curls[1] > 0.55 && curls[2] < 0.40) {
      const mx = (pts[4].x + pts[8].x) * 0.5;
      const my = (pts[4].y + pts[8].y) * 0.5;
      pts[4].x = pts[4].x * 0.25 + mx * 0.75;
      pts[4].y = pts[4].y * 0.25 + my * 0.75;
      pts[8].x = pts[8].x * 0.25 + mx * 0.75;
      pts[8].y = pts[8].y * 0.25 + my * 0.75;
    }
    return pts;
  }

  function filterLandmarks(raw, dt) {
    if (!raw || raw.length < 21) return null;
    if (!smoothLM || smoothLM.length !== 21) {
      smoothLM = new Array(21);
      for (let i = 0; i < 21; i++) {
        smoothLM[i] = {
          x: lmFilters[i][0].filter(raw[i].x, dt),
          y: lmFilters[i][1].filter(raw[i].y, dt),
          z: lmFilters[i][2].filter(raw[i].z || 0, dt)
        };
      }
      return smoothLM;
    }
    for (let i = 0; i < 21; i++) {
      smoothLM[i].x = lmFilters[i][0].filter(raw[i].x, dt);
      smoothLM[i].y = lmFilters[i][1].filter(raw[i].y, dt);
      smoothLM[i].z = lmFilters[i][2].filter(raw[i].z || 0, dt);
    }
    return smoothLM;
  }

  function stabilizeGesture(rawGesture) {
    if (rawGesture === handGesture) {
      pendingGesture = rawGesture;
      pendingCount = 0;
      return handGesture;
    }
    // Immediate release from grab -> open so ball throws have zero lag!
    if ((handGesture === 'grab' || handGesture === 'pinch') && rawGesture === 'open') {
      pendingGesture = rawGesture;
      pendingCount = 0;
      return rawGesture;
    }
    if (rawGesture === pendingGesture) {
      pendingCount++;
      if (pendingCount >= 2) {
        pendingCount = 0;
        return rawGesture;
      }
    } else {
      pendingGesture = rawGesture;
      pendingCount = 1;
    }
    return handGesture === 'none' ? rawGesture : handGesture;
  }

  function analyzeHandContour(hb, skin, W, H) {
    const cx = hb.sumX / hb.cells;
    const cy = hb.sumY / hb.cells;
    const BINS = 36;
    const maxR = new Float32Array(BINS);
    let rSum = 0, rCount = 0;
    let mxx = 0, myy = 0, mxy = 0;

    for (let y = hb.minY; y <= hb.maxY; y++) {
      for (let x = hb.minX; x <= hb.maxX; x++) {
        const idx = y * W + x;
        if (!skin[idx]) continue;
        const dx = (x + 0.5) - cx;
        const dy = (y + 0.5) - cy;
        mxx += dx * dx; myy += dy * dy; mxy += dx * dy;
        const isEdge = x === hb.minX || x === hb.maxX || y === hb.minY || y === hb.maxY ||
          !skin[idx - 1] || !skin[idx + 1] || !skin[idx - W] || !skin[idx + W];
        if (!isEdge) continue;
        const r = Math.hypot(dx, dy);
        rSum += r; rCount++;
        let ang = Math.atan2(dy, dx);
        if (ang < 0) ang += Math.PI * 2;
        const bin = Math.min(BINS - 1, Math.floor((ang / (Math.PI * 2)) * BINS));
        if (r > maxR[bin]) maxR[bin] = r;
      }
    }
    const smoothR = new Float32Array(BINS);
    for (let i = 0; i < BINS; i++) {
      smoothR[i] = (maxR[(i + BINS - 1) % BINS] + maxR[i] * 2 + maxR[(i + 1) % BINS]) * 0.25;
    }
    const meanR = rCount > 0 ? rSum / rCount : 1;
    let peaks = 0, lastPeakBin = -99;
    for (let i = 0; i < BINS; i++) {
      const deg = (i / BINS) * 360;
      if (deg > 60 && deg < 120) continue;
      const prev = smoothR[(i + BINS - 1) % BINS];
      const cur = smoothR[i];
      const next = smoothR[(i + 1) % BINS];
      if (cur > prev && cur >= next && cur > meanR * 1.22 && (i - lastPeakBin) >= 3) {
        peaks++; lastPeakBin = i;
      }
    }
    peaks = Math.min(5, peaks);
    const tilt = clamp(0.5 * Math.atan2(2 * mxy, myy - mxx), -0.55, 0.55);
    return { peaks, tilt };
  }

  // Lazy non-blocking MediaPipe GestureRecognizer (GPU WebGL delegate with automatic CPU fallback).
  async function tryInitMediaPipe() {
    if (mpState !== 'idle') return;
    mpState = 'loading';
    try {
      const visionMod = await import('https://cdn.jsdelivr.net/npm/@mediapipe/tasks-vision@0.10.14');
      const fileset = await visionMod.FilesetResolver.forVisionTasks(
        'https://cdn.jsdelivr.net/npm/@mediapipe/tasks-vision@0.10.14/wasm'
      );
      const modelUrl = 'https://storage.googleapis.com/mediapipe-models/gesture_recognizer/gesture_recognizer/float16/1/gesture_recognizer.task';
      const mkOpts = (delegate) => ({
        baseOptions: { modelAssetPath: modelUrl, delegate },
        runningMode: 'VIDEO',
        numHands: 1,
        minHandDetectionConfidence: 0.45,
        minHandPresenceConfidence: 0.45,
        minTrackingConfidence: 0.45
      });
      try {
        mpRecognizer = await visionMod.GestureRecognizer.createFromOptions(fileset, mkOpts('GPU'));
        mpDelegate = 'GPU';
      } catch (_) {
        mpRecognizer = await visionMod.GestureRecognizer.createFromOptions(fileset, mkOpts('CPU'));
        mpDelegate = 'CPU';
      }
      mpState = 'ready';
    } catch (_) {
      mpState = 'failed';
    }
  }

  function scheduleNextFrame() {
    if (!running) return;
    if (typeof vid.requestVideoFrameCallback === 'function') {
      rvfcId = vid.requestVideoFrameCallback(onVideoFrame);
    } else {
      rafId = requestAnimationFrame(onRAF);
    }
  }

  function onVideoFrame(now) {
    if (!running) return;
    tick(now);
    scheduleNextFrame();
  }

  function onRAF(now) {
    if (!running) return;
    if (vid.readyState >= 2 && vid.currentTime !== lastVideoTime) {
      lastVideoTime = vid.currentTime;
      tick(now);
    }
    scheduleNextFrame();
  }

  async function startCamera() {
    stopCamera();
    readBrowserOrientation();
    if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
      setError('Camera API unavailable in WebView');
      return;
    }
    msgEl.textContent = 'Requesting camera...';
    msgEl.classList.remove('hide');
    try {
      const idealW = screenLandscape ? 640 : 480;
      const idealH = screenLandscape ? 480 : 640;
      try {
        stream = await navigator.mediaDevices.getUserMedia({
          video: {
            facingMode: { ideal: facing },
            width: { ideal: idealW },
            height: { ideal: idealH },
            frameRate: { ideal: 60, min: 24 }
          },
          audio: false
        });
      } catch (_) {
        stream = await navigator.mediaDevices.getUserMedia({
          video: { facingMode: { ideal: facing } },
          audio: false
        });
      }
      vid.srcObject = stream;
      await vid.play();
      msgEl.classList.add('hide');
      lastT = performance.now();
      lastVideoTime = -1;
      running = true;
      scheduleNextFrame();
      setTimeout(tryInitMediaPipe, 250);
    } catch (err) {
      const name = err && err.name ? err.name : 'Error';
      setError('Camera error (' + name + '): ' + (err && err.message ? err.message : String(err)));
    }
  }

  function stopCamera() {
    running = false;
    if (rvfcId && typeof vid.cancelVideoFrameCallback === 'function') {
      try { vid.cancelVideoFrameCallback(rvfcId); } catch (_) {}
      rvfcId = 0;
    }
    if (rafId) { cancelAnimationFrame(rafId); rafId = 0; }
    if (restartTimer) { clearTimeout(restartTimer); restartTimer = null; }
    if (stream) {
      stream.getTracks().forEach(t => { try { t.stop(); } catch (_) {} });
      stream = null;
    }
  }

  window.botcamFlip = function() {
    facing = (facing === 'user') ? 'environment' : 'user';
    startCamera();
  };
  window.botcamRestart = startCamera;
  window.botcamSetOrientation = function(deg, land, rMode, mMode) {
    const prevLand = screenLandscape;
    screenDeg = normDeg(deg || 0);
    screenLandscape = !!land;
    if (typeof rMode === 'number') rotMode = rMode;
    if (typeof mMode === 'string') mirrorMode = mMode;
    resetSmoothing();
    if (prevLand !== screenLandscape) {
      scheduleOrientationRestart();
    }
  };
  window.addEventListener('pagehide', stopCamera);

  function gestureColor(g) {
    switch (g) {
      case 'grab': return '#34d399';
      case 'pinch': return '#2dd4bf';
      case 'point': return '#fbbf24';
      case 'peace': return '#f472b6';
      case 'thumbs_up': return '#60a5fa';
      default: return '#38bdf8';
    }
  }

  function drawHudSkeleton(lm, gesture) {
    if (!lm || lm.length < 21) return;
    const hw = hud.width, hh = hud.height;
    const col = gestureColor(gesture);
    hctx.save();
    hctx.strokeStyle = col;
    hctx.lineWidth = 2;
    hctx.lineCap = 'round';
    hctx.beginPath();
    for (let i = 0; i < BONES.length; i++) {
      const a = lm[BONES[i][0]], b = lm[BONES[i][1]];
      hctx.moveTo((a.x * 0.5 + 0.5) * hw, (a.y * 0.5 + 0.5) * hh);
      hctx.lineTo((b.x * 0.5 + 0.5) * hw, (b.y * 0.5 + 0.5) * hh);
    }
    hctx.stroke();
    for (let i = 0; i < 21; i++) {
      const p = lm[i];
      const px = (p.x * 0.5 + 0.5) * hw;
      const py = (p.y * 0.5 + 0.5) * hh;
      const isTip = (i === 4 || i === 8 || i === 12 || i === 16 || i === 20);
      hctx.fillStyle = isTip ? '#ffffff' : col;
      hctx.beginPath();
      hctx.arc(px, py, isTip ? 2.6 : 1.7, 0, Math.PI * 2);
      hctx.fill();
    }
    hctx.restore();
  }

  function drawRotatedToCanvas(ctx, dstW, dstH, rotDeg, mirror) {
    ctx.save();
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.clearRect(0, 0, dstW, dstH);
    ctx.translate(dstW / 2, dstH / 2);
    // Apply mirror AFTER rotation (in canvas matrix order: scale first, rotate second = rotate source then mirror output).
    if (mirror) ctx.scale(-1, 1);
    if (rotDeg !== 0) ctx.rotate((rotDeg * Math.PI) / 180);
    const drawW = (rotDeg === 90 || rotDeg === 270) ? dstH : dstW;
    const drawH = (rotDeg === 90 || rotDeg === 270) ? dstW : dstH;
    ctx.drawImage(vid, -drawW / 2, -drawH / 2, drawW, drawH);
    ctx.restore();
  }

  function runSkinAnalysis(W, H, rotDeg, mirror, needHand) {
    if (W !== gridW || H !== gridH) {
      gridW = W; gridH = H;
      procCanvas.width = W; procCanvas.height = H;
      prevLuma = new Uint8Array(W * H);
    }
    drawRotatedToCanvas(pctx, W, H, rotDeg, mirror);
    const data = pctx.getImageData(0, 0, W, H).data;
    const total = W * H;
    const skin = new Uint8Array(total);
    const mot = new Uint8Array(total);
    for (let idx = 0; idx < total; idx++) {
      const off = idx * 4;
      const r = data[off], g = data[off + 1], b = data[off + 2];
      const Y = 0.299 * r + 0.587 * g + 0.114 * b;
      const Cb = 128 - 0.168736 * r - 0.331264 * g + 0.5 * b;
      const Cr = 128 + 0.5 * r - 0.418688 * g - 0.081312 * b;
      const luma = Y < 0 ? 0 : (Y > 255 ? 255 : Y | 0);
      const diff = Math.abs(luma - prevLuma[idx]);
      prevLuma[idx] = luma;
      if (Y > 42 && Cb >= 76 && Cb <= 128 && Cr >= 132 && Cr <= 176) skin[idx] = 1;
      if (diff > 14) mot[idx] = 1;
    }
    const visited = new Uint8Array(total);
    const queue = new Int32Array(total);
    const blobs = [];
    for (let s = 0; s < total; s++) {
      if (!skin[s] || visited[s]) continue;
      let qh = 0, qt = 0;
      queue[qt++] = s; visited[s] = 1;
      let cells = 0, motHits = 0, sumX = 0, sumY = 0;
      let minX = W, maxX = -1, minY = H, maxY = -1;
      while (qh < qt) {
        const cur = queue[qh++];
        const cx = cur % W, cy = (cur / W) | 0;
        cells++;
        if (mot[cur]) motHits++;
        sumX += cx + 0.5; sumY += cy + 0.5;
        if (cx < minX) minX = cx;
        if (cx > maxX) maxX = cx;
        if (cy < minY) minY = cy;
        if (cy > maxY) maxY = cy;
        if (cx > 0) { const n = cur - 1; if (skin[n] && !visited[n]) { visited[n] = 1; queue[qt++] = n; } }
        if (cx + 1 < W) { const n = cur + 1; if (skin[n] && !visited[n]) { visited[n] = 1; queue[qt++] = n; } }
        if (cy > 0) { const n = cur - W; if (skin[n] && !visited[n]) { visited[n] = 1; queue[qt++] = n; } }
        if (cy + 1 < H) { const n = cur + W; if (skin[n] && !visited[n]) { visited[n] = 1; queue[qt++] = n; } }
      }
      if (cells >= 6) blobs.push({ cells, motHits, sumX, sumY, minX, maxX, minY, maxY });
    }

    let faceIdx = -1, bestFace = 0;
    for (let i = 0; i < blobs.length; i++) {
      const b = blobs[i];
      const cx = (b.sumX / b.cells) / W;
      const cy = (b.sumY / b.cells) / H;
      const score = b.cells * (1 - 0.45 * Math.abs(cx - 0.5)) * (1.15 - 0.55 * cy);
      if (score > bestFace) { bestFace = score; faceIdx = i; }
    }
    if (faceIdx >= 0) {
      const fb = blobs[faceIdx];
      faceBox = fb;
      const fx = ((fb.sumX / fb.cells) / W) * 2 - 1;
      const fy = ((fb.sumY / fb.cells) / H) * 2 - 1;
      if (!hasFace) { faceX = fx; faceY = fy; }
      else { faceX = faceX * 0.65 + fx * 0.35; faceY = faceY * 0.65 + fy * 0.35; }
      hasFace = true; faceMiss = 0;
    } else if (++faceMiss > 6) {
      hasFace = false; faceBox = null;
    }

    if (!needHand) return null;
    let handIdx = -1, bestHand = 0;
    for (let i = 0; i < blobs.length; i++) {
      if (i === faceIdx) continue;
      const b = blobs[i];
      if (b.cells < 6) continue;
      const score = b.cells * (1 + (b.motHits / b.cells) * 2.5);
      if (score > bestHand) { bestHand = score; handIdx = i; }
    }
    return { handBlob: handIdx >= 0 ? blobs[handIdx] : null, skin };
  }

  function tick(now) {
    if (vid.readyState < 2) return;
    frameSeq++;
    const vw = vid.videoWidth || 320;
    const vh = vid.videoHeight || 240;
    const dt = Math.max(0.008, Math.min(0.25, (now - lastT) / 1000));
    lastT = now;
    emaFPS = emaFPS * 0.88 + (1 / dt) * 0.12;

    const rotDeg = computeEffectiveRot();
    const mirror = shouldMirror();
    updateVideoTransform(rotDeg, mirror);

    const uprightW = (rotDeg === 90 || rotDeg === 270) ? vh : vw;
    const uprightH = (rotDeg === 90 || rotDeg === 270) ? vw : vh;
    const isPort = uprightH > uprightW;
    const mpReady = (mpState === 'ready' && mpRecognizer !== null);

    // 1. Hand Tracking — ZERO-COPY MediaPipe GPU GestureRecognizer fast path!
    let usedMP = false;
    let outLM = null;
    let handBox = null;

    if (mpReady) {
      try {
        const ts = Math.max(mpLastTs + 1, Math.round(now));
        mpLastTs = ts;
        let srcEl = vid;
        let alreadyMirrored = false;
        if (rotDeg !== 0) {
          const RW = isPort ? 192 : 256;
          const RH = isPort ? 256 : 192;
          if (rotCanvas.width !== RW || rotCanvas.height !== RH) {
            rotCanvas.width = RW; rotCanvas.height = RH;
          }
          drawRotatedToCanvas(rctx, RW, RH, rotDeg, mirror);
          srcEl = rotCanvas;
          alreadyMirrored = true;
        }
        const res = mpRecognizer.recognizeForVideo(srcEl, ts);
        if (res && res.landmarks && res.landmarks.length > 0 && res.landmarks[0].length >= 21) {
          const raw = res.landmarks[0].map(p => {
            const nx = p.x * 2 - 1;
            const ny = p.y * 2 - 1;
            return {
              x: clamp((mirror && !alreadyMirrored) ? -nx : nx, -1, 1),
              y: clamp(ny, -1, 1),
              z: p.z || 0
            };
          });
          outLM = filterLandmarks(raw, dt);
          const hx = outLM[9].x;
          const hy = outLM[9].y;
          if (!hasHand) { handX = hx; handY = hy; handVX = 0; handVY = 0; }
          else {
            handVX = handVX * 0.45 + ((hx - handX) / dt) * 0.55;
            handVY = handVY * 0.45 + ((hy - handY) / dt) * 0.55;
            handX = hx;
            handY = hy;
          }
          handScale = clamp(Math.hypot(outLM[0].x - outLM[9].x, outLM[0].y - outLM[9].y) * 1.45, 0.14, 0.55);

          let mlName = '', mlScore = 0;
          if (res.gestures && res.gestures.length > 0 && res.gestures[0].length > 0) {
            mlName = res.gestures[0][0].categoryName || '';
            mlScore = res.gestures[0][0].score || 0;
          }
          const cl = classify21(outLM, mlName, mlScore);
          const stableG = stabilizeGesture(cl.gesture);
          handGesture = stableG;
          fingerCount = cl.fingerCount;
          grab = (stableG === 'grab' || stableG === 'pinch');
          hasHand = true;
          handMiss = 0;
          handEngine = mpDelegate === 'GPU' ? 'mp-gpu' : 'mp-cpu';
          usedMP = true;
        } else if (++handMiss > 5) {
          hasHand = false; grab = false; handGesture = 'none'; fingerCount = 0;
          resetLMFilters();
        } else if (hasHand && smoothLM) {
          outLM = smoothLM;
        }
      } catch (_) {
        // If GPU delegate hits WebGL error, let offline contour fallback handle this frame.
        usedMP = false;
      }
    }

    // 2. Face tracking (throttled to every 5th frame when MediaPipe GPU runs to prevent GPU readback stalls!)
    //    OR full offline contour 21-point hand tracking when MediaPipe is not loaded yet.
    const W = isPort ? 28 : 36;
    const H = isPort ? 36 : 28;
    if (!mpReady) {
      const sk = runSkinAnalysis(W, H, rotDeg, mirror, true);
      if (sk && sk.handBlob) {
        const hb = sk.handBlob;
        handBox = hb;
        const hx = ((hb.sumX / hb.cells) / W) * 2 - 1;
        const hy = ((hb.sumY / hb.cells) / H) * 2 - 1;
        if (!hasHand) { handX = hx; handY = hy; handVX = 0; handVY = 0; emaArea = hb.cells; }
        else {
          handVX = handVX * 0.5 + ((hx - handX) / dt) * 0.5;
          handVY = handVY * 0.5 + ((hy - handY) / dt) * 0.5;
          handX = handX * 0.5 + hx * 0.5;
          handY = handY * 0.5 + hy * 0.5;
        }
        hasHand = true; handMiss = 0;
        const bw = hb.maxX - hb.minX + 1, bh = hb.maxY - hb.minY + 1;
        const solidity = hb.cells / Math.max(1, bw * bh);
        if (!grab && hb.cells > emaArea) emaArea = emaArea * 0.88 + hb.cells * 0.12;
        const contracted = emaArea > 14 && hb.cells < emaArea * 0.76;
        const ca = analyzeHandContour(hb, sk.skin, W, H);
        let g = 'open';
        if (solidity > 0.67 || contracted || ca.peaks === 0) g = 'grab';
        else if (ca.peaks === 1) g = (bh > bw * 1.15) ? 'point' : 'thumbs_up';
        else if (ca.peaks === 2) g = 'peace';
        else if (ca.peaks === 3 && solidity > 0.55) g = 'pinch';
        if (g === 'grab' || g === 'pinch') { grabHold++; releaseHold = 0; if (grabHold >= 2) grab = true; }
        else { releaseHold++; grabHold = 0; if (releaseHold >= 2) grab = false; }
        const targetCurls = curlsForGesture(grab && g !== 'pinch' ? 'grab' : g);
        for (let f = 0; f < 5; f++) smoothCurls[f] = smoothCurls[f] * 0.5 + targetCurls[f] * 0.5;
        handScale = clamp(Math.max(bw / W, bh / H) * 0.95, 0.18, 0.44);
        outLM = filterLandmarks(synthesize21(handX, handY, handScale, ca.tilt, smoothCurls), dt);
        const cl = classify21(outLM, '', 0);
        handGesture = stabilizeGesture(cl.gesture);
        fingerCount = cl.fingerCount;
        handEngine = 'contour';
      } else if (++handMiss > 6) {
        hasHand = false; grab = false; grabHold = 0; releaseHold = 0;
        handGesture = 'none'; fingerCount = 0; resetLMFilters();
      } else if (hasHand && smoothLM) {
        outLM = smoothLM;
      }
    } else if (frameSeq % 5 === 0) {
      runSkinAnalysis(24, 18, rotDeg, mirror, false);
    }

    // 3. Draw PiP HUD only when WebView is actually visible (> 16px wide)!
    if (window.innerWidth > 16) {
      const hudW = isPort ? 144 : 192, hudH = isPort ? 192 : 144;
      if (hud.width !== hudW || hud.height !== hudH) { hud.width = hudW; hud.height = hudH; }
      badge.textContent = (isPort ? 'PORT ' : 'LAND ') + rotDeg + '° · ' + Math.round(emaFPS) + 'fps · ' + (usedMP ? handEngine.toUpperCase() : '21P');
      hctx.clearRect(0, 0, hud.width, hud.height);
      if (faceBox) {
        const sx = hud.width / gridW, sy = hud.height / gridH;
        hctx.strokeStyle = 'rgba(56,189,248,0.75)';
        hctx.lineWidth = 1.5;
        hctx.strokeRect(faceBox.minX * sx, faceBox.minY * sy, (faceBox.maxX - faceBox.minX + 1) * sx, (faceBox.maxY - faceBox.minY + 1) * sy);
      }
      if (hasHand && outLM) {
        drawHudSkeleton(outLM, handGesture);
      }
    }

    const gLabel = handGesture && handGesture !== 'none' ? handGesture.toUpperCase() : (grab ? 'GRAB' : 'OPEN');
    let status = 'Camera ' + Math.round(emaFPS) + 'fps · Searching...';
    if (hasFace && hasHand) status = 'Face + ' + gLabel + ' (' + fingerCount + 'f · ' + handEngine + ')';
    else if (hasFace) status = 'Tracking Face · ' + Math.round(emaFPS) + 'fps (' + (mpReady ? handEngine : '21p') + ')';
    else if (hasHand) status = 'Hand ' + gLabel + ' (' + fingerCount + 'f · ' + handEngine + ')';

    post({
      active: true,
      hasFace, faceX, faceY,
      hasHand, handX, handY,
      grab,
      gesture: handGesture,
      fingerCount,
      handScale,
      handLandmarks: hasHand && outLM ? outLM : [],
      handEngine,
      handVX, handVY,
      source: 'native-cam',
      status,
      fps: emaFPS,
      frameW: vw,
      frameH: vh,
      appliedRotation: rotDeg
    });
  }

  startCamera();
})();
</script>
</body>
</html>`
