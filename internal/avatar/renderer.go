package avatar

import (
	"math"

	"github.com/nsgo-dev/nsgo/core"
)

// Draw renders the 2.5D avatar centered at (cx, cy) with visual diameter size.
// If a bot-avatar-pack (.json) is loaded on ctrl, it projects its 2.5D layered
// skull mesh via NSGo's DrawVertices; otherwise it renders the built-in
// procedural 2.5D Maker character.
func Draw(d *core.Drawing, ctrl *Controller, pose Pose, cx, cy, size float32, oled bool) {
	if ctrl == nil || size <= 0 {
		return
	}
	cx += float32(pose.OLEDDrift[0])
	cy += float32(pose.OLEDDrift[1])

	// Subtle state aura behind the avatar (especially striking on pure OLED black).
	drawStateAura(d, pose, cx, cy, size, oled)

	if ctrl.Pack != nil && ctrl.Pack.HasImg {
		drawLoadedPack(d, ctrl.Pack, pose, cx, cy, size)
		return
	}
	drawProcedural25D(d, ctrl.Config, pose, cx, cy, size)
}

func drawStateAura(d *core.Drawing, pose Pose, cx, cy, size float32, oled bool) {
	accent := StateAccent(pose.State)
	r := size * 0.62
	alpha := uint8(42 + int(pose.GlowPulse*28))
	if pose.State == StateIdle {
		alpha = uint8(20 + int(pose.GlowPulse*14))
	}
	if oled {
		// On pure OLED black, keep glow compact and crisp so outer screen stays #000000.
		r = size * 0.56
	}
	d.Save()
	d.SetFillGradient(core.CanvasRadial(cx, cy, size*0.18, cx, cy, r,
		core.GradientStop{Offset: 0, Color: WithAlpha(accent, alpha)},
		core.GradientStop{Offset: 0.65, Color: WithAlpha(accent, alpha/3)},
		core.GradientStop{Offset: 1, Color: WithAlpha(accent, 0)},
	))
	d.BeginPath().Arc(cx, cy, r, 0, float32(math.Pi*2), false).Fill()

	// Thinking / Coding / Waiting thin orbital ring indicator.
	if pose.State == StateThinking || pose.State == StateCoding || pose.State == StateWaiting {
		ringR := size * 0.50
		d.SetStrokeColor(WithAlpha(accent, uint8(95+int(pose.GlowPulse*70))))
		d.SetLineWidth(2.2)
		if pose.State == StateThinking {
			d.SetLineDash(6, 10)
		} else if pose.State == StateCoding {
			d.SetLineDash(18, 8)
		}
		d.BeginPath().Arc(cx, cy, ringR, 0, float32(math.Pi*2), false).Stroke()
		d.SetLineDash()
	}
	d.Restore()
}

