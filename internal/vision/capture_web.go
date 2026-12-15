//go:build js && wasm

package vision

import (
	"context"
	"syscall/js"
	"time"
)

// runLocalCamera uses the browser's getUserMedia + offscreen Canvas2D to feed
// RGB24 frames directly into the pure-Go vision.Processor on Web targets.
func (m *Manager) runLocalCamera(ctx context.Context) {
	const w, h = 160, 120
	nav := js.Global().Get("navigator")
	mediaDevices := nav.Get("mediaDevices")
	if !mediaDevices.Truthy() {
		m.emit(Observation{Active: true, Source: "web-cam", Status: "Browser camera requires HTTPS or localhost"})
		return
	}

	m.emit(Observation{Active: true, Source: "web-cam", Status: "Requesting browser camera permission..."})

	constraints := js.Global().Get("Object").New()
	vOpts := js.Global().Get("Object").New()
	vOpts.Set("width", w)
	vOpts.Set("height", h)
	vOpts.Set("facingMode", "user")
	constraints.Set("video", vOpts)

	streamCh := make(chan js.Value, 1)
	errCh := make(chan string, 1)

	thenFn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			streamCh <- args[0]
		}
		return nil
	})
	catchFn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		msg := "Camera permission denied"
		if len(args) > 0 {
			msg = args[0].Call("toString").String()
		}
		errCh <- msg
		return nil
	})
	defer thenFn.Release()
	defer catchFn.Release()

	mediaDevices.Call("getUserMedia", constraints).Call("then", thenFn).Call("catch", catchFn)

	var stream js.Value
	select {
	case <-ctx.Done():
		return
	case msg := <-errCh:
		m.emit(Observation{Active: true, Source: "web-cam", Status: msg})
		return
	case stream = <-streamCh:
	}

	doc := js.Global().Get("document")
	video := doc.Call("createElement", "video")
	video.Set("srcObject", stream)
	video.Set("muted", true)
	video.Set("playsInline", true)
	video.Call("play")

	canvas := doc.Call("createElement", "canvas")
	canvas.Set("width", w)
	canvas.Set("height", h)
	ctx2d := canvas.Call("getContext", "2d")

	defer func() {
		tracks := stream.Call("getTracks")
		for i := 0; i < tracks.Length(); i++ {
			tracks.Index(i).Call("stop")
		}
	}()

	proc := NewProcessor()
	rgba := make([]byte, w*h*4)
	rgb := make([]byte, w*h*3)
	ticker := time.NewTicker(55 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if video.Get("readyState").Int() < 2 {
				continue
			}
			vw := video.Get("videoWidth").Int()
			vh := video.Get("videoHeight").Int()
			cw, ch := w, h
			if vh > vw && vw > 0 {
				cw, ch = h, w
			}
			if canvas.Get("width").Int() != cw || canvas.Get("height").Int() != ch {
				canvas.Set("width", cw)
				canvas.Set("height", ch)
				rgba = make([]byte, cw*ch*4)
				rgb = make([]byte, cw*ch*3)
			}
			ctx2d.Call("drawImage", video, 0, 0, cw, ch)
			imgData := ctx2d.Call("getImageData", 0, 0, cw, ch).Get("data")
			js.CopyBytesToGo(rgba, imgData)
			for i, j := 0, 0; i < len(rgba); i, j = i+4, j+3 {
				rgb[j] = rgba[i]
				rgb[j+1] = rgba[i+1]
				rgb[j+2] = rgba[i+2]
			}
			obs := proc.ProcessRGBOriented(rgb, cw, ch, now, "web-cam", m.Orientation())
			m.emit(obs)
		}
	}
}
