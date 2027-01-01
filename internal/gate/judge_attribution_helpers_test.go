package gate

import "github.com/kesokaj/fyr/internal/isolate"

func isolateJudgeExecOutputForTest(stdout, stderr string, exitCode int) isolate.JudgeExecOutput {
	return isolate.JudgeExecOutput{Stdout: stdout, Stderr: stderr, ExitCode: exitCode}
}
