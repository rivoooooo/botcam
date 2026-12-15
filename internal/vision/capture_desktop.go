//go:build !js && !android && !ios

package vision

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

func (m *Manager) runLocalCamera(ctx context.Context) {
	const w, h = 160, 120

	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		m.emit(Observation{
			Active: true,
			Source: "camera",
			Status: "ffmpeg not found — use Phone Camera (/cam) or Simulator",
		})
		return
	}

	args := desktopCameraArgs(w, h)
	if len(args) == 0 {
		m.emit(Observation{
			Active: true,
			Source: "camera",
			Status: "No local webcam detected — use Phone Camera (/cam) or Simulator",
		})
		return
	}

	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.emit(Observation{Active: true, Source: "camera", Status: "Camera pipe error: " + err.Error()})
		return
	}
	if err := cmd.Start(); err != nil {
		m.emit(Observation{Active: true, Source: "camera", Status: "Failed to open camera: " + err.Error()})
		return
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	m.emit(Observation{Active: true, Source: "local-cam", Status: "Opening local camera..."})

	proc := NewProcessor()
	frame := make([]byte, w*h*3)
	for {
		if ctx.Err() != nil {
			return
		}
		if _, err := io.ReadFull(stdout, frame); err != nil {
			if ctx.Err() == nil {
				m.emit(Observation{
					Active: true,
					Source: "camera",
					Status: "Camera unavailable — pair Phone Camera (/cam) or use Simulator",
				})
			}
			return
		}
		obs := proc.ProcessRGBOriented(frame, w, h, time.Now(), "local-cam", m.Orientation())
		m.emit(obs)
	}
}

func desktopCameraArgs(w, h int) []string {
	size := "160x120"
	_ = w
	_ = h
	switch runtime.GOOS {
	case "linux":
		dev := findLinuxVideoDevice()
		if dev == "" {
			return nil
		}
		return []string{
			"-hide_banner", "-loglevel", "error",
			"-f", "v4l2", "-framerate", "20", "-video_size", "320x240", "-i", dev,
			"-vf", "scale=" + size,
			"-f", "rawvideo", "-pix_fmt", "rgb24", "pipe:1",
		}
	case "darwin":
		return []string{
			"-hide_banner", "-loglevel", "error",
			"-f", "avfoundation", "-framerate", "20", "-video_size", "320x240", "-i", "0",
			"-vf", "scale=" + size,
			"-f", "rawvideo", "-pix_fmt", "rgb24", "pipe:1",
		}
	case "windows":
		return []string{
			"-hide_banner", "-loglevel", "error",
			"-f", "dshow", "-framerate", "20", "-video_size", "320x240", "-i", "video=Integrated Camera",
			"-vf", "scale=" + size,
			"-f", "rawvideo", "-pix_fmt", "rgb24", "pipe:1",
		}
	default:
		return nil
	}
}

func findLinuxVideoDevice() string {
	matches, _ := filepath.Glob("/dev/video*")
	for _, dev := range matches {
		if fi, err := os.Stat(dev); err == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
			return dev
		}
	}
	return ""
}
