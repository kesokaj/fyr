//go:build linux && cgo

package isolate

import (
	"syscall"
	"unsafe"
)

// Go's syscall.AllThreadsSyscall returns ENOTSUP in cgo-linked binaries (such
// as `go test -race`). Production fyr builds use CGO_ENABLED=0 (PRD.md R4),
// which compiles landlock_syscalls_nocgo_linux.go and applies credential and
// Landlock transitions across every OS thread in PID 1.
const isolateAllThreadsSyscallActive = false

var (
	landlockAllThreadsSyscall  = syscall.Syscall
	landlockAllThreadsSyscall6 = syscall.Syscall6
)

func capsetSyscall(hdr *capUserHeader, data *[2]capUserData) syscall.Errno {
	_, _, errno := syscall.Syscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(hdr)), uintptr(unsafe.Pointer(&data[0])), 0)
	return errno
}
