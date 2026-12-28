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
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestABIMaskAndCleanIsolateEnv(t *testing.T) {
	t.Parallel()
	if abiMask(0) != 0 || abiMask(1) != (1<<13)-1 || abiMask(2) != (1<<14)-1 || abiMask(3) != (1<<15)-1 || abiMask(5) != (1<<16)-1 {
		t.Fatalf("unexpected abiMask values: %d %d %d", abiMask(1), abiMask(3), abiMask(5))
	}
	cleaned := cleanIsolateEnv([]string{"A=1", IsolateInitEnv + "=1", "B=2"})
	if len(cleaned) != 2 || cleaned[0] != "A=1" || cleaned[1] != "B=2" {
		t.Fatalf("cleanIsolateEnv = %v", cleaned)
	}
}

func TestPrepareIsolatedCmdForwardsGOCOVERDIR(t *testing.T) {
	if err := CheckAvailable(); err != nil {
		t.Skipf("landlock unavailable: %v", err)
	}
	covDir := t.TempDir()
	wantCov := covDir
	if r, err := filepath.EvalSymlinks(covDir); err == nil {
		wantCov = r
	}
	t.Setenv("GOCOVERDIR", covDir)
	pol := Policy{
		Argv: []string{"/bin/true"},
		Dir:  t.TempDir(),
		Env:  []string{"PATH=/bin"},
	}
	cmd, cleanup, err := prepareIsolatedCmd(pol)
	if err != nil {
		t.Fatalf("prepareIsolatedCmd: %v", err)
	}
	defer cleanup()

	if !slices.Contains(cmd.Env, "GOCOVERDIR="+wantCov) || !slices.Contains(cmd.Env, IsolateInitEnv+"=1") {
		t.Fatalf("PID 1 cmd.Env missing expected vars: %v", cmd.Env)
	}
	raw, err := io.ReadAll(cmd.ExtraFiles[0])
	if err != nil {
		t.Fatalf("read policy pipe: %v", err)
	}
	var got Policy
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal policy: %v", err)
	}
	if !slices.Contains(got.RWPaths, wantCov) {
		t.Errorf("policy RWPaths missing covDir %s: %v", wantCov, got.RWPaths)
	}
	if hasEnvKey(got.Env, "GOCOVERDIR") {
		t.Errorf("GOCOVERDIR leaked into child Policy.Env: %v", got.Env)
	}
}

func TestWithCoverDirForInit(t *testing.T) {
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r
	}
	t.Chdir(base)
	if err := os.MkdirAll(filepath.Join(base, "rel", "cov"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "hostrel", "cov"), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GOCOVERDIR", "")
	gotPol, gotEnv := withCoverDirForInit(
		Policy{Env: []string{"PATH=/bin", "GOCOVERDIR=rel/cov"}},
		[]string{"PATH=/bin", "GOCOVERDIR=rel/cov", IsolateInitEnv + "=1"},
	)
	wantRel := filepath.Join(base, "rel", "cov")
	if !slices.Contains(gotPol.RWPaths, wantRel) {
		t.Errorf("RWPaths missing pol.Env relative GOCOVERDIR %s: %v", wantRel, gotPol.RWPaths)
	}
	if !slices.Contains(gotEnv, "GOCOVERDIR="+wantRel) {
		t.Errorf("initEnv missing normalized GOCOVERDIR=%s: %v", wantRel, gotEnv)
	}
	if got := slices.DeleteFunc(slices.Clone(gotEnv), func(s string) bool { return !strings.HasPrefix(s, "GOCOVERDIR=") }); len(got) != 1 {
		t.Errorf("expected single GOCOVERDIR in initEnv, got %v", gotEnv)
	}

	absCov := t.TempDir()
	wantAbs := absCov
	if r, err := filepath.EvalSymlinks(absCov); err == nil {
		wantAbs = r
	}
	gotAbsPol, gotAbsEnv := withCoverDirForInit(Policy{Env: []string{"GOCOVERDIR=" + absCov}}, nil)
	if !slices.Contains(gotAbsPol.RWPaths, wantAbs) || !slices.Contains(gotAbsEnv, "GOCOVERDIR="+wantAbs) {
		t.Errorf("abs pol.Env GOCOVERDIR: rw=%v env=%v want=%s", gotAbsPol.RWPaths, gotAbsEnv, wantAbs)
	}

	t.Setenv("GOCOVERDIR", "hostrel/cov")
	wantHost := filepath.Join(base, "hostrel", "cov")
	hostPol, hostEnv := withCoverDirForInit(Policy{Env: []string{"PATH=/bin"}}, []string{"PATH=/bin"})
	if !slices.Contains(hostPol.RWPaths, wantHost) || !slices.Contains(hostEnv, "GOCOVERDIR="+wantHost) {
		t.Errorf("relative host GOCOVERDIR: rw=%v env=%v want=%s", hostPol.RWPaths, hostEnv, wantHost)
	}

	emptyPol, emptyEnv := withCoverDirForInit(Policy{Env: []string{"GOCOVERDIR="}}, []string{"GOCOVERDIR="})
	if len(emptyPol.RWPaths) != 0 || slices.Contains(emptyEnv, "GOCOVERDIR=hostrel/cov") {
		t.Errorf("empty pol.Env GOCOVERDIR fell back to host: rw=%v env=%v", emptyPol.RWPaths, emptyEnv)
	}
}

