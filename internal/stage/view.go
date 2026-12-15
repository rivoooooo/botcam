package stage

import (
	"time"

	"github.com/nsgo-dev/game/pkg/gameloop"
	"github.com/nsgo-dev/game/pkg/screen"
	"github.com/nsgo-dev/nsgo/core"
)

// StageView mounts the NSGo Game Engine loop (gameloop.Loop + screen.Viewport +
// core.Canvas) inside an NSGo native UI tree. All avatar & ball rendering runs
// strictly inside the game engine; native UI chrome lives outside this view.
type StageView struct {
	Engine *Engine
}

func (s StageView) Render(cx *core.Scope) core.Node {
	eng := s.Engine
	alpha := core.NewSignal(cx, 0.0)

	vp := screen.Viewport{
		Width:    640,
		Height:   480,
		Mode:     screen.ModeExpand,
		BarColor: core.RGB(0x000000),
	}

	var lastWinSize core.Size

	loop := &gameloop.Loop{
		Rate:     60,
		MaxSteps: 4,
		Update: func(dt time.Duration) {
			eng.Update(dt)
		},
		Draw: func(a float64) {
			alpha.Set(a)
		},
	}
	loop.Run(cx)

	toGame := func(pt core.Point) (float32, float32, bool) {
		if lastWinSize.Width <= 0 || lastWinSize.Height <= 0 {
			return 0, 0, false
		}
		gp, ok := vp.ViewToGame(lastWinSize, pt)
		return float32(gp.X), float32(gp.Y), ok
	}

	return core.View{
		Style: core.Style{
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			Width:      core.Pct(100),
			Height:     core.Pct(100),
		},
		OnLayout: func(b core.Bounds) {
			lastWinSize = b.Size
		},
		OnMouseMove: func(ev core.MouseEvent) {
			if gx, gy, ok := toGame(ev.Position); ok {
				eng.PointerMove(gx, gy)
			}
		},
		OnMouseDown: func(ev core.MouseButtonEvent) {
			if gx, gy, ok := toGame(ev.Position); ok {
				eng.PointerDown(gx, gy)
			}
		},
		OnMouseUp: func(ev core.MouseButtonEvent) {
			if gx, gy, ok := toGame(ev.Position); ok {
				eng.PointerUp(gx, gy)
			}
		},
		OnTouch: func(ev core.TouchEvent) {
			if len(ev.Touches) == 0 {
				return
			}
			pt := ev.Touches[0].Position
			gx, gy, ok := toGame(pt)
			if !ok {
				return
			}
			switch ev.Phase {
			case core.TouchStart:
				eng.PointerDown(gx, gy)
			case core.TouchMove:
				eng.PointerMove(gx, gy)
			case core.TouchEnd, core.TouchCancel:
				eng.PointerUp(gx, gy)
			}
		},
		Children: []core.Node{
			core.Canvas{
				TestID: "avatar-game-canvas",
				Label:  "2.5D Bot Avatar Interactive Game Stage",
				Style: core.Style{
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					Width:      core.Pct(100),
					Height:     core.Pct(100),
				},
				Draw: func(d *core.Drawing, win core.Size) {
					lastWinSize = win
					a := alpha.Get()
					vp.Draw(d, win, func(d *core.Drawing, virtualSize core.Size) {
						eng.Draw(d, virtualSize, a)
					})
				},
			},
		},
	}
}
