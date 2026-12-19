package orcasync

import "slices"

// stablyai/orca v1.4.310 的官方 x64 安装包（SHA-256 fb2d15e75e3670ba01ad70788a11a6ced160fa9abe00b97507bfceed746a852d）。
const desktopASAR = "8f5bb4ba2229bc9bfa3eebf0443fe58a674c4c1e7f14a1be16b30bac1c792d67"
const desktopSigner = "f32ce1e12ad7da5685385a09fc6397ea3a61ac4d5303f3d4fdc22b08cafa4241"

var desktopFiles = map[string]string{
	"Orca.exe": "a8d538a1545fe05b2230b8a19eb9370f0f7773cb5aee478ca438bf7a3cb8c497",

	"d3dcompiler_47.dll":      "f5c95e919b4ffa1ac71049cd45b9f986d2965e6888395ca2806337985334fa56",
	"dxcompiler.dll":          "60493a47e08dbb23eccb4595dd2c9b812abc93765d5765bbb51f690f79e6b1f0",
	"ffmpeg.dll":              "51d1aaaf1d3d3da69a07b1d89fe6359746f8c8167cc65589148c3fd617435aac",
	"icudtl.dat":              "e1ed8f674bb8449731b79cae956042da59f9ecbd37c8d3f86586a22b4836e5b2",
	"Orca_wer.dll":            "171da1dde9ba842b976149dac21333334b7f325aae545776cb316e58617c2126",
	"snapshot_blob.bin":       "41234e66b70c89201c40f041bd6776f89d55a9a322a7c3078c07b6f886197591",
	"v8_context_snapshot.bin": "c25b3719f11bf02de70e3c4709c96c5f6ce0f8a7a9cee26af99109e798eab656",
	"vk_swiftshader.dll":      "0db6ec8ddecfe5155f01ae6a5d862f5c6643b38365b88d764d6b2eba0a5522ed",
	"vulkan-1.dll":            "2974505a90d7c613ebde98579365794422d2e146aa69f85ade4f8bb38304118c",
}

type desktopTreePin struct {
	files  int
	digest string
}

// 清单以签名安装包内 ASAR 的实际散列索引，不使用版本字符串或本地自报身份。
// 三棵树依次是解包模块、外置模块、编译缓存，必须来自同一发布包。
type desktopRelease struct {
	unpacked, modules, compiled desktopTreePin
}

var desktopReleases = map[string]desktopRelease{
	desktopASAR: {
		desktopTreePin{3710, "c3703ebf817fbc44113279bb6336ebb22740c0a02c6608eff78a85e13ecbb9bd"},
		desktopTreePin{797, "238856fed678e1e9b957be43cec73489805ab8f890912568f97b1f3943aafc30"},
		desktopTreePin{101, "aca2169f3f3ea6955992a2df6c6b176d1e40c8d0dd7c5a29a07bdacc4975247f"},
	},
	// 1.4.314 x64，签名安装包 SHA-256 243381ab3caa115ebe28a5279788dcb6c6e1b0093a29f5248bd1aa09f97fec9a。
	"f1150c22c4a27569bc57085882602569c984730a6c66301988ea82d5db4fa3cd": {
		desktopTreePin{4347, "b7c6c2193524ec1b3d1430daaa8494a19f7dfcbda774de486c0850652190a2c6"},
		desktopTreePin{974, "e8e220d2fa3a5a2947649a52274020a9e078d7b49bd68562e27d6beb025d2014"},
		desktopTreePin{130, "1fb34802a389fce9bece04e346bbf59f190786224481c74d3c85739a83b81119"},
	},
}

func (r desktopRelease) trees() map[string]desktopTreePin {
	return map[string]desktopTreePin{
		"resources/app.asar.unpacked":  r.unpacked,
		"resources/node_modules":       r.modules,
		"resources/node-compile-cache": r.compiled,
	}
}

// 来自 Orca structured-agent-session-surface-capabilities。仅使用同一已认证连接的声明。
func requireConditionalRename(capabilities []string) error {
	if !slices.Contains(capabilities, "agent-session.structured.rename.v1") ||
		!slices.Contains(capabilities, "agent-session.rename.expected-name.v1") {
		return ErrOrcaCapability
	}
	return nil
}