func TestWithCoverDirForInitRejectsUnsafeTargets(t *testing.T) {
	base := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("GOCOVERDIR", "")

	filePath := filepath.Join(base, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{".ssh", ".config"} {
		if err := os.MkdirAll(filepath.Join(fakeHome, sub, "cov"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	linkHome := filepath.Join(base, "link-home")
	if err := os.Symlink(fakeHome, linkHome); err != nil {
		t.Fatal(err)
	}
	linkRoot := filepath.Join(base, "link-root")
	if err := os.Symlink("/", linkRoot); err != nil {
		t.Fatal(err)
	}

	badDirs := []string{
		filepath.Join(base, "missing"),
		filePath,
		"/",
		os.TempDir(),
		"/etc",
		fakeHome,
		linkHome,
		linkRoot,
		filepath.Join(fakeHome, ".ssh"),
		filepath.Join(fakeHome, ".config", "cov"),
	}
	for _, bad := range badDirs {
		pol, env := withCoverDirForInit(
			Policy{Env: []string{"PATH=/bin", "GOCOVERDIR=" + bad}},
			[]string{"PATH=/bin", "GOCOVERDIR=" + bad, IsolateInitEnv + "=1"},
		)
		if len(pol.RWPaths) != 0 {
			t.Errorf("unsafe GOCOVERDIR=%q leaked into RWPaths: %v", bad, pol.RWPaths)
		}
		if hasEnvKey(env, "GOCOVERDIR") {
			t.Errorf("unsafe GOCOVERDIR=%q stayed in initEnv: %v", bad, env)
		}
	}
}

func hasEnvKey(env []string, key string) bool {
	_, ok := envValue(env, key)
	return ok
}

func TestIsolateLandlockDropsCapabilities(t *testing.T) {
	if err := CheckAvailable(); err != nil {
		t.Skipf("landlock unavailable: %v", err)
	}
	base := t.TempDir()
	app := filepath.Join(base, "app")
	home := filepath.Join(base, "home")
	tmp := filepath.Join(base, "tmp")
	for _, d := range []string{app, home, tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd, cleanup, err := Command(CommandOpts{
		Dir:         app,
		ScratchHome: home,
		TmpDir:      tmp,
		RealHome:    base,
		Argv:        []string{"/bin/cat", "/proc/self/status"},
	})
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	defer cleanup()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("confined cat /proc/self/status: %v\n%s", err, string(out))
	}
	assertZeroCapsAndNoNewPrivs(t, "/proc/self/status", string(out))

	// Inspect every OS thread of PID 1 from PID 2 inside the PID namespace.
	// Use open-only redirection (`: < /proc/.../mem`) instead of `cat` because
	// reading offset 0 fails with EIO even on dumpable processes; /proc/self/mem
	// serves as the positive control proving open succeeds when dumpable.
	script := `for f in /proc/1/task/*/status; do echo "=== $f ==="; cat "$f"; done; if (/bin/true </proc/self/mem) 2>/dev/null; then echo "SELF_MEM_OPENED=1"; else echo "SELF_MEM_OPENED=0"; fi; if (/bin/true </proc/1/mem) 2>/dev/null; then echo "PID1_MEM_OPENED=1"; else echo "PID1_MEM_OPENED=0"; fi`
	cmd2, cleanup2, err := Command(CommandOpts{
		Dir:         app,
		ScratchHome: home,
		TmpDir:      tmp,
		RealHome:    base,
		Argv:        []string{"/bin/sh", "-c", script},
	})
	if err != nil {
		t.Fatalf("Command (PID 1 threads): %v", err)
	}
	defer cleanup2()
	out2, err := cmd2.CombinedOutput()
	if err != nil {
		t.Fatalf("confined PID 1 thread inspection: %v\n%s", err, string(out2))
	}
	body := string(out2)
	if !strings.Contains(body, "SELF_MEM_OPENED=1") {
		t.Fatalf("positive control /proc/self/mem open failed (assertion invalid), got:\n%s", body)
	}
	if !strings.Contains(body, "PID1_MEM_OPENED=0") {
		t.Fatalf("expected /proc/1/mem open to fail (PR_SET_DUMPABLE=0), got:\n%s", body)
	}
	if isolateAllThreadsSyscallActive {
		sections := strings.Split(body, "=== /proc/1/task/")
		threadCount := 0
		for _, sec := range sections[1:] {
			hdr, rest, ok := strings.Cut(sec, " ===\n")
			if !ok {
				continue
			}
			threadCount++
			assertZeroCapsAndNoNewPrivs(t, "/proc/1/task/"+hdr, rest)
		}
		if threadCount < 2 {
			t.Fatalf("expected >= 2 Go OS threads in PID 1 to verify AllThreadsSyscall, got %d:\n%s", threadCount, body)
		}
		t.Logf("verified %d PID 1 OS threads with AllThreadsSyscall active (CGO_ENABLED=0)", threadCount)
		return
	}
	if os.Getenv(isolateNoCGOInnerEnv) == "1" {
		t.Fatalf("%s=1 ran with isolateAllThreadsSyscallActive=false; expected CGO_ENABLED=0", isolateNoCGOInnerEnv)
	}
	t.Log("cgo build (isolateAllThreadsSyscallActive=false): running CGO_ENABLED=0 subtest for multi-thread PID 1 cap verification")
	t.Run("nocgo_all_threads_caps", func(t *testing.T) {
		goBin, err := exec.LookPath("go")
		if err != nil {
			t.Skip("go binary not on PATH; cannot verify CGO_ENABLED=0 multi-thread PID 1 caps")
		}
		cmd := exec.CommandContext(t.Context(), goBin, "test", "-v", "-count=1", "-timeout=2m", "-run", "^TestIsolateLandlockDropsCapabilities$", ".")
		cmd.Env = replaceEnvVars(os.Environ(), map[string]string{"CGO_ENABLED": "0", isolateNoCGOInnerEnv: "1"})
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("CGO_ENABLED=0 multi-thread PID 1 cap test failed: %v\n%s", err, string(out))
		}
		if !strings.Contains(string(out), "AllThreadsSyscall active (CGO_ENABLED=0)") {
			t.Fatalf("CGO_ENABLED=0 subtest did not confirm AllThreadsSyscall verification:\n%s", string(out))
		}
	})
}

const isolateNoCGOInnerEnv = "FYR_TEST_NOCGO_INNER"

func replaceEnvVars(env []string, overrides map[string]string) []string {
	out := make([]string, 0, len(env)+len(overrides))
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok {
			if _, drop := overrides[k]; drop {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func assertZeroCapsAndNoNewPrivs(t *testing.T, label, text string) {
	t.Helper()
	status := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			status[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	for _, key := range []string{"CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb"} {
		if got := status[key]; got != "0000000000000000" {
			t.Errorf("%s %s = %q, want 0000000000000000", label, key, got)
		}
	}
	if got := status["NoNewPrivs"]; got != "1" {
		t.Errorf("%s NoNewPrivs = %q, want 1", label, got)
	}
}

func TestOpenConfinedBinRootRefusesFIFOWithoutBlocking(t *testing.T) {
	t.Parallel()
	sb := t.TempDir()
	fifo := filepath.Join(sb, "bin")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	root, err := os.OpenRoot(sb)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()
	binRoot, err := openConfinedBinRoot(root, fifo)
	if err == nil {
		if binRoot != nil {
			_ = binRoot.Close()
		}
		t.Fatal("openConfinedBinRoot succeeded on FIFO, want refusal")
	}
	if !strings.Contains(err.Error(), "symlink or non-directory refused") {
		t.Fatalf("unexpected error: %v", err)
	}
}

type capSyscallMock struct {
	euid                int
	effCaps             uint32
	bset                map[uintptr]bool
	lastCap             uintptr
	bsetDropErr         syscall.Errno
	secbitsCur          uintptr
	secbitsSetErr       syscall.Errno
	capsetErr           syscall.Errno
	dumpableErr         syscall.Errno
	ambientCleared      bool
	droppedCaps         []uintptr
	secbitsSetTo        uintptr
	secbitsSetCall      bool
	capsetCalled        bool
	capsetVersion       uint32
	capsetData          [2]capUserData
	dumpableSetCall     bool
	dumpableSetTo       uintptr
	dumpableAfterCapset bool
}

func (m *capSyscallMock) install(t *testing.T) {
	t.Helper()
	prevCapGet := capGetFn
	prevCapSet := capSetFn
	prevSys6 := landlockSyscall6
	prevAllSys6 := landlockAllThreadsSyscall6
	prevEuid := capGeteuid
	t.Cleanup(func() {
		capGetFn = prevCapGet
		capSetFn = prevCapSet
		landlockSyscall6 = prevSys6
		landlockAllThreadsSyscall6 = prevAllSys6
		capGeteuid = prevEuid
	})
	capGeteuid = func() int { return m.euid }
	capGetFn = func(hdr *capUserHeader, data *[2]capUserData) syscall.Errno {
		if hdr.version != llCapVersion3 {
			return syscall.EINVAL
		}
		data[0].effective = m.effCaps
		return 0
	}
	capSetFn = func(hdr *capUserHeader, data *[2]capUserData) syscall.Errno {
		m.capsetCalled = true
		m.capsetVersion = hdr.version
		m.capsetData = *data
		return m.capsetErr
	}
	// Read-only prctl queries use single-thread syscall.
	landlockSyscall6 = func(trap, a1, a2, a3, a4, a5, a6 uintptr) (uintptr, uintptr, syscall.Errno) {
		if trap != syscall.SYS_PRCTL {
			return 0, 0, syscall.ENOSYS
		}
		switch a1 {
		case llPrCapBsetRead:
			if a2 > m.lastCap {
				return 0, 0, syscall.EINVAL
			}
			if m.bset[a2] {
				return 1, 0, 0
			}
			return 0, 0, 0
		case llPrGetSecurebits:
			return m.secbitsCur, 0, 0
		}
		return 0, 0, syscall.EINVAL
	}
	// Mutating prctl transitions must use AllThreadsSyscall6.
	landlockAllThreadsSyscall6 = func(trap, a1, a2, a3, a4, a5, a6 uintptr) (uintptr, uintptr, syscall.Errno) {
		if trap != syscall.SYS_PRCTL {
			return 0, 0, syscall.ENOSYS
		}
		switch a1 {
		case llPrCapAmbient:
			if a2 == llPrCapAmbientClearAll {
				m.ambientCleared = true
				return 0, 0, 0
			}
		case llPrCapBsetDrop:
			if m.bsetDropErr != 0 {
				return 0, 0, m.bsetDropErr
			}
			m.droppedCaps = append(m.droppedCaps, a2)
			return 0, 0, 0
		case llPrSetSecurebits:
			m.secbitsSetCall = true
			m.secbitsSetTo = a2
			if m.secbitsSetErr != 0 {
				return 0, 0, m.secbitsSetErr
			}
			return 0, 0, 0
		case llPrSetDumpable:
			m.dumpableSetCall = true
			m.dumpableSetTo = a2
			m.dumpableAfterCapset = m.capsetCalled
			if m.dumpableErr != 0 {
				return 0, 0, m.dumpableErr
			}
			return 0, 0, 0
		}
		return 0, 0, syscall.EINVAL
	}
}

func TestDropCapabilitiesUnit(t *testing.T) {
	t.Run("drops bset, locks SECBIT_NOROOT, and zeroes caps when CAP_SETPCAP present", func(t *testing.T) {
		m := &capSyscallMock{
			euid:    1000,
			effCaps: 1 << llCapSetpcap,
			bset:    map[uintptr]bool{0: true, 1: false, 2: true, 3: true},
			lastCap: 3,
		}
		m.install(t)
		if err := dropCapabilities(); err != nil {
			t.Fatalf("dropCapabilities: %v", err)
		}
		if !m.ambientCleared {
			t.Error("ambient caps not cleared")
		}
		wantDropped := []uintptr{0, 2, 3}
		if !slices.Equal(m.droppedCaps, wantDropped) {
			t.Errorf("dropped caps = %v, want %v", m.droppedCaps, wantDropped)
		}
		wantSec := uintptr(llSecbitNoroot | llSecbitNorootLocked)
		if !m.secbitsSetCall || m.secbitsSetTo != wantSec {
			t.Errorf("secbits = (called=%v, val=%#x), want %#x", m.secbitsSetCall, m.secbitsSetTo, wantSec)
		}
		if !m.capsetCalled || m.capsetVersion != llCapVersion3 || m.capsetData != [2]capUserData{} {
			t.Errorf("capset = (called=%v, ver=%#x, data=%+v), want v3 all-zero", m.capsetCalled, m.capsetVersion, m.capsetData)
		}
		if !m.dumpableSetCall || m.dumpableSetTo != 0 || !m.dumpableAfterCapset {
			t.Errorf("PR_SET_DUMPABLE = (called=%v, val=%d, afterCapset=%v), want (true, 0, true)", m.dumpableSetCall, m.dumpableSetTo, m.dumpableAfterCapset)
		}
	})

	t.Run("unprivileged without CAP_SETPCAP tolerates EPERM and still zeroes caps", func(t *testing.T) {
		m := &capSyscallMock{
			euid:          1000,
			effCaps:       0,
			bset:          map[uintptr]bool{0: true, 1: true},
			lastCap:       1,
			bsetDropErr:   syscall.EPERM,
			secbitsSetErr: syscall.EPERM,
		}
		m.install(t)
		if err := dropCapabilities(); err != nil {
			t.Fatalf("unprivileged dropCapabilities returned error: %v", err)
		}
		if !m.ambientCleared || !m.capsetCalled || m.capsetVersion != llCapVersion3 || m.capsetData != [2]capUserData{} || !m.dumpableSetCall || m.dumpableSetTo != 0 || !m.dumpableAfterCapset {
			t.Errorf("expected ambient clear + capset v3 zero + PR_SET_DUMPABLE=0; ambient=%v capset=%v ver=%#x data=%+v dumpable=(%v,%d,%v)", m.ambientCleared, m.capsetCalled, m.capsetVersion, m.capsetData, m.dumpableSetCall, m.dumpableSetTo, m.dumpableAfterCapset)
		}
	})

	t.Run("root fails closed on bounding-set EPERM", func(t *testing.T) {
		m := &capSyscallMock{
			euid:        0,
			effCaps:     0,
			bset:        map[uintptr]bool{0: true},
			lastCap:     0,
			bsetDropErr: syscall.EPERM,
		}
		m.install(t)
		if err := dropCapabilities(); err == nil {
			t.Fatal("dropCapabilities as uid 0 succeeded despite PR_CAPBSET_DROP EPERM")
		}
	})

	t.Run("CAP_SETPCAP holder fails closed on SECBIT_NOROOT EPERM", func(t *testing.T) {
		m := &capSyscallMock{
			euid:          1000,
			effCaps:       1 << llCapSetpcap,
			bset:          map[uintptr]bool{0: true},
			lastCap:       0,
			secbitsSetErr: syscall.EPERM,
		}
		m.install(t)
		if err := dropCapabilities(); err == nil {
			t.Fatal("dropCapabilities with CAP_SETPCAP succeeded despite PR_SET_SECUREBITS EPERM")
		}
	})

	t.Run("fails closed when capset returns error", func(t *testing.T) {
		m := &capSyscallMock{
			euid:          1000,
			effCaps:       0,
			bset:          map[uintptr]bool{},
			lastCap:       0,
			secbitsSetErr: syscall.EPERM,
			capsetErr:     syscall.EPERM,
		}
		m.install(t)
		if err := dropCapabilities(); err == nil {
			t.Fatal("dropCapabilities succeeded despite SYS_CAPSET error")
		}
	})

	t.Run("fails closed when PR_SET_DUMPABLE returns error", func(t *testing.T) {
		m := &capSyscallMock{
			euid:        1000,
			effCaps:     1 << llCapSetpcap,
			bset:        map[uintptr]bool{},
			lastCap:     0,
			dumpableErr: syscall.EPERM,
		}
		m.install(t)
		if err := dropCapabilities(); err == nil {
			t.Fatal("dropCapabilities succeeded despite PR_SET_DUMPABLE error")
		}
	})
}

func TestFormatMountPrivateError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name               string
		err                error
		target             error
		apparmorRestricted bool
		wantHint           bool
	}{
		{"EPERM restricted", syscall.EPERM, syscall.EPERM, true, true},
		{"EACCES restricted", syscall.EACCES, syscall.EACCES, true, true},
		{"wrapped EPERM restricted", fmt.Errorf("mount failed: %w", syscall.EPERM), syscall.EPERM, true, true},
		{"EPERM unrestricted", syscall.EPERM, syscall.EPERM, false, false},
		{"EACCES unrestricted", syscall.EACCES, syscall.EACCES, false, false},
		{"ENOENT restricted", syscall.ENOENT, syscall.ENOENT, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := formatMountPrivateError(tc.err, tc.apparmorRestricted)
			if got == nil {
				t.Fatal("formatMountPrivateError returned nil")
			}
			if !errors.Is(got, tc.target) {
				t.Errorf("errors.Is(%v, %v) = false, want true", got, tc.target)
			}
			msg := got.Error()
			if !strings.HasPrefix(msg, "mount / private: ") {
				t.Errorf("message %q missing prefix", msg)
			}
			for _, sub := range []string{
				"Ubuntu 26.04 AppArmor",
				"kernel.apparmor_restrict_unprivileged_userns=0",
				"AppArmor profile",
				"docs/deploy.md",
			} {
				has := strings.Contains(msg, sub)
				if tc.wantHint && !has {
					t.Errorf("message %q missing expected hint substring %q", msg, sub)
				}
				if !tc.wantHint && has {
					t.Errorf("message %q unexpectedly contains hint substring %q", msg, sub)
				}
			}
		})
	}

	t.Run("readAppArmorUserNSRestrictFrom parses sysctl fail-open", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if readAppArmorUserNSRestrictFrom(filepath.Join(dir, "missing")) {
			t.Error("missing sysctl path returned true, want false")
		}
		for _, tc := range []struct {
			name string
			body string
			want bool
		}{
			{"enabled", "1\n", true},
			{"enabled-trimmed", " 1 \n", true},
			{"disabled", "0\n", false},
			{"unexpected", "2\n", false},
		} {
			p := filepath.Join(dir, tc.name)
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := readAppArmorUserNSRestrictFrom(p); got != tc.want {
				t.Errorf("readAppArmorUserNSRestrictFrom(%q=%q) = %v, want %v", tc.name, tc.body, got, tc.want)
			}
		}
	})
}

func TestLandlockRulesetAttrABI(t *testing.T) {
	cases := []struct {
		name       string
		abi        int
		wantLen    int
		wantScoped uint64
	}{
		{"abi_1", 1, 8, 0},
		{"abi_3", 3, 8, 0},
		{"abi_5", 5, 8, 0},
		{"abi_6", 6, 24, 0x3},
		{"abi_7", 7, 24, 0x3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prevSys := landlockSyscall
			prevCreate := landlockCreateRulesetFn
			prevAllSys := landlockAllThreadsSyscall
			prevAllSys6 := landlockAllThreadsSyscall6
			t.Cleanup(func() {
				landlockSyscall = prevSys
				landlockCreateRulesetFn = prevCreate
				landlockAllThreadsSyscall = prevAllSys
				landlockAllThreadsSyscall6 = prevAllSys6
			})

			var gotAttr []byte
			landlockSyscall = func(trap, a1, a2, a3 uintptr) (uintptr, uintptr, syscall.Errno) {
				if trap == sysLandlockCreateRuleset && a3 == llCreateRulesetVersion {
					return uintptr(tc.abi), 0, 0
				}
				return 0, 0, syscall.ENOSYS
			}
			landlockCreateRulesetFn = func(attr []byte) (uintptr, syscall.Errno) {
				gotAttr = slices.Clone(attr)
				fd, err := syscall.Open(os.DevNull, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
				if err != nil {
					t.Fatalf("open %s: %v", os.DevNull, err)
				}
				return uintptr(fd), 0
			}
			landlockAllThreadsSyscall6 = func(trap, a1, a2, a3, a4, a5, a6 uintptr) (uintptr, uintptr, syscall.Errno) {
				return 0, 0, 0
			}
			landlockAllThreadsSyscall = func(trap, a1, a2, a3 uintptr) (uintptr, uintptr, syscall.Errno) {
				return 0, 0, 0
			}

			if err := applyLandlock(Policy{}); err != nil {
				t.Fatalf("applyLandlock(abi=%d): %v", tc.abi, err)
			}
			if len(gotAttr) != tc.wantLen {
				t.Fatalf("abi=%d attr len = %d, want %d", tc.abi, len(gotAttr), tc.wantLen)
			}
			if gotFS := binary.NativeEndian.Uint64(gotAttr[0:8]); gotFS != abiMask(tc.abi) {
				t.Errorf("abi=%d handled_access_fs = %#x, want %#x", tc.abi, gotFS, abiMask(tc.abi))
			}
			if tc.wantLen == 24 {
				if gotNet := binary.NativeEndian.Uint64(gotAttr[8:16]); gotNet != 0 {
					t.Errorf("abi=%d handled_access_net = %#x, want 0", tc.abi, gotNet)
				}
				if gotScoped := binary.NativeEndian.Uint64(gotAttr[16:24]); gotScoped != tc.wantScoped {
					t.Errorf("abi=%d scoped = %#x, want %#x", tc.abi, gotScoped, tc.wantScoped)
				}
			}
		})
	}

	t.Run("create_ruleset_error_fails_closed", func(t *testing.T) {
		prevSys := landlockSyscall
		prevCreate := landlockCreateRulesetFn
		t.Cleanup(func() {
			landlockSyscall = prevSys
			landlockCreateRulesetFn = prevCreate
		})
		landlockSyscall = func(trap, a1, a2, a3 uintptr) (uintptr, uintptr, syscall.Errno) {
			if trap == sysLandlockCreateRuleset && a3 == llCreateRulesetVersion {
				return 6, 0, 0
			}
			return 0, 0, syscall.ENOSYS
		}
		landlockCreateRulesetFn = func(attr []byte) (uintptr, syscall.Errno) {
			return 0, syscall.EINVAL
		}
		if err := applyLandlock(Policy{}); err == nil || !errors.Is(err, syscall.EINVAL) {
			t.Fatalf("applyLandlock error = %v, want EINVAL", err)
		}
	})
}
