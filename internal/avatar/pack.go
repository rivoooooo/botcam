package avatar

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	_ "golang.org/x/image/webp"
)

// Pack mirrors the JSON format exported by https://bot-avatar.com/#/maker
// (format: "bot-avatar-pack", version: 1).
type Pack struct {
	Format  string            `json:"format"`
	Version int               `json:"version"`
	Name    string            `json:"name"`
	Created string            `json:"created,omitempty"`
	Rig     Rig               `json:"rig"`
	Layers  map[string]string `json:"layers"` // data URLs for "back", "face", "eyes", "front"
}

// Rig describes the 2.5D skull ellipsoid, bumps, side-locks, and gaze limits
// used by bot-avatar.com's WebGL shader and ported here to pure Go.
type Rig struct {
	Head      HeadEllipsoid `json:"head"`
	Bumps     []Bump        `json:"bumps,omitempty"`
	HairDepth float64       `json:"hairDepth,omitempty"`
	BackDepth float64       `json:"backDepth,omitempty"`
	HairRamp  [2]float64    `json:"hairRamp,omitempty"`
	Locks     *LocksConfig  `json:"locks,omitempty"`
	Shade     float64       `json:"shade,omitempty"`
	Camera    float64       `json:"camera,omitempty"`
	Rest      PoseAngles    `json:"rest"`
	Idle      PoseAngles    `json:"idle"`
	HeadYaw   [2]float64    `json:"headYaw,omitempty"`
	HeadPitch [2]float64    `json:"headPitch,omitempty"`
	GazeYaw   [2]float64    `json:"gazeYaw,omitempty"`
	GazePitch [2]float64    `json:"gazePitch,omitempty"`
	Eyes      *EyesRig      `json:"eyes,omitempty"`
	Zoom      float64       `json:"zoom,omitempty"`
}

type HeadEllipsoid struct {
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	RX      float64 `json:"rx"`
	RY      float64 `json:"ry"`
	Depth   float64 `json:"depth"`
	Profile float64 `json:"profile,omitempty"`
}

type Bump struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	R     float64 `json:"r,omitempty"`
	RX    float64 `json:"rx,omitempty"`
	RY    float64 `json:"ry,omitempty"`
	Depth float64 `json:"depth"`
	Power float64 `json:"power,omitempty"`
	Mode  string  `json:"mode,omitempty"` // "add" or "max"
}

type LocksConfig struct {
	Root     float64    `json:"root"`
	Full     float64    `json:"full"`
	X        [2]float64 `json:"x"`
	Center   float64    `json:"center"`
	Swing    float64    `json:"swing"`
	MaxSwing float64    `json:"maxSwing"`
	Length   float64    `json:"length"`
}

type PoseAngles struct {
	Yaw   float64 `json:"yaw"`
	Pitch float64 `json:"pitch"`
}

type EyesRig struct {
	Mode   string     `json:"mode,omitempty"`
	At     [3]float64 `json:"at,omitempty"`
	PerDeg float64    `json:"perDeg,omitempty"`
	X      [2]float64 `json:"x,omitempty"`
	Y      [2]float64 `json:"y,omitempty"`
}

// LoadedPack holds decoded layer textures and the prebuilt 2.5D skull mesh
// ready to render through NSGo's Drawing.DrawVertices on every platform.
type LoadedPack struct {
	Name     string
	Rig      Rig
	Back     core.ImageSource
	Face     core.ImageSource
	Eyes     core.ImageSource
	Front    core.ImageSource
	EyeColor core.Color
	Mesh     SkullMesh
	HasImg   bool
}

// SkullMesh is a subdivided grid over [0,1]^2 with 3D skull positions, normals,
// and hanging side-lock weights matching bot-avatar.com's xe(rig).
type SkullMesh struct {
	Grid   int
	Pos    [][3]float64
	UV     [][2]float64
	Nrm    [][3]float64
	Hang   []float64
	Root   [][3]float64
	TriIdx []int
}

// DefaultRig returns a standard front-facing bot-avatar.com rig.
func DefaultRig() Rig {
	return Rig{
		Head:      HeadEllipsoid{X: 0.5, Y: 0.52, RX: 0.34, RY: 0.35, Depth: 0.42, Profile: 0.55},
		HairDepth: 0.08,
		BackDepth: -0.09,
		Shade:     0.45,
		Camera:    3.2,
		HeadYaw:   [2]float64{-20, 20},
		HeadPitch: [2]float64{-14, 10},
		GazeYaw:   [2]float64{-40, 40},
		GazePitch: [2]float64{-28, 28},
		Zoom:      1.0,
	}
}

// LoadPackFile loads a bot-avatar.com/#/maker exported .json file from disk.
func LoadPackFile(path string) (*LoadedPack, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParsePackJSON(data)
}

