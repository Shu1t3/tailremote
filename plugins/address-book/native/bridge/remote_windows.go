package main

/*
#include "../remote.h"
*/
import "C"

import (
	"sync"
	"sync/atomic"
	"unsafe"

	book "github.com/Shu1t3/tailremote/plugins/address-book/native"
	"github.com/Shu1t3/tailremote/plugins/address-book/native/remote"
	"golang.org/x/sys/windows"
)

var service atomic.Pointer[remote.Host]
var lifecycle sync.Mutex
var release func()

//export TRBookRemote
func TRBookRemote(version, op C.int32_t, id C.uint64_t, ptr unsafe.Pointer, n, a, b C.int32_t) C.int32_t {
	if version != C.TR_BOOK_ABI || n < 0 || n > 65536 || (n > 0 && ptr == nil) {
		return -1
	}
	data := unsafe.Slice((*byte)(ptr), int(n))
	switch op {
	case C.TRB_VERSION:
		return C.sizeof_TRBookEvent
	case C.TRB_OPEN:
		lifecycle.Lock()
		defer lifecycle.Unlock()
		if service.Load() != nil || a < 1 || a > 64 || n == 0 {
			return -1
		}
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil || !user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
			return -1
		}
		dir := string(data)
		unlock, err := book.AcquireServer(dir)
		if err != nil {
			return -1
		}
		device, err := book.LoadServer(dir)
		if err != nil {
			unlock()
			return -1
		}
		defer clear(device.Seed)
		release = unlock
		service.Store(remote.Start(device.Server, device.ID, device.PublicID, device.Seed, int(a)))
		return 1
	case C.TRB_STOP:
		lifecycle.Lock()
		defer lifecycle.Unlock()
		if h := service.Swap(nil); h != nil {
			h.Stop()
			release()
			release = nil
		}
		return 1
	}
	h := service.Load()
	if h == nil {
		return -1
	}
	switch op {
	case C.TRB_STATUS:
		s := h.Status()
		if len(s) > len(data) {
			return -1
		}
		return C.int32_t(copy(data, s))
	case C.TRB_NEXT:
		if n != C.sizeof_TRBookEvent {
			return -1
		}
		event := h.Poll()
		e := (*C.TRBookEvent)(ptr)
		if len(event.Data) > len(e.bytes) {
			return -1
		}
		e.id = C.uint64_t(event.ID)
		e.a, e.b, e.length = C.int32_t(event.A), C.int32_t(event.B), C.int32_t(len(event.Data))
		copy(unsafe.Slice((*byte)(unsafe.Pointer(&e.bytes[0])), len(e.bytes)), event.Data)
		return C.int32_t(event.Kind)
	case C.TRB_ACTIVE:
		if h.Active(uint64(id)) {
			return 1
		}
		return 0
	default:
		return C.int32_t(h.Handle(uint64(id), int(op), data, int(a), int(b)))
	}
}
