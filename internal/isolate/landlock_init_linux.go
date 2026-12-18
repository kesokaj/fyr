//go:build linux

package isolate

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// MaybeRunInit completes confined child startup when FYR_ISOLATE_INIT=1.
// Call it at the start of main and TestMain before any work runs.
func MaybeRunInit() {
	if os.Getenv(IsolateInitEnv) != "1" {
		return
	}
	runtime.LockOSThread()
	pol, err := readInitPolicy()
	if err != nil {
		fmt.Fprintf(os.Stderr, "fyr isolate: %v\n", err)
		os.Exit(126)
	}
	if err := mountIsolatedFS(!pol.Network); err != nil {
		fmt.Fprintf(os.Stderr, "fyr isolate: %v\n", err)
		os.Exit(126)
	}
	if err := dropCapabilities(); err != nil {
		fmt.Fprintf(os.Stderr, "fyr isolate: %v\n", err)
		os.Exit(126)
	}
	pol.RWPaths = append(pol.RWPaths, "/dev/pts")
	if err := applyLandlock(pol); err != nil {
		fmt.Fprintf(os.Stderr, "fyr isolate: %v\n", err)
		os.Exit(126)
	}
	if pol.Dir != "" {
		if err := os.Chdir(pol.Dir); err != nil {
			fmt.Fprintf(os.Stderr, "fyr isolate chdir %s: %v\n", pol.Dir, err)
			os.Exit(126)
		}
	}
	os.Exit(runInitChild(pol))
}

// runInitChild spawns the sandboxed command as PID 2 while PID 1 stays alive as
// the CLONE_NEWPID init process so child workers never observe PPID == 1 (BUG-549).
func runInitChild(pol Policy) int {
	cmd := exec.Command(pol.Argv[0], pol.Argv[1:]...)
	cmd.Env = cleanIsolateEnv(pol.Env)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	sigCh := make(chan os.Signal, 8)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT)
	if err := cmd.Start(); err != nil {
		signal.Stop(sigCh)
		fmt.Fprintf(os.Stderr, "fyr isolate exec %s: %v\n", pol.Argv[0], err)
		return 127
	}
	_ = os.Stdin.Close()
	_ = os.Stdout.Close()
	done := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-sigCh:
				_ = cmd.Process.Signal(s)
			case <-done:
				return
			}
		}
	}()
	err := cmd.Wait()
	signal.Stop(sigCh)
	close(done)
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 1
}

const appArmorUserNSRestrictPath = "/proc/sys/kernel/apparmor_restrict_unprivileged_userns"

func readAppArmorUserNSRestrict() bool {
	return readAppArmorUserNSRestrictFrom(appArmorUserNSRestrictPath)
}

func readAppArmorUserNSRestrictFrom(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(b)) == "1"
}

func formatMountPrivateError(err error, apparmorRestricted bool) error {
	if apparmorRestricted && (errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)) {
		return fmt.Errorf("mount / private: %w (hint: Ubuntu 26.04 AppArmor blocks unprivileged userns; set kernel.apparmor_restrict_unprivileged_userns=0 or install an AppArmor profile for ~/.local/bin/fyr; see docs/deploy.md)", err)
	}
	return fmt.Errorf("mount / private: %w", err)
}

func mountIsolatedFS(bringLoopback bool) error {
	if err := syscall.Mount("none", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return formatMountPrivateError(err, readAppArmorUserNSRestrict())
	}
	if err := syscall.Mount("proc", "/proc", "proc", syscall.MS_NOSUID|syscall.MS_NOEXEC|syscall.MS_NODEV, ""); err != nil {
		return fmt.Errorf("mount /proc: %w", err)
	}
	if err := syscall.Mount("devpts", "/dev/pts", "devpts", syscall.MS_NOSUID|syscall.MS_NOEXEC, "newinstance,ptmxmode=0666,mode=0620"); err != nil {
		return fmt.Errorf("mount /dev/pts: %w", err)
	}
	if err := syscall.Mount("/dev/pts/ptmx", "/dev/ptmx", "", syscall.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind /dev/ptmx: %w", err)
	}
	if bringLoopback {
		if err := bringUpLoopback(); err != nil {
			return err
		}
	}
	return nil
}

type capUserHeader struct {
	version uint32
	pid     int32
}

type capUserData struct {
	effective   uint32
	permitted   uint32
	inheritable uint32
}

var (
	capGetFn = capgetSyscall
	capSetFn = capsetSyscall
)

func capgetSyscall(hdr *capUserHeader, data *[2]capUserData) syscall.Errno {
	_, _, errno := syscall.Syscall(syscall.SYS_CAPGET, uintptr(unsafe.Pointer(hdr)), uintptr(unsafe.Pointer(&data[0])), 0)
	return errno
}