// drawLoadedPack renders an imported bot-avatar.com/#/maker .json pack using
// 2.5D skull ellipsoid mesh deformation + directional shading via DrawVertices.
func drawLoadedPack(d *core.Drawing, pack *LoadedPack, pose Pose, cx, cy, size float32) {
	rig := pack.Rig
	rot := HeadRotation(pose.Yaw, pose.Pitch)
	cam := rig.Camera
	if cam <= 0 {
		cam = 3.2
	}
	shadeK := rig.Shade
	if shadeK <= 0 {
		shadeK = 0.45
	}
	zoom := rig.Zoom
	if zoom <= 0 {
		zoom = 1.0
	}
	scale := float64(size) * zoom

	rollRad := pose.Roll * math.Pi / 180.0
	cr, sr := math.Cos(rollRad), math.Sin(rollRad)
	light := [3]float64{0.32, 0.45, 0.83}

	drawMeshLayer := func(img core.ImageSource, dz float64, hang bool, uvOffX, uvOffY float64) {
		if img.Empty() {
			return
		}
		imgW := float64(img.Size.Width)
		imgH := float64(img.Size.Height)
		if (imgW <= 0 || imgH <= 0) && img.Pixels != nil {
			b := img.Pixels.Bounds()
			imgW = float64(b.Dx())
			imgH = float64(b.Dy())
		}
		if imgW <= 0 || imgH <= 0 {
			return
		}
		m := pack.Mesh
		verts := make([]core.CanvasVertex, 0, len(m.TriIdx))
		proj := func(idx int) core.CanvasVertex {
			p := m.Pos[idx]
			p[2] += dz
			// Hanging side-locks swing around their root below the crown.
			if hang && m.Hang[idx] > 0.001 && rig.Locks != nil {
				h := m.Hang[idx]
				rt := m.Root[idx]
				dx := p[0] - rt[0]
				dy := p[1] - rt[1]
				ang := pose.LockSwing * h
				ca, sa := math.Cos(ang), math.Sin(ang)
				p[0] = rt[0] + dx*ca - dy*sa
				p[1] = rt[1] + dx*sa + dy*ca
			}
			// Rotate around head pivot.
			piv := [3]float64{rig.Head.X - 0.5, 0.5 - rig.Head.Y, 0}
			q := [3]float64{p[0] - piv[0], p[1] - piv[1], p[2] - piv[2]}
			r := rot.MulVec(q)
			// Apply roll + squash-and-stretch body bounce.
			rx := r[0]*cr - r[1]*sr
			ry := r[0]*sr + r[1]*cr
			px := (rx+piv[0])*pose.ScaleX + pose.BodyX
			py := (ry+piv[1])*pose.ScaleY + pose.BodyY
			pz := r[2] + piv[2]

			w := math.Max(0.25, 1.0-pz/cam)
			sx := float64(cx) + (px/w)*scale
			sy := float64(cy) - (py/w)*scale

			// Directional turn shading (only delta from rest normal, matching bot-avatar.com).
			n0 := m.Nrm[idx]
			n2 := rot.MulVec(n0)
			d0 := math.Max(0, n0[0]*light[0]+n0[1]*light[1]+n0[2]*light[2])
			d2 := math.Max(0, n2[0]*light[0]+n2[1]*light[1]+n2[2]*light[2])
			delta := d2 - d0
			if delta > 0 {
				delta *= 0.3
			}
			shade := clamp(1.0+shadeK*delta, 0.65, 1.15)
			col := clampU8(255.0 * shade)

			return core.CanvasVertex{
				Position: core.Point{X: core.Points(sx), Y: core.Points(sy)},
				TexCoord: core.Point{
					X: core.Points(clamp(m.UV[idx][0]+uvOffX, 0, 1) * imgW),
					Y: core.Points(clamp(m.UV[idx][1]+uvOffY, 0, 1) * imgH),
				},
				Color: RGBA8(col, col, col, 255),
			}
		}
		for _, idx := range m.TriIdx {
			verts = append(verts, proj(idx))
		}
		d.DrawVertices(img, verts)
	}

	backDz := rig.BackDepth
	if backDz == 0 {
		backDz = -0.09
	}
	hairDz := rig.HairDepth
	if hairDz == 0 {
		hairDz = 0.08
	}

	drawMeshLayer(pack.Back, backDz, false, 0, 0)
	drawMeshLayer(pack.Face, 0, false, 0, 0)
	// Eyes: when open, render the sprite eye layer shifted by gaze (with lid squash);
	// when blinking or happy (^ ^), draw crisp eyelid arcs at the rig's eye anchors!
	if !pack.Eyes.Empty() && pose.Lid > 0.22 && pose.Bend < 0.45 {
		gazeShiftX := -pose.GazeX * 0.022
		gazeShiftY := -pose.GazeY * 0.015
		if rig.Eyes != nil && rig.Eyes.X[1] > 0 {
			gazeShiftX = -clamp(pose.GazeX*rig.Eyes.X[1]*1.15, rig.Eyes.X[0], rig.Eyes.X[1])
			gazeShiftY = -clamp(pose.GazeY*rig.Eyes.Y[1]*1.15, rig.Eyes.Y[0], rig.Eyes.Y[1])
		}
		drawMeshLayer(pack.Eyes, 0.015, false, gazeShiftX, gazeShiftY)
		if pose.Cut > 0.12 {
			drawPackEyeExpr(d, pack, pose, rot, cx, cy, scale, cam, cr, sr, true)
		}
	} else {
		drawPackEyeExpr(d, pack, pose, rot, cx, cy, scale, cam, cr, sr, false)
	}
	drawMeshLayer(pack.Front, hairDz, true, 0, 0)
}

