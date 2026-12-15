package avatar

import (
	_ "embed"
	"sync"
)

//go:embed packs/rin.json
var embeddedRinPack []byte

//go:embed packs/nadeshiko.json
var embeddedNadeshikoPack []byte

var (
	builtinPacksOnce sync.Once
	builtinPacksMap  map[string]*LoadedPack
)

// BuiltinPackIDs lists the embedded official bot-avatar.com web packs.
const (
	PackWebRin       = "web-rin"
	PackWebNadeshiko = "web-nadeshiko"
)

func initBuiltinPacks() {
	builtinPacksOnce.Do(func() {
		builtinPacksMap = make(map[string]*LoadedPack, 2)
		if lp, err := ParsePackJSON(embeddedRinPack); err == nil {
			lp.Name = "Rin (Web)"
			builtinPacksMap[PackWebRin] = lp
		}
		if lp, err := ParsePackJSON(embeddedNadeshikoPack); err == nil {
			lp.Name = "Nadeshiko (Web)"
			builtinPacksMap[PackWebNadeshiko] = lp
		}
	})
}

// BuiltinPack returns one of the embedded official bot-avatar.com web packs
// (PackWebRin or PackWebNadeshiko), or nil if id is not an embedded pack.
func BuiltinPack(id string) *LoadedPack {
	initBuiltinPacks()
	return builtinPacksMap[id]
}
