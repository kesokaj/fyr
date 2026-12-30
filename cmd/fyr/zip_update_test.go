package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

var (
	cachedMarkedZipOnce  sync.Once
	cachedMarkedZipBytes []byte
	cachedMarkedZipErr   error
)

func cachedMarkedZip(t *testing.T) string {
	t.Helper()
	tpl := sharedInstallFixture(t)
	cachedMarkedZipOnce.Do(func() {
		cachedMarkedZipBytes, cachedMarkedZipErr = buildMarkedZipBytes(tpl.repo)
	})
	if cachedMarkedZipErr != nil {
		t.Fatalf("build marked zip fixture: %v", cachedMarkedZipErr)
	}
	zp := filepath.Join(t.TempDir(), "styrman-harness-main.zip")
	if err := os.WriteFile(zp, cachedMarkedZipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	return zp
}

func buildMarkedZipBytes(repo string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "fyr-marked-zip-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	tree := filepath.Join(tmp, "tree")
	if err := os.CopyFS(tree, os.DirFS(repo)); err != nil {
		return nil, err
	}
	ctx := filepath.Join(tree, "context", "AGENTS.md")
	b, err := os.ReadFile(ctx)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(ctx, append([]byte("<!-- ZIPMARKER -->\n"), b...), 0o644); err != nil {
		return nil, err
	}
	return zipTreeBytes(tree)
}

func zipTreeBytes(tree string) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := filepath.WalkDir(tree, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(tree, p)
		if err != nil {
			return err
		}
		w, err := zw.Create("styrman-harness-main/" + filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func isolateZipHome(t *testing.T, home, ver string) {
	t.Helper()
	emptyPath := t.TempDir()
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		if ver != "" {
			ov.version = ver
		}
		env := map[string]string{"FYR_REPO": "", "PATH": emptyPath}
		for k, v := range ov.env {
			if _, ok := env[k]; !ok {
				env[k] = v
			}
		}
		ov.env = env
	})
	t.Cleanup(restore)
}

func TestZipPlaceParallelSeam(t *testing.T) {
	t.Parallel()
	const releaseVer = "v1.2.3"
	const develVer = "b9cae29346b2"

	shadowDir := t.TempDir()
	shadowBin := filepath.Join(shadowDir, "fyr")
	if err := os.WriteFile(shadowBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	emptyDir := t.TempDir()

	var wg sync.WaitGroup
	errs := make(chan string, 24)
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			assertZipSeamReleaseWorker(t, releaseVer, emptyDir, errs)
		}()
		go func() {
			defer wg.Done()
			assertZipSeamDevelWorker(t, develVer, shadowDir, shadowBin, errs)
		}()
	}
	go func() {
		wg.Wait()
		close(errs)
	}()
	for msg := range errs {
		t.Error(msg)
	}

	assertZipSeamFallback(t)
}

func assertZipSeamReleaseWorker(t *testing.T, releaseVer, emptyDir string, errs chan<- string) {
	home := t.TempDir()
	if err := harness.SaveState(home, harness.State{Repo: "/srv/installed-checkout"}); err != nil {
		errs <- err.Error()
		return
	}
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.version = releaseVer
		ov.env = map[string]string{"FYR_REPO": "", "PATH": emptyDir}
	})
	defer restore()

	if err := refuseDevelZipOverPath(home); err != nil {
		errs <- "release refuseDevelZipOverPath: " + err.Error()
	}
	if err := knownCheckout("", home, "/srv/other-checkout"); err == nil {
		errs <- "release knownCheckout expected refusal when FYR_REPO is empty"
	}
	var pathBuf bytes.Buffer
	pathHint(home, &pathBuf)
	if !strings.Contains(pathBuf.String(), "is not on PATH; add it") {
		errs <- "release pathHint did not read empty PATH override: " + pathBuf.String()
	}
	var noteBuf bytes.Buffer
	develZipNote("", cliVersion(home), &noteBuf)
	if noteBuf.Len() != 0 {
		errs <- "release develZipNote should be empty, got: " + noteBuf.String()
	}
}