func drawPackEyeExpr(
	d *core.Drawing,
	pack *LoadedPack,
	pose Pose,
	rot Mat3,
	cx, cy float32,
	scale, cam, cr, sr float64,
	angryOnly bool,
) {
	rig := pack.Rig
	eyeL, eyeR, eyeV := 0.37, 0.63, 0.64
	if rig.Eyes != nil && rig.Eyes.At[0] > 0 && rig.Eyes.At[1] > 0 {
		eyeL, eyeR, eyeV = rig.Eyes.At[0], rig.Eyes.At[1], rig.Eyes.At[2]
	}
	piv := [3]float64{rig.Head.X - 0.5, 0.5 - rig.Head.Y, 0}
	projUV := func(u, v float64) (float32, float32) {
		z := EvalDepth(rig, u, v) + 0.022
		q := [3]float64{(u - 0.5) - piv[0], (0.5 - v) - piv[1], z - piv[2]}
		r := rot.MulVec(q)
		rx := r[0]*cr - r[1]*sr
		ry := r[0]*sr + r[1]*cr
		px := (rx+piv[0])*pose.ScaleX + pose.BodyX
		py := (ry+piv[1])*pose.ScaleY + pose.BodyY
		pz := r[2] + piv[2]
		w := math.Max(0.25, 1.0-pz/cam)
		return float32(float64(cx) + (px/w)*scale), float32(float64(cy) - (py/w)*scale)
	}

	eyeCol := pack.EyeColor
	if eyeCol == 0 {
		eyeCol = core.RGB(0x3B4252)
	}
	hw := float32(scale * 0.052)
	d.Save()
	d.SetStrokeColor(eyeCol).SetLineCap(core.CapRound)
	for i, eu := range []float64{eyeL, eyeR} {
		ex, ey := projUV(eu+pose.GazeX*0.012, eyeV+pose.GazeY*0.008)
		if angryOnly {
			// Slanted angry brow lines above each eye.
			d.SetLineWidth(float32(math.Max(2.6, scale*0.013)))
			tilt := float32(pose.Cut * scale * 0.024)
			by := ey - float32(scale*0.048)
			d.BeginPath()
			if i == 0 {
				d.MoveTo(ex-hw*1.05, by-tilt*0.5).LineTo(ex+hw*0.95, by+tilt)
			} else {
				d.MoveTo(ex-hw*0.95, by+tilt).LineTo(ex+hw*1.05, by-tilt*0.5)
			}
			d.Stroke()
			continue
		}
		// Closed lid or happy ^ arc matching bot-avatar.com formedEye.
		d.SetLineWidth(float32(math.Max(3.0, scale*0.016)))
		arcH := float32(pose.Bend * scale * 0.042)
		d.BeginPath()
		d.MoveTo(ex-hw, ey+arcH*0.25)
		d.QuadTo(ex, ey-arcH*1.15, ex+hw, ey+arcH*0.25)
		d.Stroke()
	}
	d.Restore()
}