// dropCapabilities clears ambient caps, drops the bounding set, locks
// SECBIT_NOROOT, zeroes CapEff/CapPrm/CapInh via capset(v3), and disables
// dumpability (PR_SET_DUMPABLE=0) across all OS threads before exec.
// EPERM on bounding-set or securebits calls is tolerated only when running
// unprivileged without CAP_SETPCAP; root and CAP_SETPCAP holders fail closed.
func dropCapabilities() error {
	if _, _, errno := landlockAllThreadsSyscall6(syscall.SYS_PRCTL, llPrCapAmbient, llPrCapAmbientClearAll, 0, 0, 0, 0); errno != 0 {
		return fmt.Errorf("clear ambient caps: %w", errno)
	}
	hasSetpcap, err := hasEffectiveCap(llCapSetpcap)
	if err != nil {
		return err
	}
	strict := capGeteuid() == 0 || hasSetpcap
	if err := dropBoundingSet(strict); err != nil {
		return err
	}
	if err := setNoRootSecurebit(strict); err != nil {
		return err
	}
	if err := clearProcessCaps(); err != nil {
		return err
	}
	return disableDumpable()
}

func hasEffectiveCap(capBit uint) (bool, error) {
	hdr := capUserHeader{version: llCapVersion3}
	var data [2]capUserData
	if errno := capGetFn(&hdr, &data); errno != 0 {
		return false, fmt.Errorf("capget: %w", errno)
	}
	word := capBit / 32
	if int(word) >= len(data) {
		return false, nil
	}
	return data[word].effective&(1<<(capBit%32)) != 0, nil
}

func dropBoundingSet(strict bool) error {
	for capNum := uintptr(0); capNum < llMaxCapCount; capNum++ {
		r1, _, errno := landlockSyscall6(syscall.SYS_PRCTL, llPrCapBsetRead, capNum, 0, 0, 0, 0)
		if errno == syscall.EINVAL {
			return nil
		}
		if errno != 0 {
			return fmt.Errorf("read cap bounding set %d: %w", capNum, errno)
		}
		if r1 == 0 {
			continue
		}
		if _, _, errno := landlockAllThreadsSyscall6(syscall.SYS_PRCTL, llPrCapBsetDrop, capNum, 0, 0, 0, 0); errno != 0 {
			if errno == syscall.EPERM && !strict {
				return nil
			}
			return fmt.Errorf("drop cap bounding set %d: %w", capNum, errno)
		}
	}
	return nil
}

func setNoRootSecurebit(strict bool) error {
	cur, _, errno := landlockSyscall6(syscall.SYS_PRCTL, llPrGetSecurebits, 0, 0, 0, 0, 0)
	if errno != 0 {
		return fmt.Errorf("get securebits: %w", errno)
	}
	want := cur | llSecbitNoroot | llSecbitNorootLocked
	if want == cur {
		return nil
	}
	if _, _, errno := landlockAllThreadsSyscall6(syscall.SYS_PRCTL, llPrSetSecurebits, want, 0, 0, 0, 0); errno != 0 {
		if errno == syscall.EPERM && !strict {
			return nil
		}
		return fmt.Errorf("set SECBIT_NOROOT: %w", errno)
	}
	return nil
}

func clearProcessCaps() error {
	hdr := capUserHeader{version: llCapVersion3}
	var zero [2]capUserData
	if errno := capSetFn(&hdr, &zero); errno != 0 {
		return fmt.Errorf("capset zero: %w", errno)
	}
	return nil
}

func disableDumpable() error {
	if _, _, errno := landlockAllThreadsSyscall6(syscall.SYS_PRCTL, llPrSetDumpable, 0, 0, 0, 0, 0); errno != 0 {
		return fmt.Errorf("prctl PR_SET_DUMPABLE=0: %w", errno)
	}
	return nil
}

func bringUpLoopback() error {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return fmt.Errorf("loopback socket: %w", err)
	}
	defer syscall.Close(fd)
	var ifr [40]byte
	copy(ifr[:16], "lo")
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), siocGIFFlags, uintptr(unsafe.Pointer(&ifr[0]))); errno != 0 {
		return fmt.Errorf("loopback SIOCGIFFlags: %w", errno)
	}
	binary.NativeEndian.PutUint16(ifr[16:18], binary.NativeEndian.Uint16(ifr[16:18])|iffUp)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), siocSIFFlags, uintptr(unsafe.Pointer(&ifr[0]))); errno != 0 {
		return fmt.Errorf("loopback SIOCSIFFlags: %w", errno)
	}
	return nil
}

func readInitPolicy() (Policy, error) {
	f := os.NewFile(3, "isolate-policy")
	if f == nil {
		return Policy{}, errors.New("missing policy fd")
	}
	data, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return Policy{}, err
	}
	var pol Policy
	if err := json.Unmarshal(data, &pol); err != nil {
		return Policy{}, err
	}
	if len(pol.Argv) == 0 || pol.Argv[0] == "" {
		return Policy{}, errors.New("empty argv in policy")
	}
	return pol, nil
}

func cleanIsolateEnv(env []string) []string {
	out := make([]string, 0, len(env))
	prefix := IsolateInitEnv + "="
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return out
}
