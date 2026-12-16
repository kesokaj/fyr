#!/usr/bin/env python3
"""Zero-dependency Draw.io (.drawio) validator for Google Cloud-style architecture diagrams.

Verifies:
  - Well-formed uncompressed <mxfile>/<diagram>/<mxGraphModel>/<root>
  - Mandatory root cells id="0" and id="1" (parent="0")
  - Unique IDs, valid parent/source/target links, and acyclic parent chains
  - Zero unresolved icon=<provider>:<slug> tokens
  - Verified Draw.io shape IDs (gcp3, gcp2, kubernetes, aws4, azure2, cisco19),
    safe base64 inline SVGs (no <script> or external URLs), and no hallucinated shapes
  - Finite positive geometry, child containment inside parent containers, no sibling overlaps
  - Google style checks (orthogonal edges, zone header clearance, legend presence)
"""

import sys

sys.dont_write_bytecode = True

import argparse
import base64
import json
import math
import pathlib
import re
import urllib.parse
import xml.etree.ElementTree as ET

CATALOG_PATH = pathlib.Path(__file__).resolve().parent.parent / "references" / "icon-catalog.json"

GCP2_HALLUCINATION_HINTS = {
    "cloud_run": "Use icon=gcp:cloud_run or shape=mxgraph.gcp3.cloudrun",
    "cloud_sql": "Use icon=gcp:cloud_sql or shape=mxgraph.gcp3.cloudsql",
    "cloud_storage": "Use icon=gcp:cloud_storage or shape=mxgraph.gcp3.cloud_storage",
    "compute_engine": "Use icon=gcp:compute_engine or shape=mxgraph.gcp3.computeengine",
    "kubernetes_engine": "Use icon=gcp:kubernetes_engine or shape=mxgraph.gcp3.gke",
    "gke": "Use icon=gcp:kubernetes_engine or shape=mxgraph.gcp3.gke",
    "cloud_build": "Use icon=gcp:cloud_build",
    "artifact_registry": "Use icon=gcp:artifact_registry",
    "cloud_deploy": "Use icon=gcp3:devops or icon=gcp:deployment_manager",
    "load_balancing": "Use icon=gcp:cloud_load_balancing",
    "cloud_load_balancing": "Use icon=gcp:cloud_load_balancing",
    "cloud_armor": "Use icon=gcp:cloud_armor",
    "cloud_logging": "Use icon=gcp:cloud_logging",
    "cloud_monitoring": "Use icon=gcp:cloud_monitoring",
    "bigquery": "Use icon=gcp:bigquery or shape=mxgraph.gcp3.bigquery",
    "cloud_pubsub": "Use icon=gcp:pub_sub",
    "pubsub": "Use icon=gcp:pub_sub",
    "cloud_functions": "Use icon=gcp:cloud_functions",
    "vpc": "Use icon=gcp:virtual_private_cloud",
    "cloud_iam": "Use icon=gcp:iam",
    "alloydb": "Use icon=gcp:alloydb or shape=mxgraph.gcp3.alloydb",
    "cloud_spanner": "Use icon=gcp:cloud_spanner or shape=mxgraph.gcp3.cloudspanner",
    "vertex_ai": "Use shape=mxgraph.gcp3.vertexai",
}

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


def load_sets():
    cat = json.loads(CATALOG_PATH.read_text(encoding="utf-8"))
    return {
        "gcp3": set(cat["gcp3"]["products"]) | set(cat["gcp3"]["categories"]),
        "gcp2": set(cat["gcp2"]["shapes"]),
        "k8s": set(cat["kubernetes"]["pr_icons"]),
        "aws4_res": set(cat["aws4"]["resource_icons"]),
        "aws4_direct": set(cat["aws4"]["direct_shapes"]),
        "azure2": set(cat["azure2"]["svg_paths"]),
        "cisco19_pr": set(cat["cisco19"]["pr_icons"]),
        "cisco19_direct": set(cat["cisco19"]["direct_shapes"]),
    }


def parse_geom(cell):
    g = cell.find("mxGeometry")
    if g is None:
        return None
    if g.get("relative") == "1":
        return {"relative": True}
    try:
        x = float(g.get("x", "0"))
        y = float(g.get("y", "0"))
        w = float(g.get("width", "0"))
        h = float(g.get("height", "0"))
        if not all(math.isfinite(v) for v in (x, y, w, h)):
            return {"invalid": True}
        return {"relative": False, "x": x, "y": y, "w": w, "h": h}
    except ValueError:
        return {"invalid": True}