// drawProcedural25D renders the built-in customizable 2.5D Bot Avatar with
// true 3D-projected head rotation, parallax depth layers, hanging locks,
// and bot-avatar.com's exact eyelid/bend/cut expression geometry.
func drawProcedural25D(d *core.Drawing, cfg MakerConfig, pose Pose, cx, cy, size float32) {
	rot := HeadRotation(pose.Yaw, pose.Pitch)
	cam := 3.2
	r := float64(size) * 0.33 // base head radius in canvas units
	headDepth := cfg.HeadDepth
	if headDepth <= 0 {
		headDepth = 0.42
	}
	hairDepth := cfg.HairDepth
	if hairDepth <= 0 {
		hairDepth = 0.11
	}

	// Project a 3D point in head-local units (1.0 == head radius) onto canvas space.
	rollRad := pose.Roll * math.Pi / 180.0
	cr, sr := math.Cos(rollRad), math.Sin(rollRad)
	proj := func(x, y, z float64) (float32, float32, float64) {
		p := rot.MulVec([3]float64{x, y, z})
		rx := p[0]*cr - p[1]*sr
		ry := p[0]*sr + p[1]*cr
		px := rx*pose.ScaleX + pose.BodyX*2.2
		py := ry*pose.ScaleY + pose.BodyY*2.2
		pz := p[2]
		w := math.Max(0.4, 1.0-(pz*headDepth)/cam)
		sx := float64(cx) + (px/w)*r
		sy := float64(cy) - (py/w)*r
		return float32(sx), float32(sy), 1.0 / w
	}

	// Turn shading delta (left vs right cheek lighting shift when head rotates).
	yawNorm := clamp(pose.Yaw/22.0, -1, 1)
	pitchNorm := clamp(pose.Pitch/16.0, -1, 1)
	shade := cfg.ShadeStrength
	if shade <= 0 {
		shade = 0.45
	}

	// 1. NECK & SHOULDERS (stays anchored below head for crisp 2.5D parallax).
	d.Save()
	bodyX := cx + float32(pose.BodyX*float64(size)*0.45)
	bodyY := cy + float32(r*0.92) - float32(pose.BodyY*float64(size)*0.22)
	// Shoulders
	d.SetFillColor(rgbMul(cfg.OutfitHex, 1.0))
	d.BeginPath()
	d.MoveTo(bodyX-float32(r*0.86), bodyY+float32(r*0.62))
	d.QuadTo(bodyX-float32(r*0.72), bodyY+float32(r*0.14), bodyX-float32(r*0.24), bodyY+float32(r*0.08))
	d.LineTo(bodyX+float32(r*0.24), bodyY+float32(r*0.08))
	d.QuadTo(bodyX+float32(r*0.72), bodyY+float32(r*0.14), bodyX+float32(r*0.86), bodyY+float32(r*0.62))
	d.ClosePath().Fill()
	// Collar accent
	d.SetStrokeColor(rgbAlpha(cfg.AccentHex, 170)).SetLineWidth(float32(r * 0.055))
	d.BeginPath()
	d.MoveTo(bodyX-float32(r*0.26), bodyY+float32(r*0.12))
	d.QuadTo(bodyX, bodyY+float32(r*0.30), bodyX+float32(r*0.26), bodyY+float32(r*0.12))
	d.Stroke()
	// Neck shadow
	d.SetFillColor(rgbMul(cfg.SkinHex, 0.88))
	d.BeginPath().RoundRect(bodyX-float32(r*0.21), bodyY-float32(r*0.16), float32(r*0.42), float32(r*0.32), float32(r*0.12)).Fill()
	d.Restore()

	// 2. BACK HAIR / BACK SHELL (depth = -0.68, moves OPPOSITE to face turn!).
	bx, by, bs := proj(0, 0.06, -0.68)
	d.Save()
	switch cfg.Style {
	case StyleBobBun:
		// Iconic top hair bun (depth -0.25, high on crown — shifts beautifully with yaw/pitch!)
		bunX, bunY, bunS := proj(0, 1.18, -0.22)
		d.SetFillColor(rgbMul(cfg.HairDarkHex, 0.95))
		d.BeginPath().Ellipse(bunX, bunY, float32(r*0.38*bunS), float32(r*0.33*bunS)).Fill()
		d.SetFillColor(rgbMul(cfg.HairHex, 1.0))
		d.BeginPath().Ellipse(bunX-float32(yawNorm*r*0.04), bunY-float32(r*0.03), float32(r*0.32*bunS), float32(r*0.26*bunS)).Fill()
		// Hair tie accent
		tieX, tieY, tieS := proj(0, 0.93, -0.15)
		d.SetStrokeColor(rgbMul(cfg.AccentHex, 1.0)).SetLineWidth(float32(r * 0.08 * tieS)).SetLineCap(core.CapRound)
		d.BeginPath().MoveTo(tieX-float32(r*0.24*tieS), tieY).QuadTo(tieX, tieY+float32(r*0.06), tieX+float32(r*0.24*tieS), tieY).Stroke()

		// Back bob volume
		d.SetFillColor(rgbMul(cfg.HairDarkHex, 0.92))
		d.BeginPath().Ellipse(bx, by+float32(r*0.08), float32(r*1.16*bs), float32(r*1.12*bs)).Fill()
	case StyleLong:
		// Flowing back hair curtains with gentle swing
		sw := float32(pose.LockSwing * r * 0.85)
		d.SetFillColor(rgbMul(cfg.HairDarkHex, 0.96))
		d.BeginPath()
		d.MoveTo(bx-float32(r*1.12*bs), by-float32(r*0.15))
		d.QuadTo(bx-float32(r*1.26*bs)+sw, by+float32(r*0.85), bx-float32(r*0.85*bs)+sw*1.4, by+float32(r*1.42))
		d.QuadTo(bx+sw, by+float32(r*1.52), bx+float32(r*0.85*bs)+sw*1.4, by+float32(r*1.42))
		d.QuadTo(bx+float32(r*1.26*bs)+sw, by+float32(r*0.85), bx+float32(r*1.12*bs), by-float32(r*0.15))
		d.ClosePath().Fill()
		d.BeginPath().Ellipse(bx, by+float32(r*0.02), float32(r*1.18*bs), float32(r*1.08*bs)).Fill()
	case StyleCyber:
		// Outer metallic shell + neon glowing rim
		d.SetFillColor(rgbMul(cfg.HairDarkHex, 1.0))
		d.BeginPath().Ellipse(bx, by, float32(r*1.14*bs), float32(r*1.04*bs)).Fill()
		d.SetStrokeColor(rgbAlpha(cfg.AccentHex, 140)).SetLineWidth(float32(r * 0.04))
		d.BeginPath().Ellipse(bx, by, float32(r*1.14*bs), float32(r*1.04*bs)).Stroke()
	case StyleMintBot:
		// Playful twin fox/cat ear tufts projected in 3D
		for _, side := range []float64{-1, 1} {
			ex, ey, _ := proj(side*0.68, 0.95, -0.05)
			tx, ty, _ := proj(side*0.92, 1.48, -0.18)
			bx2, by2, _ := proj(side*0.26, 0.88, -0.05)
			d.SetFillColor(rgbMul(cfg.HairHex, 0.96))
			d.BeginPath().MoveTo(ex, ey).LineTo(tx, ty).LineTo(bx2, by2).ClosePath().Fill()
			d.SetFillColor(rgbAlpha(cfg.AccentHex, 150))
			d.BeginPath().MoveTo(ex*0.82+tx*0.18, ey*0.82+ty*0.18).
				LineTo(tx*0.82+bx2*0.18, ty*0.82+by2*0.18).
				LineTo(bx2*0.78+ex*0.22, by2*0.78+ey*0.22).ClosePath().Fill()
		}
		d.SetFillColor(rgbMul(cfg.HairDarkHex, 0.95))
		d.BeginPath().Ellipse(bx, by+float32(r*0.06), float32(r*1.15*bs), float32(r*1.08*bs)).Fill()
	}
	d.Restore()

	// 3. EARS / CYBER HEADSET PODS (depth = 0.0, left & right sides).
	for _, side := range []float64{-1, 1} {
		ex, ey, es := proj(side*0.96, -0.06, -0.06)
		d.Save()
		if cfg.Style == StyleCyber {
			d.SetFillColor(rgbMul(cfg.HairHex, 1.05))
			d.BeginPath().Ellipse(ex, ey, float32(r*0.22*es), float32(r*0.36*es)).Fill()
			d.SetStrokeColor(rgbMul(cfg.AccentHex, 1.0)).SetLineWidth(float32(r * 0.045))
			d.BeginPath().Ellipse(ex, ey, float32(r*0.13*es), float32(r*0.24*es)).Stroke()
		} else {
			d.SetFillColor(rgbMul(cfg.SkinHex, 0.94))
			d.BeginPath().Ellipse(ex, ey, float32(r*0.18*es), float32(r*0.24*es)).Fill()
		}
		d.Restore()
	}

	// 4. FACE / SKULL ELLIPSOID (projected center + directional turn shading).
	fx, fy, fs := proj(0, 0, 0.25)
	faceRX := float32(r * 0.95 * fs)
	faceRY := float32(r * 0.93 * fs)
	d.Save()
	// Base skin / visor gradient shifted with head turn (bot-avatar shading principle).
	gradOffX := float32(-yawNorm * r * 0.35)
	gradOffY := float32(-pitchNorm * r * 0.25)
	skinLit := rgbMul(cfg.SkinHex, 1.0+shade*0.08)
	skinMid := rgbMul(cfg.SkinHex, 1.0)
	skinDim := rgbMul(cfg.SkinHex, 1.0-shade*0.24)
	d.SetFillGradient(core.CanvasRadial(
		fx+gradOffX-faceRX*0.15, fy+gradOffY-faceRY*0.2, faceRX*0.1,
		fx, fy, faceRX*1.15,
		core.GradientStop{Offset: 0, Color: skinLit},
		core.GradientStop{Offset: 0.72, Color: skinMid},
		core.GradientStop{Offset: 1, Color: skinDim},
	))
	// Slight anime chin taper using smooth Bezier head silhouette.
	d.BeginPath()
	d.MoveTo(fx, fy-faceRY)
	d.CubicTo(fx+faceRX*0.92, fy-faceRY, fx+faceRX*1.04, fy-faceRY*0.1, fx+faceRX*0.84, fy+faceRY*0.58)
	d.QuadTo(fx+faceRX*0.42, fy+faceRY*1.04, fx, fy+faceRY*1.05)
	d.QuadTo(fx-faceRX*0.42, fy+faceRY*1.04, fx-faceRX*0.84, fy+faceRY*0.58)
	d.CubicTo(fx-faceRX*1.04, fy-faceRY*0.1, fx-faceRX*0.92, fy-faceRY, fx, fy-faceRY)
	d.ClosePath().Fill()

	if cfg.Style == StyleCyber {
		// Glossy glass visor bezel inside cyber bot head.
		vx, vy, vs := proj(0, -0.02, 0.52)
		d.SetFillColor(core.RGB(0x06080E))
		d.BeginPath().RoundRect(vx-float32(r*0.74*vs), vy-float32(r*0.46*vs), float32(r*1.48*vs), float32(r*0.90*vs), float32(r*0.36*vs)).Fill()
		d.SetStrokeColor(rgbAlpha(cfg.AccentHex, 150)).SetLineWidth(float32(r * 0.03))
		d.BeginPath().RoundRect(vx-float32(r*0.74*vs), vy-float32(r*0.46*vs), float32(r*1.48*vs), float32(r*0.90*vs), float32(r*0.36*vs)).Stroke()
	} else {
		// Subtle warm face outline
		d.SetStrokeColor(rgbMul(cfg.SkinHex, 0.78)).SetLineWidth(float32(r * 0.025))
		d.Stroke()
	}

	// Cheek blush (projected on face surface).
	if pose.Blush > 0.05 && cfg.Style != StyleCyber {
		blushA := uint8(clamp(pose.Blush*105, 0, 140))
		for _, side := range []float64{-1, 1} {
			chX, chY, chS := proj(side*0.48, -0.24, 0.72)
			d.SetFillGradient(core.CanvasRadial(chX, chY, 0, chX, chY, float32(r*0.20*chS),
				core.GradientStop{Offset: 0, Color: RGBA8(255, 128, 152, blushA)},
				core.GradientStop{Offset: 1, Color: RGBA8(255, 128, 152, 0)},
			))
			d.BeginPath().Ellipse(chX, chY, float32(r*0.20*chS), float32(r*0.12*chS)).Fill()
		}
	}
	d.Restore()

	// 5. EXPRESSIVE 2.5D EYES (bot-avatar.com lid / bend / cut + independent gaze shift!).
	eyeScale := cfg.EyeScale
	if eyeScale <= 0 {
		eyeScale = 1.0
	}
	for _, side := range []float64{-1, 1} {
		// Eye socket on the curved skull surface (depth 0.85).
		ex, ey, es := proj(side*0.36, -0.03, 0.85)
		// Foreshorten horizontal eye width slightly when turning away for 2.5D realism.
		foreshorten := 1.0 - math.Abs(yawNorm)*0.16
		if side*yawNorm > 0 {
			foreshorten += 0.05
		}
		ew := float32(r * 0.21 * eyeScale * es * foreshorten)
		eh := float32(r * 0.26 * eyeScale * es)

		// Gaze offset inside eye socket.
		gx := float32(pose.GazeX) * ew * 0.42
		gy := float32(pose.GazeY) * eh * 0.32

		drawFormedEye(d, cfg, ex, ey, ew, eh, gx, gy, side > 0, pose)
	}

	// 6. EXPRESSIVE MOUTH (projected on lower face surface).
	mx, my, ms := proj(0, -0.44, 0.84)
	drawMouth(d, cfg, mx, my, float32(r*0.20*ms), pose)

	// 7. FRONT HAIR / BANGS & HANGING SIDE LOCKS (highest Z = +0.95 + hairDepth!).
	if cfg.Style != StyleCyber {
		drawFrontHairAndLocks(d, cfg, pose, proj, r, hairDepth)
	} else {
		// Cyber visor forehead indicator & specular sweep.
		hx, hy, hs := proj(0, 0.62, 0.90)
		accent := StateAccent(pose.State)
		d.Save()
		d.SetFillColor(accent)
		d.BeginPath().RoundRect(hx-float32(r*0.22*hs), hy-float32(r*0.04*hs), float32(r*0.44*hs), float32(r*0.08*hs), float32(r*0.04*hs)).Fill()
		d.Restore()
	}
}

