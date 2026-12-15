package vision

import "math"

// GestureKind names the recognized hand gesture.
type GestureKind string

const (
	GestureNone     GestureKind = "none"
	GestureOpen     GestureKind = "open"
	GestureGrab     GestureKind = "grab"
	GesturePinch    GestureKind = "pinch"
	GesturePoint    GestureKind = "point"
	GesturePeace    GestureKind = "peace"
	GestureThumbsUp GestureKind = "thumbs_up"
)

// HandLandmark is one normalized 2D/3D point in screen space:
// X, Y in [-1, +1] (+X right, +Y down), Z relative depth.
type HandLandmark struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z,omitempty"`
}

// HandSkeletonBones defines the canonical 21-point MediaPipe hand bone topology
// (wrist=0, thumb=1..4, index=5..8, middle=9..12, ring=13..16, pinky=17..20).
var HandSkeletonBones = [][2]int{
	// Palm & wrist fan
	{0, 1}, {0, 5}, {0, 9}, {0, 13}, {0, 17},
	{5, 9}, {9, 13}, {13, 17},
	// Thumb
	{1, 2}, {2, 3}, {3, 4},
	// Index
	{5, 6}, {6, 7}, {7, 8},
	// Middle
	{9, 10}, {10, 11}, {11, 12},
	// Ring
	{13, 14}, {14, 15}, {15, 16},
	// Pinky
	{17, 18}, {18, 19}, {19, 20},
}

// Classify21Landmarks classifies a canonical 21-point hand skeleton using a
// rotation-invariant Fingerpose-style 3D bone-vector curl classifier combined
// with wrist-relative reach and thumb-index pinch geometry.
func Classify21Landmarks(pts []HandLandmark) (gesture GestureKind, fingerCount int, isGrab bool) {
	if len(pts) < 21 {
		return GestureNone, 0, false
	}
	dist2 := func(a, b int) float64 {
		return math.Hypot(pts[a].X-pts[b].X, pts[a].Y-pts[b].Y)
	}
	dist3 := func(a, b int) float64 {
		dx := pts[a].X - pts[b].X
		dy := pts[a].Y - pts[b].Y
		dz := (pts[a].Z - pts[b].Z) * 0.6
		return math.Sqrt(dx*dx + dy*dy + dz*dz)
	}
	// Joint alignment cosine in [-1, +1]: +1 means straight extended finger, <= 0.35 means bent/curled.
	segCos := func(a, b, c int) float64 {
		v1x, v1y := pts[b].X-pts[a].X, pts[b].Y-pts[a].Y
		v2x, v2y := pts[c].X-pts[b].X, pts[c].Y-pts[b].Y
		m1 := math.Hypot(v1x, v1y)
		m2 := math.Hypot(v2x, v2y)
		if m1 < 1e-5 || m2 < 1e-5 {
			return 0
		}
		return (v1x*v2x + v1y*v2y) / (m1 * m2)
	}

	palmScale := dist2(0, 9)
	if palmScale < 1e-4 {
		palmScale = 0.15
	}

	// Fingerpose-style finger extension check: combines phalanx straightness (rotation-invariant)
	// with wrist-to-tip reach so tilted/angled hands classify accurately!
	fingerUp := func(mcp, pip, dip, tip int) bool {
		reachOK := dist2(0, tip) > dist2(0, pip)*1.08 && dist2(mcp, tip) > palmScale*0.40
		straightOK := segCos(mcp, pip, dip) > 0.32 && segCos(pip, dip, tip) > 0.20
		return reachOK && (straightOK || dist2(0, tip) > dist2(0, pip)*1.24)
	}
	indexUp := fingerUp(5, 6, 7, 8)
	middleUp := fingerUp(9, 10, 11, 12)
	ringUp := fingerUp(13, 14, 15, 16)
	pinkyUp := fingerUp(17, 18, 19, 20)
	// Thumb extended when tip is far from index MCP & pinky MCP and thumb bones stay open.
	thumbUp := dist2(4, 5) > palmScale*0.44 && dist2(4, 17) > dist2(2, 17)*1.06

	ext := [5]bool{thumbUp, indexUp, middleUp, ringUp, pinkyUp}
	for _, e := range ext {
		if e {
			fingerCount++
		}
	}

	pinchDist := dist3(4, 8) / palmScale
	if pinchDist < 0.44 && (middleUp || ringUp || pinkyUp) {
		return GesturePinch, fingerCount, true
	}
	if indexUp && !middleUp && !ringUp && !pinkyUp {
		return GesturePoint, fingerCount, false
	}
	if indexUp && middleUp && !ringUp && !pinkyUp {
		return GesturePeace, fingerCount, false
	}
	if fingerCount <= 1 {
		// Thumbs up works in upright orientation (thumb pointing up relative to wrist/MCP).
		if thumbUp && !indexUp && !middleUp && !ringUp && !pinkyUp && pts[4].Y < pts[2].Y-palmScale*0.22 {
			return GestureThumbsUp, 1, false
		}
		return GestureGrab, fingerCount, true
	}
	if fingerCount >= 4 {
		return GestureOpen, fingerCount, false
	}
	return GestureOpen, fingerCount, false
}

