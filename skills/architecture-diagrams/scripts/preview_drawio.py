#!/usr/bin/env python3
"""Zero-dependency structural SVG preview renderer (and optional PNG exporter) for .drawio XML.

Renders zones, rounded Product Cards, doubleRect stacked cards, validated inline SVG
icons, provider vector badges for native stencils, wrapped HTML labels, orthogonal
connectors with explicit anchors/waypoints, and legends so diagrams can be visually
verified even without Draw.io Desktop installed.
"""

import sys

sys.dont_write_bytecode = True

import argparse
import base64
import html
import html.parser
import json
import math
import pathlib
import re
import shutil
import subprocess
import urllib.parse
import xml.etree.ElementTree as ET

CATALOG_PATH = pathlib.Path(__file__).resolve().parent.parent / "references" / "icon-catalog.json"
_AZURE2_CATALOG_CACHE = None
SAFE_LABEL_HTML_TAGS = frozenset({
    "b", "br", "div", "em", "font", "i", "p", "small", "span", "strong", "sub", "sup", "u",
})
SAFE_LABEL_HTML_ATTRS = frozenset({"align", "class", "color", "dir", "face", "size", "style"})
SAFE_MXFILE_ATTRS = frozenset({"agent", "compressed", "etag", "host", "modified", "pages", "type", "version"})
SAFE_DIAGRAM_ATTRS = frozenset({"id", "name"})
SAFE_MODEL_ATTRS = frozenset({
    "arrows", "background", "connect", "dx", "dy", "fold", "grid", "gridSize",
    "guides", "math", "page", "pageHeight", "pageScale", "pageWidth", "shadow", "tooltips",
})
SAFE_WRAPPER_ATTRS = frozenset({"id", "label", "link", "tooltip"})
SAFE_CELL_ATTRS = frozenset({"connectable", "edge", "id", "parent", "source", "style", "target", "value", "vertex"})
SAFE_MODEL_NUM_RE = re.compile(r"^[0-9.+-]+$")

SAFE_COLOR_RE = re.compile(r"^(#[0-9a-fA-F]{3,8}|[a-zA-Z]{3,20}|none)$")
SAFE_DASH_RE = re.compile(r"^[0-9.,\s]+$")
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


def parse_float(val, default, lo=None, hi=None):
    try:
        n = float(val)
        if not math.isfinite(n):
            return default
    except (TypeError, ValueError):
        return default
    if lo is not None:
        n = max(lo, n)
    if hi is not None:
        n = min(hi, n)
    return n


def safe_color(val, default):
    if not val:
        return default
    val = val.strip()
    return val if SAFE_COLOR_RE.match(val) else default


def esc_attr(val):
    return html.escape(str(val), quote=True)


def parse_style(style_str):
    out = {}
    bare = set()
    for part in style_str.split(";"):
        part = part.strip()
        if not part:
            continue
        if "=" in part:
            k, v = part.split("=", 1)
            out[k.strip()] = v.strip()
        else:
            bare.add(part)
    return out, bare


def parse_label_lines(raw_val):
    """Parse simple Draw.io HTML labels into list of (text, bold, color, size)."""
    if not raw_val:
        return []
    text = raw_val.replace("\r\n", "\n")
    parts = re.split(r"<br\s*/?>|\n", text, flags=re.IGNORECASE)
    lines = []
    for p in parts:
        bold = bool(re.search(r"<b>|<strong>", p, flags=re.IGNORECASE))
        m_col = re.search(r'color\s*[:=]\s*["\']?(#[0-9a-fA-F]{3,6})', p)
        m_sz = re.search(r"font-size\s*:\s*([0-9.]+)px", p)
        clean = html.unescape(re.sub(r"<[^>]+>", "", p)).strip()
        if clean:
            col = safe_color(m_col.group(1), None) if m_col else None
            sz = parse_float(m_sz.group(1), None, lo=5.0, hi=48.0) if m_sz else None
            lines.append((clean, bold, col, sz))
    return lines


def wrap_text(text, max_chars):
    if max_chars <= 4 or len(text) <= max_chars:
        return [text]
    words = text.split(" ")
    out, cur = [], ""
    for w in words:
        if not cur:
            cur = w
        elif len(cur) + 1 + len(w) <= max_chars:
            cur += " " + w
        else:
            out.append(cur)
            cur = w
    if cur:
        out.append(cur)
    return out


def sanitize_inline_svg_b64(payload):
    """Strictly validate base64 SVG payload via XML parsing and reject active/external content."""
    try:
        raw_bytes = base64.b64decode(payload, validate=True)
    except Exception:
        return None
    ok, _ = validate_inline_svg_xml(raw_bytes)
    if not ok:
        return None
    return base64.b64encode(raw_bytes).decode("ascii")


def _bad_image_badge(x, y, w, h):
    return (
        f'  <rect x="{x:.1f}" y="{y:.1f}" width="{w:.1f}" height="{h:.1f}" rx="4" fill="#EA4335"/>'
        f'  <text x="{x + w/2:.1f}" y="{y + h/2 + 3:.1f}" text-anchor="middle" font-size="7.5" font-weight="700" fill="#FFFFFF">BAD</text>'
    )