func drawFormedEye(d *core.Drawing, cfg MakerConfig, x, y, rx, ry, gx, gy float32, isRight bool, pose Pose) {
	lid := pose.Lid
	bend := pose.Bend
	cut := pose.Cut

	d.Save()
	// Closed / Happy ^ arc stroke (matching bot-avatar.com's formedEye shader).
	if lid < 0.22 || bend > 0.45 {
		strokeCol := rgbMul(cfg.EyeHex, 0.65)
		if cfg.Style == StyleCyber {
			strokeCol = StateAccent(pose.State)
		}
		d.SetStrokeColor(strokeCol).SetLineWidth(float32(math.Max(2.5, float64(rx)*0.24))).SetLineCap(core.CapRound)
		hw := rx * 0.95
		arcH := float32(bend) * ry * 0.68
		d.BeginPath()
		d.MoveTo(x-hw, y+arcH*0.25)
		d.QuadTo(x, y-arcH*1.15, x+hw, y+arcH*0.25)
		d.Stroke()
		d.Restore()
		return
	}

	// Open eye squashed vertically by lid openness.
	curRY := ry * float32(clamp(lid, 0.12, 1.12))

	if cfg.Style == StyleCyber {
		// Glowing OLED cyber eyes (high contrast on #000000!).
		glowCol := StateAccent(pose.State)
		if pose.State == StateIdle {
			glowCol = rgbMul(cfg.EyeHex, 1.0)
		}
		// Outer halo
		d.SetFillGradient(core.CanvasRadial(x+gx, y+gy, curRY*0.1, x+gx, y+gy, rx*1.55,
			core.GradientStop{Offset: 0, Color: WithAlpha(glowCol, 110)},
			core.GradientStop{Offset: 1, Color: WithAlpha(glowCol, 0)},
		))
		d.BeginPath().Arc(x+gx, y+gy, rx*1.55, 0, float32(math.Pi*2), false).Fill()

		// Glowing pill eye
		d.SetFillColor(glowCol)
		d.BeginPath().Ellipse(x+gx, y+gy, rx*0.82, curRY*0.92).Fill()
		// Crisp white core catchlight
		d.SetFillColor(RGBA8(255, 255, 255, 220))
		d.BeginPath().Ellipse(x+gx-rx*0.22, y+gy-curRY*0.26, rx*0.22, curRY*0.22).Fill()
	} else {
		// Sclera (soft white)
		d.SetFillColor(core.RGB(0xFFFFFF))
		d.BeginPath().Ellipse(x, y, rx*1.02, curRY*1.02).Fill()

		// Clip to sclera so iris stays cleanly inside eye while gazing.
		d.BeginPath().Ellipse(x, y, rx*1.02, curRY*1.02).Clip()

		// Layered iris
		ix, iy := x+gx, y+gy
		irisRX, irisRY := rx*0.76, curRY*0.86
		d.SetFillGradient(core.CanvasLinear(ix, iy-irisRY, ix, iy+irisRY,
			core.GradientStop{Offset: 0, Color: rgbMul(cfg.EyeHex, 0.65)},
			core.GradientStop{Offset: 0.55, Color: rgbMul(cfg.EyeHex, 1.0)},
			core.GradientStop{Offset: 1, Color: rgbMul(cfg.EyeHex, 1.38)},
		))
		d.BeginPath().Ellipse(ix, iy, irisRX, irisRY).Fill()

		// Deep pupil
		d.SetFillColor(rgbMul(cfg.EyeHex, 0.35))
		d.BeginPath().Ellipse(ix, iy+irisRY*0.05, irisRX*0.44, irisRY*0.46).Fill()

		// Dual specular catchlights
		d.SetFillColor(RGBA8(255, 255, 255, 240))
		d.BeginPath().Arc(ix-irisRX*0.30, iy-irisRY*0.30, rx*0.22, 0, float32(math.Pi*2), false).Fill()
		d.SetFillColor(RGBA8(255, 255, 255, 190))
		d.BeginPath().Arc(ix+irisRX*0.26, iy+irisRY*0.30, rx*0.10, 0, float32(math.Pi*2), false).Fill()
	}

	// Angry slanted upper lid cut (bot-avatar.com's cut uniform!).
	if cut > 0.05 {
		d.SetFillColor(rgbMul(cfg.SkinHex, 1.0))
		if cfg.Style == StyleCyber {
			d.SetFillColor(core.RGB(0x06080E))
		}
		drop := float32(cut) * curRY * 0.95
		d.BeginPath()
		if isRight {
			d.MoveTo(x-rx*1.2, y-curRY*1.3)
			d.LineTo(x+rx*1.2, y-curRY*1.3)
			d.LineTo(x+rx*1.2, y-curRY*0.55)
			d.LineTo(x-rx*1.2, y-curRY*0.55+drop)
		} else {
			d.MoveTo(x-rx*1.2, y-curRY*1.3)
			d.LineTo(x+rx*1.2, y-curRY*1.3)
			d.LineTo(x+rx*1.2, y-curRY*0.55+drop)
			d.LineTo(x-rx*1.2, y-curRY*0.55)
		}
		d.ClosePath().Fill()
	}
	d.Restore()

	// Upper eyelash arc (non-cyber styles).
	if cfg.Style != StyleCyber {
		d.Save()
		d.SetStrokeColor(rgbMul(cfg.HairDarkHex, 0.72)).SetLineWidth(float32(math.Max(2.2, float64(rx)*0.16))).SetLineCap(core.CapRound)
		d.BeginPath()
		if cut > 0.15 {
			drop := float32(cut) * curRY * 0.65
			if isRight {
				d.MoveTo(x-rx*0.95, y-curRY*0.45+drop)
				d.LineTo(x+rx*0.95, y-curRY*0.72)
			} else {
				d.MoveTo(x-rx*0.95, y-curRY*0.72)
				d.LineTo(x+rx*0.95, y-curRY*0.45+drop)
			}
		} else {
			d.MoveTo(x-rx*1.02, y-curRY*0.18)
			d.QuadTo(x, y-curRY*1.15, x+rx*1.02, y-curRY*0.18)
		}
		d.Stroke()
		d.Restore()
	}
}