// SynthesizeHandSkeleton constructs an anatomically proportioned 21-point hand
// skeleton centered at (cx, cy) with scale s (normalized screen units), tilt
// angle rotRad, and per-finger curl values in [0=open .. 1=closed].
func SynthesizeHandSkeleton(cx, cy, s, rotRad float64, curls [5]float64) []HandLandmark {
	if s <= 0 {
		s = 0.22
	}
	ca, sa := math.Cos(rotRad), math.Sin(rotRad)
	toWorld := func(lx, ly, lz float64) HandLandmark {
		rx := lx*ca - ly*sa
		ry := lx*sa + ly*ca
		return HandLandmark{
			X: clampUnit(cx + rx*s),
			Y: clampUnit(cy + ry*s),
			Z: lz,
		}
	}

	pts := make([]HandLandmark, 21)
	// 0: Wrist (below palm center)
	pts[0] = toWorld(0.0, 0.72, 0.0)

	// Finger bases (MCPs) and open direction angles (screen space: -Y is up!)
	type fingerSpec struct {
		baseX, baseY float64
		ang          float64 // radians from -Y (0 = straight up, - = left, + = right)
		l1, l2, l3   float64
	}
	specs := [5]fingerSpec{
		// Thumb (1..4): CMC -> MCP -> IP -> TIP
		{baseX: -0.34, baseY: 0.44, ang: -0.92, l1: 0.30, l2: 0.26, l3: 0.24},
		// Index (5..8)
		{baseX: -0.30, baseY: -0.02, ang: -0.22, l1: 0.34, l2: 0.24, l3: 0.20},
		// Middle (9..12)
		{baseX: -0.04, baseY: -0.08, ang: 0.0, l1: 0.38, l2: 0.26, l3: 0.22},
		// Ring (13..16)
		{baseX: 0.21, baseY: -0.02, ang: 0.18, l1: 0.34, l2: 0.24, l3: 0.20},
		// Pinky (17..20)
		{baseX: 0.42, baseY: 0.10, ang: 0.38, l1: 0.26, l2: 0.19, l3: 0.17},
	}

	for f := 0; f < 5; f++ {
		sp := specs[f]
		curl := math.Max(0, math.Min(1, curls[f]))
		idx0 := 1 + f*4

		// Base joint (CMC for thumb, MCP for fingers)
		pts[idx0] = toWorld(sp.baseX, sp.baseY, 0.0)

		dx := math.Sin(sp.ang)
		dy := -math.Cos(sp.ang)
		if f == 0 {
			// Thumb curls inward toward the palm center (0, 0.15)
			inX := -sp.baseX * 0.7
			inY := 0.18 - sp.baseY
			p1x := sp.baseX + (dx*(1-curl*0.35)+inX*curl*0.4)*sp.l1
			p1y := sp.baseY + (dy*(1-curl*0.35)+inY*curl*0.4)*sp.l1
			p2x := p1x + (dx*(1-curl*0.72)+inX*curl*0.85)*sp.l2
			p2y := p1y + (dy*(1-curl*0.72)+inY*curl*0.85)*sp.l2
			p3x := p2x + (dx*(1-curl*0.95)+inX*curl*1.05)*sp.l3
			p3y := p2y + (dy*(1-curl*0.95)+inY*curl*1.05)*sp.l3
			pts[idx0+1] = toWorld(p1x, p1y, -0.02*curl)
			pts[idx0+2] = toWorld(p2x, p2y, -0.05*curl)
			pts[idx0+3] = toWorld(p3x, p3y, -0.08*curl)
			continue
		}

		// Fingers shorten & fold downward into the palm as curl approaches 1.
		s1 := 1.0 - curl*0.58
		s2 := 1.0 - curl*0.95
		s3 := 1.0 - curl*1.38 // folds back toward palm center when closed into fist!
		p1x := sp.baseX + dx*sp.l1*s1
		p1y := sp.baseY + dy*sp.l1*s1 + curl*0.14
		p2x := p1x + dx*sp.l2*s2 - sp.baseX*curl*0.12
		p2y := p1y + dy*sp.l2*s2 + curl*0.24
		p3x := p2x + dx*sp.l3*s3 - sp.baseX*curl*0.15
		p3y := p2y + dy*sp.l3*s3 + curl*0.28

		pts[idx0+1] = toWorld(p1x, p1y, -0.03*curl)
		pts[idx0+2] = toWorld(p2x, p2y, -0.06*curl)
		pts[idx0+3] = toWorld(p3x, p3y, -0.09*curl)
	}
	// If thumb & index curl together while middle/ring stay open (pinch), bring tips (4 & 8) cleanly together.
	if curls[0] > 0.55 && curls[1] > 0.55 && curls[2] < 0.40 {
		mx := (pts[4].X + pts[8].X) * 0.5
		my := (pts[4].Y + pts[8].Y) * 0.5
		pts[4].X = pts[4].X*0.25 + mx*0.75
		pts[4].Y = pts[4].Y*0.25 + my*0.75
		pts[8].X = pts[8].X*0.25 + mx*0.75
		pts[8].Y = pts[8].Y*0.25 + my*0.75
	}
	return pts
}

