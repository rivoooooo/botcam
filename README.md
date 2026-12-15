# BotCam — Cross-Platform 2.5D Bot Avatar & 3D Hand Companion (NSGo + NSGo Game)

Built with **NSGo (`nsgo.dev`)** hybrid cross-platform compilation and **NSGo Game (`nsgo.dev/game`)**, inspired by **`bot-avatar.com/#/maker`**.

## Highlights

- **NSGo Game Engine Stage (`internal/stage`, `internal/avatar`)**: Powered by `github.com/nsgo-dev/game` (`gameloop.Loop`, `screen.Viewport`, `physics.RigidWorld`).
  - Ships official `bot-avatar.com` web packs (**Rin** & **Nadeshiko**, embedded via `go:embed`) plus procedural presets and custom `.json` Maker pack import (WebP & PNG).
  - Pure `#000000` **OLED Black** mode, anti-burn-in pixel drift, and **Pure OLED Zen Mode**.
  - **3D Glossy Physics Balls & Gyroscope Gravity**: Full-screen `RigidWorld` ball-to-ball, wall, and avatar collisions driven by device accelerometer/gyroscope (`cx.WatchMotion`) with screen-orientation gravity alignment.
  - **Real-Time 3D Rigged Hand & 21-Point Debug Skeleton**: Embedded 3,000-triangle, 25-joint WebXR rigged 3D hand (`base_hand.glb`) skinned in pure Go via batched `DrawVertices`, with watertight Forward Kinematics chains, palm facing toward the Bot, and one-tap switching between **`3D Model`**, **`Line Debug`**, and **`3D + Lines`**.
- **NSGo Native UI (`internal/uiapp`)**: Pure native UI chrome (`core`, `ui`) layered over the game stage — floating quick-action bar (`Cam`, `Hand`, `3D/Lines`, `Ball`, `OLED`, `Zen`, `Menu`) and collapsible inspector drawer (`Avatar` / `Hooks` / `Pair` / `Cam`).
- **High-FPS Camera, Face Gaze & Hand Gesture Tracking (`internal/vision`)**:
  - Runtime camera permissions (`cx.PermissionStatus` / `cx.RequestPermission` / `cx.OpenPermissionSettings`) and 4-orientation (`0°/90°/180°/270°`) screen adaptation.
  - Zero-copy `requestVideoFrameCallback` + **Google MediaPipe `GestureRecognizer` (WebGL GPU)** + **One Euro Filter (`1€ Filter`)** + **Fingerpose-style 3D bone-angle classification** (`OPEN PALM`, `GRAB FIST`, `PINCH`, `POINT`, `PEACE`, `THUMBS UP`) with instant offline contour fallback.
- **WebSocket Pairing & Phone QR Scanner (`internal/syncws`, `internal/vision/qr_scanner.go`)**:
  - Desktop hosts a LAN WebSocket + HTTP hub (`:8765`) with 6-digit PIN and scannable QR code.
  - Phone includes a built-in rear-camera **QR Scanner** (`BarcodeDetector` + `jsQR` + pure-Go `gozxing` offline fallback) to scan the desktop QR and auto-pair in one tap.
- **Desktop Coding Agent Hooks (`internal/hooks`)**: One-click hook installation (with `.botcam.bak` backups) for **Claude Code**, **Codex CLI**, **Pi Agent**, and **Antigravity (AGY)** via `POST http://127.0.0.1:8765/api/hook`.

## Run & Hybrid Multi-Platform Build

```sh
# Run tests
go test -v ./...

# Run natively on desktop (hot reload)
nsgo dev .

# Run in browser (WebAssembly)
nsgo dev -target web .

# Run on a connected Android phone
nsgo dev -target android .

# Hybrid cross-platform builds
nsgo build -target linux_x64 .
nsgo build -target android_arm64 .
nsgo build -target web .
nsgo build -target macos_arm64 .
nsgo build -target windows_x64 .
```

## Shortcuts & Interactions

- **Press & drag anywhere on stage**: Spawn & grab a ball, flick to toss at the avatar (gentle lobs get juggled with a `happy` hop; fast throws bonk with spring recoil).
- **Hand gestures**: `GRAB` / `PINCH` holds a glowing orb in your palm, `OPEN PALM` throws it; `PEACE` triggers `happy`, `THUMBS UP` triggers `nod`.
- **Tap the avatar's face**: Playful `happy` reaction.
- **`Space`**: Drop a ball into the arena.
- **`H`**: Cycle hand render mode (`3D` → `Lines` → `3D+L`).
- **`O`**: Toggle pure `#000000` OLED Black background.
- **`Z`**: Toggle Pure OLED Zen Mode.

## Credits & Third-Party Assets

- 3D Hand Model: **Base Hand by Polyfork** (`https://polyfork.dev/asset/base-hand-e3398a`), licensed under **CC BY 4.0**.
- Built-in web avatar packs inspired by & compatible with **`https://bot-avatar.com/#/maker`**.
