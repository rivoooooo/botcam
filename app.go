// Command BotCam is a cross-platform NSGo + NSGo Game 2.5D bot avatar companion.
package main

import (
	"github.com/nsgo-dev/nsgo"

	"botcam/internal/uiapp"
)

func main() {
	nsgo.Run(uiapp.Root)
}
