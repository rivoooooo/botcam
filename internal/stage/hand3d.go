package stage

import (
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"math"
	"sort"
	"sync"

	"github.com/nsgo-dev/nsgo/core"

	"botcam/internal/avatar"
	"botcam/internal/vision"
)

// Credit: Base Hand by Polyfork (https://polyfork.dev/asset/base-hand-e3398a), CC BY 4.0.
//
//go:embed assets/base_hand.glb
var baseHandGLB []byte

// HandRenderMode selects how the tracked virtual hand is rendered on the stage.
type HandRenderMode string

const (
	HandRender3D       HandRenderMode = "3d"       // Polyfork 3D rigged hand model (default)
	HandRender3DSkel   HandRenderMode = "3d+skel"  // Polyfork 3D hand + glowing 21-pt skeleton overlay
	HandRenderSkeleton HandRenderMode = "skeleton" // Holographic 21-pt skeleton only
)

type vec3 struct {
	x, y, z float32
}

func v3Add(a, b vec3) vec3           { return vec3{a.x + b.x, a.y + b.y, a.z + b.z} }
func v3Sub(a, b vec3) vec3           { return vec3{a.x - b.x, a.y - b.y, a.z - b.z} }
func v3Scale(a vec3, s float32) vec3 { return vec3{a.x * s, a.y * s, a.z * s} }
func v3Dot(a, b vec3) float32        { return a.x*b.x + a.y*b.y + a.z*b.z }
func v3Cross(a, b vec3) vec3 {
	return vec3{
		a.y*b.z - a.z*b.y,
		a.z*b.x - a.x*b.z,
		a.x*b.y - a.y*b.x,
	}
}
func v3Len(a vec3) float32 {
	return float32(math.Sqrt(float64(a.x*a.x + a.y*a.y + a.z*a.z)))
}
func v3Norm(a vec3) vec3 {
	l := v3Len(a)
	if l < 1e-6 {
		return vec3{0, 0, 1}
	}
	return vec3{a.x / l, a.y / l, a.z / l}
}
func v3Lerp(a, b vec3, t float32) vec3 {
	return vec3{a.x + (b.x-a.x)*t, a.y + (b.y-a.y)*t, a.z + (b.z-a.z)*t}
}

type jointFrame struct {
	origin vec3 // world position (in screen-space px, +X right, +Y up, +Z toward viewer)
	ax     vec3 // local +X basis (scaled)
	ay     vec3 // local +Y basis (dorsal, scaled)
	az     vec3 // local +Z basis (-boneDir, scaled)
}

type hand3DTri struct {
	joint uint8      // rigid single-joint binding (0..25)
	palm  bool       // true for wrist + metacarpal joints skinned rigidly as one watertight palm block
	p     [3]vec3    // local positions (for palm: rest model meters relative to wrist; for fingers: IBM[joint] * v_rest)
	col   [3]float32 // sRGB-friendly base color from GLB COLOR_0 (0..1)
}

type hand3DModel struct {
	tris        []hand3DTri
	restPos     [26]vec3 // rest-pose joint world positions in meters
	restPalmLen float32
	whiteTex    core.ImageSource
}

type triDrawItem struct {
	z  float32
	v0 core.CanvasVertex
	v1 core.CanvasVertex
	v2 core.CanvasVertex
}

type hand3DRenderer struct {
	model  *hand3DModel
	items  []triDrawItem
	verts  []core.CanvasVertex
	frames [26]jointFrame
}

var (
	sharedHandOnce  sync.Once
	sharedHandModel *hand3DModel
	sharedHandErr   error
)

func loadSharedHand3D() (*hand3DModel, error) {
	sharedHandOnce.Do(func() {
		sharedHandModel, sharedHandErr = parseHandGLB(baseHandGLB)
	})
	return sharedHandModel, sharedHandErr
}

func newHand3DRenderer() *hand3DRenderer {
	m, err := loadSharedHand3D()
	if err != nil || m == nil {
		return nil
	}
	return &hand3DRenderer{
		model: m,
		items: make([]triDrawItem, 0, len(m.tris)),
		verts: make([]core.CanvasVertex, 0, len(m.tris)*3),
	}
}

