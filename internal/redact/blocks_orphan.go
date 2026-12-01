package redact

import "strings"

const maxOrphanPEMLookbackLines = 128

type emittedLine struct {
	raw      string
	origIdx  int
	redacted bool
}

var pemHeaderKeys = map[string]bool{
	"proc-type":                true,
	"dek-info":                 true,
	"content-domain":           true,
	"key-info":                 true,
	"mic-info":                 true,
	"originator-id-asymmetric": true,
	"originator-id-symmetric":  true,
	"originator-certificate":   true,
	"issuer-certificate":       true,
	"version":                  true,
	"comment":                  true,
	"messageid":                true,
	"hash":                     true,
	"charset":                  true,
	"encryption":               true,
}

// orphanPEMTailStart walks backwards from the end of already-emitted lines to
// locate immediately contiguous PEM base64 and header continuation lines
// preceding an orphan blockClose marker, strictly bounded by
// maxOrphanPEMLookbackLines so normal prose above is untouched.
func orphanPEMTailStart(out []emittedLine, jsonl bool) int {
	if len(out) == 0 {
		return 0
	}
	limit := max(0, len(out)-maxOrphanPEMLookbackLines)
	start, k := scanOrphanPEMBase64(out, limit, jsonl)
	return scanOrphanPEMHeaders(out, start, k, limit, jsonl)
}

func scanOrphanPEMHeaders(out []emittedLine, start, k, limit int, jsonl bool) int {
	if k < limit || out[k].redacted {
		return start
	}
	if classifyPEMLine(out[k].raw, jsonl) == pemLineBlank {
		if !hasPriorPEMHeader(out, k, limit, jsonl) {
			return start
		}
		start = k
		k--
	}
	for k >= limit && !out[k].redacted {
		switch classifyPEMLine(out[k].raw, jsonl) {
		case pemLineHeader:
			start = k
			k--
		case pemLineHeaderPartial:
			return k
		default:
			return start
		}
	}
	return start
}

func hasPriorPEMHeader(out []emittedLine, k, limit int, jsonl bool) bool {
	if k <= limit || out[k-1].redacted {
		return false
	}
	prev := classifyPEMLine(out[k-1].raw, jsonl)
	return prev == pemLineHeader || prev == pemLineHeaderPartial
}

func scanOrphanPEMBase64(out []emittedLine, limit int, jsonl bool) (int, int) {
	n := len(out)
	start, k := n, n-1
	for k >= limit && !out[k].redacted {
		kind := classifyPEMLine(out[k].raw, jsonl)
		if kind == pemLineBase64 {
			start = k
			k--
			continue
		}
		if kind == pemLineBase64Partial {
			return k, limit - 1
		}
		atTail := k == n-1 || (k == n-2 && isPGPChecksumEntry(out[n-1].raw, jsonl))
		if kind == pemLineShortTail && atTail && k > limit && !out[k-1].redacted {
			prev := classifyPEMLine(out[k-1].raw, jsonl)
			if prev == pemLineBase64 || prev == pemLineBase64Partial || prev == pemLineHeader || prev == pemLineHeaderPartial {
				start = k
				k--
				continue
			}
		}
		break
	}
	return start, k
}

func isPGPChecksumEntry(raw string, jsonl bool) bool {
	s := strings.TrimSpace(strings.TrimSuffix(raw, "\n"))
	if !jsonl {
		return isPGPChecksum(s)
	}
	vals, ok := jsonlStringValues(strings.TrimSuffix(raw, "\n"))
	if !ok {
		return isPGPChecksum(s)
	}
	for _, v := range vals {
		if isPGPChecksum(strings.TrimSpace(v)) {
			return true
		}
	}
	return false
}

func isPGPChecksum(s string) bool {
	return len(s) == 5 && s[0] == '=' && isAllBase64Data(s[1:])
}
