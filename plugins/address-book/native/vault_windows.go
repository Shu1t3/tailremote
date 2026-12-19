package native

import (
	"encoding/base64"
	"unsafe"

	"golang.org/x/sys/windows"
)

func protect(scope string, data []byte, encrypt bool) []byte {
	if len(data) == 0 || len(data) > 8192 {
		return nil
	}
	extra := []byte(scope)
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	entropy := windows.DataBlob{Size: uint32(len(extra)), Data: &extra[0]}
	var out windows.DataBlob
	var err error
	if encrypt {
		err = windows.CryptProtectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
}
func (systemVault) store(scope, token string) string {
	return base64.StdEncoding.EncodeToString(protect(scope, []byte(token), true))
}
func (systemVault) load(scope, handle string) string {
	blob, err := base64.StdEncoding.DecodeString(handle)
	if err != nil {
		return ""
	}
	return string(protect(scope, blob, false))
}
func (systemVault) remove(scope, handle string) {}