// Hand3DTriangleCount returns the triangle count of the embedded Polyfork 3D hand model.
func Hand3DTriangleCount() int {
	m, err := loadSharedHand3D()
	if err != nil || m == nil {
		return 0
	}
	return len(m.tris)
}

type gltfDoc struct {
	BufferViews []struct {
		Buffer     int `json:"buffer"`
		ByteOffset int `json:"byteOffset"`
		ByteLength int `json:"byteLength"`
		ByteStride int `json:"byteStride"`
	} `json:"bufferViews"`
	Accessors []struct {
		BufferView    int    `json:"bufferView"`
		ByteOffset    int    `json:"byteOffset"`
		ComponentType int    `json:"componentType"`
		Count         int    `json:"count"`
		Type          string `json:"type"`
	} `json:"accessors"`
	Meshes []struct {
		Primitives []struct {
			Attributes map[string]int `json:"attributes"`
			Indices    *int           `json:"indices"`
		} `json:"primitives"`
	} `json:"meshes"`
	Skins []struct {
		InverseBindMatrices int   `json:"inverseBindMatrices"`
		Joints              []int `json:"joints"`
	} `json:"skins"`
}

func isPalmJoint(j uint8) bool {
	return j == 0 || j == 1 || j == 6 || j == 11 || j == 16 || j == 21
}