def render_stencil_badge(x, y, w, h, st):
    """Render a clean vector emblem for native Draw.io stencils in the structural preview."""
    shape = st.get("shape", "")
    img = st.get("image", "")
    if img:
        if img.startswith("data:image/svg+xml,"):
            clean_b64 = sanitize_inline_svg_b64(img[len("data:image/svg+xml,"):])
            if clean_b64:
                return (
                    f'  <image x="{x:.1f}" y="{y:.1f}" width="{w:.1f}" height="{h:.1f}" '
                    f'preserveAspectRatio="xMidYMid meet" href="data:image/svg+xml;base64,{clean_b64}"/>'
                )
            return _bad_image_badge(x, y, w, h)
        if img.startswith("img/lib/azure2/"):
            azure2 = _load_azure2_catalog()
            if azure2 is not None and img in azure2:
                bg = "#0078D4"
                tag = pathlib.Path(img).stem[:3].upper()
                return (
                    f'  <rect x="{x:.1f}" y="{y:.1f}" width="{w:.1f}" height="{h:.1f}" rx="5" fill="{esc_attr(bg)}"/>'
                    f'  <text x="{x + w/2:.1f}" y="{y + h/2 + 3:.1f}" text-anchor="middle" font-size="7.5" font-weight="700" fill="#FFFFFF">{html.escape(tag)}</text>'
                )
        return _bad_image_badge(x, y, w, h)

    if shape == "mxgraph.gcp2.users":
        col = safe_color(st.get("fillColor"), "#202124")
        cx = x + w / 2
        cy_head = y + h * 0.34
        r = min(w, h) * 0.21
        body_y = y + h * 0.58
        bw = w * 0.72
        return (
            f'  <g fill="{esc_attr(col)}">'
            f'<circle cx="{cx:.1f}" cy="{cy_head:.1f}" r="{r:.1f}"/>'
            f'<path d="M {cx - bw/2:.1f} {y + h - 2:.1f} '
            f'Q {cx - bw/2:.1f} {body_y:.1f} {cx:.1f} {body_y:.1f} '
            f'Q {cx + bw/2:.1f} {body_y:.1f} {cx + bw/2:.1f} {y + h - 2:.1f} Z"/>'
            "</g>"
        )

    if shape.startswith("mxgraph.gcp3."):
        bg = safe_color(st.get("fillColor"), "#4285F4")
        tag = shape[len("mxgraph.gcp3."):][:4].upper()
    elif shape.startswith("mxgraph.gcp2."):
        bg = safe_color(st.get("fillColor"), "#5F6368")
        tag = shape[len("mxgraph.gcp2."):][:3].upper()
    elif shape.startswith("mxgraph.kubernetes."):
        bg = safe_color(st.get("fillColor"), "#326CE5")
        tag = st.get("prIcon", "k8s")[:4].upper()
    elif shape.startswith("mxgraph.aws4."):
        cand = safe_color(st.get("fillColor"), "#ED7100")
        bg = "#ED7100" if cand.lower() in ("#232f3e", "none") else cand
        tag = st.get("resIcon", shape).split(".")[-1][:4].upper()
    elif shape.startswith("mxgraph.cisco19."):
        bg = "#005073"
        tag = st.get("prIcon", shape.split(".")[-1])[:3].upper()
    else:
        return ""

    if shape.startswith("mxgraph.kubernetes."):
        cx, cy = x + w / 2, y + h / 2
        rx, ry = w * 0.46, h * 0.46
        pts = (
            f"{cx:.1f},{cy-ry:.1f} {cx+rx:.1f},{cy-ry*0.45:.1f} "
            f"{cx+rx*0.85:.1f},{cy+ry*0.75:.1f} {cx:.1f},{cy+ry:.1f} "
            f"{cx-rx*0.85:.1f},{cy+ry*0.75:.1f} {cx-rx:.1f},{cy-ry*0.45:.1f}"
        )
        return (
            f'  <polygon points="{pts}" fill="{esc_attr(bg)}" stroke="#FFFFFF" stroke-width="1"/>'
            f'  <text x="{cx:.1f}" y="{cy + 3:.1f}" text-anchor="middle" font-size="7.5" font-weight="700" fill="#FFFFFF">{html.escape(tag)}</text>'
        )

    return (
        f'  <rect x="{x:.1f}" y="{y:.1f}" width="{w:.1f}" height="{h:.1f}" rx="5" fill="{esc_attr(bg)}"/>'
        f'  <text x="{x + w/2:.1f}" y="{y + h/2 + 3:.1f}" text-anchor="middle" font-size="7.5" font-weight="700" fill="#FFFFFF">{html.escape(tag)}</text>'
    )


def anchor_point(rect, x_frac, y_frac):
    x, y, w, h = rect
    return (x + w * x_frac, y + h * y_frac)


