//go:build linux

package isolate

import (
	"encoding/json"
	"io"
	"os"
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
	status := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			status[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	for _, key := range []string{"CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb"} {
		if got := status[key]; got != "0000000000000000" {
			t.Errorf("/proc/self/status %s = %q, want 0000000000000000", key, got)
		}
	}
}

type capSyscallMock struct {
	euid           int
	effCaps        uint32
	bset           map[uintptr]bool
	lastCap        uintptr
	bsetDropErr    syscall.Errno
	secbitsCur     uintptr
	secbitsSetErr  syscall.Errno
	capsetErr      syscall.Errno
	ambientCleared bool
	droppedCaps    []uintptr
	secbitsSetTo   uintptr
	secbitsSetCall bool
	capsetCalled   bool
	capsetVersion  uint32
	capsetData     [2]capUserData
}

func (m *capSyscallMock) install(t *testing.T) {
	t.Helper()
	prevCapGet := capGetFn
	prevCapSet := capSetFn
	prevSys6 := landlockSyscall6
	prevEuid := capGeteuid
	t.Cleanup(func() {
		capGetFn = prevCapGet
		capSetFn = prevCapSet
		landlockSyscall6 = prevSys6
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
	landlockSyscall6 = func(trap, a1, a2, a3, a4, a5, a6 uintptr) (uintptr, uintptr, syscall.Errno) {
		if trap != syscall.SYS_PRCTL {
			return 0, 0, syscall.ENOSYS
		}
		switch a1 {
		case llPrCapAmbient:
			if a2 == llPrCapAmbientClearAll {
				m.ambientCleared = true
				return 0, 0, 0
			}
		case llPrCapBsetRead:
			if a2 > m.lastCap {
				return 0, 0, syscall.EINVAL
			}
			if m.bset[a2] {
				return 1, 0, 0
			}
			return 0, 0, 0
		case llPrCapBsetDrop:
			if m.bsetDropErr != 0 {
				return 0, 0, m.bsetDropErr
			}
			m.droppedCaps = append(m.droppedCaps, a2)
			return 0, 0, 0
		case llPrGetSecurebits:
			return m.secbitsCur, 0, 0
		case llPrSetSecurebits:
			m.secbitsSetCall = true
			m.secbitsSetTo = a2
			if m.secbitsSetErr != 0 {
				return 0, 0, m.secbitsSetErr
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
		if !m.ambientCleared || !m.capsetCalled || m.capsetVersion != llCapVersion3 || m.capsetData != [2]capUserData{} {
			t.Errorf("expected ambient clear + capset v3 zero; ambient=%v capset=%v ver=%#x data=%+v", m.ambientCleared, m.capsetCalled, m.capsetVersion, m.capsetData)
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
}