def strip_html(val):
    return re.sub(r"<[^>]+>", "", val or "").strip()


def validate_shape(cid, st, sets, errors):
    if "icon" in st:
        errors.append(
            f"{cid}: unresolved placeholder icon={st['icon']}; run scripts/drawio_icons.py resolve"
        )
    shape = st.get("shape", "")
    if shape.startswith("mxgraph.gcp3."):
        name = shape[len("mxgraph.gcp3."):]
        if name not in sets["gcp3"]:
            errors.append(f"{cid}: unknown mxgraph.gcp3 shape {name!r}")
    elif shape.startswith("mxgraph.gcp2."):
        name = shape[len("mxgraph.gcp2."):]
        if name not in sets["gcp2"]:
            hint = GCP2_HALLUCINATION_HINTS.get(name, "check scripts/drawio_icons.py search")
            errors.append(f"{cid}: unknown mxgraph.gcp2 shape {name!r} ({hint})")
    elif shape == "mxgraph.kubernetes.icon2":
        pr = st.get("prIcon", "")
        if pr not in sets["k8s"]:
            errors.append(f"{cid}: unknown kubernetes prIcon {pr!r}")
    elif shape.startswith("mxgraph.kubernetes."):
        errors.append(
            f"{cid}: unsupported kubernetes shape {shape!r} (use shape=mxgraph.kubernetes.icon2;prIcon=<slug>)"
        )
    elif shape == "mxgraph.aws4.resourceIcon":
        res = st.get("resIcon", "")
        if not res.startswith("mxgraph.aws4.") or res[len("mxgraph.aws4."):] not in sets["aws4_res"]:
            errors.append(f"{cid}: unknown aws4 resIcon {res!r}")
    elif shape.startswith("mxgraph.aws4."):
        name = shape[len("mxgraph.aws4."):]
        if name not in sets["aws4_direct"] and name not in ("group", "group2", "groupCenter", "productIcon"):
            hint = f" (use shape=mxgraph.aws4.resourceIcon;resIcon=mxgraph.aws4.{name})" if name in sets["aws4_res"] else ""
            errors.append(f"{cid}: unknown mxgraph.aws4 direct shape {name!r}{hint}")
    elif shape == "mxgraph.cisco19.rect":
        pr = st.get("prIcon", "")
        if pr not in sets["cisco19_pr"]:
            errors.append(f"{cid}: unknown cisco19 prIcon {pr!r}")
    elif shape.startswith("mxgraph.cisco19."):
        name = shape[len("mxgraph.cisco19."):]
        if name not in sets["cisco19_direct"]:
            errors.append(f"{cid}: unknown mxgraph.cisco19 shape {name!r}")

    img = st.get("image", "")
    if img:
        low_img = img.lower()
        if low_img.startswith("http://") or low_img.startswith("https://"):
            errors.append(f"{cid}: external image URL {img!r} is not allowed; use local verified icons or inline SVG")
        elif img.startswith("img/lib/azure2/"):
            if img not in sets["azure2"]:
                errors.append(f"{cid}: unknown azure2 SVG path {img!r}")
        elif img.startswith("img/lib/"):
            errors.append(f"{cid}: unverified Draw.io image path {img!r}")
        elif img.startswith("data:image/svg+xml,"):
            payload = img[len("data:image/svg+xml,"):]
            try:
                raw_bytes = base64.b64decode(payload, validate=True)
            except Exception as exc:
                errors.append(f"{cid}: invalid base64 inline SVG ({exc})")
            else:
                ok, reason = validate_inline_svg_xml(raw_bytes)
                if not ok:
                    errors.append(f"{cid}: inline SVG rejected ({reason})")
        elif low_img.startswith("data:image/svg+xml"):
            errors.append(
                f"{cid}: malformed Draw.io SVG data URI {img[:40]!r} (Draw.io expects data:image/svg+xml,<base64> without ';base64,')"
            )
        else:
            errors.append(
                f"{cid}: unallowlisted image value {img[:60]!r} (only verified img/lib/azure2/... or data:image/svg+xml,<base64> allowed)"
            )