def route_orthogonal(p1, p2, exit_xy, entry_xy, waypoints):
    pts = [p1]
    if waypoints:
        pts.extend(waypoints)
        pts.append(p2)
        ortho = [pts[0]]
        for nxt in pts[1:]:
            prev = ortho[-1]
            if abs(prev[0] - nxt[0]) > 0.5 and abs(prev[1] - nxt[1]) > 0.5:
                ortho.append((nxt[0], prev[1]))
            ortho.append(nxt)
        return ortho

    x1, y1 = p1
    x2, y2 = p2
    if abs(x1 - x2) < 1.0 or abs(y1 - y2) < 1.0:
        return [p1, p2]
    ex, ey = exit_xy
    nx, ny = entry_xy
    horiz_exit = ex in (0.0, 1.0) and ey not in (0.0, 1.0)
    horiz_entry = nx in (0.0, 1.0) and ny not in (0.0, 1.0)
    if horiz_exit and horiz_entry:
        mx = (x1 + x2) / 2.0
        return [p1, (mx, y1), (mx, y2), p2]
    if not horiz_exit and not horiz_entry:
        my = (y1 + y2) / 2.0
        return [p1, (x1, my), (x2, my), p2]
    if horiz_exit and not horiz_entry:
        return [p1, (x2, y1), p2]
    return [p1, (x1, y2), p2]


def _is_unsafe_drawio_link(link):
    if _svg_has_unsafe_scheme(link):
        return True
    return any(
        re.sub(r"[\x00-\x20\x7f]+", "", cand).lower().startswith("file:")
        for cand in _svg_variants(link)
    )


def _load_azure2_catalog():
    global _AZURE2_CATALOG_CACHE
    if _AZURE2_CATALOG_CACHE is None:
        try:
            cat = json.loads(CATALOG_PATH.read_text(encoding="utf-8"))
            paths = cat.get("azure2", {}).get("svg_paths")
            if isinstance(paths, list) and all(isinstance(p, str) for p in paths):
                _AZURE2_CATALOG_CACHE = frozenset(paths)
            else:
                _AZURE2_CATALOG_CACHE = False
        except (OSError, ValueError, TypeError):
            _AZURE2_CATALOG_CACHE = False
    return _AZURE2_CATALOG_CACHE if _AZURE2_CATALOG_CACHE is not False else None


