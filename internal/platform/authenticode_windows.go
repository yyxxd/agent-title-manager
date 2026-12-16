package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"unsafe"

	"golang.org/x/sys/windows"
)

var wintrust = windows.NewLazySystemDLL("wintrust.dll")
var providerFromState = wintrust.NewProc("WTHelperProvDataFromStateData")
var signerFromProvider = wintrust.NewProc("WTHelperGetProvSignerFromChain")
var certFromSigner = wintrust.NewProc("WTHelperGetProvCertFromChain")

// AuthenticodeSignerSHA256 returns the certificate Windows accepted for the file.
func AuthenticodeSignerSHA256(path string) string {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil || providerFromState.Find() != nil || signerFromProvider.Find() != nil || certFromSigner.Find() != nil {
		return ""
	}
	file := windows.WinTrustFileInfo{Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: name}
	data := windows.WinTrustData{
		Size: uint32(unsafe.Sizeof(windows.WinTrustData{})), UIChoice: windows.WTD_UI_NONE,
		UnionChoice: windows.WTD_CHOICE_FILE, StateAction: windows.WTD_STATEACTION_VERIFY,
		ProvFlags: windows.WTD_CACHE_ONLY_URL_RETRIEVAL, FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file),
	}
	err = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	defer func() {
		data.StateAction = windows.WTD_STATEACTION_CLOSE
		_ = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	}()
	if err != nil || data.StateData == 0 {
		return ""
	}
	return verifiedSignerDigest(data.StateData)
}

func verifiedSignerDigest(state windows.Handle) string {
	provider, _, _ := providerFromState.Call(uintptr(state))
	if provider == 0 {
		return ""
	}
	signer, _, _ := signerFromProvider.Call(provider, 0, 0, 0)
	if signer == 0 {
		return ""
	}
	record, _, _ := certFromSigner.Call(signer, 0)
	if record == 0 {
		return ""
	}
	// CRYPT_PROVIDER_CERT starts with cbStruct and pCert.
	cert := (**struct {
		size    uint32
		context *windows.CertContext
	})(unsafe.Pointer(&record))
	context := (*cert).context
	if context == nil || context.EncodedCert == nil || context.Length == 0 || context.Length > 64<<10 {
		return ""
	}
	digest := sha256.Sum256(unsafe.Slice(context.EncodedCert, context.Length))
	return hex.EncodeToString(digest[:])
}