def detect_parent_cycles(dname, cells, errors):
    reported = set()
    for cid in cells:
        if cid in ("0", "1"):
            continue
        seen = {}
        cur = cid
        while cur and cur in cells and cur not in ("0", "1"):
            if cur in seen:
                cycle_key = frozenset(seen.keys())
                if cycle_key not in reported:
                    reported.add(cycle_key)
                    errors.append(f"[{dname}] parent cycle detected involving {cur!r}")
                break
            seen[cur] = True
            cur = cells[cur].get("parent")


def validate_file(path, sets):
    errors = []
    warnings = []
    try:
        raw_xml = pathlib.Path(path).read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError) as exc:
        return [f"file/XML error: {exc}"], []
    if re.search(r"<!\s*(?:DOCTYPE|ENTITY)\b", raw_xml, re.IGNORECASE):
        return ["file/XML error: DOCTYPE/ENTITY declarations are not allowed in .drawio XML"], []
    if re.search(r"<\?(?!xml(?:\s|\?>))", raw_xml, re.IGNORECASE):
        return ["file/XML error: disallowed processing instruction in .drawio XML"], []
    try:
        root = ET.fromstring(raw_xml)
    except ET.ParseError as exc:
        return [f"file/XML error: {exc}"], []

    if root.tag != "mxfile":
        errors.append(f"root element is <{root.tag}>, expected <mxfile>")
        return errors, warnings

    diagrams = root.findall("diagram")
    if not diagrams:
        errors.append("missing <diagram> element inside <mxfile>")
        return errors, warnings

    for diag in diagrams:
        dname = diag.get("name", diag.get("id", "diagram"))
        model = diag.find("mxGraphModel")
        if model is None:
            errors.append(f"[{dname}] missing uncompressed <mxGraphModel> (compressed diagram XML is not allowed)")
            continue
        rnode = model.find("root")
        if rnode is None:
            errors.append(f"[{dname}] missing <root> inside <mxGraphModel>")
            continue

        cells = {}
        vertices = {}
        children_by_parent = {}
        has_solid_edge = False
        has_dashed_edge = False
        has_legend = False

        for node in list(rnode):
            if node.tag == "mxCell":
                cell = node
                cid = cell.get("id")
                val = cell.get("value") or ""
            elif node.tag in ("UserObject", "object"):
                link = (node.get("link") or "").strip()
                if link:
                    compact_link = re.sub(r"[\x00-\x20\x7f]+", "", link).lower()
                    if _svg_has_unsafe_scheme(link) or compact_link.startswith("file:"):
                        errors.append(f"[{dname}] <{node.tag}> id={node.get('id')!r}: disallowed link scheme {link!r}")
                sub_cells = node.findall("mxCell")
                if len(sub_cells) != 1:
                    errors.append(f"[{dname}] <{node.tag}> id={node.get('id')!r}: expected exactly 1 nested <mxCell>, got {len(sub_cells)}")
                    continue
                cell = sub_cells[0]
                cid = cell.get("id") or node.get("id")
                val = cell.get("value") or node.get("label") or ""
                if not cell.get("value") and node.get("label"):
                    cell.set("value", node.get("label"))
            else:
                errors.append(f"[{dname}] disallowed element <{node.tag}> inside <root>")
                continue

            if not cid:
                errors.append(f"[{dname}] <mxCell> missing id attribute")
                continue
            if cid in cells:
                errors.append(f"[{dname}] duplicate mxCell id {cid!r}")
                continue
            cells[cid] = cell
            if "legend" in cid.lower() or "traffic flow" in val.lower():
                has_legend = True

        if "0" not in cells:
            errors.append(f"[{dname}] missing mandatory root cell id='0'")
        if "1" not in cells or cells["1"].get("parent") != "0":
            errors.append(f"[{dname}] missing mandatory layer cell id='1' parent='0'")

        detect_parent_cycles(dname, cells, errors)

        for cid, cell in cells.items():
            if cid in ("0", "1"):
                continue
            parent = cell.get("parent")
            if not parent or parent not in cells:
                errors.append(f"[{dname}] {cid}: parent {parent!r} does not exist")
            is_v = cell.get("vertex") == "1"
            is_e = cell.get("edge") == "1"
            if is_v and is_e:
                errors.append(f"[{dname}] {cid}: cell cannot set both vertex='1' and edge='1'")
            st, bare = parse_style(cell.get("style", ""))
            validate_shape(f"[{dname}] {cid}", st, sets, errors)

            if is_v:
                geom = parse_geom(cell)
                if geom is None or geom.get("invalid"):
                    errors.append(f"[{dname}] {cid}: vertex missing valid finite <mxGeometry>")
                elif not geom.get("relative"):
                    if geom["w"] <= 0 or geom["h"] <= 0:
                        errors.append(f"[{dname}] {cid}: vertex has non-positive size ({geom['w']}x{geom['h']})")
                    vertices[cid] = {"cell": cell, "geom": geom, "st": st, "bare": bare, "parent": parent}
                    children_by_parent.setdefault(parent, []).append(cid)
            elif is_e:
                src = cell.get("source")
                tgt = cell.get("target")
                if src and src not in cells:
                    errors.append(f"[{dname}] {cid}: edge source {src!r} does not exist")
                if tgt and tgt not in cells:
                    errors.append(f"[{dname}] {cid}: edge target {tgt!r} does not exist")
                if src and tgt:
                    if st.get("dashed") == "1":
                        has_dashed_edge = True
                    else:
                        has_solid_edge = True
                    if st.get("edgeStyle") != "orthogonalEdgeStyle":
                        warnings.append(f"[{dname}] {cid}: edge missing edgeStyle=orthogonalEdgeStyle")

        for cid, info in vertices.items():
            parent = info["parent"]
            if parent in vertices:
                pg = vertices[parent]["geom"]
                g = info["geom"]
                tol = 2.0
                if g["x"] < -tol or g["y"] < -tol or g["x"] + g["w"] > pg["w"] + tol or g["y"] + g["h"] > pg["h"] + tol:
                    errors.append(
                        f"[{dname}] {cid}: child bounds ({g['x']:.0f},{g['y']:.0f} {g['w']:.0f}x{g['h']:.0f}) "
                        f"overflow parent {parent} ({pg['w']:.0f}x{pg['h']:.0f})"
                    )
                pst = vertices[parent]["st"]
                pval = strip_html(vertices[parent]["cell"].get("value", ""))
                if pst.get("container") == "1" and pval and info["st"].get("part") != "1" and pst.get("verticalAlign") == "top":
                    if g["y"] < 28:
                        warnings.append(
                            f"[{dname}] {cid}: placed at y={g['y']:.0f} inside labeled zone {parent} (reserve >= 28px for zone title)"
                        )

        for parent, cids in children_by_parent.items():
            boxes = []
            for cid in cids:
                info = vertices[cid]
                if "text" in info["bare"] or info["st"].get("part") == "1":
                    continue
                g = info["geom"]
                boxes.append((cid, g["x"], g["y"], g["x"] + g["w"], g["y"] + g["h"]))
            for i in range(len(boxes)):
                id1, x1a, y1a, x1b, y1b = boxes[i]
                for j in range(i + 1, len(boxes)):
                    id2, x2a, y2a, x2b, y2b = boxes[j]
                    ox = min(x1b, x2b) - max(x1a, x2a)
                    oy = min(y1b, y2b) - max(y1a, y2a)
                    if ox > 4.0 and oy > 4.0:
                        errors.append(
                            f"[{dname}] sibling overlap between {id1} and {id2} (parent={parent}, overlap={ox:.0f}x{oy:.0f}px)"
                        )

        if has_solid_edge and has_dashed_edge and not has_legend:
            warnings.append(f"[{dname}] diagram uses both solid and dashed arrows but has no Legend box")

    return errors, warnings


def main():
    parser = argparse.ArgumentParser(description="Validate Google-style .drawio architecture diagrams.")
    parser.add_argument("files", nargs="+", help="One or more .drawio files")
    parser.add_argument("--strict", action="store_true", help="Treat style warnings as errors")
    parser.add_argument("--json", action="store_true", help="Emit JSON summary")
    args = parser.parse_args()

    sets = load_sets()
    results = []
    exit_code = 0
    for f in args.files:
        p = pathlib.Path(f)
        errs, warns = validate_file(p, sets)
        ok = len(errs) == 0 and (not args.strict or len(warns) == 0)
        if not ok:
            exit_code = 1
        results.append({"file": str(p), "ok": ok, "errors": errs, "warnings": warns})

    if args.json:
        print(json.dumps(results, indent=2))
    else:
        for r in results:
            status = "PASS" if r["ok"] else "FAIL"
            print(f"{status}  {r['file']}  (errors={len(r['errors'])}, warnings={len(r['warnings'])})")
            for e in r["errors"]:
                print(f"  ERROR: {e}")
            for w in r["warnings"]:
                print(f"  WARN:  {w}")
    return exit_code


if __name__ == "__main__":
    sys.exit(main())
