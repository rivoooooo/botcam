package stage

import (
	"math"

	"github.com/nsgo-dev/nsgo/core"

	"botcam/internal/avatar"
	"botcam/internal/vision"
)

type handTheme struct {
	primary core.Color
	glow    core.Color
	fill    core.Color
	tip     core.Color
}

func handThemeForGesture(g vision.GestureKind) handTheme {
	switch g {
	case vision.GestureGrab:
		return handTheme{
			primary: core.RGB(0x34D399),
			glow:    core.RGB(0x6EE7B7),
			fill:    core.RGB(0x10B981),
			tip:     core.RGB(0xECFDF5),
		}
	case vision.GesturePinch:
		return handTheme{
			primary: core.RGB(0x2DD4BF),
			glow:    core.RGB(0x99F6E4),
			fill:    core.RGB(0x14B8A6),
			tip:     core.RGB(0xF0FDFA),
		}
	case vision.GesturePoint:
		return handTheme{
			primary: core.RGB(0xFBBF24),
			glow:    core.RGB(0xFDE68A),
			fill:    core.RGB(0xF59E0B),
			tip:     core.RGB(0xFFFBEB),
		}
	case vision.GesturePeace:
		return handTheme{
			primary: core.RGB(0xF472B6),
			glow:    core.RGB(0xFBCFE8),
			fill:    core.RGB(0xEC4899),
			tip:     core.RGB(0xFDF2F8),
		}
	case vision.GestureThumbsUp:
		return handTheme{
			primary: core.RGB(0x60A5FA),
			glow:    core.RGB(0xBFDBFE),
			fill:    core.RGB(0x3B82F6),
			tip:     core.RGB(0xEFF6FF),
		}
	default: // Open palm
		return handTheme{
			primary: core.RGB(0x38BDF8),
			glow:    core.RGB(0x7DD3FC),
			fill:    core.RGB(0x0EA5E9),
			tip:     core.RGB(0xF0F9FF),
		}
	}
}

// projectHandLandmarks maps normalized [-1, +1] 21-point hand landmarks into
// stage pixels while preserving a true 1:1 anatomical palm aspect ratio across
// portrait, landscape, and ultrawide screens.
func projectHandLandmarks(pts []vision.HandLandmark, w, h float32) (px [21]float32, py [21]float32) {
	if len(pts) < 21 {
		return px, py
	}
	// Anchor palm center to full stage coordinates so the hand can reach every corner.
	palmX := float32((pts[0].X + pts[5].X + pts[9].X + pts[13].X + pts[17].X) * 0.2)
	palmY := float32((pts[0].Y + pts[5].Y + pts[9].Y + pts[13].Y + pts[17].Y) * 0.2)
	cxPx := (palmX*0.5 + 0.5) * w
	cyPx := (palmY*0.5 + 0.5) * h

	// Use uniform isotropic scale derived from min(w, h) so fingers never stretch in landscape/portrait!
	minDim := w
	if h < minDim {
		minDim = h
	}
	scale := minDim * 0.52
	for i := 0; i < 21; i++ {
		px[i] = cxPx + (float32(pts[i].X)-palmX)*scale
		py[i] = cyPx + (float32(pts[i].Y)-palmY)*scale
	}
	return px, py
}