func drawMouth(d *core.Drawing, cfg MakerConfig, x, y, w float32, pose Pose) {
	d.Save()
	strokeCol := rgbMul(cfg.HairDarkHex, 0.75)
	if cfg.Style == StyleCyber {
		strokeCol = StateAccent(pose.State)
	}
	d.SetStrokeColor(strokeCol).SetLineWidth(float32(math.Max(2.0, float64(w)*0.12))).SetLineCap(core.CapRound)

	if pose.MouthOpen > 0.35 && pose.MouthMood > 0.4 {
		// Happy open smile
		d.SetFillColor(core.RGB(0xE06D82))
		if cfg.Style == StyleCyber {
			d.SetFillColor(strokeCol)
		}
		h := w * float32(0.55+pose.MouthOpen*0.4)
		d.BeginPath()
		d.MoveTo(x-w*0.78, y-h*0.15)
		d.QuadTo(x, y+h*1.15, x+w*0.78, y-h*0.15)
		d.ClosePath().Fill().Stroke()
	} else if pose.MouthOpen > 0.4 {
		// Surprised 'o' mouth
		d.SetFillColor(core.RGB(0xD96E7F))
		if cfg.Style == StyleCyber {
			d.SetFillColor(strokeCol)
		}
		d.BeginPath().Ellipse(x, y+w*0.1, w*0.32, w*0.38).Fill().Stroke()
	} else {
		// Curved smile / neutral / frown
		curve := float32(pose.MouthMood) * w * 0.55
		d.BeginPath()
		d.MoveTo(x-w*0.62, y)
		d.QuadTo(x, y+curve, x+w*0.62, y)
		d.Stroke()
	}
	d.Restore()
}