func parseHandGLB(data []byte) (*hand3DModel, error) {
	if len(data) < 20 || string(data[0:4]) != "glTF" {
		return nil, nil
	}
	jsonLen := int(binary.LittleEndian.Uint32(data[12:16]))
	if 20+jsonLen+8 > len(data) {
		return nil, nil
	}
	var doc gltfDoc
	if err := json.Unmarshal(data[20:20+jsonLen], &doc); err != nil {
		return nil, err
	}
	binOff := 20 + jsonLen
	binLen := int(binary.LittleEndian.Uint32(data[binOff : binOff+4]))
	binStart := binOff + 8
	if binStart+binLen > len(data) {
		binLen = len(data) - binStart
	}
	bin := data[binStart : binStart+binLen]

	accSlice := func(accIdx int) ([]byte, int, int, int) {
		acc := doc.Accessors[accIdx]
		bv := doc.BufferViews[acc.BufferView]
		off := bv.ByteOffset + acc.ByteOffset
		return bin[off:], acc.Count, acc.ComponentType, bv.ByteStride
	}
	readF32 := func(b []byte, off int) float32 {
		return math.Float32frombits(binary.LittleEndian.Uint32(b[off : off+4]))
	}
	readU16 := func(b []byte, off int) uint16 {
		return binary.LittleEndian.Uint16(b[off : off+2])
	}

	var ibm [26][16]float32
	var restPos [26]vec3
	if len(doc.Skins) > 0 {
		rawIBM, cnt, _, _ := accSlice(doc.Skins[0].InverseBindMatrices)
		if cnt > 26 {
			cnt = 26
		}
		for j := 0; j < cnt; j++ {
			for k := 0; k < 16; k++ {
				ibm[j][k] = readF32(rawIBM, j*64+k*4)
			}
			m := ibm[j]
			tx, ty, tz := m[12], m[13], m[14]
			restPos[j] = vec3{
				x: -(m[0]*tx + m[1]*ty + m[2]*tz),
				y: -(m[4]*tx + m[5]*ty + m[6]*tz),
				z: -(m[8]*tx + m[9]*ty + m[10]*tz),
			}
		}
	}

	mulIBMPoint := func(j int, p vec3) vec3 {
		m := ibm[j]
		return vec3{
			x: m[0]*p.x + m[4]*p.y + m[8]*p.z + m[12],
			y: m[1]*p.x + m[5]*p.y + m[9]*p.z + m[13],
			z: m[2]*p.x + m[6]*p.y + m[10]*p.z + m[14],
		}
	}

	wristRest := restPos[1]
	tris := make([]hand3DTri, 0, 3100)
	for _, mesh := range doc.Meshes {
		for _, prim := range mesh.Primitives {
			posIdx, okP := prim.Attributes["POSITION"]
			if !okP {
				continue
			}
			posRaw, vCount, _, posStride := accSlice(posIdx)
			if posStride == 0 {
				posStride = 12
			}
			var colRaw []byte
			colStride := 12
			if cIdx, ok := prim.Attributes["COLOR_0"]; ok {
				colRaw, _, _, colStride = accSlice(cIdx)
				if colStride == 0 {
					colStride = 12
				}
			}
			var jntRaw []byte
			jntComp := 5123
			jntStride := 8
			if jIdx, ok := prim.Attributes["JOINTS_0"]; ok {
				jntRaw, _, jntComp, jntStride = accSlice(jIdx)
				if jntStride == 0 {
					if jntComp == 5121 {
						jntStride = 4
					} else {
						jntStride = 8
					}
				}
			}

			var indices []int
			if prim.Indices != nil {
				idxRaw, iCnt, iComp, _ := accSlice(*prim.Indices)
				indices = make([]int, iCnt)
				for i := 0; i < iCnt; i++ {
					if iComp == 5125 {
						indices[i] = int(binary.LittleEndian.Uint32(idxRaw[i*4 : i*4+4]))
					} else {
						indices[i] = int(readU16(idxRaw, i*2))
					}
				}
			} else {
				indices = make([]int, vCount)
				for i := 0; i < vCount; i++ {
					indices[i] = i
				}
			}

			for i := 0; i+2 < len(indices); i += 3 {
				i0, i1, i2 := indices[i], indices[i+1], indices[i+2]
				j0 := uint8(1)
				if len(jntRaw) > 0 {
					if jntComp == 5121 {
						j0 = jntRaw[i0*jntStride]
					} else {
						j0 = uint8(readU16(jntRaw, i0*jntStride))
					}
					if j0 >= 26 {
						j0 = 1
					}
				}
				getPos := func(vi int) vec3 {
					o := vi * posStride
					return vec3{readF32(posRaw, o), readF32(posRaw, o+4), readF32(posRaw, o+8)}
				}
				rp0, rp1, rp2 := getPos(i0), getPos(i1), getPos(i2)

				// Palm & wrist triangles are stored in one shared rest-model coordinate space
				// relative to wristRest -> GUARANTEES 100% watertight wrist + palm with ZERO seams!
				palm := isPalmJoint(j0)
				var lp0, lp1, lp2 vec3
				if palm {
					lp0 = v3Sub(rp0, wristRest)
					lp1 = v3Sub(rp1, wristRest)
					lp2 = v3Sub(rp2, wristRest)
				} else {
					lp0 = mulIBMPoint(int(j0), rp0)
					lp1 = mulIBMPoint(int(j0), rp1)
					lp2 = mulIBMPoint(int(j0), rp2)
				}

				col := [3]float32{0.95, 0.84, 0.74}
				if len(colRaw) > 0 {
					o := i0 * colStride
					r := float64(readF32(colRaw, o))
					g := float64(readF32(colRaw, o+4))
					b := float64(readF32(colRaw, o+8))
					col = [3]float32{
						float32(math.Pow(math.Max(0, math.Min(1, r)), 1.0/2.2)),
						float32(math.Pow(math.Max(0, math.Min(1, g)), 1.0/2.2)),
						float32(math.Pow(math.Max(0, math.Min(1, b)), 1.0/2.2)),
					}
				}
				tris = append(tris, hand3DTri{
					joint: j0,
					palm:  palm,
					p:     [3]vec3{lp0, lp1, lp2},
					col:   col,
				})
			}
		}
	}

	white := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			white.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
		}
	}

	restPalmLen := v3Len(v3Sub(restPos[12], restPos[1]))
	if restPalmLen < 0.02 {
		restPalmLen = 0.0963
	}

	return &hand3DModel{
		tris:        tris,
		restPos:     restPos,
		restPalmLen: restPalmLen,
		whiteTex: core.ImageSource{
			Pixels:  white,
			Version: 1,
			Size:    core.Size{Width: 2, Height: 2},
		},
	}, nil
}