// drawVirtualHandSkeleton renders a glowing holographic 21-point palm & finger
// skeleton directly onto the NSGo Game stage canvas so users can preview live
// hand articulation and recognized gestures on-screen.
func drawVirtualHandSkeleton(d *core.Drawing, w, h float32, v VisionInput, t float32, lightBg bool, showPill bool) {
	pts := v.HandLandmarks
	gesture := v.Gesture
	fingers := v.FingerCount
	if len(pts) < 21 {
		// Graceful fallback if a remote sender only supplied hand center & grab state.
		if gesture == "" || gesture == vision.GestureNone {
			if v.Grab {
				gesture = vision.GestureGrab
			} else {
				gesture = vision.GestureOpen
			}
		}
		sc := v.HandScale
		if sc <= 0 {
			sc = 0.24
		}
		pts = vision.SynthesizeHandSkeleton(v.HandX, v.HandY, sc, 0, vision.CurlsForGesture(gesture))
		if fingers == 0 && gesture == vision.GestureOpen {
			fingers = 5
		}
	}
	if gesture == "" || gesture == vision.GestureNone {
		g, fc, _ := vision.Classify21Landmarks(pts)
		gesture = g
		fingers = fc
	}

	// Project normalized [-1, +1] landmarks into aspect-preserving stage pixel space.
	px, py := projectHandLandmarks(pts, w, h)

	th := handThemeForGesture(gesture)
	pulse := float32(0.5 + 0.5*math.Sin(float64(t)*6.5))

	d.Save()

	// 1. Translucent holographic palm polygon fill (wrist -> thumb base -> knuckles -> wrist).
	palmIdx := [7]int{0, 1, 2, 5, 9, 13, 17}
	pFillAlpha := uint8(46)
	if lightBg {
		pFillAlpha = 38
	}
	d.SetFillColor(avatar.WithAlpha(th.fill, pFillAlpha))
	d.BeginPath().MoveTo(px[palmIdx[0]], py[palmIdx[0]])
	for i := 1; i < len(palmIdx); i++ {
		d.LineTo(px[palmIdx[i]], py[palmIdx[i]])
	}
	d.ClosePath().Fill()

	// 2. Pulsing holographic palm core orb centered inside the palm.
	palmCX := (px[0] + px[5] + px[9] + px[13] + px[17]) * 0.2
	palmCY := (py[0] + py[5] + py[9] + py[13] + py[17]) * 0.2
	palmRad := float32(math.Hypot(float64(px[9]-px[0]), float64(py[9]-py[0]))) * 0.52
	if palmRad < 14 {
		palmRad = 14
	}
	if palmRad > 68 {
		palmRad = 68
	}
	d.SetFillGradient(core.CanvasRadial(palmCX, palmCY, 2, palmCX, palmCY, palmRad*(1.0+0.12*pulse),
		core.GradientStop{Offset: 0, Color: avatar.WithAlpha(th.glow, 95)},
		core.GradientStop{Offset: 0.55, Color: avatar.WithAlpha(th.primary, 32)},
		core.GradientStop{Offset: 1, Color: avatar.WithAlpha(th.primary, 0)},
	))
	d.BeginPath().Arc(palmCX, palmCY, palmRad*(1.0+0.12*pulse), 0, float32(math.Pi*2), false).Fill()

	// Subtle targeting reticle ring around palm core.
	d.SetStrokeColor(avatar.WithAlpha(th.primary, 115)).SetLineWidth(1.3)
	d.SetLineDash(4, 4)
	d.BeginPath().Arc(palmCX, palmCY, palmRad*0.42, 0, float32(math.Pi*2), false).Stroke()
	d.SetLineDash()

	// 3. Outer OLED neon bloom pass for all 23 skeleton bones (single batched GPU stroke!).
	d.SetLineCap(core.CapRound).SetLineJoin(core.JoinRound)
	d.SetStrokeColor(avatar.WithAlpha(th.glow, 58)).SetLineWidth(8.0)
	d.BeginPath()
	for _, b := range vision.HandSkeletonBones {
		d.MoveTo(px[b[0]], py[b[0]]).LineTo(px[b[1]], py[b[1]])
	}
	d.Stroke()

	// 4. Crisp inner skeleton bone lines (batched: palm frame + fingers = only 2 GPU strokes!).
	d.SetStrokeColor(avatar.WithAlpha(th.glow, 220)).SetLineWidth(3.1)
	d.BeginPath()
	for idx := 0; idx < 8; idx++ {
		b := vision.HandSkeletonBones[idx]
		d.MoveTo(px[b[0]], py[b[0]]).LineTo(px[b[1]], py[b[1]])
	}
	d.Stroke()
	d.SetStrokeColor(avatar.WithAlpha(th.primary, 235)).SetLineWidth(2.6)
	d.BeginPath()
	for idx := 8; idx < len(vision.HandSkeletonBones); idx++ {
		b := vision.HandSkeletonBones[idx]
		d.MoveTo(px[b[0]], py[b[0]]).LineTo(px[b[1]], py[b[1]])
	}
	d.Stroke()

	// 5. Pinch / Grab energy bridge between thumb tip (4) and index tip (8).
	if gesture == vision.GesturePinch || gesture == vision.GestureGrab {
		midX := (px[4] + px[8]) * 0.5
		midY := (py[4] + py[8]) * 0.5
		d.SetStrokeColor(avatar.WithAlpha(th.tip, 225)).SetLineWidth(2.4)
		d.BeginPath().MoveTo(px[4], py[4]).LineTo(px[8], py[8]).Stroke()
		d.SetStrokeColor(avatar.WithAlpha(th.glow, 190)).SetLineWidth(1.8)
		d.BeginPath().Arc(midX, midY, 10+4*pulse, 0, float32(math.Pi*2), false).Stroke()
	}

	// 6. Articulated 21 joint nodes (wrist ring, knuckles, glowing fingertip orbs).
	for i := 0; i < 21; i++ {
		x, y := px[i], py[i]
		switch {
		case i == 0:
			// Wrist anchor double ring
			d.SetFillColor(avatar.WithAlpha(th.fill, 180))
			d.BeginPath().Arc(x, y, 6.2, 0, float32(math.Pi*2), false).Fill()
			d.SetStrokeColor(avatar.WithAlpha(th.tip, 240)).SetLineWidth(2.0)
			d.BeginPath().Arc(x, y, 6.2, 0, float32(math.Pi*2), false).Stroke()
			d.SetStrokeColor(avatar.WithAlpha(th.glow, 110)).SetLineWidth(1.3)
			d.BeginPath().Arc(x, y, 10.5+2.0*pulse, 0, float32(math.Pi*2), false).Stroke()
		case i == 4 || i == 8 || i == 12 || i == 16 || i == 20:
			// Fingertip luminous orb with halo
			d.SetFillGradient(core.CanvasRadial(x, y, 1, x, y, 12.5,
				core.GradientStop{Offset: 0, Color: avatar.WithAlpha(th.glow, 185)},
				core.GradientStop{Offset: 1, Color: avatar.WithAlpha(th.primary, 0)},
			))
			d.BeginPath().Arc(x, y, 12.5, 0, float32(math.Pi*2), false).Fill()
			d.SetFillColor(th.tip)
			d.BeginPath().Arc(x, y, 4.6, 0, float32(math.Pi*2), false).Fill()
			d.SetStrokeColor(th.primary).SetLineWidth(1.8)
			d.BeginPath().Arc(x, y, 4.6, 0, float32(math.Pi*2), false).Stroke()
		case i == 5 || i == 9 || i == 13 || i == 17:
			// MCP knuckle joint
			d.SetFillColor(core.RGB(0x060A12))
			d.BeginPath().Arc(x, y, 4.4, 0, float32(math.Pi*2), false).Fill()
			d.SetStrokeColor(th.glow).SetLineWidth(2.0)
			d.BeginPath().Arc(x, y, 4.4, 0, float32(math.Pi*2), false).Stroke()
		default:
			// Intermediate finger joint (CMC/PIP/DIP)
			d.SetFillColor(core.RGB(0x060A12))
			d.BeginPath().Arc(x, y, 3.4, 0, float32(math.Pi*2), false).Fill()
			d.SetStrokeColor(th.primary).SetLineWidth(1.8)
			d.BeginPath().Arc(x, y, 3.4, 0, float32(math.Pi*2), false).Stroke()
		}
	}

	// 6b. Velocity vector debug arrow in Line Debug mode when moving briskly.
	if vSpd := float32(math.Hypot(v.HandVX, v.HandVY)); vSpd > 0.25 {
		vx := clampF32(float32(v.HandVX)*42, -90, 90)
		vy := clampF32(float32(v.HandVY)*42, -90, 90)
		d.SetStrokeColor(avatar.WithAlpha(th.tip, 195)).SetLineWidth(2.0)
		d.BeginPath().MoveTo(palmCX, palmCY).LineTo(palmCX+vx, palmCY+vy).Stroke()
		d.SetFillColor(th.tip)
		d.BeginPath().Arc(palmCX+vx, palmCY+vy, 3.0, 0, float32(math.Pi*2), false).Fill()
	}

	// 7. Compact floating gesture pill below wrist (stays inside screen bounds).
	if showPill {
		drawHandGesturePill(d, w, h, px[0], py[0], gesture, fingers, v.HandEngine, th, lightBg, "LINES")
	}

	d.Restore()
}