class _SafeLabelHTMLParser(html.parser.HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.bad_reasons = []

    def _check_tag(self, tag, attrs):
        tl = (tag or "").lower()
        if tl not in SAFE_LABEL_HTML_TAGS:
            self.bad_reasons.append(f"disallowed HTML tag <{tag}>")
        for k, v in attrs:
            kl = (k or "").lower()
            if kl not in SAFE_LABEL_HTML_ATTRS:
                self.bad_reasons.append(f"disallowed HTML attr {k!r} on <{tag}>")
                continue
            if not v:
                continue
            is_style = kl == "style"
            if _svg_has_unsafe_scheme(v, decode_css=is_style) or _svg_has_external_url(v, decode_css=is_style):
                self.bad_reasons.append(f"unsafe URI in HTML attr {k!r}")
            elif is_style and _svg_has_disallowed_css(v):
                self.bad_reasons.append("disallowed CSS in HTML style attr")

    def handle_starttag(self, tag, attrs):
        self._check_tag(tag, attrs)

    def handle_startendtag(self, tag, attrs):
        self._check_tag(tag, attrs)

    def handle_decl(self, decl):
        self.bad_reasons.append("disallowed HTML declaration")

    def handle_pi(self, data):
        self.bad_reasons.append("disallowed HTML processing instruction")

    def unknown_decl(self, data):
        self.bad_reasons.append("disallowed HTML declaration")


def _check_html_label_quarantine(dname, cid, text, is_html, reasons):
    if not text:
        return
    if not is_html and "<" not in text:
        return
    parser = _SafeLabelHTMLParser()
    parser.feed(text)
    parser.close()
    for tag in re.findall(r"<\s*/?\s*([a-zA-Z][a-zA-Z0-9:-]*)", text):
        if tag.lower() not in SAFE_LABEL_HTML_TAGS:
            parser.bad_reasons.append(f"disallowed HTML tag <{tag}>")
    if re.search(r"<\s*[!?]", text):
        parser.bad_reasons.append("disallowed HTML declaration/comment/PI")
    if parser.bad_reasons:
        reasons.append(f"[{dname}] {cid}: unsafe HTML label ({parser.bad_reasons[0]})")


def _check_cell_geometry_quarantine(dname, cid, cell, reasons):
    if (cell.text or "").strip():
        reasons.append(f"[{dname}] {cid}: unexpected text inside <mxCell>")
    geom_count = 0
    for ch in list(cell):
        if ch.tag != "mxGeometry":
            reasons.append(f"[{dname}] {cid}: disallowed child <{ch.tag}> inside <mxCell>")
            continue
        geom_count += 1
        if geom_count > 1:
            reasons.append(f"[{dname}] {cid}: multiple <mxGeometry> children inside <mxCell>")
        for gch in list(ch):
            if gch.tag in ("mxPoint", "mxRectangle"):
                if list(gch):
                    reasons.append(f"[{dname}] {cid}: disallowed nested children inside <{gch.tag}>")
            elif gch.tag == "Array":
                for ach in list(gch):
                    if ach.tag != "mxPoint" or list(ach):
                        reasons.append(f"[{dname}] {cid}: disallowed child <{ach.tag}> inside <Array>")
            else:
                reasons.append(f"[{dname}] {cid}: disallowed child <{gch.tag}> inside <mxGeometry>")


def _check_cell_image_quarantine(dname, cid, cell, reasons, wrapper=None):
    for ck in cell.attrib:
        if ck not in SAFE_CELL_ATTRS:
            reasons.append(f"[{dname}] {cid}: disallowed attribute {ck!r} on <mxCell>")
    style_raw = cell.get("style", "")
    if re.search(r"\bstencil\s*\(", style_raw.lower()) or re.search(r"\bstencil\s*\(", _css_unescape(style_raw).lower()):
        reasons.append(f"[{dname}] {cid}: disallowed stencil() in cell style")
    st, bare = parse_style(style_raw)
    if "placeholders" in {b.lower() for b in bare} or (st.get("placeholders") or "0").strip() not in ("", "0"):
        reasons.append(f"[{dname}] {cid}: disallowed placeholders in cell style")
    img = st.get("image", "")
    if img:
        if img.startswith("data:image/svg+xml,"):
            if sanitize_inline_svg_b64(img[len("data:image/svg+xml,"):]) is None:
                reasons.append(f"[{dname}] {cid}: rejected inline SVG in image=")
        elif img.startswith("img/lib/azure2/"):
            azure2 = _load_azure2_catalog()
            if azure2 is None or img not in azure2:
                reasons.append(f"[{dname}] {cid}: unallowlisted azure2 image= value")
        else:
            reasons.append(f"[{dname}] {cid}: disallowed image= value")
    for k, v in st.items():
        if k == "image" or not v:
            continue
        if _svg_has_unsafe_scheme(v, decode_css=True) or _svg_has_external_url(v, decode_css=True) or _svg_has_disallowed_css(v):
            reasons.append(f"[{dname}] {cid}: disallowed URI/CSS in style key {k!r}")
    for tok in bare:
        if _svg_has_unsafe_scheme(tok, decode_css=True) or _svg_has_external_url(tok, decode_css=True) or _svg_has_disallowed_css(tok):
            reasons.append(f"[{dname}] {cid}: disallowed URI/CSS in bare style token")
    is_html = st.get("html") == "1"
    _check_html_label_quarantine(dname, cid, cell.get("value") or "", is_html, reasons)
    if wrapper is not None:
        if (wrapper.text or "").strip():
            reasons.append(f"[{dname}] {cid}: unexpected text inside <{wrapper.tag}>")
        for wk in wrapper.attrib:
            if wk not in SAFE_WRAPPER_ATTRS:
                reasons.append(f"[{dname}] {cid}: disallowed attribute {wk!r} on <{wrapper.tag}>")
        _check_html_label_quarantine(dname, cid, wrapper.get("label") or "", is_html, reasons)
        tooltip = wrapper.get("tooltip") or ""
        if tooltip:
            _check_html_label_quarantine(dname, cid, tooltip, True, reasons)
    _check_cell_geometry_quarantine(dname, cid, cell, reasons)


def _collect_quarantine_reasons(diagrams):
    reasons = []
    for diag in diagrams:
        dname = diag.get("name", diag.get("id", "diagram"))
        for dk in diag.attrib:
            if dk not in SAFE_DIAGRAM_ATTRS:
                reasons.append(f"[{dname}] disallowed attribute {dk!r} on <diagram>")
        if (diag.text or "").strip():
            reasons.append(f"[{dname}] stray or compressed text inside <diagram>")
        diag_children = list(diag)
        if len(diag_children) != 1 or diag_children[0].tag != "mxGraphModel":
            reasons.append(f"[{dname}] expected exact single <mxGraphModel> inside <diagram>")
            continue
        model = diag_children[0]
        if (model.text or "").strip() or (model.tail or "").strip():
            reasons.append(f"[{dname}] unexpected text around <mxGraphModel>")
        for mk, mv in model.attrib.items():
            if mk not in SAFE_MODEL_ATTRS:
                reasons.append(f"[{dname}] disallowed attribute {mk!r} on <mxGraphModel>")
            elif mk == "background":
                if mv and not SAFE_COLOR_RE.match(mv.strip()):
                    reasons.append(f"[{dname}] disallowed background attribute on <mxGraphModel>")
            elif mk == "math":
                if mv.strip() not in ("", "0"):
                    reasons.append(f"[{dname}] disallowed math attribute on <mxGraphModel>")
            elif mv and not SAFE_MODEL_NUM_RE.match(mv.strip()):
                reasons.append(f"[{dname}] disallowed value in <mxGraphModel> attribute {mk!r}")
        model_children = list(model)
        if len(model_children) != 1 or model_children[0].tag != "root":
            reasons.append(f"[{dname}] expected exact single <root> inside <mxGraphModel>")
            continue
        rnode = model_children[0]
        if (rnode.text or "").strip() or (rnode.tail or "").strip():
            reasons.append(f"[{dname}] unexpected text around <root>")
        for node in list(rnode):
            if node.tag == "mxCell":
                _check_cell_image_quarantine(dname, node.get("id") or "", node, reasons)
            elif node.tag in ("UserObject", "object"):
                link = (node.get("link") or "").strip()
                if link and _is_unsafe_drawio_link(link):
                    reasons.append(f"[{dname}] <{node.tag}> id={node.get('id')!r}: disallowed link scheme")
                sub_children = list(node)
                sub_cells = [ch for ch in sub_children if ch.tag == "mxCell"]
                if len(sub_cells) != 1 or len(sub_children) != 1:
                    reasons.append(
                        f"[{dname}] <{node.tag}> id={node.get('id')!r}: expected exactly 1 nested <mxCell>"
                    )
                for sub in sub_cells:
                    _check_cell_image_quarantine(
                        dname, sub.get("id") or node.get("id") or "", sub, reasons, wrapper=node
                    )
            else:
                reasons.append(f"[{dname}] disallowed element <{node.tag}> inside <root>")
    return reasons


def render_diagram_svg_checked(drawio_path):
    raw_xml = pathlib.Path(drawio_path).read_text(encoding="utf-8")
    if re.search(r"<!\s*(?:DOCTYPE|ENTITY)\b", raw_xml, re.IGNORECASE):
        raise ValueError("DOCTYPE/ENTITY declarations are not allowed in .drawio XML")
    if re.search(r"<\?(?!xml(?:\s|\?>))", raw_xml, re.IGNORECASE):
        raise ValueError("Disallowed processing instruction in .drawio XML")
    root = ET.fromstring(raw_xml)
    diagrams = root.findall("diagram")
    if not diagrams:
        raise ValueError("Missing <diagram> in .drawio file")
    diag = diagrams[0]
    model = diag.find("mxGraphModel")
    if model is None:
        raise ValueError("Missing uncompressed <mxGraphModel>")
    rnode = model.find("root")
    if rnode is None:
        raise ValueError("Missing <root> inside <mxGraphModel>")

    quarantine_reasons = []
    if root.tag != "mxfile":
        quarantine_reasons.append(f"unexpected root element <{root.tag}>")
    if (root.text or "").strip():
        quarantine_reasons.append(f"unexpected text inside <{root.tag}>")
    for rk, rv in root.attrib.items():
        if rk not in SAFE_MXFILE_ATTRS:
            quarantine_reasons.append(f"disallowed attribute {rk!r} on <{root.tag}>")
        elif rk == "compressed" and rv.strip().lower() not in ("", "false", "0"):
            quarantine_reasons.append(f"disallowed compressed={rv!r} on <{root.tag}>")
    for child in list(root):
        if child.tag != "diagram":
            quarantine_reasons.append(f"disallowed element <{child.tag}> inside <{root.tag}>")
    quarantine_reasons.extend(_collect_quarantine_reasons(diagrams))

    cells = {}
    order = []
    for node in list(rnode):
        if node.tag == "mxCell":
            c = node
            cid = c.get("id")
        elif node.tag in ("UserObject", "object"):
            sub_cells = node.findall("mxCell")
            if len(sub_cells) != 1:
                continue
            c = sub_cells[0]
            cid = c.get("id") or node.get("id")
            if not c.get("value") and node.get("label"):
                c.set("value", node.get("label"))
        else:
            continue
        if cid:
            cells[cid] = c
            order.append(cid)

    abs_rect = {}

    def get_abs(cid, visiting=None):
        if cid in abs_rect:
            return abs_rect[cid]
        if cid in ("0", "1") or cid not in cells:
            return (0.0, 0.0, 0.0, 0.0)
        if visiting is None:
            visiting = set()
        if cid in visiting:
            return (0.0, 0.0, 0.0, 0.0)
        visiting.add(cid)
        c = cells[cid]
        g = c.find("mxGeometry")
        if g is None:
            abs_rect[cid] = (0.0, 0.0, 0.0, 0.0)
            return abs_rect[cid]
        px, py, pw, ph = get_abs(c.get("parent", "1"), visiting)
        if g.get("relative") == "1":
            rx = parse_float(g.get("x"), 0.0)
            ry = parse_float(g.get("y"), 0.0)
            w = parse_float(g.get("width"), 0.0, lo=0.0)
            h = parse_float(g.get("height"), 0.0, lo=0.0)
            off = g.find("mxPoint[@as='offset']")
            ox = parse_float(off.get("x"), 0.0) if off is not None else 0.0
            oy = parse_float(off.get("y"), 0.0) if off is not None else 0.0
            rect = (px + pw * rx + ox, py + ph * ry + oy, w, h)
        else:
            x = parse_float(g.get("x"), 0.0)
            y = parse_float(g.get("y"), 0.0)
            w = parse_float(g.get("width"), 0.0, lo=0.0)
            h = parse_float(g.get("height"), 0.0, lo=0.0)
            rect = (px + x, py + y, w, h)
        abs_rect[cid] = rect
        return rect

    for cid in order:
        if cells[cid].get("vertex") == "1":
            get_abs(cid)

    max_x = parse_float(model.get("pageWidth"), 1200.0, lo=200.0, hi=20000.0)
    max_y = parse_float(model.get("pageHeight"), 800.0, lo=200.0, hi=20000.0)
    if abs_rect:
        max_x = min(20000.0, max(200.0, max(x + w for x, y, w, h in abs_rect.values()) + 30.0))
        max_y = min(20000.0, max(200.0, max(y + h for x, y, w, h in abs_rect.values()) + 30.0))

    svg_lines = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {max_x:.0f} {max_y:.0f}" width="{max_x:.0f}" height="{max_y:.0f}">',
        "  <defs>",
        "    <style>",
        "      text { font-family: 'Roboto', 'Google Sans', Helvetica, Arial, sans-serif; }",
        "    </style>",
        '    <marker id="arr-dark" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">',
        '      <path d="M 0 1.2 L 9 5 L 0 8.8 z" fill="#202124"/>',
        "    </marker>",
        '    <marker id="arr-muted" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">',
        '      <path d="M 0 1.2 L 9 5 L 0 8.8 z" fill="#5F6368"/>',
        "    </marker>",
        '    <marker id="arr-blue" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">',
        '      <path d="M 0 1.2 L 9 5 L 0 8.8 z" fill="#4285F4"/>',
        "    </marker>",
        "  </defs>",
        f'  <rect x="0" y="0" width="{max_x:.0f}" height="{max_y:.0f}" fill="#FFFFFF"/>',
    ]

    for cid in order:
        c = cells[cid]
        if c.get("vertex") != "1":
            continue
        x, y, w, h = abs_rect.get(cid, (0.0, 0.0, 0.0, 0.0))
        if w <= 0.0 or h <= 0.0:
            continue
        st, bare = parse_style(c.get("style", ""))
        shape = st.get("shape", "")
        img = st.get("image", "")
        is_text_only = "text" in bare

        if (shape.startswith("mxgraph.") and shape != "mxgraph.gcp2.doubleRect") or img:
            badge = render_stencil_badge(x, y, w, h, st)
            if badge:
                svg_lines.append(badge)
        elif not is_text_only:
            fill = safe_color(st.get("fillColor"), "#FFFFFF")
            if fill == "none":
                fill_attr = 'fill="none"'
            else:
                op_val = parse_float(st.get("fillOpacity"), None, lo=0.0, hi=100.0)
                op_attr = f' fill-opacity="{op_val/100.0:.2f}"' if op_val is not None else ""
                fill_attr = f'fill="{esc_attr(fill)}"{op_attr}'
            stroke = safe_color(st.get("strokeColor"), "#DADCE0")
            sw = parse_float(st.get("strokeWidth"), 1.0, lo=0.2, hi=12.0)
            stroke_attr = 'stroke="none"' if stroke == "none" else f'stroke="{esc_attr(stroke)}" stroke-width="{sw:.1f}"'
            dash_attr = ""
            if st.get("dashed") == "1":
                dp_raw = st.get("dashPattern", "6 4")
                dp = dp_raw.replace(" ", ",") if SAFE_DASH_RE.match(dp_raw) else "6,4"
                dash_attr = f' stroke-dasharray="{esc_attr(dp)}"'
            rx = parse_float(st.get("arcSize"), 4.0, lo=0.0, hi=50.0) if st.get("rounded") == "1" else 0.0
            if shape == "mxgraph.gcp2.doubleRect":
                dw, dh = max(1.0, w - 5.0), max(1.0, h - 5.0)
                svg_lines.append(
                    f'  <rect x="{x+5:.1f}" y="{y+5:.1f}" width="{dw:.1f}" height="{dh:.1f}" rx="{rx:.1f}" {fill_attr} {stroke_attr}{dash_attr}/>'
                )
                svg_lines.append(
                    f'  <rect x="{x:.1f}" y="{y:.1f}" width="{dw:.1f}" height="{dh:.1f}" rx="{rx:.1f}" {fill_attr} {stroke_attr}{dash_attr}/>'
                )
            else:
                svg_lines.append(
                    f'  <rect x="{x:.1f}" y="{y:.1f}" width="{w:.1f}" height="{h:.1f}" rx="{rx:.1f}" {fill_attr} {stroke_attr}{dash_attr}/>'
                )

        lines = parse_label_lines(c.get("value", ""))
        if lines:
            base_fs = parse_float(st.get("fontSize"), 11.0, lo=6.0, hi=48.0)
            base_col = safe_color(st.get("fontColor"), "#202124")
            align = st.get("align", "center")
            valign = st.get("verticalAlign", "middle")
            sp_left = parse_float(st.get("spacingLeft"), 4.0, lo=0.0, hi=200.0)
            sp_right = parse_float(st.get("spacingRight"), 4.0, lo=0.0, hi=200.0)
            sp_top = parse_float(st.get("spacingTop"), 6.0, lo=0.0, hi=200.0)
            avail_w = max(24.0, w - sp_left - sp_right)
            max_chars = max(8, int(avail_w / (base_fs * 0.56)))

            rendered_lines = []
            for txt, bold, col, sz in lines:
                fs = sz or base_fs
                for wrapped in wrap_text(txt, max_chars):
                    rendered_lines.append((wrapped, bold, col or base_col, fs))

            line_h = base_fs * 1.32
            total_h = len(rendered_lines) * line_h
            if valign == "top":
                start_y = y + sp_top + base_fs
            elif valign == "bottom":
                start_y = y + h - total_h + base_fs - 4.0
            else:
                start_y = y + (h - total_h) / 2.0 + base_fs * 0.85

            if align == "left":
                tx, anchor = x + sp_left, "start"
            elif align == "right":
                tx, anchor = x + w - sp_right, "end"
            else:
                tx, anchor = x + w / 2.0, "middle"

            for idx, (txt, bold, col, fs) in enumerate(rendered_lines):
                ty = start_y + idx * line_h
                fw = "600" if (bold or st.get("fontStyle") == "1") else "400"
                svg_lines.append(
                    f'  <text x="{tx:.1f}" y="{ty:.1f}" text-anchor="{anchor}" '
                    f'font-size="{fs:.1f}" font-weight="{fw}" fill="{esc_attr(col)}">{html.escape(txt)}</text>'
                )

    for cid in order:
        c = cells[cid]
        if c.get("edge") != "1":
            continue
        st, _ = parse_style(c.get("style", ""))
        g = c.find("mxGeometry")
        src_id = c.get("source")
        tgt_id = c.get("target")
        p_parent = get_abs(c.get("parent", "1"))

        if src_id and src_id in abs_rect and tgt_id and tgt_id in abs_rect:
            sr = abs_rect[src_id]
            tr = abs_rect[tgt_id]
            ex = parse_float(st.get("exitX"), 0.5, lo=0.0, hi=1.0)
            ey = parse_float(st.get("exitY"), 0.5, lo=0.0, hi=1.0)
            nx = parse_float(st.get("entryX"), 0.5, lo=0.0, hi=1.0)
            ny = parse_float(st.get("entryY"), 0.5, lo=0.0, hi=1.0)
            if "exitX" not in st and "exitY" not in st:
                dx = (tr[0] + tr[2] / 2) - (sr[0] + sr[2] / 2)
                dy = (tr[1] + tr[3] / 2) - (sr[1] + sr[3] / 2)
                if abs(dx) >= abs(dy):
                    ex, ey = (1.0, 0.5) if dx >= 0 else (0.0, 0.5)
                else:
                    ex, ey = (0.5, 1.0) if dy >= 0 else (0.5, 0.0)
            if "entryX" not in st and "entryY" not in st:
                dx = (tr[0] + tr[2] / 2) - (sr[0] + sr[2] / 2)
                dy = (tr[1] + tr[3] / 2) - (sr[1] + sr[3] / 2)
                if abs(dx) >= abs(dy):
                    nx, ny = (0.0, 0.5) if dx >= 0 else (1.0, 0.5)
                else:
                    nx, ny = (0.5, 0.0) if dy >= 0 else (0.5, 1.0)

            p1 = anchor_point(sr, ex, ey)
            p2 = anchor_point(tr, nx, ny)
            waypoints = []
            if g is not None:
                arr = g.find("Array[@as='points']")
                if arr is not None:
                    for pt in arr.findall("mxPoint"):
                        waypoints.append((
                            p_parent[0] + parse_float(pt.get("x"), 0.0),
                            p_parent[1] + parse_float(pt.get("y"), 0.0),
                        ))
            pts = route_orthogonal(p1, p2, (ex, ey), (nx, ny), waypoints)
        elif g is not None:
            sp = g.find("mxPoint[@as='sourcePoint']")
            tp = g.find("mxPoint[@as='targetPoint']")
            if sp is None or tp is None:
                continue
            pts = [
                (p_parent[0] + parse_float(sp.get("x"), 0.0), p_parent[1] + parse_float(sp.get("y"), 0.0)),
                (p_parent[0] + parse_float(tp.get("x"), 0.0), p_parent[1] + parse_float(tp.get("y"), 0.0)),
            ]
        else:
            continue

        stroke = safe_color(st.get("strokeColor"), "#202124")
        sw = parse_float(st.get("strokeWidth"), 1.4, lo=0.2, hi=12.0)
        dash = ""
        if st.get("dashed") == "1":
            dp_raw = st.get("dashPattern", "6 4")
            dp = dp_raw.replace(" ", ",") if SAFE_DASH_RE.match(dp_raw) else "6,4"
            dash = f' stroke-dasharray="{esc_attr(dp)}"'
        marker_id = "arr-blue" if stroke.lower() == "#4285f4" else ("arr-muted" if stroke.lower() == "#5f6368" else "arr-dark")
        m_end = "" if st.get("endArrow") == "none" else f' marker-end="url(#{marker_id})"'
        m_start = f' marker-start="url(#{marker_id})"' if st.get("startArrow") not in (None, "none", "") else ""
        pts_str = " ".join(f"{px:.1f},{py:.1f}" for px, py in pts)
        svg_lines.append(
            f'  <polyline fill="none" stroke="{esc_attr(stroke)}" stroke-width="{sw:.1f}"{dash}{m_start}{m_end} points="{pts_str}"/>'
        )

        lbl_lines = parse_label_lines(c.get("value", ""))
        if lbl_lines:
            best_seg = max(range(len(pts) - 1), key=lambda i: abs(pts[i + 1][0] - pts[i][0]) + abs(pts[i + 1][1] - pts[i][1]))
            mx = (pts[best_seg][0] + pts[best_seg + 1][0]) / 2.0
            my = (pts[best_seg][1] + pts[best_seg + 1][1]) / 2.0
            lbl = " ".join(x[0] for x in lbl_lines)
            pw = max(36.0, len(lbl) * 5.6 + 10.0)
            svg_lines.append(
                f'  <rect x="{mx - pw/2:.1f}" y="{my - 8:.1f}" width="{pw:.1f}" height="15" rx="2" fill="#FFFFFF" fill-opacity="0.92"/>'
            )
            svg_lines.append(
                f'  <text x="{mx:.1f}" y="{my + 3:.1f}" text-anchor="middle" font-size="9" fill="#202124">{html.escape(lbl)}</text>'
            )

    svg_lines.append("</svg>")
    return "\n".join(svg_lines) + "\n", int(max_x), int(max_y), quarantine_reasons