// CurlsForGesture returns canonical finger curl values [thumb..pinky] for a gesture.
func CurlsForGesture(g GestureKind) [5]float64 {
	switch g {
	case GestureGrab:
		return [5]float64{0.85, 0.96, 0.98, 0.98, 0.96}
	case GesturePinch:
		return [5]float64{0.72, 0.70, 0.12, 0.15, 0.18}
	case GesturePoint:
		return [5]float64{0.75, 0.04, 0.95, 0.96, 0.95}
	case GesturePeace:
		return [5]float64{0.78, 0.04, 0.04, 0.95, 0.96}
	case GestureThumbsUp:
		return [5]float64{0.05, 0.95, 0.96, 0.96, 0.95}
	default: // Open palm
		return [5]float64{0.08, 0.05, 0.04, 0.06, 0.08}
	}
}

// GestureDisplayName returns a concise human-readable badge string for a gesture.
func GestureDisplayName(g GestureKind) string {
	switch g {
	case GestureOpen:
		return "OPEN PALM"
	case GestureGrab:
		return "GRAB FIST"
	case GesturePinch:
		return "PINCH"
	case GesturePoint:
		return "POINT"
	case GesturePeace:
		return "PEACE"
	case GestureThumbsUp:
		return "THUMBS UP"
	default:
		return "NONE"
	}
}
