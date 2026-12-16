#!/usr/bin/env python3
"""Shared inline SVG XML and CSS validation helpers for architecture-diagrams scripts."""

import sys

sys.dont_write_bytecode = True

import re
import urllib.parse
import xml.etree.ElementTree as ET

DISALLOWED_SVG_TAGS = {
    "script",
    "foreignobject",
    "iframe",
    "object",
    "embed",
    "animate",
    "animatetransform",
    "animatemotion",
    "set",
    "handler",
    "listener",
}

SVG_FUNCIRI_ATTRS = frozenset({
    "clip",
    "clip-path",
    "color-profile",
    "cursor",
    "fill",
    "filter",
    "marker",
    "marker-end",
    "marker-mid",
    "marker-start",
    "mask",
    "mask-image",
    "shape-inside",
    "shape-subtract",
    "stroke",
})


def _css_unescape(val):
    def _hex_sub(m):
        cp = int(m.group(1), 16)
        return chr(cp) if 0 < cp <= 0x10FFFF else "\ufffd"

    # CSS Syntax Level 3 § 3.3: normalize CRLF/CR/FF to LF before escape handling.
    out = val.replace("\r\n", "\n").replace("\r", "\n").replace("\f", "\n").replace("\x00", "\ufffd")
    out = out.replace("\\\n", "")
    out = re.sub(r"\\([0-9a-fA-F]{1,6})[ \t\n]?", _hex_sub, out)
    return re.sub(r"\\(.)", r"\1", out)


def _svg_variants(val, decode_css=False):
    out = [val, urllib.parse.unquote(val)]
    if decode_css:
        unesc = _css_unescape(val)
        out.extend((unesc, urllib.parse.unquote(unesc)))
    return out


def _svg_has_unsafe_scheme(val, decode_css=False):
    for cand in _svg_variants(val, decode_css=decode_css):
        compact = re.sub(r"[\x00-\x20\x7f]+", "", cand).lower()
        if "javascript:" in compact or "data:" in compact or "vbscript:" in compact:
            return True
    return False


def _svg_has_external_url(val, decode_css=False):
    for cand in _svg_variants(val, decode_css=decode_css):
        compact = re.sub(r"[\x00-\x20\x7f]+", "", cand).lower()
        if "http://" in compact or "https://" in compact or "file:" in compact or "//" in compact:
            return True
    return False


def _svg_has_disallowed_css(val):
    for cand in _svg_variants(val, decode_css=True):
        low = cand.lower()
        if "/*" in low or "*/" in low:
            return True
        if re.search(r"@\s*import\b", low):
            return True
        if re.search(r"(?<![a-z0-9_-])(?:-webkit-)?image-set\s*\(", low):
            return True
        if re.search(r"(?<![a-z0-9_-])src\s*\(", low):
            return True
        for m in re.finditer(r"(?<![a-z0-9_-])url\s*\(", low):
            close = low.find(")", m.end())
            if close == -1:
                return True
            inner = low[m.end():close].strip()
            if len(inner) >= 2 and inner[0] == inner[-1] and inner[0] in ("'", '"'):
                inner = inner[1:-1].strip()
            if not inner.startswith("#") or any(ch in inner for ch in ('"', "'", "(", ")")):
                return True
    return False


def validate_inline_svg_xml(raw_bytes):
    try:
        svg_text = raw_bytes.decode("utf-8")
    except UnicodeDecodeError:
        return False, "inline SVG is not valid UTF-8"
    if re.search(r"<!\s*(?:DOCTYPE|ENTITY)\b", svg_text, re.IGNORECASE):
        return False, "DOCTYPE/ENTITY declarations are not allowed in inline SVG"
    if re.search(r"<\?(?!xml(?:\s|\?>))", svg_text, re.IGNORECASE):
        return False, "disallowed processing instruction in inline SVG"
    try:
        root = ET.fromstring(svg_text)
    except ET.ParseError as exc:
        return False, f"invalid SVG XML: {exc}"
    root_local = root.tag.rsplit("}", 1)[-1].lower()
    if root_local != "svg":
        return False, f"root element <{root_local}> is not <svg>"
    root_has_ns = root.tag.startswith("{")
    if root_has_ns and root.tag[1:].split("}", 1)[0] != "http://www.w3.org/2000/svg":
        return False, "unexpected XML namespace on <svg> root"
    for el in root.iter():
        if not isinstance(el.tag, str):
            return False, "unexpected non-element node in inline SVG"
        if el.tag.startswith("{"):
            el_ns, local_tag = el.tag[1:].split("}", 1)
            if el_ns != "http://www.w3.org/2000/svg":
                return False, f"unexpected XML namespace {el_ns!r} on <{local_tag}> in inline SVG"
            local_tag = local_tag.lower()
        else:
            if root_has_ns:
                return False, f"unexpected unnamespaced element <{el.tag}> inside namespaced <svg>"
            local_tag = el.tag.lower()
        if local_tag in DISALLOWED_SVG_TAGS:
            return False, f"disallowed element <{local_tag}> in inline SVG"
        for attr_name, attr_val in el.attrib.items():
            attr_local = attr_name.rsplit("}", 1)[-1].lower()
            if attr_local.startswith("on"):
                return False, f"disallowed event attribute {attr_local!r} in inline SVG"
            is_css_attr = attr_local == "style"
            if _svg_has_unsafe_scheme(attr_val, decode_css=is_css_attr):
                return False, f"disallowed active URI scheme in attribute {attr_local!r}"
            is_xmlns = attr_local == "xmlns" or attr_name.startswith("xmlns:") or attr_name.startswith("{http://www.w3.org/2000/xmlns/}")
            if not is_xmlns and _svg_has_external_url(attr_val, decode_css=is_css_attr):
                return False, f"external URL in attribute {attr_local!r} is not allowed"
            if not is_xmlns and attr_local in ("href", "src"):
                target = attr_val.strip()
                if target and not target.startswith("#"):
                    return False, f"non-fragment URL in attribute {attr_local!r} is not allowed"
            if (is_css_attr or (not is_xmlns and attr_local in SVG_FUNCIRI_ATTRS)) and _svg_has_disallowed_css(attr_val):
                return False, f"disallowed CSS @import or non-fragment url() in attribute {attr_local!r}"
        for txt in (el.text, el.tail):
            if txt:
                if _svg_has_unsafe_scheme(txt, decode_css=(local_tag == "style")):
                    return False, "disallowed active URI scheme in inline SVG text"
        if local_tag == "style":
            if len(el) > 0:
                return False, "child elements are not allowed inside <style>"
            style_text = "".join(el.itertext())
            if style_text:
                if _svg_has_unsafe_scheme(style_text, decode_css=True):
                    return False, "disallowed active URI scheme in <style>"
                if _svg_has_external_url(style_text, decode_css=True):
                    return False, "external URL in <style> is not allowed"
                if _svg_has_disallowed_css(style_text):
                    return False, "disallowed CSS @import or non-fragment url() in <style>"
    return True, "ok"
