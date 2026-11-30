//go:build wasip1

package transformer

import (
	"runtime"
	"unsafe"
)

//go:wasmimport ob_api call
func hostCall(ptr, length uint32) uint32

//go:wasmimport ob_api reply_size
func hostReplySize(handle uint32) uint32

//go:wasmimport ob_api reply_read
func hostReplyRead(handle, ptr, capacity uint32) uint32

// exchange hands one encoded Call to the platform and returns the encoded
// Reply, or nil when the platform refused it.
func exchange(call []byte) []byte {
	handle := hostCall(uint32(uintptr(unsafe.Pointer(unsafe.SliceData(call)))), uint32(len(call)))
	runtime.KeepAlive(call)
	if handle == 0 {
		return nil
	}
	reply := make([]byte, hostReplySize(handle))
	if len(reply) == 0 || hostReplyRead(handle, uint32(uintptr(unsafe.Pointer(unsafe.SliceData(reply)))), uint32(len(reply))) != uint32(len(reply)) {
		return nil
	}
	return reply
}
