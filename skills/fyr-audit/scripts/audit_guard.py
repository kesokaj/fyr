#!/usr/bin/env python3
"""Shared ADR-505 confinement, hardened git, redaction, and private IO guards."""

from __future__ import annotations

import sys

sys.dont_write_bytecode = True

import os
import re
import secrets
import shutil
import stat
import subprocess
from pathlib import Path
from typing import Any

MAX_REDACT_FILE_BYTES = 64 * 1024
MAX_REDACT_LINES = 200
MAX_REDACT_LINE_CHARS = 512

_PEM_BEG, _PEM_END, _PEM_DASHES = "-----BEG" + "IN", "-----E" + "ND", "-----"
_PRIV_KEY_RE, _PRIV_KEY_LABEL = r"PRIV" + r"ATE ?KEY", "PRIV" + "ATE KEY"
KEY_BLOCK_OPEN_RE = re.compile(_PEM_BEG + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY_RE + r"(?: ?BLOCK)?-----", re.IGNORECASE)
KEY_BLOCK_CLOSE_RE = re.compile(_PEM_END + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY_RE + r"(?: ?BLOCK)?-----", re.IGNORECASE)
_ASSIGN_KEY = (
    r"(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63}[_-])?(?:pa" + r"ss|p" + r"wd)(?:[_-][A-Za-z0-9_-]{0,63}|[0-9][A-Za-z0-9_-]{0,63})?"
    + r"|(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63})?(?:pa" + r"ss(?:word|wd|phrase)|(?:api|sec" + r"ret|acc" + r"ess|acc" + r"ount|sto" + r"rage)[_-]?" + r"key|tok" + r"en|sec" + r"ret)[A-Za-z0-9_-]{0,63}"
)
SENSITIVE_KEY_RE = re.compile(
    r"(?i)^(?:" + _ASSIGN_KEY + r"|(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63})?(?:auth" + r"(?:orization)?|priv" + r"ate[_-]?key|(?:set[_-]?)?cook" + r"ie|creden" + r"tials?|bear" + r"er)(?:[_-][A-Za-z0-9_-]{1,63})?)\Z"
)
_TOK_BOUNDARY = r"(?:(?<![A-Za-z0-9])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_FLAG_BOUNDARY = r"(?:(?<![A-Za-z0-9_-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_SCHEME_BOUNDARY = r"(?:(?<![A-Za-z0-9+.\-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_CRED_ASSIGN_RE = re.compile(r"(?i)(?:^|[^A-Za-z0-9]|\\[nrt])(?P<flag>--)?(?P<qopen>[\"'])?(?P<key>" + _ASSIGN_KEY + r")(?P<qclose>[\"'])?[ \t]*(?P<sep>[:=]|[ \t])[ \t]*")
_AUTH_SKIP = r"(?!(?:(?:bear" + r"er|basic|tok" + r"en|digest)[ \t]+)?\[REDACTED\]"
_BUILTIN_PAT_SPECS: list[tuple[re.Pattern[str], tuple[str, ...], bool]] = [
    (re.compile(_TOK_BOUNDARY + r"AI" + r"za[0-9A-Za-z\-_]{30,50}\b"), ("AI" + "za",), False),
    (re.compile(_TOK_BOUNDARY + r"ya" + r"29\.[0-9A-Za-z\-_.]{10,}"), ("ya" + "29.",), False),
    (re.compile(_TOK_BOUNDARY + r"GOC" + r"SPX-[0-9A-Za-z\-_]{15,}\b"), ("GOC" + "SPX-",), False),
    (re.compile(_TOK_BOUNDARY + r"1/" + r"/0[A-Za-z0-9_\-]{20,}"), ("1/" + "/0",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:gh" + r"[pousr]_|github_" + r"pat_)[A-Za-z0-9_]{20,}\b"), ("gh", "github_" + "pat_"), False),
    (re.compile(_TOK_BOUNDARY + r"gl" + r"(?:pat|dt|rt|ptt)-[A-Za-z0-9_\-]{12,}\b"), ("gl",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:xo" + r"x(?:[baprs]|e-[0-9])|xap" + r"p-[0-9])-[A-Za-z0-9\-]{10,}"), ("xo", "xap"), False),
    (re.compile(_TOK_BOUNDARY + r"sk" + r"-(?:(?:ant|proj|svcacct|admin|None)-[A-Za-z0-9_\-]{8,}|[A-Za-z0-9\-_]{20,})\b"), ("sk" + "-",), False),
    (re.compile(_TOK_BOUNDARY + r"[sr]k" + r"_(?:live|test)_[A-Za-z0-9]{16,}\b"), ("k_",), False),
    (re.compile(_TOK_BOUNDARY + r"wh" + r"sec_[A-Za-z0-9]{16,}\b"), ("wh" + "sec_",), False),
    (re.compile(_TOK_BOUNDARY + r"py" + r"pi-[A-Za-z0-9\-_]{15,}\b"), ("py" + "pi-",), False),
    (re.compile(_TOK_BOUNDARY + r"AGE-" + r"SECRET-KEY-(?:PQ-)?1[0-9A-Z]{9,}\b"), ("AGE-",), False),
    (re.compile(_TOK_BOUNDARY + r"do" + r"[por]_v1_[A-Za-z0-9]{16,}\b"), ("_v1_",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:npm|hf)" + r"_[A-Za-z0-9]{20,}\b"), ("npm" + "_", "hf" + "_"), False),
    (re.compile(_TOK_BOUNDARY + r"dckr" + r"_(?:pat|oat)_[A-Za-z0-9_\-]{8,}"), ("dckr" + "_",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:AK" + r"IA|AS" + r"IA)[0-9A-Z]{16}\b"), ("AK" + "IA", "AS" + "IA"), False),
    (re.compile(_TOK_BOUNDARY + r"S" + r"G\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}\b"), ("S" + "G.",), False),
    (re.compile(_TOK_BOUNDARY + r"hv" + r"[sbr]\.[A-Za-z0-9_\-]{20,}\b"), ("hv",), False),
    (re.compile(_TOK_BOUNDARY + r"[A-Za-z0-9]{6,}\.at" + r"lasv1\.[A-Za-z0-9_=\-]{13,}"), (".at" + "lasv1.",), False),
    (re.compile(r"(?i)(?:https?://)?disc" + r"ord(?:app)?\.com[:.]?[0-9]*/api(?:/v[0-9]+)?/web" + r"hooks/[^\s\"'<>]*"), ("disc" + "ord",), True),
    (re.compile(r"(?i)(?:https?://[^:\s\"'<>]*)?(?:web" + r"hook\.office\.com/|/web" + r"hookb2/)[^\s\"'<>]*"), ("web" + "hook.office.com/", "/web" + "hookb2/"), True),
    (re.compile(r"(?i)[?&]si" + r"g=[A-Za-z0-9%_\-]{16,}"), ("si" + "g=",), True),
    (re.compile(r"(?i)(?:account" + r"key|sharedaccess" + r"key|storage_" + r"key|access_" + r"key)[ \t]*=[ \t]*(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;)\"'\]}]))(?:\"(?:[^\"\\\r\n]|\\.)+\"|'(?:[^'\\\r\n]|\\.)+'|[^\s;\"']+)"), ("key",), True),
    (re.compile(r"(?i)" + _WORD_BOUNDARY + r"auth" + r"orization[\"']?[ \t]*(?::[ \t]*(?:\"" + _AUTH_SKIP + r"\")[^\"\r\n]+\"|'" + _AUTH_SKIP + r"')[^'\r\n]+'|" + _AUTH_SKIP + r"[ \t]*(?:\r|\n|$))(?:\[REDACTED\])?[^\s\"'][^\r\n\"']*)|=[ \t]*(?:\"" + _AUTH_SKIP + r"\")[^\"\r\n]+\"|'" + _AUTH_SKIP + r"')[^'\r\n]+'|[A-Za-z0-9._\-]+[ \t]+(?!\[REDACTED\][ \t]*(?:\r|\n|$))(?:\[REDACTED\][ \t]*)?[A-Za-z0-9._\-~+/=:,][^\r\n\"']*))"), ("auth" + "orization",), True),
    (re.compile(r"(?i)" + _WORD_BOUNDARY + r"bear" + r"er\s+(?!\[REDACTED\](?![^\s,;\"']))(?:\[REDACTED\])?[A-Za-z0-9._\-~+/]{12,}=*"), ("bear" + "er",), True),
    (re.compile(r"(?i)(?:(?:\"(?:set-)?cook" + r"ie\"|'(?:set-)?cook" + r"ie')[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*(?:[,\]}]|\r|\n|$))[^\r\n]+|(?:set-)?cook" + r"ie[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*;?[ \t]*(?:\r|\n|$))[^\r\n]+|document\.cook" + r"ie[ \t]*=[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|`(?:\[REDACTED\]|)`|\[REDACTED\])[ \t]*(?:;|\r|\n|$))(?:\"(?:[^\"\\\r\n]|\\.)*(?:\"|\\?(?=[\r\n]|$))|'(?:[^'\\\r\n]|\\.)*(?:'|\\?(?=[\r\n]|$))|`(?:[^`\\\r\n]|\\.)*(?:`|\\?(?=[\r\n]|$))|[^\r\n;\"'`])+)"), ("cook" + "ie",), True),
    (re.compile(r"(?i)(?:^|(?<=\s))(?:-b|--cook" + r"ie)[ =](?:\"(?!\[REDACTED\])[^\s\"=\r\n]+=[^\s\"\r\n][^\"\r\n]*\"|'(?!\[REDACTED\])[^\s'=\r\n]+=[^\s'\r\n][^'\r\n]*'|[\"']?(?!\[REDACTED\])\S+=\S+)"), ("-b", "--cook" + "ie"), True),
    (re.compile(_TOK_BOUNDARY + r"ey" + r"J[A-Za-z0-9_\-]{8,}\.(?:[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*|[A-Za-z0-9_\-]*\.[A-Za-z0-9_\-]{8,})"), ("ey" + "J",), False),
    (re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//(?:[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@|(?!\[REDACTED\]@)[^/\s:@\"'<>]{16,}:?@)"), ("://",), False),
    (re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-" + r"u|--us" + r"er|--user" + r"name)(?:\s+|=|[\"']\s*,\s*[\"'])?\\?[\"']?(?:[A-Za-z0-9_.][^\s:%\"']{0,63})?[\"']?[:%][\"']?(?!\[REDACTED\])[^\s\"']+"), ("-u", "--us" + "er"), True),
    (re.compile(r"(?i)\bht" + r"passwd\s+-[a-z]*b[a-z]*(?:\s+\S+)*"), ("ht" + "passwd",), True),
    (re.compile(r"(?i)-pa" + r"ss(?:in|out|word)?\s+[\"']?pa" + r"ss:(?!\[REDACTED\])\S+|-(?:src|dest)?(?:sto" + r"re|ke" + r"y)pa" + r"ss\s+(?!\[REDACTED\])\S+"), ("pa" + "ss",), True),
    (re.compile(r'(?i)"au' + r'th"\s*:\s*"(?!\[REDACTED\]")[A-Za-z0-9+/=]{8,}"|(?:["\']?_?au' + r'th["\']?|\.?dockerconfig' + r'json["\']?)\s*[:=]\s*["\']?(?!\[REDACTED\])[A-Za-z0-9+/]{16,}={0,2}'), ("au" + "th", "dockerconfig" + "json"), True),
    (re.compile(r"(?i)creden" + r"tials?[\"']?\s*[:=]\s*[\"']?(?!\[REDACTED\])[A-Za-z0-9+=_\-][A-Za-z0-9+/=_.\-]{15,}"), ("creden" + "tial",), True),
]
BUILTIN_REDACT_PATTERNS: list[re.Pattern[str]] = [spec[0] for spec in _BUILTIN_PAT_SPECS]
_PAT_PREFILTER = {spec[0]: (spec[1], spec[2]) for spec in _BUILTIN_PAT_SPECS}
GITLEAKS_EXTRA_PATTERNS: list[re.Pattern[str]] = [re.compile(r"(?im)^(\s*(?:Finding|Sec" + r"ret)\s*:\s*).+$")]

_MAX_ORPHAN_PEM_LOOKBACK_LINES = 128
_ORPHAN_PEM_CLOSE_SUFFIXES = (
    "KEY", "KEY BLOCK", "CERTIFICATE", "CERTIFICATE REQUEST",
    "PGP MESSAGE", "PGP SIGNATURE", "PKCS7", "X509 CRL", "CSR",
)
_PEM_HEADER_KEYS = frozenset({
    "proc-type", "dek-info", "content-domain", "key-info", "mic-info",
    "originator-id-asymmetric", "originator-id-symmetric", "originator-certificate",
    "issuer-certificate", "version", "comment", "messageid", "hash", "charset", "encryption",
})
_B64_CHARS = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/")
_HEX_LOWER_CHARS = frozenset("0123456789abcdef")
_PEM_NONE, _PEM_BLANK, _PEM_SHORT_TAIL, _PEM_HEADER, _PEM_BASE64 = 0, 1, 2, 3, 4
_PEM_CLOSE_CANDIDATE_RE = re.compile(
    _PEM_END + r"[^-\r\n]{1,64}(?:-----)?|(?:[\u2013\u2014\u2212]{1,5}[ \t]{0,4}|(?<![A-Za-z0-9]))E"
    + r"ND[A-Za-z0-9 ]{1,48}" + _PRIV_KEY_RE + r"(?: ?BLOCK)?(?:[ \t]{0,4}[\u2013\u2014\u2212]{1,5})?",
    re.IGNORECASE,
)
_NUMERIC_COUNT_PREFIXES = frozenset({
    "est", "always_on_est", "input", "output", "max", "min", "total", "actual", "cache",
    "cache_read", "cacheread", "cache_write", "cachewrite", "cached", "prompt", "completion",
    "context", "budget", "used", "limit", "num", "count", "window", "last_actual", "lastactual", "turn", "peak",
})
_PROSE_COMPOUND_KEYS = frozenset({
    "must-pa" + "ss", "must_pa" + "ss", "fast-pa" + "ss", "smoke-pa" + "ss",
    "first-pa" + "ss", "second-pa" + "ss", "single-pa" + "ss", "multi-pa" + "ss",
})
_NUMERIC_TOK_METRIC_KEYS = frozenset({
    "mean_tok" + "en_efficiency", "tok" + "en_efficiency", "tok" + "ens_in", "tok" + "ens_out",
    "tok" + "en_count", "tok" + "en_budget", "tok" + "en_limit",
})
_CLI_VAL = r"(?:\"(?:[^\"\\\r\n]|\\.)*(?:\"|\\?(?=[\r\n]|$))\S*|'(?:[^'\\\r\n]|\\.)*(?:'|\\?(?=[\r\n]|$))\S*|\S+)"
_CLI_FLAG_SPECS: tuple[tuple[tuple[str, ...], re.Pattern[str], re.Pattern[str]], ...] = (
    (
        ("ssh" + "pass", "my" + "sql", "maria" + "db", "lo" + "gin", "mon" + "go"),
        re.compile(r"(?i)\b(?:ssh" + r"pass|my" + r"sql\S*|maria" + r"db\S*|docker[^\S\n]+lo" + r"gin|podman[^\S\n]+lo" + r"gin|mon" + r"go(?:sh)?)\b"),
        re.compile(r"[^\S\n]-p[^\S\n]*(?P<val>" + _CLI_VAL + r")"),
    ),
    (
        ("redis-",),
        re.compile(r"(?i)\bredis-" + r"cli\b"),
        re.compile(r"[^\S\n]-a[^\S\n]*(?P<val>" + _CLI_VAL + r")"),
    ),
    (
        ("sql" + "cmd",),
        re.compile(r"(?i)\bsql" + r"cmd\b"),
        re.compile(r"[^\S\n]-P[^\S\n]*(?P<val>" + _CLI_VAL + r")"),
    ),
    (
        ("ld" + "ap",),
        re.compile(r"(?i)\bld" + r"ap\w+\b"),
        re.compile(r"[^\S\n]-w[^\S\n]*(?P<val>" + _CLI_VAL + r")"),
    ),
    (
        ("lf" + "tp",),
        re.compile(r"(?i)\blf" + r"tp\b"),
        re.compile(r"(?i)[^\S\n]-u[^\S\n]*[^\s,]+,(?P<val>" + _CLI_VAL + r")"),
    ),
)
_JSON_FLOAT_RE = re.compile(r"^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?\Z")
_BENIGN_BARE_LITERALS = frozenset({"true", "false", "null", "none"})


def _is_json_metric_number(s: str) -> bool:
  if not s or len(s) > 24:
    return False
  if "." not in s and "e" not in s and "E" not in s:
    return len(s) <= 9 and s.isascii() and s.isdigit() and (len(s) == 1 or s[0] != "0")
  return bool(_JSON_FLOAT_RE.match(s))


def _is_numeric_token_metric_key(key: str) -> bool:
  norm = key.replace("-", "_")
  if norm in _NUMERIC_TOK_METRIC_KEYS:
    return True
  suffix = "tok" + "ens"
  return norm.endswith(suffix) and norm[:-len(suffix)].rstrip("_") in _NUMERIC_COUNT_PREFIXES


def _scan_quoted_value(s: str, val_start: int) -> tuple[str | None, int]:
  if val_start >= len(s) or s[val_start] not in ('"', "'"):
    return None, -1
  q, i = s[val_start], val_start + 1
  while i < len(s):
    ch = s[i]
    if ch in ("\n", "\r"):
      return None, -1
    if ch == "\\" and i + 1 < len(s) and s[i + 1] not in ("\n", "\r"):
      i += 2
      continue
    if ch == q:
      return s[val_start + 1:i], i + 1
    i += 1
  return None, -1


def _eval_cred_assign_match(s: str, m: re.Match[str]) -> tuple[tuple[int, int] | None, int]:
  sep_start, sep_end = m.start("sep"), m.end("sep")
  sep, flag = s[sep_start:sep_end].strip(), m.group("flag") or ""
  if not sep and not flag:
    return None, sep_end
  if sep == "=":
    if sep_start > 0 and s[sep_start - 1] in "=!<>":
      return None, sep_end
    if sep_end < len(s) and s[sep_end] == "=":
      return None, sep_end + 1
  qopen, qclose = m.group("qopen"), m.group("qclose")
  span_start = m.start("flag") if flag else (m.start("qopen") if qopen and qopen == qclose else m.start("key"))
  val_start = m.end()
  quoted, q_end = _scan_quoted_value(s, val_start)
  if q_end >= 0 and quoted is not None:
    if not quoted or quoted == "[REDACTED]":
      return None, sep_end
    key = m.group("key").lower()
    if sep == ":" and not flag and key in _PROSE_COMPOUND_KEYS:
      return None, sep_end
    if not flag and "api" not in key and _is_numeric_token_metric_key(key) and _is_json_metric_number(quoted):
      return None, sep_end
    return (span_start, q_end), q_end
  end = val_start
  while end < len(s) and s[end] not in (" ", "\t", "\n", "\f", "\r"):
    end += 1
  bare_end = end
  while bare_end > val_start and s[bare_end - 1] in ",;)\"']}" and not (s[bare_end - 1] == "]" and s.endswith("[REDACTED]", val_start, bare_end)):
    bare_end -= 1
  v = s[val_start:bare_end]
  if not v or v == "[REDACTED]" or v.lower() in _BENIGN_BARE_LITERALS:
    return None, sep_end
  key = m.group("key").lower()
  if ("pa" + "ss") in key or ("p" + "wd") in key or ("sec" + "ret") in key:
    if sep == ":" and not flag and key in _PROSE_COMPOUND_KEYS:
      return None, sep_end
    return ((span_start, bare_end), bare_end) if len(v) >= 4 else (None, sep_end)
  if not flag and "api" not in key and _is_numeric_token_metric_key(key) and _is_json_metric_number(v):
    return None, sep_end
  if len(v) >= 8 or (len(v) >= 6 and any("0" <= c <= "9" for c in v)):
    return (span_start, bare_end), bare_end
  return None, sep_end


def _find_cred_assign_spans(s: str) -> list[tuple[int, int]]:
  if ":" not in s and "=" not in s and "--" not in s:
    return []
  spans: list[tuple[int, int]] = []
  off, n = 0, len(s)
  while off < n:
    m = _CRED_ASSIGN_RE.search(s, off)
    if m is None:
      break
    span, next_off = _eval_cred_assign_match(s, m)
    if span is not None:
      spans.append(span)
    off = next_off if next_off > off else max(m.end(), off + 1)
  return spans


def _find_cli_flag_secret_spans(s: str) -> list[tuple[int, int]]:
  red_re = re.compile(r'(?:\[REDACTED\]|"\[REDACTED\]"|\'\[REDACTED\]\')[,;\]}]*|(?:\[REDACTED\]["\']|"\[REDACTED\]"\'|\'\[REDACTED\]\'")[,\]}]*')
  spans: list[tuple[int, int]] = []
  off = 0
  for line in s.split("\n"):
    low = line.lower()
    for needles, tool_re, flag_re in _CLI_FLAG_SPECS:
      if not any(nd in low for nd in needles):
        continue
      pos = 0
      while pos < len(line):
        tm = tool_re.search(line, pos)
        if tm is None:
          break
        fpos, fm = tm.end(), None
        while fpos < len(line):
          cand = flag_re.search(line, fpos)
          if cand is None:
            break
          if red_re.fullmatch(cand.group("val")):
            fpos = cand.end()
            continue
          fm = cand
          break
        if fm is None:
          break
        cur_tm = tm
        while True:
          ntm = tool_re.search(line, cur_tm.end(), fm.start())
          if ntm is None:
            break
          cur_tm = ntm
        span_start, span_end, fpos = cur_tm.start(), fm.end(), fm.end()
        while fpos < len(line):
          nfm = flag_re.search(line, fpos)
          if nfm is None or tool_re.search(line, fpos, nfm.start()) is not None:
            break
          if not red_re.fullmatch(nfm.group("val")):
            span_end = nfm.end()
          fpos = nfm.end()
        spans.append((off + span_start, off + span_end))
        pos = span_end
    off += len(line) + 1
  return spans


def _is_orphan_pem_close_match(s: str, start: int, end: int) -> bool:
  m = s[start:end]
  if KEY_BLOCK_CLOSE_RE.fullmatch(m):
    return True
  up = m.upper()
  bounded = up.startswith(_PEM_DASHES) and up.endswith(_PEM_DASHES)
  inner = up[len(_PEM_DASHES):-len(_PEM_DASHES)] if bounded else up.lstrip("-\u2013\u2014\u2212 \t").rstrip("-\u2013\u2014\u2212 \t")
  if not bounded and not up.startswith(_PEM_DASHES) and start > 0 and s[start - 1].isalnum() and m[0] not in "\u2013\u2014\u2212":
    return False
  if not inner.startswith("E" + "ND "):
    return False
  label = inner[4:].strip()
  if not label or not all((c.isascii() and c.isalnum()) or c == " " for c in label):
    return False
  if any(label == suf or label.endswith(" " + suf) for suf in (_PRIV_KEY_LABEL, _PRIV_KEY_LABEL + " BLOCK")):
    return True
  return bounded and any(label == suf or label.endswith(" " + suf) for suf in _ORPHAN_PEM_CLOSE_SUFFIXES)


def _find_orphan_close_matches(s: str, region_start: int, region_end: int) -> list[tuple[int, int]]:
  matches: list[tuple[int, int]] = []
  off = region_start
  while off < region_end:
    m = _PEM_CLOSE_CANDIDATE_RE.search(s, off, region_end)
    if m is None:
      break
    if _is_orphan_pem_close_match(s, m.start(), m.end()):
      matches.append((m.start(), m.end()))
      off = m.end()
    else:
      off = m.start() + 3
  return matches


def _is_pgp_checksum(s: str) -> bool:
  return len(s) == 5 and s[0] == "=" and all(c in _B64_CHARS for c in s[1:])


def _is_valid_b64(s: str) -> bool:
  stripped = s.rstrip("=")
  return len(s) - len(stripped) <= 2 and bool(stripped) and all(c in _B64_CHARS for c in stripped)


def _scan_b64_flags(s: str) -> tuple[bool, bool, bool, bool, bool, bool, bool, bool, bool, bool]:
  up = lo = in_up = mid_up = adj_up = dig = plus = slash = eq = up_after = prev_up = False
  for i, c in enumerate(s):
    is_up = "A" <= c <= "Z"
    if is_up:
      up, in_up = True, in_up or i > 0
      mid_up = mid_up or (i > 0 and s[i - 1] not in "/+")
      adj_up = adj_up or prev_up
      up_after = up_after or (i > 0 and ("a" <= s[i - 1] <= "z" or "0" <= s[i - 1] <= "9"))
    elif "a" <= c <= "z":
      lo = True
    elif "0" <= c <= "9":
      dig = True
    elif c == "+":
      plus = True
    elif c == "/":
      slash = True
    elif c == "=":
      eq = True
    prev_up = is_up
  return (up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after)


def _is_strong_pem_b64(s: str) -> bool:
  if _is_pgp_checksum(s):
    return True
  n = len(s)
  if n < 4 or not _is_valid_b64(s):
    return False
  up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after = _scan_b64_flags(s)
  has_l = up or lo
  if s[0] == "/":
    return bool(up and lo and dig and (n >= 16 if eq else (n >= 48 and (plus or up_after))))
  if eq:
    return (n >= 16 and has_l) or (n >= 8 and up and lo and dig) or (not slash and not plus and (has_l or dig))
  if slash or plus:
    return bool(up and lo and (adj_up or mid_up) and (n >= 24 or (n >= 16 and n % 4 == 0 and dig)))
  if all(c in _HEX_LOWER_CHARS for c in s):
    return False
  if n >= 32:
    return has_l
  if n >= 16:
    return (up and lo) or (dig and has_l)
  if n >= 8:
    return (in_up and lo) or (dig and has_l)
  return n % 4 == 0 and up and lo and dig


def _classify_pem_line(raw: str) -> int:
  s = raw.replace("\x00", "").strip()
  if not s:
    return _PEM_BLANK
  if ":" in s:
    k, v = s.split(":", 1)
    if v.strip() and k.strip().lower() in _PEM_HEADER_KEYS:
      return _PEM_HEADER
  if _is_strong_pem_b64(s):
    return _PEM_BASE64
  if 4 <= len(s) <= 76 and _is_valid_b64(s):
    up, lo, _, _, _, dig, plus, slash, eq, up_after = _scan_b64_flags(s)
    has_l = up or lo
    if s[0] == "/":
      if eq and (has_l or dig):
        return _PEM_SHORT_TAIL
      if up and lo and dig and (s.count("/") == 1 or plus or (len(s) >= 16 and up_after)):
        return _PEM_SHORT_TAIL
    elif not (slash and (not has_l or (not up and s.count("/") >= 2))):
      return _PEM_SHORT_TAIL
  return _PEM_NONE


def _scan_orphan_pem_tail_idx(prev_lines: list[tuple[int, str]]) -> int:
  n, start, k = len(prev_lines), len(prev_lines), len(prev_lines) - 1
  while k >= 0:
    kind = _classify_pem_line(prev_lines[k][1])
    if kind == _PEM_BASE64:
      start, k = k, k - 1
      continue
    at_tail = k == n - 1 or (k == n - 2 and _is_pgp_checksum(prev_lines[n - 1][1].replace("\x00", "").strip()))
    if kind == _PEM_SHORT_TAIL and at_tail and k > 0 and _classify_pem_line(prev_lines[k - 1][1]) in (_PEM_BASE64, _PEM_HEADER):
      start, k = k, k - 1
      continue
    break
  if k > 0 and _classify_pem_line(prev_lines[k][1]) == _PEM_BLANK and _classify_pem_line(prev_lines[k - 1][1]) == _PEM_HEADER:
    start, k = k, k - 1
  while k >= 0 and _classify_pem_line(prev_lines[k][1]) == _PEM_HEADER:
    start, k = k, k - 1
  return start


def _has_matching_non_private_pem_open(s: str, c_start: int, c_end: int, min_offset: int) -> bool:
  tok = s[c_start:c_end]
  if KEY_BLOCK_CLOSE_RE.fullmatch(tok):
    return False
  up = tok.upper()
  if not up.startswith(_PEM_END.upper()) or not up.endswith(_PEM_DASHES) or c_start <= min_offset:
    return False
  label = up[len(_PEM_END):-len(_PEM_DASHES)].strip()
  return bool(label and _PRIV_KEY_LABEL not in label and (_PEM_BEG + " " + label + _PEM_DASHES).upper() in s[max(0, min_offset):c_start].upper())


def _prefixed_pem_line_start(seg: str) -> tuple[int, int]:
  eq_end = len(seg.rstrip(" \t\r\x00").rstrip("="))
  for delim in ('"', "'", ":", "="):
    idx = seg.rfind(delim, 0, eq_end if delim == "=" else len(seg))
    if idx >= 0:
      rest = seg[idx + 1:]
      kind = _classify_pem_line(rest)
      if kind in (_PEM_BASE64, _PEM_HEADER):
        return idx + 1 + (len(rest) - len(rest.lstrip(" \t\r\x00"))), kind
  last_non_ws = len(seg.rstrip(" \t\r\x00")) - 1
  cur = seg.rfind(":") if last_non_ws >= 0 else -1
  while cur > 0:
    prev = seg.rfind(":", 0, cur)
    if prev < 0:
      break
    if cur < last_non_ws and seg[prev + 1:cur].replace("\x00", "").strip().lower() in _PEM_HEADER_KEYS:
      cand = seg[prev + 1:cur]
      return prev + 1 + (len(cand) - len(cand.lstrip(" \t\r\x00"))), _PEM_HEADER
    cur = prev
  return -1, _PEM_NONE


def _orphan_pem_escaped_nl_start(s: str, m_start: int, min_offset: int) -> int:
  parts = s[min_offset:m_start].split("\\n")
  if len(parts) <= 1:
    return m_start
  prev_lines: list[tuple[int, str]] = []
  off = min_offset
  for seg in parts[:-1]:
    prev_lines.append((off, seg[:-2] if seg.endswith("\\r") else seg))
    off += len(seg) + 2
  prev_lines = prev_lines[-_MAX_ORPHAN_PEM_LOOKBACK_LINES:]
  n, tail_idx = len(prev_lines), _scan_orphan_pem_tail_idx(prev_lines)
  start_off = prev_lines[tail_idx][0] if tail_idx < n else m_start
  if tail_idx > 0:
    b_off, b_seg = prev_lines[tail_idx - 1]
    p_idx, p_kind = _prefixed_pem_line_start(b_seg)
    if p_kind in (_PEM_BASE64, _PEM_HEADER):
      start_off = b_off + p_idx
    elif tail_idx > 1:
      b_kind = _classify_pem_line(b_seg)
      at_tail = tail_idx - 1 == n - 1 or (tail_idx - 1 == n - 2 and _is_pgp_checksum(prev_lines[n - 1][1].replace("\x00", "").strip()))
      if (b_kind == _PEM_SHORT_TAIL and at_tail) or (b_kind == _PEM_BLANK and tail_idx < n):
        p_off, p_seg = prev_lines[tail_idx - 2]
        p_idx, p_kind = _prefixed_pem_line_start(p_seg)
        if p_kind == _PEM_HEADER or (b_kind == _PEM_SHORT_TAIL and p_kind == _PEM_BASE64):
          start_off = p_off + p_idx
  if start_off < m_start:
    return start_off
  last_raw = parts[-1]
  last_clean = last_raw[:-2] if last_raw.endswith("\\r") else last_raw
  if _classify_pem_line(last_clean) == _PEM_BASE64:
    stripped = last_raw.lstrip(" \t\r\x00")
    return m_start - len(stripped) if stripped else off
  p_idx, p_kind = _prefixed_pem_line_start(last_clean)
  return off + p_idx if p_kind == _PEM_BASE64 else m_start


def _orphan_pem_span_start(s: str, m_start: int, min_offset: int) -> int:
  nl = s.rfind("\n", min_offset, m_start)
  line_start = min_offset if nl < 0 else nl + 1
  prev_lines: list[tuple[int, str]] = []
  end = line_start
  while end > min_offset and len(prev_lines) < _MAX_ORPHAN_PEM_LOOKBACK_LINES:
    pnl = s.rfind("\n", min_offset, end - 1)
    start = min_offset if pnl < 0 else pnl + 1
    raw = s[start:end - 1]
    prev_lines.append((start, raw[:-1] if raw.endswith("\r") else raw))
    end = start
  prev_lines.reverse()
  tail_idx = _scan_orphan_pem_tail_idx(prev_lines)
  if tail_idx < len(prev_lines):
    return prev_lines[tail_idx][0]
  esc_start = _orphan_pem_escaped_nl_start(s, m_start, line_start)
  if esc_start < m_start:
    return esc_start
  prefix = s[line_start:m_start]
  if _classify_pem_line(prefix) == _PEM_BASE64:
    stripped = prefix.lstrip(" \t\r\x00")
    return m_start - len(stripped) if stripped else line_start
  return m_start


def _find_pem_spans(s: str) -> list[tuple[int, int]]:
  if _PEM_DASHES not in s and "key" not in s.lower():
    return []
  spans: list[tuple[int, int]] = []
  pos, n = 0, len(s)
  while pos < n:
    m_open = KEY_BLOCK_OPEN_RE.search(s, pos)
    orphan_min = pos
    for c_start, c_end in _find_orphan_close_matches(s, pos, m_open.start() if m_open is not None else n):
      if not _has_matching_non_private_pem_open(s, c_start, c_end, orphan_min):
        spans.append((_orphan_pem_span_start(s, c_start, orphan_min), c_end))
      orphan_min = c_end
    if m_open is None:
      break
    m_close = KEY_BLOCK_CLOSE_RE.search(s, m_open.end())
    end = m_close.end() if m_close is not None else n
    spans.append((m_open.start(), end))
    pos = end
  return spans


def _apply_redaction_spans(s: str, spans: list[tuple[int, int]]) -> str:
  if not spans:
    return s
  merged: list[tuple[int, int]] = []
  for start, end in sorted(spans):
    if merged and start <= merged[-1][1]:
      merged[-1] = (merged[-1][0], max(merged[-1][1], end))
    else:
      merged.append((start, end))
  out: list[str] = []
  pos = 0
  for start, end in merged:
    out.extend((s[pos:start], "[REDACTED]"))
    pos = end
  out.append(s[pos:])
  return "".join(out)


def _pat_may_match(pat: re.Pattern[str], text: str, low_cache: list[str | None]) -> bool:
  spec = _PAT_PREFILTER.get(pat)
  if spec is None:
    return True
  needles, ci = spec
  if not ci:
    return any(n in text for n in needles)
  if low_cache[0] is None:
    low_cache[0] = text.lower()
  return any(n in low_cache[0] for n in needles)


def _find_secret_spans(s: str, patterns: list[re.Pattern[str]]) -> list[tuple[int, int]]:
  spans = _find_pem_spans(s) + _find_cred_assign_spans(s) + _find_cli_flag_secret_spans(s)
  low_cache: list[str | None] = [None]
  for pat in patterns:
    if _pat_may_match(pat, s, low_cache):
      spans.extend((m.start(), m.end()) for m in pat.finditer(s) if m.start() < m.end())
  return spans


def redact_key_blocks(text: str) -> str:
  """Linear state-machine redactor for PEM/PGP key blocks and orphan PEM tails."""
  spans = _find_pem_spans(text)
  return _apply_redaction_spans(text, spans) if spans else text


def redact_text(text: str, patterns: list[re.Pattern[str]]) -> str:
  out = redact_key_blocks(text)
  low_cache: list[str | None] = [None]
  for pat in patterns:
    if _pat_may_match(pat, out, low_cache):
      new_out = pat.sub("[REDACTED]", out)
      if new_out != out:
        out, low_cache[0] = new_out, None
  extra_spans = _find_cred_assign_spans(out) + _find_cli_flag_secret_spans(out)
  if extra_spans:
    out = _apply_redaction_spans(out, extra_spans)
  if "\x00" in out:
    idx_map = [i for i, ch in enumerate(out) if ch != "\x00"]
    nul_stripped = "".join(out[i] for i in idx_map)
    spans = [(idx_map[s], idx_map[e - 1] + 1) for s, e in _find_secret_spans(nul_stripped, patterns) if s < e <= len(idx_map)]
    spans.extend(_find_secret_spans(out.replace("\x00", " "), patterns))
    if spans:
      out = _apply_redaction_spans(out, spans)
  return out


def is_sensitive_unredacted_pair(key: Any, val: Any) -> bool:
  if not isinstance(key, str) or val is None or isinstance(val, bool) or val in ("", "[REDACTED]", [], (), {}):
    return False
  cands = (key, key.strip(), key.replace("\x00", ""), key.replace("\x00", "").strip(), key.replace("\x00", " ").strip()) if ("\x00" in key or key != key.strip()) else (key,)
  low = next((c.lower() for c in cands if c and SENSITIVE_KEY_RE.match(c)), "")
  if not low or low in _PROSE_COMPOUND_KEYS:
    return False
  if isinstance(val, str):
    return not ("api" not in low and _is_numeric_token_metric_key(low) and _is_json_metric_number(val))
  if isinstance(val, (int, float)):
    return not ("api" not in low and _is_numeric_token_metric_key(low) and _is_json_metric_number(str(val)))
  return isinstance(val, (list, tuple, dict))


def redact_obj(obj: Any, patterns: list[re.Pattern[str]]) -> Any:
  if isinstance(obj, str):
    return redact_text(obj, patterns)
  if not isinstance(obj, (list, tuple, dict)):
    return obj
  root_box: list[Any] = [None]
  stack: list[tuple[Any, Any, Any, bool, bool]] = [(root_box, 0, obj, False, False)]
  while stack:
    parent, slot, val, is_dict, raw_done = stack.pop()
    if raw_done:
      res: Any = val
    elif isinstance(val, str):
      res = redact_text(val, patterns)
    elif isinstance(val, (list, tuple)):
      res = [None] * len(val)
      for idx in range(len(val) - 1, -1, -1):
        stack.append((res, idx, val[idx], False, False))
    elif isinstance(val, dict):
      res = {}
      for k, v in reversed(list(val.items())):
        rk = redact_text(k, patterns) if isinstance(k, str) else k
        if is_sensitive_unredacted_pair(k, v):
          stack.append((res, rk, "[REDACTED]", True, True))
        else:
          stack.append((res, rk, v, True, False))
    else:
      res = val
    if is_dict:
      if slot in parent and type(parent[slot]) is int and type(res) is int:
        parent[slot] = parent[slot] + res
      else:
        parent[slot] = res
    else:
      parent[slot] = res
  return root_box[0]


def find_secret_matches(text: str, patterns: list[re.Pattern[str]]) -> list[int]:
  variants = (
      [text, text.replace("\x00", ""), text.replace("\x00", " ")]
      if "\x00" in text
      else [text]
  )
  hits: list[int] = []
  if any(_find_pem_spans(v) for v in variants):
    hits.append(1)
  if any(_find_cred_assign_spans(v) or _find_cli_flag_secret_spans(v) for v in variants):
    hits.append(2)
  low_caches: list[list[str | None]] = [[None] for _ in variants]
  for idx, pat in enumerate(patterns, start=3):
    if any(_pat_may_match(pat, v, lc) and pat.search(v) for v, lc in zip(variants, low_caches)):
      hits.append(idx)
  return hits


def validate_header_field(name: str, value: str) -> str | None:
  if "\r" in value or "\n" in value or "\x00" in value:
    return f"Header field {name!r} must not contain CR, LF, or NUL"
  return None


def sanitize_header_value(value: str, patterns: list[re.Pattern[str]]) -> str:
  cleaned = re.sub(r"[\r\n\x00]+", " ", value).strip()
  return re.sub(r"[\r\n\x00]+", " ", redact_text(cleaned, patterns))


def _has_control_chars(value: str) -> bool:
  return any(
      ord(ch) < 0x20
      or ord(ch) == 0x7F
      or 0x80 <= ord(ch) <= 0x9F
      or ch in ("\u2028", "\u2029")
      for ch in value
  )


def _valid_env_home() -> tuple[str | None, str | None]:
  env_home = os.environ.get("HOME", "")
  if _has_control_chars(env_home):
    return None, "Invalid HOME environment variable"
  if not env_home.strip():
    return None, "HOME is unset or empty"
  if env_home.strip().startswith(("-", "~")):
    return None, f"Invalid HOME {env_home!r}"
  return env_home, None


def _expand_tilde(raw_path: str) -> tuple[Path | None, str | None]:
  """Expand '~' or '~/...' using validated HOME; reject ~otheruser and control chars."""
  if _has_control_chars(raw_path):
    return None, "contains control character"
  if raw_path.strip() == "":
    return None, "path is empty"
  if raw_path.startswith("~"):
    if raw_path != "~" and not raw_path.startswith(("~/", "~" + os.sep)):
      return None, "~user expansion is disallowed"
    env_home, err = _valid_env_home()
    if err or env_home is None:
      return None, err or "HOME is unset or empty"
    rest = raw_path[2:].lstrip("/" + os.sep) if len(raw_path) > 1 else ""
    return (Path(env_home) / rest if rest else Path(env_home)), None
  return Path(raw_path), None


def _normalize_path(
    raw_path: str, *, reject_leading_dash: bool = False
) -> tuple[Path | None, str | None]:
  cand, err = _expand_tilde(raw_path)
  if err or cand is None:
    return None, err or "invalid path"
  if reject_leading_dash and raw_path.lstrip().startswith("-"):
    return None, "must not start with '-'"
  try:
    return cand.resolve(), None
  except (OSError, ValueError, RuntimeError) as exc:
    return None, str(exc)


def resolve_root_dir(raw_root: str) -> tuple[Path | None, str | None]:
  resolved, err = _normalize_path(raw_root)
  if err or resolved is None:
    return None, f"Invalid --root {raw_root!r}: {err}"
  return resolved, None


def resolve_home_dir(raw_home: str | None) -> tuple[Path | None, str | None]:
  if raw_home is not None:
    resolved, err = _normalize_path(raw_home, reject_leading_dash=True)
    if err or resolved is None:
      return None, f"Invalid --home {raw_home!r}: {err}"
  else:
    env_home, err = _valid_env_home()
    if err or env_home is None:
      return None, f"Invalid --home: {err}"
    resolved, err = _normalize_path(env_home, reject_leading_dash=True)
    if err or resolved is None:
      return None, f"Invalid --home: {err}"
  if resolved == Path(resolved.anchor):
    label = f"Invalid --home {raw_home!r}" if raw_home is not None else "Invalid --home"
    return None, f"{label}: cannot be filesystem root"
  return resolved, None


def _read_redact_file_bytes(raw_path: Path, label: str) -> tuple[bytes | None, str | None]:
  sym_err = reject_symlink_components(raw_path)
  if sym_err:
    return None, sym_err
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
  try:
    fd = os.open(str(raw_path), flags)
  except OSError as exc:
    return None, f"Cannot open --redact-file {label!r}: {exc}"
  try:
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode):
      return None, f"--redact-file is not a regular file: {label!r}"
    if st.st_size > MAX_REDACT_FILE_BYTES:
      return None, f"--redact-file exceeds {MAX_REDACT_FILE_BYTES} byte cap"
    chunks: list[bytes] = []
    total = 0
    while True:
      chunk = os.read(fd, 8192)
      if not chunk:
        break
      total += len(chunk)
      if total > MAX_REDACT_FILE_BYTES:
        return None, f"--redact-file exceeds {MAX_REDACT_FILE_BYTES} byte cap"
      chunks.append(chunk)
    return b"".join(chunks), None
  except OSError as exc:
    return None, f"Cannot read --redact-file {label!r}: {exc}"
  finally:
    os.close(fd)


def load_redact_patterns(
    redact_file: str | None,
) -> tuple[list[re.Pattern[str]] | None, Path | None, str | None]:
  """Load built-in patterns plus literal-escaped entries from --redact-file."""
  patterns = list(BUILTIN_REDACT_PATTERNS)
  if redact_file is None:
    return patterns, None, None
  raw_path, exp_err = _expand_tilde(redact_file)
  if exp_err or raw_path is None:
    return None, None, f"Invalid --redact-file {redact_file!r}: {exp_err}"
  try:
    raw_bytes, read_err = _read_redact_file_bytes(raw_path, redact_file)
  except (OSError, ValueError, RuntimeError) as exc:
    return None, None, f"Invalid --redact-file {redact_file!r}: {exc}"
  if read_err or raw_bytes is None:
    return None, None, read_err or "Cannot read --redact-file"

  lines = raw_bytes.decode("utf-8", errors="replace").splitlines()
  if len(lines) > MAX_REDACT_LINES:
    return None, None, f"--redact-file exceeds {MAX_REDACT_LINES} line cap"
  for lineno, line in enumerate(lines, start=1):
    if len(line) > MAX_REDACT_LINE_CHARS:
      return None, None, f"--redact-file line {lineno} exceeds {MAX_REDACT_LINE_CHARS} char cap"
    entry = line.strip()
    if not entry or entry.startswith("#"):
      continue
    patterns.append(re.compile(re.escape(entry)))
  try:
    resolved = raw_path.resolve()
  except (OSError, ValueError, RuntimeError) as exc:
    return None, None, f"Invalid --redact-file {redact_file!r}: {exc}"
  return patterns, resolved, None


def _hardened_git_env() -> dict[str, str]:
  env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
  env["GIT_CONFIG_GLOBAL"] = os.devnull
  env["GIT_CONFIG_NOSYSTEM"] = "1"
  env["GIT_TERMINAL_PROMPT"] = "0"
  env["GIT_NO_LAZY_FETCH"] = "1"
  return env


def find_git_ancestor(cwd: Path) -> Path | None:
  cur = cwd.resolve()
  for _ in range(64):
    if (cur / ".git").exists():
      return cur
    if cur.parent == cur:
      break
    cur = cur.parent
  return None


def _resolve_git_bin(
    cwd: Path, git_top: Path | None = None
) -> tuple[str | None, str | None]:
  effective_top = git_top if git_top is not None else find_git_ancestor(cwd)
  git_bin, in_repo = resolve_external_tool("git", cwd, effective_top)
  if git_bin:
    return git_bin, None
  if in_repo:
    return None, "Refusing repo-local git binary"
  return None, "git executable not found on PATH"


def _discover_git_filter_overrides(
    git_bin: str, cwd: Path, env: dict[str, str], timeout: int
) -> tuple[list[str] | None, int, str]:
  cfg_cmd = [
      git_bin, "--no-optional-locks", "config", "--includes",
      "--name-only", "-z", "--get-regexp", r"^filter\..*\.(clean|smudge|process)$",
  ]
  try:
    proc = subprocess.run(
        cfg_cmd, cwd=str(cwd), capture_output=True, encoding="utf-8",
        errors="replace", timeout=timeout, check=False, env=env,
    )
  except subprocess.TimeoutExpired:
    return None, 124, f"Timed out discovering git filters after {timeout}s"
  except OSError as exc:
    return None, 127, str(exc)
  if proc.returncode == 1:
    return [], 0, ""
  if proc.returncode != 0:
    return None, proc.returncode, (
        f"git filter config discovery failed (rc={proc.returncode}): {proc.stderr.strip()}"
    )
  overrides: list[str] = []
  seen_keys: set[str] = set()
  seen_prefixes: set[str] = set()
  for key in (entry.strip() for entry in proc.stdout.split("\x00") if entry.strip()):
    if "=" in key or "\n" in key or "\r" in key:
      return None, 128, f"Refusing unsafe git filter config key: {key!r}"
    if key not in seen_keys:
      seen_keys.add(key)
      overrides.extend(["-c", f"{key}="])
    prefix = key.rsplit(".", 1)[0]
    if prefix not in seen_prefixes:
      seen_prefixes.add(prefix)
      overrides.extend(["-c", f"{prefix}.required=false"])
  return overrides, 0, ""


def git_run(
    args: list[str],
    cwd: Path,
    timeout: int = 25,
    git_top: Path | None = None,
) -> tuple[int, str, str]:
  """Run git with stripped GIT_* env, external binary, and neutralized filters."""
  git_bin, bin_err = _resolve_git_bin(cwd, git_top=git_top)
  if bin_err or not git_bin:
    return 127, "", bin_err or "git executable not found"
  env = _hardened_git_env()
  safe_args = list(args)
  if safe_args and safe_args[0] == "diff":
    extras: list[str] = []
    if "--no-ext-diff" not in safe_args:
      extras.append("--no-ext-diff")
    if "--no-textconv" not in safe_args:
      extras.append("--no-textconv")
    if extras:
      safe_args = ["diff", *extras, *safe_args[1:]]
  filter_overrides: list[str] = []
  if safe_args and safe_args[0] not in {"config", "rev-parse"}:
    discovered, d_rc, d_err = _discover_git_filter_overrides(git_bin, cwd, env, timeout)
    if discovered is None:
      return d_rc, "", d_err
    filter_overrides = discovered
  cmd = [
      git_bin,
      "--no-optional-locks",
      "-c", "core.fsmonitor=false",
      "-c", "diff.external=",
      "-c", "core.hooksPath=/dev/null",
      "-c", "log.showSignature=false",
      "-c", "core.pager=cat",
      "-c", "status.submoduleSummary=false",
      "-c", "diff.ignoreSubmodules=all",
      *filter_overrides,
      *safe_args,
  ]
  try:
    proc = subprocess.run(
        cmd,
        cwd=str(cwd),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
        check=False,
        env=env,
    )
    return proc.returncode, proc.stdout, proc.stderr
  except subprocess.TimeoutExpired:
    return 124, "", f"Timed out after {timeout}s"
  except OSError as exc:
    return 127, "", str(exc)


def detect_git_top(root: Path) -> Path | None:
  rc, out, _ = git_run(["rev-parse", "--show-toplevel"], root, timeout=15)
  top = out.rstrip("\r\n")
  if rc == 0 and top:
    return Path(top).resolve()
  return None


def _is_relative_to(path: Path, base: Path) -> bool:
  try:
    path.relative_to(base)
    return True
  except ValueError:
    return False


def _os_ancestor_symlinks() -> set[Path]:
  """Collect OS-owned root symlink prefixes (e.g. /var -> /private/var on macOS)."""
  allowed: set[Path] = set()
  if sys.platform == "darwin":
    try:
      for entry in Path("/").iterdir():
        if entry.is_symlink() and os.readlink(entry).lstrip("/").startswith("private/"):
          allowed.add(entry)
    except OSError:
      pass
  return allowed


def reject_symlink_components(raw_path: Path) -> str | None:
  os_allowed = _os_ancestor_symlinks()
  full = raw_path if raw_path.is_absolute() else (Path.cwd() / raw_path)
  parts = full.parts
  if not parts:
    return f"Invalid path: {raw_path}"
  cur = Path(parts[0])
  for idx, part in enumerate(parts[1:], start=1):
    is_leaf = idx == len(parts) - 1
    if part == ".":
      continue
    if part == "..":
      cur = cur.parent
      continue
    cur = cur / part
    if cur.is_symlink() and (is_leaf or cur not in os_allowed):
      return f"Refusing symlinked path component: {cur}"
  if cur.is_symlink():
    return f"Refusing symlinked path: {cur}"
  return None


def _check_home_confinement(
    state_dir: Path, base_home: Path, allow_audit_subdir: bool, label: str
) -> str | None:
  if _is_relative_to(base_home, state_dir):
    return f"Refusing --state-dir equal to or ancestor of {label} directory: {state_dir}"
  raw_fyr_cfg = base_home / ".config" / "fyr"
  raw_audit = raw_fyr_cfg / "audit"
  fyr_cfg = raw_fyr_cfg.resolve()
  if _is_relative_to(fyr_cfg, state_dir) or _is_relative_to(raw_fyr_cfg, state_dir):
    return f"Refusing --state-dir equal to or ancestor of {label} fyr config directory: {state_dir}"
  if _is_relative_to(state_dir, fyr_cfg):
    rel = state_dir.relative_to(fyr_cfg)
    if not allow_audit_subdir:
      return f"Refusing --state-dir inside {label} fyr config directory: {state_dir}"
    if raw_fyr_cfg.is_symlink() or raw_audit.is_symlink():
      return f"Refusing --state-dir inside {label} fyr config while audit/ is a symlink: {state_dir}"
    if len(rel.parts) != 2 or rel.parts[0] != "audit":
      return (
          f"Refusing --state-dir under fyr config outside audit/<subdir>: {state_dir}"
      )
  for raw_dir, desc in (
      (base_home / ".gemini", ".gemini directory"),
      (base_home / ".config" / "sh-agent", "legacy config directory"),
  ):
    resolved_dir = raw_dir.resolve()
    if (
        _is_relative_to(state_dir, resolved_dir)
        or _is_relative_to(resolved_dir, state_dir)
        or _is_relative_to(raw_dir, state_dir)
    ):
      return f"Refusing --state-dir targeting or enclosing {label} {desc}: {state_dir}"
  return None


def _check_repo_confinement(state_dir: Path, root: Path | None, git_top: Path | None) -> str | None:
  bases: list[Path] = []
  if root is not None:
    resolved_root = root.resolve()
    bases.append(resolved_root)
    if git_top is None and resolved_root.is_dir():
      git_top = detect_git_top(resolved_root) or find_git_ancestor(resolved_root)
  if git_top is not None:
    resolved_top = git_top.resolve()
    if resolved_top not in bases:
      bases.append(resolved_top)
  for base in bases:
    if _is_relative_to(state_dir, base):
      return f"Refusing --state-dir inside audited repository: {state_dir} is inside {base}"
    if _is_relative_to(base, state_dir):
      return f"Refusing --state-dir enclosing audited repository: {state_dir} is an ancestor of {base}"
  return None


def validate_state_dir(
    raw_state_dir: str,
    home_dir: Path,
    root: Path | None,
    git_top: Path | None = None,
    explicit_home: bool = False,
) -> tuple[Path | None, str | None]:
  raw_path, exp_err = _expand_tilde(raw_state_dir)
  if exp_err or raw_path is None:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exp_err}"
  try:
    sym_err = reject_symlink_components(raw_path)
    if sym_err:
      return None, sym_err
    state_dir = raw_path.resolve()
  except (OSError, ValueError, RuntimeError) as exc:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exc}"
  if state_dir == state_dir.parent:
    return None, f"Refusing filesystem root as --state-dir: {state_dir}"

  repo_err = _check_repo_confinement(state_dir, root, git_top)
  if repo_err:
    return None, repo_err

  home_resolved = home_dir.resolve()
  env_home_raw = os.environ.get("HOME", "")
  if env_home_raw and _has_control_chars(env_home_raw):
    return None, "Invalid HOME environment variable"
  try:
    real_home = Path.home().resolve()
  except (OSError, ValueError, RuntimeError):
    return None, "Unable to resolve real HOME directory"
  err = _check_home_confinement(state_dir, home_resolved, allow_audit_subdir=True, label="home")
  if err:
    return None, err
  if home_resolved != real_home:
    err = _check_home_confinement(
        state_dir, real_home, allow_audit_subdir=not explicit_home, label="real-home"
    )
    if err:
      return None, err
  return state_dir, None


def ensure_secure_dir(path: Path) -> str | None:
  sym_err = reject_symlink_components(path)
  if sym_err:
    return sym_err
  missing: list[Path] = []
  cur = path
  while not cur.exists() and not cur.is_symlink():
    missing.append(cur)
    if cur.parent == cur:
      break
    cur = cur.parent
  if cur.is_symlink():
    return f"Refusing symlinked directory component: {cur}"
  for d in reversed(missing):
    try:
      os.mkdir(d, 0o700)
    except FileExistsError:
      pass
    except OSError as exc:
      return f"Cannot create directory {d}: {exc}"
  flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
  try:
    fd = os.open(str(path), flags)
  except OSError as exc:
    return f"Refusing non-directory or symlinked path {path}: {exc}"
  try:
    st = os.fstat(fd)
    if not stat.S_ISDIR(st.st_mode):
      return f"Path is not a directory: {path}"
    if hasattr(os, "fchmod"):
      os.fchmod(fd, 0o700)
    else:
      os.chmod(path, 0o700)
  except OSError as exc:
    return f"Cannot enforce 0700 on {path}: {exc}"
  finally:
    os.close(fd)
  return None


def _open_private_temp(path: Path) -> tuple[int, Path | None, str | None]:
  flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
  for _ in range(5):
    cand = path.parent / f".{path.name}.tmp.{os.getpid()}.{secrets.token_hex(6)}"
    try:
      return os.open(str(cand), flags, 0o600), cand, None
    except FileExistsError:
      continue
    except OSError as exc:
      return -1, None, f"Cannot create temp file for {path}: {exc}"
  return -1, None, f"Cannot allocate unique temp file for {path}"


def write_private_text(path: Path, content: str) -> tuple[int, str | None]:
  sym_err = reject_symlink_components(path)
  if sym_err:
    return 0, sym_err
  fd, tmp_path, open_err = _open_private_temp(path)
  if open_err or fd < 0 or tmp_path is None:
    return 0, open_err or f"Cannot open temp file for {path}"
  try:
    try:
      if hasattr(os, "fchmod"):
        os.fchmod(fd, 0o600)
      data = content.encode("utf-8", errors="replace")
      view = memoryview(data)
      written = 0
      while written < len(data):
        n = os.write(fd, view[written:])
        if n <= 0:
          return 0, f"Short write to {path}"
        written += n
      size = os.fstat(fd).st_size
    finally:
      os.close(fd)
      fd = -1
    try:
      st = os.lstat(path)
      if stat.S_ISLNK(st.st_mode):
        return 0, f"Refusing symlinked destination: {path}"
      if not stat.S_ISREG(st.st_mode):
        return 0, f"Refusing non-regular destination: {path}"
    except FileNotFoundError:
      pass
    os.replace(str(tmp_path), str(path))
    tmp_path = None
    return size, None
  except OSError as exc:
    return 0, f"Failed writing {path}: {exc}"
  finally:
    if tmp_path is not None:
      try:
        os.unlink(str(tmp_path))
      except OSError:
        pass


def read_private_nonbinary(path: Path) -> tuple[str | None, bool, str | None]:
  """Read a regular non-symlink file; returns (text, has_nul, error)."""
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
  try:
    fd = os.open(str(path), flags)
  except OSError as exc:
    return None, False, str(exc)
  try:
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode):
      return None, False, f"Not a regular file: {path}"
    chunks: list[bytes] = []
    while True:
      chunk = os.read(fd, 65536)
      if not chunk:
        break
      chunks.append(chunk)
    raw = b"".join(chunks)
  except OSError as exc:
    return None, False, str(exc)
  finally:
    os.close(fd)
  has_nul = b"\x00" in raw
  return raw.decode("utf-8", errors="replace"), has_nul, None


def is_inside_repo(bin_path: str, root: Path, git_top: Path | None) -> bool:
  if (
      not bin_path
      or _has_control_chars(bin_path)
      or bin_path.startswith("~")
      or not os.path.isabs(bin_path)
  ):
    return True
  norm_abs = os.path.abspath(bin_path)
  raw_abs = Path(norm_abs)
  try:
    resolved = Path(bin_path).resolve()
    resolved_norm = raw_abs.resolve()
    bases = [root.resolve(), Path(os.path.abspath(str(root)))]
    if git_top is not None:
      bases.extend([git_top.resolve(), Path(os.path.abspath(str(git_top)))])
  except (OSError, ValueError, RuntimeError):
    return True
  candidates = (resolved, raw_abs, resolved_norm)
  return any(
      _is_relative_to(cand, b) for cand in candidates for b in bases
  )


def resolve_external_tool(
    name: str, root: Path, git_top: Path | None
) -> tuple[str | None, bool]:
  """Resolve tool via PATH and refuse relative, tilde, control-char, or repo-local binaries."""
  found = shutil.which(name)
  if not found:
    return None, False
  if (
      _has_control_chars(found)
      or found.startswith("~")
      or not os.path.isabs(found)
      or is_inside_repo(found, root, git_top)
  ):
    return None, True
  return os.path.abspath(found), False
