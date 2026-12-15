package vision

import (
	"math"
	"time"
)

// Mode selects where camera person & hand-grab observations come from.
type Mode string

const (
	ModeOff       Mode = "off"
	ModeWebView   Mode = "webview" // Real on-device mobile/desktop camera via NSGo core.WebView(Media: WebCamera)
	ModeLocalCam  Mode = "camera"  // Desktop ffmpeg or Web WASM getUserMedia
	ModeRemoteWS  Mode = "remote"
	ModeSimulated Mode = "sim"
)

// Observation is the normalized per-frame output of the vision pipeline.
type Observation struct {
	Active          bool           `json:"active"`
	HasFace         bool           `json:"hasFace"`
	FaceX           float64        `json:"faceX"` // [-1, +1], +X right in current screen orientation
	FaceY           float64        `json:"faceY"` // [-1, +1], +Y down in current screen orientation
	HasHand         bool           `json:"hasHand"`
	HandX           float64        `json:"handX"`
	HandY           float64        `json:"handY"`
	Grab            bool           `json:"grab"`
	Gesture         GestureKind    `json:"gesture,omitempty"`
	FingerCount     int            `json:"fingerCount,omitempty"`
	HandScale       float64        `json:"handScale,omitempty"`
	HandLandmarks   []HandLandmark `json:"handLandmarks,omitempty"` // 21-point canonical palm/finger skeleton
	HandEngine      string         `json:"handEngine,omitempty"`    // "mediapipe" | "contour" | "sim"
	HandVX          float64        `json:"handVX"`                  // normalized units/sec in current screen orientation
	HandVY          float64        `json:"handVY"`
	Source          string         `json:"source"`
	Status          string         `json:"status"`
	FPS             float64        `json:"fps"`
	FrameW          int            `json:"frameW,omitempty"`
	FrameH          int            `json:"frameH,omitempty"`
	AppliedRotation int            `json:"appliedRotation,omitempty"`
}

// Processor implements a fast, pure-Go (zero-cgo) RGB24 person-position and
// hand-grab gesture recognizer using YCbCr skin segmentation + motion energy +
// connected-component compactness & area-contraction tracking.
type Processor struct {
	w, h     int
	prevLuma []uint8

	// Smoothed outputs.
	hasFace bool
	faceX   float64
	faceY   float64

	hasHand      bool
	handX        float64
	handY        float64
	handVX       float64
	handVY       float64
	grab         bool
	grabHold     int
	releaseHold  int
	emaHandArea  float64
	lastFrameAt  time.Time
	emaFPS       float64
	faceMisses   int
	handMisses   int
}

type blob struct {
	cells    int
	skinHits int
	motHits  int
	sumX     float64
	sumY     float64
	minX     int
	maxX     int
	minY     int
	maxY     int
}

// NewProcessor initializes a pure-Go vision processor.
func NewProcessor() *Processor {
	return &Processor{}
}

// ProcessRGB analyzes one RGB24 frame (len(rgb) == w*h*3) with default
// front-camera mirror and no extra rotation.
func (p *Processor) ProcessRGB(rgb []byte, w, h int, now time.Time, source string) Observation {
	return p.ProcessRGBOriented(rgb, w, h, now, source, DefaultOrientationConfig())
}

