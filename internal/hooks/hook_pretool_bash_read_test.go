package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/readledger"
)

func TestPreToolBashReadAdvisoryAndClamps(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, dbPath := openPhase1TestStore(t, repo)
	home := t.TempDir()
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(repo, "small.go"), []byte("package main\n\nfunc Small() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var big strings.Builder
	big.WriteString("package main\n\n")
	for i := 1; i <= 620; i++ {
		fmt.Fprintf(&big, "func BigLine%03d() int { return %d }\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(repo, "big.go"), []byte(big.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	d := Deps{
		Now:       func() time.Time { return time.Unix(1700000300, 0) },
		ProjectDB: func(r string) string { return filepath.Join(r, ".agents", "scratch", "search.db") },
		ResolveSessionLedgerDir: func(sessionDir, _ string) string {
			return sessionDir
		},
		OpenSessionLedgerStore: func(_, _ string) (*Store, string, error) {
			return &Store{SQLDB: st.SQLDB, Path: dbPath, CloseFn: func() error { return nil }}, repo, nil
		},
		CheckAndRecordResolvedRead: func(s *Store, root, convID, resolved string, start, end, turn int) (readledger.ReadDecision, error) {
			return readledger.CheckAndRecordResolvedRead(s, readledger.Hooks{
				Now: func() time.Time { return time.Unix(1700000300, 0) },
			}, root, convID, resolved, start, end, turn)
		},
	}

	callBash := func(convID, cmd string) HookDecisionOutput {
		t.Helper()
		var buf bytes.Buffer
		in := HookInput{
			ConversationID: convID,
			WorkspacePaths: []string{repo},
			ToolCall:       HookToolCall{Name: "run_command", Args: map[string]any{"CommandLine": cmd}},
		}
		if err := HandlePreToolBashCtx(ctx, d, home, repo, st, repo, in, &buf); err != nil {
			t.Fatalf("HandlePreToolBashCtx(%q): %v", cmd, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(buf.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		return dec
	}

	// 1. Unpiped unranged workspace read emits compact (<= 140 B) [BASH_READ] advisory with allow.
	dSmall := callBash("conv-bash-small", "cat small.go")
	if dSmall.Decision != "allow" || !strings.HasPrefix(dSmall.Reason, "[BASH_READ] ") || len(dSmall.Reason) > 140 {
		t.Fatalf("cat small.go = %+v (len=%d), want allow with <=140B [BASH_READ] advisory", dSmall, len(dSmall.Reason))
	}
	if !strings.Contains(dSmall.Reason, "read_file (StartLine/EndLine)") {
		t.Fatalf("cat small.go reason = %q, want unpiped unranged advisory", dSmall.Reason)
	}

	// 2. Stdin-redirect workspace read also emits compact [BASH_READ] advisory with allow.
	dStdin := callBash("conv-bash-stdin", "cat < small.go")
	if dStdin.Decision != "allow" || !strings.HasPrefix(dStdin.Reason, "[BASH_READ] ") || len(dStdin.Reason) > 140 {
		t.Fatalf("cat < small.go = %+v (len=%d), want allow with <=140B [BASH_READ] advisory", dStdin, len(dStdin.Reason))
	}

	// 3. Lossy-piped workspace read emits compact (<= 140 B) lossy [BASH_READ] advisory with allow.
	dPipe := callBash("conv-bash-pipe", "cat small.go | grep foo")
	if dPipe.Decision != "allow" || !strings.HasPrefix(dPipe.Reason, "[BASH_READ] ") || len(dPipe.Reason) > 140 {
		t.Fatalf("cat small.go | grep foo = %+v (len=%d), want allow with <=140B [BASH_READ] advisory", dPipe, len(dPipe.Reason))
	}
	if !strings.Contains(dPipe.Reason, "Piped shell read does not stamp read_ledger") {
		t.Fatalf("cat small.go | grep foo reason = %q, want lossy-pipe advisory", dPipe.Reason)
	}

	// 4. Pure measurement commands (wc -l and | wc -l) emit no [BASH_READ] advisory.
	for _, cmd := range []string{"wc -l small.go", "cat small.go | wc -l"} {
		dWC := callBash("conv-bash-wc", cmd)
		if dWC.Decision != "allow" || strings.Contains(dWC.Reason, "[BASH_READ]") {
			t.Fatalf("%q = %+v, want allow without [BASH_READ]", cmd, dWC)
		}
	}

	// 5. Ranged unpiped read emits no [BASH_READ] advisory.
	dRanged := callBash("conv-bash-ranged", "head -n 20 small.go")
	if dRanged.Decision != "allow" || strings.Contains(dRanged.Reason, "[BASH_READ]") {
		t.Fatalf("head -n 20 small.go = %+v, want allow without [BASH_READ]", dRanged)
	}

	// 6. Existing [UNCHANGED_NOTE] advisory on 2nd small read is not overwritten by [BASH_READ].
	dRepeat := callBash("conv-bash-small", "cat small.go")
	if dRepeat.Decision != "allow" || !strings.Contains(dRepeat.Reason, "[UNCHANGED_NOTE]") {
		t.Fatalf("2nd cat small.go = %+v, want allow with [UNCHANGED_NOTE]", dRepeat)
	}

	// 7. >=600-line cat (direct and stdin-redirect) still denies with [CLAMPED].
	for _, tc := range []struct{ conv, cmd string }{
		{"conv-bash-big-direct", "cat big.go"},
		{"conv-bash-big-stdin", "cat < big.go"},
	} {
		dBig := callBash(tc.conv, tc.cmd)
		if dBig.Decision != "deny" || !strings.HasPrefix(dBig.Reason, "[CLAMPED]\n") {
			t.Fatalf("%q = %+v, want deny [CLAMPED]", tc.cmd, dBig)
		}
	}

	// 8. Ranged stdin-redirect reads (head/sed) allow without [CLAMPED] or [BASH_READ].
	for _, tc := range []struct{ conv, cmd string }{
		{"conv-bash-big-head-stdin", "head -n 20 < big.go"},
		{"conv-bash-small-sed-stdin", "sed -n '1,10p' < small.go"},
	} {
		dOK := callBash(tc.conv, tc.cmd)
		if dOK.Decision != "allow" || strings.Contains(dOK.Reason, "[BASH_READ]") || strings.Contains(dOK.Reason, "[CLAMPED]") {
			t.Fatalf("%q = %+v, want allow without [BASH_READ]/[CLAMPED]", tc.cmd, dOK)
		}
	}

	// 9. Lossy-piped stdin-redirect and mixed unpiped+lossy commands emit lossy [BASH_READ] (<= 140 B).
	for _, tc := range []struct{ conv, cmd string }{
		{"conv-bash-stdin-pipe", "cat < small.go | grep foo"},
		{"conv-bash-mixed-lossy", "cat small.go && cat small.go | grep foo"},
	} {
		dLossy := callBash(tc.conv, tc.cmd)
		if dLossy.Decision != "allow" || !strings.HasPrefix(dLossy.Reason, "[BASH_READ] ") || len(dLossy.Reason) > 140 {
			t.Fatalf("%q = %+v (len=%d), want allow with <=140B [BASH_READ]", tc.cmd, dLossy, len(dLossy.Reason))
		}
		if !strings.Contains(dLossy.Reason, "Piped shell read does not stamp read_ledger") {
			t.Fatalf("%q reason = %q, want lossy-pipe advisory", tc.cmd, dLossy.Reason)
		}
	}
}