func assertZipSeamDevelWorker(t *testing.T, develVer, shadowDir, shadowBin string, errs chan<- string) {
	home := t.TempDir()
	if err := harness.SaveState(home, harness.State{Repo: "/srv/installed-checkout"}); err != nil {
		errs <- err.Error()
		return
	}
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.version = develVer
		ov.env = map[string]string{"FYR_REPO": "/srv/override", "PATH": shadowDir}
	})
	defer restore()

	err := refuseDevelZipOverPath(home)
	if err == nil || !strings.Contains(err.Error(), develVer) {
		errs <- "devel refuseDevelZipOverPath expected refusal naming " + develVer
	}
	if err := knownCheckout("", home, "/srv/other-checkout"); err != nil {
		errs <- "devel knownCheckout expected FYR_REPO override bypass, got: " + err.Error()
	}
	var pathBuf bytes.Buffer
	pathHint(home, &pathBuf)
	if !strings.Contains(pathBuf.String(), shadowBin) {
		errs <- "devel pathHint did not read shadow PATH override: " + pathBuf.String()
	}
	var stBuf bytes.Buffer
	if err := statusWithoutSource(harness.State{Repo: harness.ZipPrefix + "sha256:0123456789abcdef"}, home, &stBuf); err != nil {
		errs <- "devel statusWithoutSource unexpected error: " + err.Error()
	}
	if !strings.Contains(stBuf.String(), develVer) {
		errs <- "devel statusWithoutSource did not read version override: " + stBuf.String()
	}
	var noteBuf bytes.Buffer
	develZipNote("", cliVersion(home), &noteBuf)
	if !strings.Contains(noteBuf.String(), develVer) {
		errs <- "devel develZipNote did not name version override: " + noteBuf.String()
	}
	c := &runtimeCtx{cmd: "update", home: home, out: &bytes.Buffer{}}
	if handled, err := c.zipPlaceWithoutSource(); handled || err != nil {
		errs <- "devel zipPlaceWithoutSource ignored FYR_REPO override"
	}
	zipHome := t.TempDir()
	if err := harness.SaveState(zipHome, harness.State{Repo: harness.ZipPrefix + "sha256:0123456789abcdef"}); err != nil {
		errs <- err.Error()
		return
	}
	restoreZip := withCLITestOverride(zipHome, func(ov *cliTestOverride) {
		ov.version = develVer
		ov.env = map[string]string{"FYR_REPO": ""}
	})
	defer restoreZip()
	zc := &runtimeCtx{cmd: "update", home: zipHome, out: &bytes.Buffer{}}
	if handled, err := zc.zipPlaceWithoutSource(); !handled || err == nil || !strings.Contains(err.Error(), develVer) {
		errs <- "devel zipPlaceWithoutSource expected handled error naming " + develVer
	}
}

func assertZipSeamFallback(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.version = "v9.9.9"
	})
	restore()
	if _, loaded := cliTestHomes.Load(cliHomeKey(home)); loaded {
		t.Errorf("cliTestHomes leaked key %q after restore", cliHomeKey(home))
	}
	var buf bytes.Buffer
	if err := statusWithoutSource(harness.State{Repo: harness.ZipPrefix + "sha256:0123456789abcdef"}, home, &buf); err != nil {
		t.Errorf("unset home statusWithoutSource unexpected error: %v", err)
	}
	if !strings.Contains(buf.String(), buildVersion()) {
		t.Errorf("unset home statusWithoutSource did not fall back to buildVersion %q:\n%s", buildVersion(), buf.String())
	}
}