def render_diagram_svg(drawio_path):
    svg_text, width, height, _ = render_diagram_svg_checked(drawio_path)
    return svg_text, width, height


def export_png(drawio_path, svg_path, png_path, width, height, chrome_no_sandbox=False, quarantine_reasons=None):
    abs_drawio = str(drawio_path.resolve())
    abs_png = str(png_path.resolve())
    failures = []

    if quarantine_reasons:
        summary = "; ".join(quarantine_reasons[:3])
        if len(quarantine_reasons) > 3:
            summary += f" (+{len(quarantine_reasons) - 3} more)"
        failures.append(f"skipped drawio CLI on quarantined input ({summary})")
    else:
        drawio_bin = shutil.which("drawio") or shutil.which("diagrams.net")
        if drawio_bin:
            try:
                res = subprocess.run(
                    [drawio_bin, "--export", "--format", "png", "--scale", "2", "--output", abs_png, abs_drawio],
                    capture_output=True,
                    text=True,
                    timeout=30,
                )
                if res.returncode == 0 and png_path.exists():
                    return f"drawio CLI ({drawio_bin})"
                failures.append(f"{drawio_bin} exited {res.returncode}: {res.stderr.strip()[:200]}")
            except (OSError, subprocess.TimeoutExpired) as exc:
                failures.append(f"{drawio_bin}: {exc}")

    chrome = shutil.which("google-chrome") or shutil.which("chromium") or shutil.which("chromium-browser")
    if chrome:
        win_w = max(width + 40, 800)
        win_h = max(height + 40, 600)
        cmd = [chrome, "--headless=new", "--disable-gpu"]
        if chrome_no_sandbox:
            cmd.append("--no-sandbox")
        cmd.extend([
            f"--window-size={win_w},{win_h}",
            "--default-background-color=ffffffff",
            f"--screenshot={abs_png}",
            svg_path.resolve().as_uri(),
        ])
        try:
            res = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
            if res.returncode == 0 and png_path.exists():
                return f"headless Chrome ({chrome})"
            failures.append(f"{chrome} exited {res.returncode}: {res.stderr.strip()[:200]}")
        except (OSError, subprocess.TimeoutExpired) as exc:
            failures.append(f"{chrome}: {exc}")

    if failures:
        raise RuntimeError("PNG export failed: " + "; ".join(failures))
    raise RuntimeError("Neither drawio CLI nor google-chrome/chromium was found to render PNG")


