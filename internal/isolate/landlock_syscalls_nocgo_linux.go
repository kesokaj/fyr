//go:build linux && !cgo

package isolate

import (
	"syscall"
	"unsafe"
)

const isolateAllThreadsSyscallActive = true

var (
	landlockAllThreadsSyscall  = syscall.AllThreadsSyscall
	landlockAllThreadsSyscall6 = syscall.AllThreadsSyscall6
)

func capsetSyscall(hdr *capUserHeader, data *[2]capUserData) syscall.Errno {
	_, _, errno := syscall.AllThreadsSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(hdr)), uintptr(unsafe.Pointer(&data[0])), 0)
	return errno
}