func drawHandGesturePill(
	d *core.Drawing,
	w, h, wristX, wristY float32,
	gesture vision.GestureKind,
	fingers int,
	engine string,
	th handTheme,
	lightBg bool,
	modeTag string,
) {
	label := vision.GestureDisplayName(gesture) + " · " + itoa(fingers) + "F"
	switch engine {
	case "mp-gpu":
		if modeTag != "" {
			label += " [" + modeTag + "·GPU]"
		} else {
			label += " [GPU]"
		}
	case "mp-cpu":
		label += " [CPU]"
	case "mediapipe":
		label += " [MP]"
	case "sim":
		if modeTag != "" {
			label += " [" + modeTag + "·SIM]"
		} else {
			label += " [SIM]"
		}
	default:
		if modeTag != "" {
			label += " [" + modeTag + "]"
		}
	}
	pillW := float32(len(label))*6.8 + 22
	if pillW < 96 {
		pillW = 96
	}
	pillH := float32(22)
	bx := clampF32(wristX, pillW*0.5+10, w-pillW*0.5-10)
	by := clampF32(wristY+24, 68, h-20)

	pillBg := avatar.RGBA8(6, 10, 18, 210)
	if lightBg {
		pillBg = avatar.RGBA8(255, 255, 255, 220)
	}
	d.SetFillColor(pillBg)
	d.BeginPath().RoundRect(bx-pillW*0.5, by-pillH*0.5, pillW, pillH, 11).Fill()
	d.SetStrokeColor(avatar.WithAlpha(th.primary, 200)).SetLineWidth(1.3)
	d.BeginPath().RoundRect(bx-pillW*0.5, by-pillH*0.5, pillW, pillH, 11).Stroke()

	d.SetTextAlign(core.TextAlignCenter)
	d.SetTextBaseline(core.BaselineMiddle)
	textCol := th.tip
	if lightBg {
		textCol = core.RGB(0x0F172A)
	}
	d.SetFillColor(textCol)
	d.FillText(label, bx, by+0.5, core.Font{Size: 10.5, Weight: core.FontWeightBold})
}
