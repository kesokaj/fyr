package gate

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestGateSecretsSurgicalFalsePositivesAndClassDiagnostic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	join := func(parts ...string) string { return strings.Join(parts, "") }

	t.Run("must-pass benign prose and table-test payloads pass gate", func(t *testing.T) {
		wt := addWorktreeBranch(t, repo, "feat-benign-secrets")
		body := strings.Join([]string{
			"package pkg",
			"",
			join("// Must-", "pass", ": canonical install still works."),
			join("// fast-", "pass", ": verifies quick parser path"),
			"var cases = map[string]string{",
			join("\t\"trailing ", "tok", "ens\": ", "`{\"root_cause\":\"x\",\"what\":\"y\"}{}`,"),
			join("\t\"extra_", "tok", "ens\": ", "`[\"a\",\"b\"]`,"),
			"}",
			"",
		}, "\n")
		writeFile(t, filepath.Join(wt, "pkg", "cases_test.go"), body)
		runGit(t, wt, "add", "pkg/cases_test.go")
		runGit(t, wt, "commit", "-m", "add benign test cases")

		rep, err := Gate(ctx, GateOptions{Dir: repo, Target: wt, Lease: []string{"pkg/**"}})
		if err != nil || !rep.OK {
			t.Fatalf("expected benign test diff to pass gate, err=%v findings=%+v", err, rep.Findings)
		}
	})

	mustFail := []struct {
		name      string
		branch    string
		line      string
		forbid    string
		wantClass string
	}{
		{
			name:      "db_pass assignment in test file",
			branch:    "feat-sec-dbpass",
			line:      join("// ", "db_pa", "ss", "=", "letmein"),
			forbid:    "letmein",
			wantClass: "secret assignment",
		},
		{
			name:      "quoted must_pass in test file",
			branch:    "feat-sec-mustpass",
			line:      join("var x = `", "must_", "pass", `="`, "hunter2secret", `"`+"`"),
			forbid:    "hunter2secret",
			wantClass: "secret assignment",
		},
		{
			name:      "tokens equals assignment in test file",
			branch:    "feat-sec-tokenseq",
			line:      join("// ", "tok", "ens=", "abcdef1234"),
			forbid:    "abcdef1234",
			wantClass: "secret assignment",
		},
		{
			name:      "singular token colon in test file",
			branch:    "feat-sec-token",
			line:      join("// ", "tok", "en: ", "abcdef1234"),
			forbid:    "abcdef1234",
			wantClass: "secret assignment",
		},
		{
			name:      "pem private key header in test file",
			branch:    "feat-sec-pem",
			line:      join("// ---", "--BEGIN RSA ", "PRI", "VATE KEY-----"),
			forbid:    join("PRI", "VATE KEY"),
			wantClass: "private key",
		},
		{
			name:      "auth header credential in test file",
			branch:    "feat-sec-bearer",
			line:      join("// ", "Bear", "er ", "supersecrettoken99"),
			forbid:    "supersecrettoken99",
			wantClass: "bearer",
		},
		{
			name:      "must-pass followed by spaced password assignment",
			branch:    "feat-sec-mustpass-pw",
			line:      join("// Must-", "pass", ": ", "pa", "ssword", " = ", "letmein99"),
			forbid:    "letmein99",
			wantClass: "secret assignment",
		},
		{
			name:      "must-pass followed by quoted token",
			branch:    "feat-sec-mustpass-tok",
			line:      join("// Must-", "pass", ": ", "tok", "en", `: "`, "abc12345", `"`),
			forbid:    "abc12345",
			wantClass: "secret assignment",
		},
		{
			name:      "must-pass followed by password flag",
			branch:    "feat-sec-mustpass-flag",
			line:      join("// Must-", "pass", ": ", "--pa", "ssword", " ", "letmein99"),
			forbid:    "letmein99",
			wantClass: "secret assignment",
		},
		{
			name:      "space-qualified auth tokens backtick payload",
			branch:    "feat-sec-authtokens",
			line:      join(`var m = map[string]string{"auth `, "tok", `ens": `, "`{\"prod\":\"", "opaqueval123", "\"}`}"),
			forbid:    "opaqueval123",
			wantClass: "secret assignment",
		},
		{
			name:      "oauth_tokens backtick payload",
			branch:    "feat-sec-oauthtokens",
			line:      join(`var m = map[string]string{"oauth_`, "tok", `ens": `, "`{\"a\":\"b\"}`}"),
			forbid:    "oauth_tokens",
			wantClass: "secret assignment",
		},
		{
			name:      "jwt_tokens backtick payload",
			branch:    "feat-sec-jwttokens",
			line:      join(`var m = map[string]string{"jwt_`, "tok", `ens": `, "`{\"a\":\"b\"}`}"),
			forbid:    "jwt_tokens",
			wantClass: "secret assignment",
		},
		{
			name:      "trailing tokens backtick with spaced password key",
			branch:    "feat-sec-trailing-pw",
			line:      join(`var m = map[string]string{"trailing `, "tok", `ens": `, "`{\"", "pa", "ssword", `": "`, "letmein99", `"}`+"`}"),
			forbid:    "letmein99",
			wantClass: "secret assignment",
		},
		{
			name:      "trailing tokens unclosed backtick",
			branch:    "feat-sec-trailing-unclosed",
			line:      join(`// "trailing `, "tok", `ens": `, "`{not-closed-", "sec", "ret123"),
			forbid:    "not-closed",
			wantClass: "secret assignment",
		},
	}

	for _, tc := range mustFail {
		t.Run("must-fail "+tc.name, func(t *testing.T) {
			wt := addWorktreeBranch(t, repo, tc.branch)
			content := "package pkg\n\n" + tc.line + "\n"
			rel := "pkg/sample_test.go"
			writeFile(t, filepath.Join(wt, rel), content)
			runGit(t, wt, "add", rel)
			runGit(t, wt, "commit", "-m", "add "+tc.name)

			rep, err := Gate(ctx, GateOptions{Dir: repo, Target: wt, Lease: []string{"pkg/**"}})
			if !errors.Is(err, ErrFailed) {
				t.Fatalf("expected ErrFailed, got err=%v rep=%+v", err, rep)
			}
			wantLoc := fmt.Sprintf("%s:3 (%s)", rel, tc.wantClass)
			found := false
			for _, f := range rep.Findings {
				if strings.Contains(f.Detail, tc.forbid) {
					t.Fatalf("secret value %q leaked in finding detail: %+v", tc.forbid, f)
				}
				if f.Check == "secrets" && f.Path == rel && f.Line == 3 && strings.Contains(f.Detail, wantLoc) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected secrets finding containing %q, got %+v", wantLoc, rep.Findings)
			}
		})
	}
}