func TestUpdateFromZip(t *testing.T) {
	t.Parallel()
	zp := cachedMarkedZip(t)
	home := t.TempDir()
	isolateZipHome(t, home, "v1.2.3") // a release binary: its source would otherwise be the embedded files

	var out bytes.Buffer
	if err := run([]string{"update", "--from-zip", zp, "--home", home}, &out); err != nil {
		t.Fatalf("update --from-zip: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "UNVERIFIED") || !strings.Contains(out.String(), "nothing in the zip replaces") || !strings.Contains(out.String(), "sha256") {
		t.Errorf("output does not say what was installed and that the binary stays:\n%s", out.String())
	}
	ctx, err := os.ReadFile(filepath.Join(home, harness.AgyRoot, "rules", "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ctx), "ZIPMARKER") {
		t.Errorf("installed context is not the zip's (no ZIPMARKER): the release binary's embedded files won")
	}
	st, found, err := harness.LoadState(home)
	if err != nil || !found {
		t.Fatalf("manifest: found=%v err=%v", found, err)
	}
	if !strings.HasPrefix(st.Repo, harness.ZipPrefix+"sha256:") || st.Commit != "" {
		t.Errorf("manifest repo=%q commit=%q, want zip:sha256:… and no commit", st.Repo, st.Commit)
	}
	noZipDirsUnder(t, home)
}

func TestStatusAfterZip(t *testing.T) {
	t.Parallel()
	zp := cachedMarkedZip(t)
	home := t.TempDir()
	isolateZipHome(t, home, "v1.2.3")
	if err := run([]string{"update", "--from-zip", zp, "--home", home}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"status", "--home", home}, &out); err != nil {
		t.Fatalf("status after a zip install: %v\n%s", err, out.String())
	}
	for _, want := range []string{"from zip sha256:", "(unverified)", "installed from a zip", "not compared", "manifest files present"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "differ") {
		t.Errorf("status compared a zip install against the embedded files:\n%s", out.String())
	}

	st, _, _ := harness.LoadState(home)
	gone := st.Files[0]
	if err := os.Remove(filepath.Join(home, gone)); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err := run([]string{"status", "--home", home}, &out)
	var code exitCode
	if !errors.As(err, &code) || code != 1 {
		t.Errorf("status with a missing manifest file: err = %v, want exit 1", err)
	}
	if !strings.Contains(out.String(), "missing  ~/"+gone) {
		t.Errorf("status does not list the missing %s:\n%s", gone, out.String())
	}
}

// A manifest written before the verdict was recorded ("zip:sha256:<hex>", no
// ";…" part) still reads: status names the zip and claims no verdict.
func TestStatusLegacyZipManifest(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	isolateZipHome(t, home, "v1.2.3")
	if err := harness.SaveState(home, harness.State{Repo: harness.ZipPrefix + "sha256:0123456789abcdef0123"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_ = run([]string{"status", "--home", home}, &out)
	if !strings.Contains(out.String(), "from zip sha256:0123456789ab ") {
		t.Errorf("status does not name the legacy zip install:\n%s", out.String())
	}
	if strings.Contains(out.String(), "verified") {
		t.Errorf("status claims a verdict the legacy manifest never recorded:\n%s", out.String())
	}
}

func TestKnownCheckoutZip(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	isolateZipHome(t, home, "")
	if err := harness.SaveState(home, harness.State{Repo: harness.ZipPrefix + "sha256:0123456789abcdef0123"}); err != nil {
		t.Fatal(err)
	}
	err := knownCheckout("", home, "/some/checkout")
	if err == nil || !strings.Contains(err.Error(), "installed from a zip (sha256 0123456789ab)") || !strings.Contains(err.Error(), "--repo /some/checkout") {
		t.Errorf("err = %v, want the zip install named and the --repo way out", err)
	}
}

func TestDiffAfterZip(t *testing.T) {
	t.Parallel()
	zp := cachedMarkedZip(t)
	home := t.TempDir()
	isolateZipHome(t, home, "v1.2.3")
	if err := run([]string{"update", "--from-zip", zp, "--home", home}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"diff", "--home", home}, &out); err != nil {
		t.Fatalf("diff after a zip install: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "not compared") || strings.Contains(out.String(), "ZIPMARKER") {
		t.Errorf("diff compared a zip install against the embedded files:\n%s", out.String())
	}
}