// ParsePackJSON decodes a bot-avatar-pack JSON payload into textures + 2.5D mesh.
func ParsePackJSON(data []byte) (*LoadedPack, error) {
	var p Pack
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	if len(p.Layers) == 0 {
		return nil, errors.New("bot-avatar pack contains no layers")
	}
	rig := p.Rig
	if rig.Head.RX <= 0 {
		rig = DefaultRig()
	}
	if rig.Camera <= 0 {
		rig.Camera = 3.2
	}
	if rig.Zoom <= 0 {
		rig.Zoom = 1.0
	}
	if rig.HeadYaw == [2]float64{0, 0} {
		rig.HeadYaw = [2]float64{-18, 18}
	}
	if rig.HeadPitch == [2]float64{0, 0} {
		rig.HeadPitch = [2]float64{-12, 8}
	}

	lp := &LoadedPack{
		Name: p.Name,
		Rig:  rig,
		Mesh: BuildSkullMesh(rig, 14),
	}
	if lp.Name == "" {
		lp.Name = "Imported Bot Pack"
	}

	decodeLayer := func(keys ...string) (core.ImageSource, *image.RGBA) {
		var raw string
		for _, k := range keys {
			if v, ok := p.Layers[k]; ok && v != "" {
				raw = v
				break
			}
		}
		if raw == "" {
			return core.ImageSource{}, nil
		}
		imgBytes, err := decodeDataURL(raw)
		if err != nil || len(imgBytes) == 0 {
			return core.ImageSource{}, nil
		}
		decoded, _, err := image.Decode(bytes.NewReader(imgBytes))
		if err != nil {
			return core.ImageSource{}, nil
		}
		b := decoded.Bounds()
		rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(rgba, rgba.Bounds(), decoded, b.Min, draw.Src)
		lp.HasImg = true
		return core.ImageSource{
			Pixels:  rgba,
			Version: 1,
			Size:    core.Size{Width: core.Points(b.Dx()), Height: core.Points(b.Dy())},
		}, rgba
	}

	lp.Back, _ = decodeLayer("back")
	lp.Face, _ = decodeLayer("face", "src")
	var eyesRGBA *image.RGBA
	lp.Eyes, eyesRGBA = decodeLayer("eyes")
	lp.Front, _ = decodeLayer("hair", "front")
	lp.EyeColor = sampleEyeColor(eyesRGBA)
	if !lp.HasImg {
		return nil, errors.New("no decodable WebP/PNG/JPEG layers found in bot-avatar pack")
	}
	return lp, nil
}

func sampleEyeColor(img *image.RGBA) core.Color {
	if img == nil {
		return core.RGB(0x3B4252)
	}
	b := img.Bounds()
	var sr, sg, sb, n float64
	for y := b.Min.Y; y < b.Max.Y; y += 2 {
		for x := b.Min.X; x < b.Max.X; x += 2 {
			c := img.RGBAAt(x, y)
			if c.A < 200 {
				continue
			}
			// Prefer darker pigmented iris pixels over white sclera/highlights.
			luma := 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
			if luma > 210 {
				continue
			}
			sr += float64(c.R)
			sg += float64(c.G)
			sb += float64(c.B)
			n++
		}
	}
	if n < 4 {
		return core.RGB(0x3B4252)
	}
	return RGBA8(clampU8(sr/n), clampU8(sg/n), clampU8(sb/n), 255)
}

func decodeDataURL(s string) ([]byte, error) {
	if idx := strings.Index(s, ","); idx >= 0 && strings.HasPrefix(s, "data:") {
		s = s[idx+1:]
	}
	return base64.StdEncoding.DecodeString(strings.TrimSpace(s))
}

// EvalHeadDepth evaluates bot-avatar.com's skull ellipsoid depth at (u, v).
func EvalHeadDepth(h HeadEllipsoid, u, v float64) float64 {
	if h.RX <= 0 || h.RY <= 0 {
		return 0
	}
	dx := (u - h.X) / h.RX
	dy := (v - h.Y) / h.RY
	r2 := 1.0 - dx*dx - dy*dy
	if r2 <= 0 {
		return 0
	}
	prof := h.Profile
	if prof <= 0 {
		prof = 0.5
	}
	return h.Depth * math.Pow(r2, prof)
}

func smoothMax(a, b, k float64) float64 {
	h := math.Max(k-math.Abs(a-b), 0) / k
	return math.Max(a, b) + h*h*k*0.25
}

func smoothStep(e0, e1, x float64) float64 {
	if e1 == e0 {
		if x < e0 {
			return 0
		}
		return 1
	}
	t := math.Max(0, math.Min(1, (x-e0)/(e1-e0)))
	return t * t * (3 - 2*t)
}

