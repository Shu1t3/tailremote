package native

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func trusted(sid *windows.SID) bool {
	return sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) || sid.IsWellKnown(windows.WinLocalSystemSid)
}

// A standard user can pre-create directories under ProgramData. Validate
// both ownership and the effective allow-list before SYSTEM loads a key.
func checkServerPath(path string, directory bool) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		return errStorage
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || !trusted(owner) {
		return errStorage
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return errStorage
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errStorage
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if trusted(sid) {
			continue
		}
		if directory && sid.IsWellKnown(windows.WinBuiltinUsersSid) && ace.Header.AceFlags == 0 && uint32(ace.Mask) & ^uint32(windows.FILE_GENERIC_READ) == 0 {
			continue
		}
		return errStorage
	}
	return nil
}
func checkMachineDir(dir string) error {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil || !strings.EqualFold(filepath.Join(base, "TailRemoteBook"), dir) {
		return errStorage
	}
	return checkServerPath(dir, true)
}
func checkServerFile(path string) error {
	if err := checkMachineDir(filepath.Dir(path)); err != nil {
		return err
	}
	return checkServerPath(path, false)
}

func privateFile(path string, creation uint32) (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)")
	if err != nil {
		return 0, err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	return windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, &sa, creation, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

func AcquireServer(dir string) (func(), error) {
	if err := checkMachineDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "server.lock")
	if !absent(path) && checkServerFile(path) != nil {
		return nil, errStorage
	}
	h, err := privateFile(path, windows.OPEN_ALWAYS)
	if err != nil {
		return nil, err
	}
	return func() { windows.CloseHandle(h) }, nil
}

func putServerFile(path string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(path), ".v2-"+rand.Text())
	h, err := privateFile(tmp, windows.CREATE_NEW)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	f := os.NewFile(uintptr(h), tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || checkServerFile(tmp) != nil {
		return errStorage
	}
	return os.Rename(tmp, path)
}
