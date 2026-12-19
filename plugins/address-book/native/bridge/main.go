package main

// #include <stdlib.h>
import "C"

import (
	"unsafe"

	book "github.com/Shu1t3/tailremote/plugins/address-book/native"
)

//export TRBook
func TRBook(op, dir, a, b, c, d *C.char) *C.char {
	value, err := book.Dispatch(C.GoString(op), C.GoString(dir), C.GoString(a), C.GoString(b), C.GoString(c), C.GoString(d))
	if err != nil {
		return C.CString("!" + err.Error())
	}
	return C.CString(value)
}

//export TRBookFree
func TRBookFree(p *C.char) { C.free(unsafe.Pointer(p)) }
func main()                {}