// EvalDepth evaluates the full bot-avatar.com depth field (head + bumps).
func EvalDepth(rig Rig, u, v float64) float64 {
	d := EvalHeadDepth(rig.Head, u, v)
	for _, b := range rig.Bumps {
		rx, ry := b.RX, b.RY
		if rx <= 0 {
			rx = b.R
		}
		if ry <= 0 {
			ry = b.R
		}
		if rx <= 0 || ry <= 0 {
			continue
		}
		dx := (u - b.X) / rx
		dy := (v - b.Y) / ry
		r2 := dx*dx + dy*dy
		if b.Mode == "add" {
			t := math.Max(0, 1-r2)
			d += b.Depth * t * t
		} else {
			pow := b.Power
			if pow <= 0 {
				pow = 0.5
			}
			d = smoothMax(d, b.Depth*math.Pow(math.Max(0, 1-r2), pow), 0.05)
		}
	}
	return d
}

// HangWeight computes how freely a vertex hangs as a side-lock below the root.
func HangWeight(rig Rig, u, v float64) float64 {
	if rig.Locks == nil {
		return 0
	}
	l := rig.Locks
	vy := smoothStep(l.Root, l.Full, v)
	if vy <= 0 {
		return 0
	}
	ax := math.Abs(u - 0.5)
	vx := smoothStep(l.X[0]-0.5, l.X[1]-0.5, ax)
	if l.X[0] < 0.5 {
		// In bot-avatar, x:[0.36, 0.64] marks inner bounds; outside those hangs.
		leftOut := smoothStep(l.X[0], l.X[0]-0.08, u)
		rightOut := smoothStep(l.X[1], l.X[1]+0.08, u)
		vx = math.Max(leftOut, rightOut)
	}
	return vy * vx
}

// BuildSkullMesh generates the 2.5D skull triangle mesh matching bot-avatar.com.
func BuildSkullMesh(rig Rig, grid int) SkullMesh {
	if grid < 4 {
		grid = 12
	}
	stride := grid + 1
	n := stride * stride
	m := SkullMesh{
		Grid:   grid,
		Pos:    make([][3]float64, n),
		UV:     make([][2]float64, n),
		Nrm:    make([][3]float64, n),
		Hang:   make([]float64, n),
		Root:   make([][3]float64, n),
		TriIdx: make([]int, 0, grid*grid*6),
	}
	step := 1.0 / float64(grid)
	for j := 0; j < stride; j++ {
		v := float64(j) * step
		for i := 0; i < stride; i++ {
			u := float64(i) * step
			idx := j*stride + i
			z := EvalDepth(rig, u, v)
			m.Pos[idx] = [3]float64{u - 0.5, 0.5 - v, z}
			m.UV[idx] = [2]float64{u, v}

			dzdu := (EvalDepth(rig, u+step, v) - EvalDepth(rig, u-step, v)) / (2 * step)
			dzdv := -(EvalDepth(rig, u, v+step) - EvalDepth(rig, u, v-step)) / (2 * step)
			l := math.Sqrt(dzdu*dzdu + dzdv*dzdv + 1)
			m.Nrm[idx] = [3]float64{-dzdu / l, -dzdv / l, 1 / l}
			m.Hang[idx] = HangWeight(rig, u, v)
			if rig.Locks != nil {
				rz := EvalDepth(rig, u, rig.Locks.Root)
				m.Root[idx] = [3]float64{u - 0.5, 0.5 - rig.Locks.Root, rz}
			}
		}
	}
	for j := 0; j < grid; j++ {
		for i := 0; i < grid; i++ {
			a := j*stride + i
			m.TriIdx = append(m.TriIdx, a, a+stride, a+1, a+1, a+stride, a+stride+1)
		}
	}
	return m
}

// Mat3 is a row-major 3x3 rotation matrix.
type Mat3 [9]float64

func mat3Mul(a, b Mat3) Mat3 {
	var c Mat3
	for r := 0; r < 3; r++ {
		for col := 0; col < 3; col++ {
			c[r*3+col] = a[r*3+0]*b[0*3+col] + a[r*3+1]*b[1*3+col] + a[r*3+2]*b[2*3+col]
		}
	}
	return c
}

func (m Mat3) MulVec(v [3]float64) [3]float64 {
	return [3]float64{
		m[0]*v[0] + m[1]*v[1] + m[2]*v[2],
		m[3]*v[0] + m[4]*v[1] + m[5]*v[2],
		m[6]*v[0] + m[7]*v[1] + m[8]*v[2],
	}
}

// HeadRotation builds bot-avatar.com's yaw * pitch rotation matrix (degrees).
func HeadRotation(yawDeg, pitchDeg float64) Mat3 {
	y := yawDeg * math.Pi / 180.0
	p := pitchDeg * math.Pi / 180.0
	cy, sy := math.Cos(y), math.Sin(y)
	cp, sp := math.Cos(p), math.Sin(p)
	ry := Mat3{cy, 0, sy, 0, 1, 0, -sy, 0, cy}
	rx := Mat3{1, 0, 0, 0, cp, -sp, 0, sp, cp}
	return mat3Mul(ry, rx)
}