func drawFrontHairAndLocks(
	d *core.Drawing,
	cfg MakerConfig,
	pose Pose,
	proj func(x, y, z float64) (float32, float32, float64),
	r, hairDepth float64,
) {
	zFront := 0.92 + hairDepth*1.6

	// Hanging side locks on left and right, swinging with pose.LockSwing!
	lockLen := 1.15
	if cfg.Style == StyleLong {
		lockLen = 1.55
	}
	swingDx := math.Sin(pose.LockSwing) * lockLen * 0.72
	for _, side := range []float64{-1, 1} {
		rx0, ry0, rs0 := proj(side*0.84, 0.32, 0.42)
		midX, midY, _ := proj(side*0.94+swingDx*0.45, -0.32, 0.56)
		tipX, tipY, _ := proj(side*0.78+swingDx, -0.32-lockLen*0.65, 0.62)
		inX, inY, _ := proj(side*0.64+swingDx*0.3, -0.18, 0.58)

		d.Save()
		d.SetFillColor(rgbMul(cfg.HairHex, 0.96))
		d.BeginPath()
		d.MoveTo(rx0-float32(side*r*0.18*rs0), ry0-float32(r*0.20))
		d.QuadTo(midX+float32(side*r*0.16), midY, tipX, tipY)
		d.QuadTo(inX, inY+float32(r*0.18), rx0-float32(side*r*0.24*rs0), ry0+float32(r*0.05))
		d.ClosePath().Fill()
		d.SetStrokeColor(rgbMul(cfg.HairDarkHex, 0.82)).SetLineWidth(float32(r * 0.025))
		d.Stroke()
		d.Restore()
	}

	// Crown & layered front bangs projected forward at zFront for juicy 2.5D parallax.
	topX, topY, topS := proj(0, 0.96, 0.35)
	lX, lY, _ := proj(-0.98, 0.20, 0.38)
	rX, rY, _ := proj(0.98, 0.20, 0.38)
	b1X, b1Y, _ := proj(-0.52, 0.26, zFront)
	b2X, b2Y, _ := proj(-0.14, 0.14, zFront+0.06)
	b3X, b3Y, _ := proj(0.24, 0.18, zFront+0.04)
	b4X, b4Y, _ := proj(0.62, 0.28, zFront)

	d.Save()
	d.SetFillGradient(core.CanvasLinear(topX, topY-float32(r*0.2), topX, b2Y+float32(r*0.2),
		core.GradientStop{Offset: 0, Color: rgbMul(cfg.HairHex, 1.06)},
		core.GradientStop{Offset: 1, Color: rgbMul(cfg.HairHex, 0.94)},
	))
	d.BeginPath()
	d.MoveTo(lX, lY)
	d.CubicTo(lX-float32(r*0.12), topY+float32(r*0.06), topX-float32(r*0.62*topS), topY-float32(r*0.12), topX, topY-float32(r*0.14))
	d.CubicTo(topX+float32(r*0.62*topS), topY-float32(r*0.12), rX+float32(r*0.12), topY+float32(r*0.06), rX, rY)
	// Jagged bangs tips across the forehead
	d.QuadTo((rX+b4X)*0.5, b4Y-float32(r*0.06), b4X, b4Y)
	d.QuadTo((b4X+b3X)*0.5, b3Y-float32(r*0.14), b3X, b3Y)
	d.QuadTo((b3X+b2X)*0.5, b2Y-float32(r*0.16), b2X, b2Y)
	d.QuadTo((b2X+b1X)*0.5, b1Y-float32(r*0.14), b1X, b1Y)
	d.QuadTo((b1X+lX)*0.5, lY-float32(r*0.04), lX, lY)
	d.ClosePath().Fill()

	// Glossy anime hair highlight ribbon
	hl1X, hl1Y, _ := proj(-0.56, 0.56, zFront*0.85)
	hl2X, hl2Y, _ := proj(0.0, 0.66, zFront*0.92)
	hl3X, hl3Y, _ := proj(0.56, 0.56, zFront*0.85)
	d.SetStrokeColor(rgbAlpha(cfg.HairLightHex, 155)).SetLineWidth(float32(r * 0.075)).SetLineCap(core.CapRound)
	d.BeginPath().MoveTo(hl1X, hl1Y).QuadTo(hl2X, hl2Y, hl3X, hl3Y).Stroke()
	d.Restore()
}
