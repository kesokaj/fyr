package auto

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/models"
)

func TestUsageCapture(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("testdata/usage.txt")
	if err != nil {
		t.Fatal(err)
	}
	pools, err := models.ParseUsage(string(data))
	if err != nil {
		t.Fatal(err)
	}
	want := []models.Pool{{Name: "Gemini Models", Five: 88, Week: 71}, {Name: "Claude and GPT models", Five: disabled, Week: 0}}
	if len(pools) != 2 || pools[0] != want[0] || pools[1] != want[1] {
		t.Errorf("%+v", pools)
	}
}

func usageText(week, five string) string {
	return "P\tWeekly Limit Remaining\t" + week + "\t2026-11-07T08:56:00Z\nP\tFive Hour Limit Remaining\t" + five + "\t2026-11-01T04:56:00Z\n"
}

func TestUsageRefusals(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"empty":                      "",
		"prose":                      "You are not logged in.\n",
		"three fields":               "P\tWeekly Limit Remaining\t71%\n",
		"five fields":                "P\tWeekly Limit Remaining\t71%\tx\ty\n",
		"no pool name":               "\tWeekly Limit Remaining\t71%\tx\n",
		"unknown window":             "P\tDaily Limit Remaining\t71%\tx\n",
		"a window lacks":             "P\tWeekly Limit Remaining\t71%\tx\n",
		"over 100":                   usageText("101%", "50%"),
		"a fraction":                 usageText("0.71", "50%"),
		"negative":                   usageText("-1%", "50%"),
		"no percent sign":            usageText("71", "50%"),
		"a line with five fields":    strings.Replace(usageText("71%", "50%"), "\n", "\textra\n", 1),
		"a line with three fields":   strings.Replace(usageText("71%", "50%"), "\t2026-11-07T08:56:00Z", "", 1),
		"no pool name, both windows": strings.ReplaceAll(usageText("71%", "50%"), "P\t", "\t"),
		"a line twice":               usageText("71%", "50%") + "P\tWeekly Limit Remaining\t90%\tx\n",
		"extra malformed window":     usageText("71%", "50%") + "P\tWeekly Limit Remaining\t90%\tx\ty\n",
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			if p, err := models.ParseUsage(text); err == nil {
				t.Errorf("parsed: %+v", p)
			}
		})
	}
}

func TestUsageToleratesNotesAndUnknownRows(t *testing.T) {
	t.Parallel()

	text := "Usage Summary\n" +
		usageText("71%", "50%") +
		"P\tGemini 4 Carbon (Medium)\t100%\t2026-11-01T04:56:00Z\n" +
		"warning: update available\n"
	pools, err := models.ParseUsage(text)
	if err != nil {
		t.Fatalf("ParseUsage: %v", err)
	}
	if len(pools) != 1 || pools[0] != (models.Pool{Name: "P", Five: 50, Week: 71}) {
		t.Fatalf("pools = %+v, want [{Name:P Five:50 Week:71}]", pools)
	}
}