// ProcessRGBOriented analyzes one RGB24 frame adapting the feature grid to the
// screen's current orientation (Portrait, Landscape Left/Right, Upside-Down)
// and applying rotation + mirror alignment before skin/motion blob extraction.
func (p *Processor) ProcessRGBOriented(rgb []byte, w, h int, now time.Time, source string, cfg OrientationConfig) Observation {
	if w <= 0 || h <= 0 || len(rgb) < w*h*3 {
		return Observation{Active: true, Source: source, Status: "Invalid frame"}
	}
	dt := 0.05
	if !p.lastFrameAt.IsZero() {
		if d := now.Sub(p.lastFrameAt).Seconds(); d > 0.004 && d < 0.5 {
			dt = d
			inst := 1.0 / d
			if p.emaFPS == 0 {
				p.emaFPS = inst
			} else {
				p.emaFPS = p.emaFPS*0.85 + inst*0.15
			}
		}
	}
	p.lastFrameAt = now

	rotDeg := EffectiveRotationDeg(cfg, w, h)
	mirrorX := cfg.MirrorX
	if cfg.AutoMirror {
		mirrorX = true
	}

	// Adapt grid aspect ratio to upright screen space (40x30 landscape, 30x40 portrait).
	effW, effH := w, h
	if rotDeg == 90 || rotDeg == 270 {
		effW, effH = h, w
	}
	gw, gh := 40, 30
	if effH > effW {
		gw, gh = 30, 40
	}
	totalCells := gw * gh
	if p.w != gw || p.h != gh || len(p.prevLuma) != totalCells {
		p.w, p.h = gw, gh
		p.prevLuma = make([]uint8, totalCells)
	}

	skinMask := make([]bool, totalCells)
	motMask := make([]bool, totalCells)

	for gy := 0; gy < gh; gy++ {
		// Normalized upright screen coordinate (u, v) in [0, 1].
		v := (float64(gy) + 0.5) / float64(gh)
		for gx := 0; gx < gw; gx++ {
			u := (float64(gx) + 0.5) / float64(gw)
			su, sv := u, v
			if mirrorX {
				su = 1.0 - su
			}
			// Inverse-rotate from screen-upright back into raw sensor buffer coordinates.
			var rx, ry float64
			switch rotDeg {
			case 90:
				rx, ry = sv, 1.0-su
			case 180:
				rx, ry = 1.0-su, 1.0-sv
			case 270:
				rx, ry = 1.0-sv, su
			default:
				rx, ry = su, sv
			}
			sx := int(rx * float64(w))
			sy := int(ry * float64(h))
			if sx < 0 {
				sx = 0
			} else if sx >= w {
				sx = w - 1
			}
			if sy < 0 {
				sy = 0
			} else if sy >= h {
				sy = h - 1
			}
			off := (sy*w + sx) * 3
			r := float64(rgb[off])
			g := float64(rgb[off+1])
			b := float64(rgb[off+2])

			y := 0.299*r + 0.587*g + 0.114*b
			cb := 128.0 - 0.168736*r - 0.331264*g + 0.5*b
			cr := 128.0 + 0.5*r - 0.418688*g - 0.081312*b

			idx := gy*gw + gx
			luma := uint8(math.Max(0, math.Min(255, y)))
			diff := int(luma) - int(p.prevLuma[idx])
			if diff < 0 {
				diff = -diff
			}
			p.prevLuma[idx] = luma

			isSkin := y > 42 && cb >= 76 && cb <= 128 && cr >= 132 && cr <= 176
			isMot := diff > 16
			skinMask[idx] = isSkin
			motMask[idx] = isMot
		}
	}

	// Connected-component labeling over upright skin cells.
	visited := make([]bool, totalCells)
	var blobs []blob
	queue := make([]int, totalCells)

	for start := 0; start < totalCells; start++ {
		if !skinMask[start] || visited[start] {
			continue
		}
		head, tail := 0, 0
		queue[tail] = start
		tail++
		visited[start] = true

		b := blob{minX: gw, maxX: -1, minY: gh, maxY: -1}
		for head < tail {
			cur := queue[head]
			head++
			cx := cur % gw
			cy := cur / gw
			b.cells++
			b.skinHits++
			if motMask[cur] {
				b.motHits++
			}
			b.sumX += float64(cx) + 0.5
			b.sumY += float64(cy) + 0.5
			if cx < b.minX {
				b.minX = cx
			}
			if cx > b.maxX {
				b.maxX = cx
			}
			if cy < b.minY {
				b.minY = cy
			}
			if cy > b.maxY {
				b.maxY = cy
			}
			neighbors := [4][2]int{{cx - 1, cy}, {cx + 1, cy}, {cx, cy - 1}, {cx, cy + 1}}
			for _, nb := range neighbors {
				nx, ny := nb[0], nb[1]
				if nx >= 0 && nx < gw && ny >= 0 && ny < gh {
					ni := ny*gw + nx
					if skinMask[ni] && !visited[ni] {
						visited[ni] = true
						queue[tail] = ni
						tail++
					}
				}
			}
		}
		if b.cells >= 6 {
			blobs = append(blobs, b)
		}
	}

	// Choose face blob (largest upper-central skin blob) and hand blob (secondary distinct skin blob).
	faceIdx := -1
	bestFaceScore := 0.0
	for i, b := range blobs {
		cy := (b.sumY / float64(b.cells)) / float64(gh)
		cx := (b.sumX / float64(b.cells)) / float64(gw)
		// Favor central & upper blobs for face.
		centerBias := 1.0 - 0.45*math.Abs(cx-0.5)
		upperBias := 1.15 - 0.55*cy
		score := float64(b.cells) * centerBias * upperBias
		if score > bestFaceScore {
			bestFaceScore = score
			faceIdx = i
		}
	}

	if faceIdx >= 0 {
		fb := blobs[faceIdx]
		fx := ((fb.sumX / float64(fb.cells)) / float64(gw))*2.0 - 1.0
		fy := ((fb.sumY / float64(fb.cells)) / float64(gh))*2.0 - 1.0
		if !p.hasFace {
			p.faceX, p.faceY = fx, fy
		} else {
			p.faceX = p.faceX*0.72 + fx*0.28
			p.faceY = p.faceY*0.72 + fy*0.28
		}
		p.hasFace = true
		p.faceMisses = 0
	} else {
		p.faceMisses++
		if p.faceMisses > 12 {
			p.hasFace = false
		}
	}

	// Find secondary hand blob (separate from face, preferring active motion).
	handIdx := -1
	bestHandScore := 0.0
	for i, b := range blobs {
		if i == faceIdx {
			continue
		}
		if b.cells < 5 {
			continue
		}
		motFrac := float64(b.motHits) / float64(b.cells)
		score := float64(b.cells) * (1.0 + motFrac*2.5)
		if score > bestHandScore {
			bestHandScore = score
			handIdx = i
		}
	}

	if handIdx >= 0 {
		hb := blobs[handIdx]
		hx := ((hb.sumX / float64(hb.cells)) / float64(gw))*2.0 - 1.0
		hy := ((hb.sumY / float64(hb.cells)) / float64(gh))*2.0 - 1.0

		if !p.hasHand {
			p.handX, p.handY = hx, hy
			p.handVX, p.handVY = 0, 0
			p.emaHandArea = float64(hb.cells)
		} else {
			vx := (hx - p.handX) / dt
			vy := (hy - p.handY) / dt
			p.handVX = p.handVX*0.55 + vx*0.45
			p.handVY = p.handVY*0.55 + vy*0.45
			p.handX = p.handX*0.58 + hx*0.42
			p.handY = p.handY*0.58 + hy*0.42
		}
		p.hasHand = true
		p.handMisses = 0

		// Grab detection: closed fist / pinched hand has higher solidity (cells / bboxArea)
		// and smaller area compared to an open palm!
		bw := float64(hb.maxX - hb.minX + 1)
		bh := float64(hb.maxY - hb.minY + 1)
		solidity := float64(hb.cells) / math.Max(1, bw*bh)
		area := float64(hb.cells)
		if !p.grab && area > p.emaHandArea {
			p.emaHandArea = p.emaHandArea*0.88 + area*0.12
		}
		contracted := p.emaHandArea > 12 && area < p.emaHandArea*0.76

		wantGrab := solidity > 0.66 || contracted
		if wantGrab {
			p.grabHold++
			p.releaseHold = 0
			if p.grabHold >= 2 {
				p.grab = true
			}
		} else {
			p.releaseHold++
			p.grabHold = 0
			if p.releaseHold >= 2 {
				p.grab = false
			}
		}
	} else {
		p.handMisses++
		if p.handMisses > 6 {
			p.hasHand = false
			p.grab = false
			p.grabHold = 0
			p.releaseHold = 0
		}
	}

	status := "Tracking"
	if p.hasFace && p.hasHand {
		if p.grab {
			status = "Face + Hand GRAB"
		} else {
			status = "Face + Hand OPEN"
		}
	} else if p.hasFace {
		status = "Tracking Face"
	} else if p.hasHand {
		status = "Tracking Hand"
	} else {
		status = "Searching for person..."
	}

	var gesture GestureKind = GestureNone
	var fingerCount int
	var handScale float64
	var landmarks []HandLandmark

	if p.hasHand {
		if p.grab {
			gesture = GestureGrab
			fingerCount = 0
		} else {
			gesture = GestureOpen
			fingerCount = 5
		}
		handScale = 0.24
		if handIdx >= 0 {
			hb := blobs[handIdx]
			bw := float64(hb.maxX-hb.minX+1) / float64(gw)
			bh := float64(hb.maxY-hb.minY+1) / float64(gh)
			handScale = math.Max(0.14, math.Min(0.42, math.Max(bw, bh)*1.15))
		}
		tilt := math.Max(-0.35, math.Min(0.35, p.handVX*0.18))
		landmarks = SynthesizeHandSkeleton(p.handX, p.handY, handScale, tilt, CurlsForGesture(gesture))
	}

	return Observation{
		Active:          true,
		HasFace:         p.hasFace,
		FaceX:           p.faceX,
		FaceY:           p.faceY,
		HasHand:         p.hasHand,
		HandX:           p.handX,
		HandY:           p.handY,
		Grab:            p.grab,
		Gesture:         gesture,
		FingerCount:     fingerCount,
		HandScale:       handScale,
		HandLandmarks:   landmarks,
		HandEngine:      "contour",
		HandVX:          p.handVX,
		HandVY:          p.handVY,
		Source:          source,
		Status:          status,
		FPS:             p.emaFPS,
		FrameW:          w,
		FrameH:          h,
		AppliedRotation: rotDeg,
	}
}
