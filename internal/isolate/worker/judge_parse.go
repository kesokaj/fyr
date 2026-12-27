package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrJudgeDeniedActions indicates the confined structured-output judge
// (`tools: [finish]`, empty `permissions.allow`) attempted one or more
// disallowed tool actions in its `agy --output-format json` envelope.
var ErrJudgeDeniedActions = errors.New("judge attempted disallowed tool action(s)")

// IntentVerdictSchema is the strict JSON schema passed to `agy -p --json-schema`
// for mid-flight and branch intent drift evaluation.
const IntentVerdictSchema = `{"type":"object","properties":{"verdict":{"type":"string","enum":["ALIGNED","DRIFT","BLOCKED"]},"confidence":{"type":"string","enum":["high","medium","low"]},"summary":{"type":"string"},"drifts":{"type":"array","items":{"type":"string"}},"course_correction":{"type":"string"}},"required":["verdict","confidence","summary","drifts","course_correction"],"additionalProperties":false}`

// IntentVerdict represents the structured result returned by an intent judge.
type IntentVerdict struct {
	Verdict          string   `json:"verdict"`
	Confidence       string   `json:"confidence"`
	Summary          string   `json:"summary"`
	Drifts           []string `json:"drifts"`
	CourseCorrection string   `json:"course_correction"`
}

type agyDeniedAction struct {
	Action      string `json:"action"`
	DisplayName string `json:"display_name"`
}

type agyJudgeEnvelope struct {
	ConversationID   string            `json:"conversation_id"`
	Status           string            `json:"status"`
	Response         string            `json:"response"`
	Error            string            `json:"error"`
	StructuredOutput json.RawMessage   `json:"structured_output"`
	DeniedActions    []agyDeniedAction `json:"denied_actions"`
}

// ParseJudgeVerdict parses either an `agy --output-format json` envelope or a
// bare `{"verdict":"PASS"|"FAIL","reason":"..."}` JSON object strictly.
func ParseJudgeVerdict(raw string) (verdict, reason string, err error) {
	inner, err := judgeUnwrapPayload(raw)
	if err != nil {
		return "", "", err
	}
	return decodeStrictJudgeJSON(inner)
}

// ParseIntentVerdict parses either an `agy --output-format json` envelope or a
// bare IntentVerdict JSON object strictly, enforcing known fields and enums.
func ParseIntentVerdict(raw string) (IntentVerdict, error) {
	inner, err := judgeUnwrapPayload(raw)
	if err != nil {
		return IntentVerdict{}, err
	}
	return judgeDecodeStrictIntentJSON(inner)
}

func judgeUnwrapPayload(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty judge response")
	}
	inner, isEnv, err := unwrapJudgeEnvelope(trimmed)
	if err != nil {
		return nil, err
	}
	if !isEnv {
		return []byte(trimmed), nil
	}
	return inner, nil
}

func unwrapJudgeEnvelope(trimmed string) ([]byte, bool, error) {
	var env agyJudgeEnvelope
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if err := dec.Decode(&env); err != nil {
		return nil, false, nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false, nil
	}
	so := bytes.TrimSpace(env.StructuredOutput)
	isEnv := env.Status != "" || env.ConversationID != "" || env.Error != "" || env.Response != "" || len(so) > 0 || len(env.DeniedActions) > 0
	if !isEnv {
		return nil, false, nil
	}
	if err := judgeEnvelopeError(env); err != nil {
		return nil, true, err
	}
	if len(so) > 0 && string(so) != "null" {
		return so, true, nil
	}
	if resp := strings.TrimSpace(env.Response); resp != "" {
		return []byte(resp), true, nil
	}
	return nil, true, errors.New("empty structured_output in judge response")
}

func judgeEnvelopeError(env agyJudgeEnvelope) error {
	if len(env.DeniedActions) > 0 {
		detail := formatDeniedActions(env.DeniedActions)
		if msg := strings.TrimSpace(env.Error); msg != "" {
			return fmt.Errorf("%w: %s (error: %s)", ErrJudgeDeniedActions, detail, msg)
		}
		if env.Status != "" && !strings.EqualFold(env.Status, "SUCCESS") {
			return fmt.Errorf("%w: %s (status %s)", ErrJudgeDeniedActions, detail, env.Status)
		}
		return fmt.Errorf("%w: %s", ErrJudgeDeniedActions, detail)
	}
	if msg := strings.TrimSpace(env.Error); msg != "" {
		if env.Status != "" {
			return fmt.Errorf("judge agy status %s: %s", env.Status, msg)
		}
		return fmt.Errorf("judge agy error: %s", msg)
	}
	if env.Status != "" && !strings.EqualFold(env.Status, "SUCCESS") {
		return fmt.Errorf("judge agy status %s: unsuccessful status", env.Status)
	}
	return nil
}

func formatDeniedActions(actions []agyDeniedAction) string {
	names := make([]string, 0, len(actions))
	for _, a := range actions {
		name := strings.TrimSpace(a.DisplayName)
		if name == "" {
			name = strings.TrimSpace(a.Action)
		}
		if name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "unknown"
	}
	return strings.Join(names, ", ")
}

func decodeStrictJudgeJSON(raw []byte) (string, string, error) {
	var res struct {
		Verdict string `json:"verdict"`
		Reason  string `json:"reason"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&res); err != nil {
		return "", "", fmt.Errorf("invalid judge JSON: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", "", errors.New("unexpected trailing tokens in judge JSON")
	}
	if res.Verdict != "PASS" && res.Verdict != "FAIL" {
		return "", "", fmt.Errorf("invalid judge verdict %q", res.Verdict)
	}
	return res.Verdict, strings.TrimSpace(res.Reason), nil
}

func judgeDecodeStrictIntentJSON(raw []byte) (IntentVerdict, error) {
	var res IntentVerdict
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&res); err != nil {
		return IntentVerdict{}, fmt.Errorf("invalid intent JSON: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return IntentVerdict{}, errors.New("unexpected trailing tokens in intent JSON")
	}
	switch res.Verdict {
	case "ALIGNED", "DRIFT", "BLOCKED":
	default:
		return IntentVerdict{}, fmt.Errorf("invalid intent verdict %q", res.Verdict)
	}
	switch res.Confidence {
	case "high", "medium", "low":
	default:
		return IntentVerdict{}, fmt.Errorf("invalid intent confidence %q", res.Confidence)
	}
	res.Summary = strings.TrimSpace(res.Summary)
	res.CourseCorrection = strings.TrimSpace(res.CourseCorrection)
	cleaned := make([]string, 0, len(res.Drifts))
	for _, d := range res.Drifts {
		if s := strings.TrimSpace(d); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	res.Drifts = cleaned
	return res, nil
}
