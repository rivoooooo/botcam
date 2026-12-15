package uiapp

import (
	"github.com/nsgo-dev/nsgo/core"
	"rsc.io/qr"
)

// QRView renders a crisp scannable QR code on a native NSGo Canvas.
type QRView struct {
	DataFunc func() string
	Size     core.Points
}

func (q QRView) Render(*core.Scope) core.Node {
	sz := q.Size
	if sz <= 0 {
		sz = 160
	}
	return core.Canvas{
		Label: "Pairing QR Code",
		Style: core.Style{
			Width:        core.Pt(sz),
			Height:       core.Pt(sz),
			CornerRadius: 12,
			Background:   core.RGB(0xFFFFFF),
		},
		Draw: func(d *core.Drawing, size core.Size) {
			w, h := float32(size.Width), float32(size.Height)
			d.SetFillColor(core.RGB(0xFFFFFF)).FillRect(0, 0, w, h)
			text := ""
			if q.DataFunc != nil {
				text = q.DataFunc()
			}
			if text == "" {
				return
			}
			code, err := qr.Encode(text, qr.L)
			if err != nil || code.Size <= 0 {
				return
			}
			pad := float32(10)
			span := w - pad*2
			if h-pad*2 < span {
				span = h - pad*2
			}
			cell := span / float32(code.Size)
			ox := (w - cell*float32(code.Size)) * 0.5
			oy := (h - cell*float32(code.Size)) * 0.5
			d.SetFillColor(core.RGB(0x09090B))
			for y := 0; y < code.Size; y++ {
				for x := 0; x < code.Size; x++ {
					if code.Black(x, y) {
						d.FillRect(ox+float32(x)*cell, oy+float32(y)*cell, cell+0.35, cell+0.35)
					}
				}
			}
		},
	}
}