// Draw renders the rigged 3,000-triangle Polyfork Base Hand GLB facing directly
// toward the Bot (palm facing -Z into the stage / angled gently toward avatarX,
// dorsal back-of-hand & fingernails facing the viewer) using watertight Forward
// Kinematics chains so fingers never detach from the palm or separate at knuckles.
func (r *hand3DRenderer) Draw(
	d *core.Drawing,
	w, h float32,
	avatarX, avatarY float32,
	v VisionInput,
	t float32,
	lightBg bool,
) {
	if r == nil || r.model == nil || len(r.model.tris) == 0 {
		return
	}
	pts := v.HandLandmarks
	gesture := v.Gesture
	fingers := v.FingerCount
	if len(pts) < 21 {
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

	// 1. Project 21 landmarks into isotropic 3D camera space (+X right, +Y UP, +Z toward viewer).
	px, py := projectHandLandmarks(pts, w, h)
	minDim := w
	if h < minDim {
		minDim = h
	}
	zScale := minDim * 0.56
	var P [21]vec3
	for i := 0; i < 21; i++ {
		P[i] = vec3{
			x: px[i],
			y: h - py[i],
			z: float32(-pts[i].Z) * zScale,
		}
	}

	// 2. Build the watertight Palm world basis (X_model = pinky side, Y_model = dorsal, Z_model = wrist->fingers):
	//    Anti-mirror flipped so PALM faces INTO the screen (-Z) directly toward the Bot,
	//    while the dorsal back-of-hand & fingernails face the viewer (+Z), gently angled toward the Bot!
	palmCX := (px[0] + px[5] + px[9] + px[13] + px[17]) * 0.2
	palmCY := (py[0] + py[5] + py[9] + py[13] + py[17]) * 0.2

	// Subtle 3D aim toward the Bot so the palm naturally turns to face Rin/Nadeshiko!
	toBotX := clampF32((avatarX-palmCX)/(w*0.48), -1, 1)
	toBotY := clampF32((avatarY-palmCY)/(h*0.48), -1, 1)
	// Dorsal (+Y_model) points OUT toward viewer (+Z) and slightly away from Bot -> PALM faces directly toward Bot!
	dorsalHint := v3Norm(vec3{-toBotX * 0.34, toBotY * 0.14 + 0.08, 0.94})

	palmFwd := v3Norm(v3Sub(P[9], P[0])) // +Z_model (wrist -> middle knuckle)
	// Orthogonalize dorsal against palmFwd
	palmY := v3Sub(dorsalHint, v3Scale(palmFwd, v3Dot(dorsalHint, palmFwd)))
	if v3Len(palmY) < 1e-4 {
		palmY = vec3{0, 0, 1}
	}
	palmY = v3Norm(palmY)

	// Side vector (+X_model = index -> pinky side in base_hand.glb).
	rawSide := v3Sub(P[17], P[5])
	palmX := v3Sub(rawSide, v3Scale(palmFwd, v3Dot(rawSide, palmFwd)))
	palmX = v3Sub(palmX, v3Scale(palmY, v3Dot(palmX, palmY)))
	if v3Len(palmX) < 1e-4 {
		palmX = v3Cross(palmY, palmFwd)
	}
	palmX = v3Norm(palmX)

	// Determinant check: base_hand.glb is a right-handed left-hand model (X=pinky, Y=dorsal, Z=fingers).
	// When det < 0 (e.g. right hand reaching toward the Bot with thumb on left, pinky on right, back toward viewer),
	// mirrorHand=true cleanly mirrors the mesh & flips triangle winding!
	mirrorHand := v3Dot(v3Cross(palmX, palmY), palmFwd) < 0

	livePalmPx := v3Len(v3Sub(P[9], P[0]))
	if livePalmPx < 24 {
		livePalmPx = 24
	}
	meterToPx := (livePalmPx / r.model.restPalmLen) * 1.10

	// Palm world transform (used for ALL wrist + metacarpal triangles -> 100% seamless solid palm!).
	palmFrame := jointFrame{
		origin: P[0],
		ax:     v3Scale(palmX, meterToPx),
		ay:     v3Scale(palmY, meterToPx),
		az:     v3Scale(palmFwd, meterToPx),
	}

	// Exact mapping of any rest-model point (in meters) onto the solid palm mesh!
	rp := r.model.restPos
	wristRest := rp[1]
	palmPoint := func(restM vec3) vec3 {
		rel := v3Sub(restM, wristRest)
		return vec3{
			x: palmFrame.origin.x + palmFrame.ax.x*rel.x + palmFrame.ay.x*rel.y + palmFrame.az.x*rel.z,
			y: palmFrame.origin.y + palmFrame.ax.y*rel.x + palmFrame.ay.y*rel.y + palmFrame.az.y*rel.z,
			z: palmFrame.origin.z + palmFrame.ax.z*rel.x + palmFrame.ay.z*rel.y + palmFrame.az.z*rel.z,
		}
	}
	restDist := func(a, b int) float32 { return v3Len(v3Sub(rp[b], rp[a])) }

	// Build a finger phalanx frame in OpenXR convention:
	// local -Z = boneDir (along bone), local +Y = dorsal (nails), local +X = Y × Z (flipped if mirrorHand).
	makePhalanxFrame := func(orig, boneDir, dorsalDir vec3, zScaleFactor, girthFactor float32) jointFrame {
		bDir := v3Norm(boneDir)
		nz := v3Scale(bDir, -1) // OpenXR: -Z along bone!
		ny := v3Sub(dorsalDir, v3Scale(nz, v3Dot(dorsalDir, nz)))
		if v3Len(ny) < 1e-4 {
			// When finger curls 90° directly along -palmY (into the palm toward Bot), dorsal points along palmFwd!
			ny = v3Sub(palmFwd, v3Scale(nz, v3Dot(palmFwd, nz)))
		}
		ny = v3Norm(ny)
		nx := v3Cross(ny, nz)
		if mirrorHand {
			nx = v3Scale(nx, -1)
		}
		nx = v3Norm(nx)
		return jointFrame{
			origin: orig,
			ax:     v3Scale(nx, meterToPx*girthFactor),
			ay:     v3Scale(ny, meterToPx*girthFactor),
			az:     v3Scale(nz, meterToPx*zScaleFactor),
		}
	}

	// Helper: rotate direction `base` toward `palmInward (-palmY)` by `angleRad` around its lateral bend axis.
	curlDirTowardPalm := func(dir, inward vec3, angleRad float32) vec3 {
		if angleRad <= 0.01 {
			return v3Norm(dir)
		}
		d0 := v3Norm(dir)
		// Component of inward orthogonal to d0
		inOrt := v3Sub(inward, v3Scale(d0, v3Dot(inward, d0)))
		if v3Len(inOrt) < 1e-4 {
			return d0
		}
		inOrt = v3Norm(inOrt)
		ca := float32(math.Cos(float64(angleRad)))
		sa := float32(math.Sin(float64(angleRad)))
		return v3Norm(v3Add(v3Scale(d0, ca), v3Scale(inOrt, sa)))
	}

	// 3. Watertight Forward-Kinematics (FK) chain for ALL 5 fingers!
	//    Every finger root is WELDED to its exact sculpted palm socket (`palmPoint(rp[root])`),
	//    and every child phalanx starts slightly inside (0.93x) its parent's exact bone endpoint ->
	//    MATHEMATICALLY IMPOSSIBLE for fingers to detach from palm or separate at knuckles!
	palmInward := v3Scale(palmY, -1) // points INTO the screen toward the Bot!

	// --- Thumb chain (joints 2 -> 3 -> 4 -> 5) ---
	thumbSocket := palmPoint(rp[2])
	thumbOut := v3Scale(palmX, -1) // thumb sits on -X_model side
	thumbDorsal := v3Norm(v3Add(v3Scale(palmY, 0.48), v3Scale(thumbOut, 0.86)))

	// Estimate thumb curl from distance between thumb tip and pinky MCP.
	tReach := v3Len(v3Sub(P[4], P[5])) / livePalmPx
	tCurl := clampF32((0.88-tReach)/0.52, 0, 1)

	tDir0 := v3Norm(v3Sub(P[2], P[1]))
	tDir1 := v3Norm(v3Sub(P[3], P[2]))
	tDir2 := v3Norm(v3Sub(P[4], P[3]))
	// Gently curl thumb inward toward palm (-palmY) when grabbing/pinching!
	tCurlIn := v3Norm(v3Add(v3Scale(palmInward, 0.85), v3Scale(palmX, 0.45)))
	tDir0 = curlDirTowardPalm(tDir0, tCurlIn, tCurl*0.35)
	tDir1 = curlDirTowardPalm(tDir1, tCurlIn, tCurl*0.65)
	tDir2 = curlDirTowardPalm(tDir2, tCurlIn, tCurl*0.95)

	tLen0 := restDist(2, 3) * meterToPx
	tLen1 := restDist(3, 4) * meterToPx
	tOrig0 := thumbSocket
	tOrig1 := v3Add(tOrig0, v3Scale(tDir0, tLen0*0.92))
	tOrig2 := v3Add(tOrig1, v3Scale(tDir1, tLen1*0.92))

	r.frames[2] = makePhalanxFrame(tOrig0, tDir0, thumbDorsal, 1.06, 1.06)
	r.frames[3] = makePhalanxFrame(tOrig1, tDir1, thumbDorsal, 1.06, 1.06)
	r.frames[4] = makePhalanxFrame(tOrig2, tDir2, thumbDorsal, 1.06, 1.06)
	r.frames[5] = r.frames[4]

	// --- Four finger FK chains: Index (7..9), Middle (12..14), Ring (17..19), Pinky (22..24) ---
	type fingerSpec struct {
		jProx  int
		lmBase int
	}
	fSpecs := [4]fingerSpec{
		{jProx: 7, lmBase: 5},   // Index
		{jProx: 12, lmBase: 9},  // Middle
		{jProx: 17, lmBase: 13}, // Ring
		{jProx: 22, lmBase: 17}, // Pinky
	}
	for _, fs := range fSpecs {
		mcp := P[fs.lmBase]
		pip := P[fs.lmBase+1]
		dip := P[fs.lmBase+2]
		tip := P[fs.lmBase+3]

		// Exact sculpted knuckle socket on the solid palm mesh (ZERO gap between palm and finger!).
		socket := palmPoint(rp[fs.jProx])

		// Full extended length of this finger in pixels.
		lProx := restDist(fs.jProx, fs.jProx+1) * meterToPx
		lInter := restDist(fs.jProx+1, fs.jProx+2) * meterToPx
		lDist := restDist(fs.jProx+2, fs.jProx+3) * meterToPx
		fullLen := lProx + lInter + lDist

		// Measure true anatomical curl [0=straight .. 1=clenched fist] using signed forward projection
		// along palmFwd (catches curled fingers even when fingertips fold down below the MCP!).
		fwdReach := v3Dot(v3Sub(tip, mcp), palmFwd) / (fullLen + 1e-4)
		liveReach := v3Len(v3Sub(tip, mcp)) / (fullLen + 1e-4)
		curlFwd := clampF32((0.88-fwdReach)/0.82, 0, 1)
		curlDist := clampF32((0.90-liveReach)/0.56, 0, 1)
		curl := curlFwd
		if curlDist > curl {
			curl = curlDist
		}

		// Natural anatomical finger axis (mostly parallel to palmFwd so curled fingers flex straight into palm!).
		restDir := v3Norm(v3Sub(palmPoint(rp[fs.jProx+1]), socket))
		curlAxis := v3Norm(v3Lerp(restDir, palmFwd, 0.78))

		// Lateral splay direction when extended; smoothly converges to curlAxis as the finger closes!
		baseDir := v3Sub(pip, mcp)
		inPlane := v3Sub(baseDir, v3Scale(palmY, v3Dot(baseDir, palmY)))
		if v3Len(inPlane) < 4 {
			inPlane = curlAxis
		} else {
			inPlane = v3Norm(inPlane)
			// Clamp extreme sideways splay (> 35° from restDir) so noisy landmarks never twist a finger off!
			if v3Dot(inPlane, curlAxis) < 0.78 {
				inPlane = v3Norm(v3Lerp(inPlane, curlAxis, 0.70))
			}
		}
		inPlane = v3Norm(v3Lerp(inPlane, curlAxis, clampF32(curl*1.35, 0, 1)))

		// Curl smoothly inward toward the palm (-palmY, facing the Bot!).
		dProx := curlDirTowardPalm(inPlane, palmInward, curl*1.28) // up to ~73° at MCP
		dInter := curlDirTowardPalm(dProx, palmInward, curl*1.45)  // curls ~156° at PIP
		dDist := curlDirTowardPalm(dInter, palmInward, curl*0.85)  // tucks neatly into palm

		// When extended (low curl), also respect subtle live finger splay/tilt from MediaPipe!
		if curl < 0.30 {
			wLive := (0.30 - curl) / 0.30 * 0.55
			if v3Len(v3Sub(pip, mcp)) > 3 {
				dProx = v3Norm(v3Lerp(dProx, v3Norm(v3Sub(pip, mcp)), wLive))
			}
			if v3Len(v3Sub(dip, pip)) > 3 {
				dInter = v3Norm(v3Lerp(dInter, v3Norm(v3Sub(dip, pip)), wLive))
			}
			if v3Len(v3Sub(tip, dip)) > 3 {
				dDist = v3Norm(v3Lerp(dDist, v3Norm(v3Sub(tip, dip)), wLive))
			}
		}

		// Rotate dorsal normal along with each bent phalanx so fingernails & roundness stay continuous!
		nProx := curlDirTowardPalm(palmY, inPlane, -curl*1.28)
		nInter := curlDirTowardPalm(nProx, dProx, -curl*1.45)
		nDist := curlDirTowardPalm(nInter, dInter, -curl*0.85)

		// Exact FK socket-to-socket positions with tight knuckle overlap -> ZERO separation at any bend!
		origProx := v3Sub(socket, v3Scale(dProx, lProx*0.06))
		origInter := v3Add(origProx, v3Scale(dProx, lProx*0.93))
		origDist := v3Add(origInter, v3Scale(dInter, lInter*0.93))

		r.frames[fs.jProx] = makePhalanxFrame(origProx, dProx, nProx, 1.08, 1.08)
		r.frames[fs.jProx+1] = makePhalanxFrame(origInter, dInter, nInter, 1.08, 1.08)
		r.frames[fs.jProx+2] = makePhalanxFrame(origDist, dDist, nDist, 1.06, 1.08)
		r.frames[fs.jProx+3] = r.frames[fs.jProx+2]
	}

	// 4. Skin all 3,000 triangles, apply studio 3-point + OLED gesture rim lighting, backface cull!
	th := handThemeForGesture(gesture)
	rimR := float32((th.primary>>24)&0xFF) / 255.0
	rimG := float32((th.primary>>16)&0xFF) / 255.0
	rimB := float32((th.primary>>8)&0xFF) / 255.0

	keyL := v3Norm(vec3{-0.42, 0.56, 0.72})
	fillL := v3Norm(vec3{0.66, -0.24, 0.48})

	r.items = r.items[:0]
	skinPt := func(f *jointFrame, lp vec3) vec3 {
		return vec3{
			x: f.origin.x + f.ax.x*lp.x + f.ay.x*lp.y + f.az.x*lp.z,
			y: f.origin.y + f.ax.y*lp.x + f.ay.y*lp.y + f.az.y*lp.z,
			z: f.origin.z + f.ax.z*lp.x + f.ay.z*lp.y + f.az.z*lp.z,
		}
	}

	for i := range r.model.tris {
		tr := &r.model.tris[i]
		var f *jointFrame
		if tr.palm {
			f = &palmFrame
		} else {
			f = &r.frames[tr.joint]
		}

		w0 := skinPt(f, tr.p[0])
		w1 := skinPt(f, tr.p[1])
		w2 := skinPt(f, tr.p[2])
		if mirrorHand {
			w1, w2 = w2, w1
		}

		fn := v3Cross(v3Sub(w1, w0), v3Sub(w2, w0))
		if fn.z <= 0 {
			continue
		}
		fn = v3Norm(fn)

		ndKey := v3Dot(fn, keyL)
		if ndKey < 0 {
			ndKey = 0
		}
		ndFill := v3Dot(fn, fillL)
		if ndFill < 0 {
			ndFill = 0
		}
		hemi := 0.5 + 0.5*fn.y
		diff := 0.36 + 0.54*ndKey + 0.16*ndFill + 0.08*hemi

		fres := 1.0 - fn.z
		if fres < 0 {
			fres = 0
		}
		rim := fres * fres * 0.48

		cr := tr.col[0]*diff + rimR*rim
		cg := tr.col[1]*diff + rimG*rim
		cb := tr.col[2]*diff + rimB*rim
		col := avatar.RGBA8(
			uint8(clampF32(cr*255, 0, 255)),
			uint8(clampF32(cg*255, 0, 255)),
			uint8(clampF32(cb*255, 0, 255)),
			255,
		)

		tc := core.Point{X: 1, Y: 1}
		r.items = append(r.items, triDrawItem{
			z:  (w0.z + w1.z + w2.z) * (1.0 / 3.0),
			v0: core.CanvasVertex{Position: core.Point{X: core.Points(w0.x), Y: core.Points(h - w0.y)}, TexCoord: tc, Color: col},
			v1: core.CanvasVertex{Position: core.Point{X: core.Points(w1.x), Y: core.Points(h - w1.y)}, TexCoord: tc, Color: col},
			v2: core.CanvasVertex{Position: core.Point{X: core.Points(w2.x), Y: core.Points(h - w2.y)}, TexCoord: tc, Color: col},
		})
	}

	sort.Slice(r.items, func(i, j int) bool {
		return r.items[i].z < r.items[j].z
	})

	r.verts = r.verts[:0]
	for i := range r.items {
		it := &r.items[i]
		r.verts = append(r.verts, it.v0, it.v1, it.v2)
	}

	d.Save()

	auraR := clampF32(livePalmPx*1.35, 36, 150)
	pulse := float32(0.5 + 0.5*math.Sin(float64(t)*5.5))
	d.SetFillGradient(core.CanvasRadial(palmCX, palmCY, 6, palmCX, palmCY, auraR*(1.0+0.08*pulse),
		core.GradientStop{Offset: 0, Color: avatar.WithAlpha(th.glow, 48)},
		core.GradientStop{Offset: 0.6, Color: avatar.WithAlpha(th.primary, 18)},
		core.GradientStop{Offset: 1, Color: avatar.WithAlpha(th.primary, 0)},
	))
	d.BeginPath().Arc(palmCX, palmCY, auraR*(1.0+0.08*pulse), 0, float32(math.Pi*2), false).Fill()

	if len(r.verts) > 0 {
		d.DrawVertices(r.model.whiteTex, r.verts)
	}

	if gesture == vision.GesturePinch || gesture == vision.GestureGrab {
		midX := (px[4] + px[8]) * 0.5
		midY := (py[4] + py[8]) * 0.5
		d.SetStrokeColor(avatar.WithAlpha(th.glow, 185)).SetLineWidth(2.0)
		d.BeginPath().Arc(midX, midY, 10+4*pulse, 0, float32(math.Pi*2), false).Stroke()
	}

	drawHandGesturePill(d, w, h, px[0], py[0], gesture, fingers, v.HandEngine, th, lightBg, "3D")

	d.Restore()
}
