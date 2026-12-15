//go:build android || ios

package vision

import "context"

func (m *Manager) runLocalCamera(ctx context.Context) {
	// On Android and iOS, live camera frames come from the native NSGo WebView
	// (ModeWebView with Media: core.WebCamera + android.permission.CAMERA).
	m.emit(Observation{
		Active: true,
		Source: "mobile",
		Status: "Use Device Cam mode for native mobile front/back camera tracking",
	})
	<-ctx.Done()
}