def main():
    parser = argparse.ArgumentParser(description="Render a structural Google-style SVG preview (and optional PNG) from a .drawio file.")
    parser.add_argument("input", help="Input .drawio XML file")
    parser.add_argument("--out", required=True, help="Output .svg preview path (place under .agents/scratch/)")
    parser.add_argument("--png", help="Optional PNG screenshot output path (uses drawio CLI or headless Chrome)")
    parser.add_argument("--chrome-no-sandbox", action="store_true", help="Pass --no-sandbox to Chrome (only in restricted containers)")
    args = parser.parse_args()

    in_path = pathlib.Path(args.input)
    out_svg = pathlib.Path(args.out)
    try:
        out_svg.parent.mkdir(parents=True, exist_ok=True)
        svg_text, w, h, quarantine_reasons = render_diagram_svg_checked(in_path)
        out_svg.write_text(svg_text, encoding="utf-8")
        print(f"Wrote SVG preview: {out_svg} ({w}x{h})")
        if args.png:
            out_png = pathlib.Path(args.png)
            out_png.parent.mkdir(parents=True, exist_ok=True)
            via = export_png(
                in_path,
                out_svg,
                out_png,
                w,
                h,
                chrome_no_sandbox=args.chrome_no_sandbox,
                quarantine_reasons=quarantine_reasons,
            )
            print(f"Wrote PNG preview: {out_png} via {via}")
    except (ET.ParseError, OSError, ValueError, RuntimeError) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
