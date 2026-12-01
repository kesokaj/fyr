package redact

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
)

func classifyJSONLPEMLine(raw string) pemLineKind {
	body := strings.TrimSuffix(raw, "\n")
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return pemLineBlank
	}
	if redactPEMHeaderLine(trimmed) {
		return pemLineHeader
	}
	vals, isJSON := jsonlStringValues(body)
	if !isJSON {
		return classifyPlainLine(trimmed, false)
	}
	return classifyJSONLValues(vals)
}

func classifyJSONLValues(vals []string) pemLineKind {
	best, bestStrong := pemLineNone, pemLineNone
	hasProse := false
	for _, v := range vals {
		k := classifyPEMValue(v, true)
		best = max(best, k)
		if k == pemLineNone && strings.ContainsAny(strings.TrimSpace(v), " \t") {
			hasProse = true
		}
		if k >= pemLineHeaderPartial && (k != pemLineBase64 || isStrongJSONLProsePEMValue(v)) {
			bestStrong = max(bestStrong, k)
		}
	}
	if !hasProse {
		return best
	}
	if bestStrong != pemLineNone {
		return bestStrong
	}
	if best == pemLineShortTail || best == pemLineBase64 {
		return pemLineShortTail
	}
	return pemLineNone
}

func isStrongJSONLProsePEMValue(v string) bool {
	s := strings.TrimSpace(v)
	if strings.Contains(s, "\n") {
		return true
	}
	return isPGPChecksum(s) || len(s) >= 24 || (len(s) >= 16 && strings.HasSuffix(s, "="))
}

func jsonlStringValues(line string) ([]string, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(line, "\xef\xbb\xbf"))
	idx := strings.IndexAny(s, "{[\"")
	if idx < 0 {
		return nil, false
	}
	s = s[idx:]
	var vals []string
	parsedAny := false
	for len(s) > 0 {
		adv, ok, done := walkJSONLStringValuesChunk(s, &vals)
		if ok {
			parsedAny = true
		}
		if done || adv <= 0 || adv >= len(s) {
			break
		}
		s = s[adv:]
	}
	return vals, parsedAny
}

func walkJSONLStringValuesChunk(s string, vals *[]string) (int, bool, bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var frames []jsonFrame
	var pendingKey string
	lastStr, sawTok := "", false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return len(s), sawTok, true
		}
		if err != nil {
			off := min(max(int(dec.InputOffset()), 0), len(s))
			if errors.Is(err, io.ErrUnexpectedEOF) {
				got := appendTruncatedJSONValue(s[off:], vals)
				return len(s), sawTok || got, true
			}
			return recoverJSONError(s, off, err, lastStr, &pendingKey), sawTok, false
		}
		sawTok = true
		lastStr = collectJSONLValueToken(tok, &frames, vals)
	}
}

func appendTruncatedJSONValue(s string, vals *[]string) bool {
	tail := strings.TrimLeft(s, " \t\r\n:,")
	if !strings.HasPrefix(tail, `"`) {
		return false
	}
	v, ok := unquoteTruncatedJSONString(tail)
	if !ok {
		return false
	}
	*vals = append(*vals, v)
	return true
}

func collectJSONLValueToken(tok any, frames *[]jsonFrame, vals *[]string) string {
	switch v := tok.(type) {
	case json.Delim:
		updateJSONFrames(byte(v), frames)
		return ""
	case string:
		if len(*frames) > 0 && (*frames)[len(*frames)-1].delim == '{' {
			top := &(*frames)[len(*frames)-1]
			if top.expectKey {
				top.expectKey = false
				return v
			}
			top.expectKey = true
		}
		*vals = append(*vals, v)
		return v
	default:
		if len(*frames) > 0 && (*frames)[len(*frames)-1].delim == '{' {
			(*frames)[len(*frames)-1].expectKey = true
		}
		return ""
	}
}