func TestToolStderrExcerptOnFailure(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	failScript := filepath.Join(dir, "fail.sh")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\necho 'auth error: token expired' >&2\necho 'second detail line' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := tool(5*time.Second, dir, nil, "/bin/sh", failScript)
	if err == nil {
		t.Fatal("expected error from failing script")
	}
	if !strings.Contains(err.Error(), "stderr: auth error: token expired second detail line") {
		t.Fatalf("error missing concise stderr excerpt: %v", err)
	}
	line, stop := gateBudgetForModel(0, "", "", err)
	if !stop || !strings.Contains(line, "auth error: token expired") {
		t.Fatalf("gateBudgetForModel = (%q, %v), want stderr excerpt propagated", line, stop)
	}

	quietFail := filepath.Join(dir, "quiet-fail.sh")
	if err := os.WriteFile(quietFail, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = tool(5*time.Second, dir, nil, "/bin/sh", quietFail)
	if err == nil || strings.Contains(err.Error(), "stderr:") {
		t.Fatalf("quiet failure error = %v, want non-nil without stderr tag", err)
	}

	noisyFail := filepath.Join(dir, "noisy-fail.sh")
	if err := os.WriteFile(noisyFail, []byte("#!/bin/sh\nhead -c 16384 /dev/zero | tr '\\0' 'E' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = tool(5*time.Second, dir, nil, "/bin/sh", noisyFail)
	if err == nil || !strings.Contains(err.Error(), "stderr:") || len(err.Error()) > 512 {
		t.Fatalf("noisy failure error len=%d err=%v, want bounded stderr excerpt", len(err.Error()), err)
	}

	okWithStderr := filepath.Join(dir, "ok.sh")
	if err := os.WriteFile(okWithStderr, []byte("#!/bin/sh\necho 'non-fatal warning' >&2\nprintf 'hello\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := tool(5*time.Second, dir, nil, "/bin/sh", okWithStderr)
	if err != nil || got != "hello\n" {
		t.Fatalf("ok script = (%q, %v), want (\"hello\\n\", nil)", got, err)
	}
	t.Run("redacts_synthetic_token_straddling_excerpt_boundary", func(t *testing.T) {
		t.Parallel()
		// Assemble a synthetic token at runtime across the 240-rune truncation boundary.
		tok := strings.Join([]string{"gh" + "p_", strings.Repeat("Z", 36)}, "")
		raw := strings.Repeat("a", toolStderrExcerpt-10) + tok + " trailing"
		got := stderrExcerpt(raw)
		if strings.Contains(got, "gh"+"p_") || strings.Contains(got, strings.Repeat("Z", 12)) {
			t.Fatalf("stderrExcerpt leaked synthetic token prefix across truncation boundary: %q", got)
		}
		if len([]rune(got)) > toolStderrExcerpt+len("...") {
			t.Fatalf("stderrExcerpt length = %d runes, want <= %d", len([]rune(got)), toolStderrExcerpt+len("..."))
		}
	})
}

func TestMachineUsageAgyFallbackAndHomeIsolation(t *testing.T) {
	home := t.TempDir()
	workDir := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agyPath := filepath.Join(binDir, "agy")
	script := "#!/bin/sh\n" +
		"if [ \"$HOME\" != \"" + home + "\" ]; then\n" +
		"  echo \"wrong HOME=$HOME\" >&2\n" +
		"  exit 2\n" +
		"fi\n" +
		"printf 'Gemini Models\\tWeekly Limit Remaining\\t80%%\\t2026-12-30T00:00:00Z\\n'\n" +
		"printf 'Gemini Models\\tFive Hour Limit Remaining\\t90%%\\t2026-12-25T20:00:00Z\\n'\n"
	if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// Minimal PATH without agy (simulates launchd / systemd timer PATH).
	t.Setenv("PATH", "/usr/bin:/bin")
	out, err := (machine{}).Usage(home, workDir)
	if err != nil {
		t.Fatalf("machine.Usage with ~/.local/bin/agy fallback failed: %v", err)
	}
	pools, err := models.ParseUsage(out)
	if err != nil || len(pools) != 1 || pools[0].Week != 80 || pools[0].Five != 90 {
		t.Fatalf("ParseUsage(machine.Usage) = (%+v, %v)", pools, err)
	}

	// Failing ~/.local/bin/agy must propagate its stderr excerpt in the returned error.
	if err := os.WriteFile(agyPath, []byte("#!/bin/sh\necho 'not logged in' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = (machine{}).Usage(home, workDir)
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("failing machine.Usage err = %v, want stderr excerpt 'not logged in'", err)
	}
}

func TestResolveAgyBinaryFallback(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	nonExec := filepath.Join(tmp, "nonexec-agy")
	if err := os.WriteFile(nonExec, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirEntry := filepath.Join(tmp, "dir-agy")
	if err := os.Mkdir(dirEntry, 0o755); err != nil {
		t.Fatal(err)
	}
	brewAgy := filepath.Join(tmp, "brew-agy")
	if err := os.WriteFile(brewAgy, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	usrLocalAgy := filepath.Join(tmp, "usr-local-agy")
	if err := os.WriteFile(usrLocalAgy, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	lookMiss := func(string) (string, error) { return "", os.ErrNotExist }
	lookHit := func(string) (string, error) { return "/custom/path/agy", nil }

	if got := resolveAgyBinaryWith(lookHit, []string{brewAgy}); got != "/custom/path/agy" {
		t.Errorf("PATH hit = %q, want /custom/path/agy", got)
	}
	if got := resolveAgyBinaryWith(lookMiss, []string{nonExec, dirEntry, brewAgy, usrLocalAgy}); got != brewAgy {
		t.Errorf("fallback skipping non-exec & dir = %q, want %q", got, brewAgy)
	}
	if got := resolveAgyBinaryWith(lookMiss, []string{nonExec, dirEntry, filepath.Join(tmp, "missing")}); got != "agy" {
		t.Errorf("no valid fallback = %q, want \"agy\"", got)
	}

	paths := defaultAgyFallbackPaths("/Users/example")
	wantPaths := []string{
		filepath.Join("/Users/example", ".local", "bin", "agy"),
		"/opt/homebrew/bin/agy",
		"/usr/local/bin/agy",
	}
	if len(paths) != len(wantPaths) {
		t.Fatalf("defaultAgyFallbackPaths = %v, want %v", paths, wantPaths)
	}
	for i := range wantPaths {
		if paths[i] != wantPaths[i] {
			t.Errorf("defaultAgyFallbackPaths[%d] = %q, want %q", i, paths[i], wantPaths[i])
		}
	}
}

func TestUsageQuotesAreBounded(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("x", 2<<20)
	for name, text := range map[string]string{
		"a line":   long + "\n",
		"a pool":   strings.ReplaceAll(usageText("90%", "90%"), "P\t", long+"\t"),
		"a value":  usageText(long, "90%"),
		"a window": "P\t" + long + "\t90%\tx\n",
	} {
		t.Run(name, func(t *testing.T) {
			line, stop := gateBudgetForModel(0, "", text, nil)
			if !stop || len(line) > 2*lineLimit {
				t.Errorf("stop %v, %d bytes", stop, len(line))
			}
		})
	}
}

func TestUsagePoolCountIsBounded(t *testing.T) {
	t.Parallel()

	var b strings.Builder
	for i := range 17 {
		b.WriteString(strings.ReplaceAll(usageText("90%", "90%"), "P\t", "P"+strconv.Itoa(i)+"\t"))
	}
	if _, err := models.ParseUsage(b.String()); err == nil {
		t.Error("parsed")
	}
}

func TestUsageFloors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, week, five string
		runs             int
		err              error
		stop             bool
		want             string
	}{
		{name: "both above", week: "30%", five: "50%", want: "budget: P 50% of 5h, 30% of week remaining; floors 50/30"},
		{name: "week under", week: "29%", five: "50%", stop: true, want: "G9 budget:"},
		{name: "five under", week: "30%", five: "49%", stop: true, want: "G9 budget:"},
		{name: "five disabled", week: "90%", five: "disabled", stop: true, want: "disabled of 5h"},
		{name: "week disabled", week: "disabled", five: "90%", stop: true, want: "disabled of week"},
		{name: "day's runs spent", week: "90%", five: "90%", runs: 4, stop: true, want: "4 of 4 model runs"},
		{name: "one left", week: "90%", five: "90%", runs: 3, want: "budget:"},
		{name: "unreadable, good text beside it", week: "90%", five: "90%", err: errFake, stop: true, want: "unreadable"},
		{name: "unparsed", week: "x", five: "90%", stop: true, want: "unreadable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line, stop := gateBudgetForModel(c.runs, "", usageText(c.week, c.five), c.err)
			if stop != c.stop || !strings.Contains(line, c.want) {
				t.Errorf("%q, stop %v", line, stop)
			}
		})
	}
}

func TestUsageAnyPoolStops(t *testing.T) {
	t.Parallel()

	text := usageText("90%", "90%") + strings.ReplaceAll(usageText("10%", "90%"), "P\t", "Q\t")
	if line, stop := gateBudgetForModel(0, "", text, nil); !stop || !strings.Contains(line, "Q 90% of 5h, 10% of week") {
		t.Errorf("%q", line)
	}
}
