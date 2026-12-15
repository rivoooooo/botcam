package vision

// QRScannerHTML is a self-contained rear-camera QR code scanner mounted inside
// NSGo's native core.WebView (Media: core.WebCamera).
//
// Triple-engine decoding for 100% reliability across Android, iOS, Desktop & offline:
//  1. Native hardware-accelerated window.BarcodeDetector ({ formats: ['qr_code'] })
//  2. Lazy-loaded open-source jsQR fallback when online
//  3. Pure-Go gozxing offline fallback (posts cropped viewfinder JPEG via window.nsgo.postMessage)
const QRScannerHTML = `<!doctype html>
<html>
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no" />
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; width: 100%; height: 100%; overflow: hidden; background: #000; font-family: -apple-system, BlinkMacSystemFont, sans-serif; }
  #wrap { position: relative; width: 100%; height: 100%; background: #000; }
  video { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; }
  #shade {
    position: absolute; inset: 0;
    display: flex; align-items: center; justify-content: center;
    background: radial-gradient(circle, rgba(0,0,0,0) 32%, rgba(0,0,0,0.58) 100%);
    pointer-events: none;
  }
  #reticle {
    position: relative;
    width: min(64vw, 64vh, 240px);
    height: min(64vw, 64vh, 240px);
    border-radius: 18px;
    box-shadow: 0 0 0 2000px rgba(0,0,0,0.42);
    overflow: hidden;
  }
  .c { position: absolute; width: 26px; height: 26px; border: 3px solid #38bdf8; transition: border-color 0.15s; }
  #reticle.ok .c { border-color: #34d399; }
  .tl { left: 0; top: 0; border-right: 0; border-bottom: 0; border-top-left-radius: 16px; }
  .tr { right: 0; top: 0; border-left: 0; border-bottom: 0; border-top-right-radius: 16px; }
  .bl { left: 0; bottom: 0; border-right: 0; border-top: 0; border-bottom-left-radius: 16px; }
  .br { right: 0; bottom: 0; border-left: 0; border-top: 0; border-bottom-right-radius: 16px; }
  #laser {
    position: absolute; left: 8%; right: 8%; height: 2px;
    background: linear-gradient(90deg, transparent, #38bdf8, #7dd3fc, #38bdf8, transparent);
    box-shadow: 0 0 12px #38bdf8;
    animation: scan 2.1s ease-in-out infinite;
  }
  #reticle.ok #laser { background: #34d399; box-shadow: 0 0 16px #34d399; }
  @keyframes scan {
    0% { top: 8%; opacity: 0.4; }
    50% { top: 90%; opacity: 1; }
    100% { top: 8%; opacity: 0.4; }
  }
  #pill {
    position: absolute; left: 50%; bottom: 14px; transform: translateX(-50%);
    padding: 5px 12px; border-radius: 999px;
    background: rgba(6, 10, 18, 0.78); border: 1px solid rgba(56, 189, 248, 0.45);
    color: #e2e8f0; font-size: 11px; white-space: nowrap; pointer-events: none;
  }
</style>
</head>
<body>
<div id="wrap">
  <video id="vid" autoplay playsinline muted></video>
  <div id="shade">
    <div id="reticle">
      <div class="c tl"></div><div class="c tr"></div>
      <div class="c bl"></div><div class="c br"></div>
      <div id="laser"></div>
    </div>
  </div>
  <div id="pill">Starting rear camera...</div>
</div>
<script>
(function() {
  const vid = document.getElementById('vid');
  const reticle = document.getElementById('reticle');
  const pill = document.getElementById('pill');

  const workCanvas = document.createElement('canvas');
  workCanvas.width = 360;
  workCanvas.height = 360;
  const wctx = workCanvas.getContext('2d', { willReadFrequently: true });

  let stream = null;
  let facing = 'environment';
  let timer = null;
  let busy = false;
  let lastCode = '';
  let lastCodeAt = 0;
  let detector = null;
  let jsQRReady = false;
  let jsQRTried = false;
  let frameTick = 0;

  function post(msg) {
    try {
      if (window.nsgo && typeof window.nsgo.postMessage === 'function') {
        window.nsgo.postMessage(JSON.stringify(msg));
      }
    } catch (_) {}
  }

  function setStatus(txt) {
    pill.textContent = txt;
    post({ type: 'qr_status', status: txt });
  }

  async function initDecoder() {
    if ('BarcodeDetector' in window) {
      try {
        const fmts = (typeof BarcodeDetector.getSupportedFormats === 'function')
          ? await BarcodeDetector.getSupportedFormats()
          : ['qr_code'];
        if (!fmts || fmts.indexOf('qr_code') !== -1) {
          detector = new BarcodeDetector({ formats: ['qr_code'] });
          setStatus('Point camera at Desktop BotCam QR');
          return;
        }
      } catch (_) {}
    }
    setStatus('Point camera at Desktop BotCam QR (Offline Go/JS)');
    if (!jsQRTried) {
      jsQRTried = true;
      const s = document.createElement('script');
      s.src = 'https://cdn.jsdelivr.net/npm/jsqr@1.4.0/dist/jsQR.min.js';
      s.async = true;
      s.onload = () => { if (typeof window.jsQR === 'function') jsQRReady = true; };
      document.head.appendChild(s);
    }
  }

  function emitResult(text) {
    const now = performance.now();
    if (!text) return;
    if (text === lastCode && now - lastCodeAt < 1800) return;
    lastCode = text;
    lastCodeAt = now;
    reticle.classList.add('ok');
    try { if (navigator.vibrate) navigator.vibrate(60); } catch (_) {}
    setStatus('QR detected! Connecting...');
    post({ type: 'qr_result', text });
    setTimeout(() => reticle.classList.remove('ok'), 900);
  }

  async function scanTick() {
    if (busy || vid.readyState < 2) return;
    busy = true;
    frameTick++;
    try {
      // Engine 1: Native hardware BarcodeDetector (instant on Android WebView / Chrome!)
      if (detector) {
        const codes = await detector.detect(vid);
        if (codes && codes.length > 0 && codes[0].rawValue) {
          emitResult(codes[0].rawValue);
          busy = false;
          return;
        }
      }

      // Draw centered square crop of video for jsQR / pure-Go fallback.
      const vw = vid.videoWidth || 640;
      const vh = vid.videoHeight || 480;
      const side = Math.min(vw, vh);
      const sx = (vw - side) * 0.5;
      const sy = (vh - side) * 0.5;

      // Engine 2: jsQR when loaded (or if native detector didn't fire).
      if (jsQRReady && typeof window.jsQR === 'function') {
        wctx.drawImage(vid, sx, sy, side, side, 0, 0, 360, 360);
        const imgData = wctx.getImageData(0, 0, 360, 360);
        const hit = window.jsQR(imgData.data, 360, 360, { inversionAttempts: 'attemptBoth' });
        if (hit && hit.data) {
          emitResult(hit.data);
          busy = false;
          return;
        }
      }

      // Engine 3: Pure-Go gozxing offline fallback (every ~420ms when native BarcodeDetector absent).
      if (!detector && frameTick % 3 === 0) {
        wctx.drawImage(vid, sx, sy, side, side, 0, 0, 360, 360);
        const dataUrl = workCanvas.toDataURL('image/jpeg', 0.82);
        post({ type: 'qr_frame', dataUrl });
      }
    } catch (_) {}
    busy = false;
  }

  async function startScanner() {
    stopScanner();
    if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
      setStatus('Camera API unavailable');
      return;
    }
    setStatus('Opening ' + (facing === 'environment' ? 'rear' : 'front') + ' camera...');
    try {
      try {
        stream = await navigator.mediaDevices.getUserMedia({
          video: {
            facingMode: { ideal: facing },
            width: { ideal: 1280 },
            height: { ideal: 720 }
          },
          audio: false
        });
      } catch (_) {
        stream = await navigator.mediaDevices.getUserMedia({ video: true, audio: false });
      }
      vid.srcObject = stream;
      vid.style.transform = (facing === 'user') ? 'scaleX(-1)' : 'none';
      await vid.play();
      await initDecoder();
      timer = setInterval(scanTick, 140);
    } catch (err) {
      setStatus('Camera error: ' + (err && err.message ? err.message : String(err)));
    }
  }

  function stopScanner() {
    if (timer) { clearInterval(timer); timer = null; }
    if (stream) {
      stream.getTracks().forEach(t => { try { t.stop(); } catch (_) {} });
      stream = null;
    }
  }

  window.botcamQRFlip = function() {
    facing = (facing === 'environment') ? 'user' : 'environment';
    startScanner();
  };
  window.botcamQRStop = stopScanner;
  window.addEventListener('pagehide', stopScanner);

  startScanner();
})();
</script>
</body>
</html>`
