#!/usr/bin/env python3
"""Zero-dependency Draw.io icon lookup, Product Card generator, and token resolver.

Reads references/icon-catalog.json (verified against jgraph/drawio, Apache-2.0).
Ranking prefers Google Cloud (gcp -> gcp3 -> gcp2) before K8s, AWS4, Azure2, Cisco19.
"""

import sys

sys.dont_write_bytecode = True

import argparse
import difflib
import html
import json
import os
import pathlib
import re
import tempfile
import xml.etree.ElementTree as ET

CATALOG_PATH = pathlib.Path(__file__).resolve().parent.parent / "references" / "icon-catalog.json"

PROVIDER_PRIORITY = {
    "gcp": 0,
    "gcp3": 1,
    "gcp2": 2,
    "k8s": 3,
    "aws4": 4,
    "azure2": 5,
    "cisco19": 6,
}

# Friendly aliases -> canonical provider:slug
ALIASES = {
    "gcp:gke": "gcp:kubernetes_engine",
    "gcp:gcs": "gcp:cloud_storage",
    "gcp:pubsub": "gcp:pub_sub",
    "gcp:vpc": "gcp:virtual_private_cloud",
    "gcp:kms": "gcp:key_management_service",
    "gcp:iap": "gcp:identity_aware_proxy",
    "gcp:lb": "gcp:cloud_load_balancing",
    "gcp:service_mesh": "gcp:anthos_service_mesh",
    "gcp:cloud_deploy": "gcp3:devops",
    "gcp:vertex_ai": "gcp3:vertexai",
    "gcp:secret_manager": "gcp:key_management_service",
    "gcp:workload_identity": "gcp:iam",
    "gcp:policy_controller": "gcp3:securityidentity",
    "gcp:config_sync": "gcp3:devops",
    "gcp2:user": "gcp2:users",
    "k8s:service": "k8s:svc",
    "k8s:deployment": "k8s:deploy",
    "k8s:ingress": "k8s:ing",
    "k8s:namespace": "k8s:ns",
    "k8s:configmap": "k8s:cm",
    "aws4:alb": "aws4:elastic_load_balancing",
    "aws4:elb": "aws4:elastic_load_balancing",
    "aws4:ebs": "aws4:elastic_block_store",
    "aws4:efs": "aws4:elastic_file_system",
    "aws4:kms": "aws4:key_management_service",
    "aws4:cloudwatch": "aws4:cloudwatch_2",
    "aws4:postgres": "aws4:rds",
    "aws4:redis": "aws4:elasticache",
}

SAFE_STYLE_VAL_RE = re.compile(r"^[#A-Za-z0-9_.-]+$")


def load_catalog():
    return json.loads(CATALOG_PATH.read_text(encoding="utf-8"))


def slug_from_azure_path(path):
    stem = pathlib.Path(path).stem.lower()
    return re.sub(r"[^a-z0-9]+", "_", stem).strip("_")


def build_index(cat):
    """Return list of dicts: {provider, slug, label, key, style}."""
    entries = []
    for slug, info in cat["gcp_svg"].items():
        style = (
            "editableCssRules=.*;html=1;shape=image;imageAspect=0;aspect=fixed;"
            f"image=data:image/svg+xml,{info['svg_b64']};"
        )
        entries.append({
            "provider": "gcp",
            "slug": slug,
            "label": info["label"],
            "key": f"gcp:{slug}",
            "style": style,
        })
    p3 = cat["gcp3"]["style_prefix"]
    for slug in cat["gcp3"]["products"]:
        entries.append({
            "provider": "gcp3",
            "slug": slug,
            "label": f"GCP3 {slug}",
            "key": f"gcp3:{slug}",
            "style": f"{p3}{slug};",
        })
    for slug in cat["gcp3"]["categories"]:
        entries.append({
            "provider": "gcp3",
            "slug": slug,
            "label": f"GCP3 category {slug}",
            "key": f"gcp3:{slug}",
            "style": f"{p3}{slug};",
        })
    p2 = cat["gcp2"]["style_prefix"]
    for slug in cat["gcp2"]["shapes"]:
        entries.append({
            "provider": "gcp2",
            "slug": slug,
            "label": f"GCP2 {slug.replace('_', ' ')}",
            "key": f"gcp2:{slug}",
            "style": f"{p2}{slug};",
        })
    pk = cat["kubernetes"]["style_prefix"]
    for slug in cat["kubernetes"]["pr_icons"]:
        entries.append({
            "provider": "k8s",
            "slug": slug,
            "label": f"Kubernetes {slug}",
            "key": f"k8s:{slug}",
            "style": f"{pk}{slug};",
        })
    pa = cat["aws4"]["resource_icon_prefix"]
    seen_aws = set()
    for slug in cat["aws4"]["resource_icons"]:
        seen_aws.add(slug)
        entries.append({
            "provider": "aws4",
            "slug": slug,
            "label": f"AWS {slug.replace('_', ' ')}",
            "key": f"aws4:{slug}",
            "style": f"{pa}{slug};",
        })
    for slug in cat["aws4"]["direct_shapes"]:
        if slug in seen_aws:
            continue
        entries.append({
            "provider": "aws4",
            "slug": slug,
            "label": f"AWS {slug.replace('_', ' ')}",
            "key": f"aws4:{slug}",
            "style": (
                "sketch=0;outlineConnect=0;gradientColor=none;strokeColor=none;"
                f"fillColor=#232F3E;aspect=fixed;html=1;shape=mxgraph.aws4.{slug};"
            ),
        })
    paz = cat["azure2"]["style_prefix"]
    seen_az = {}
    for p in cat["azure2"]["svg_paths"]:
        slug = slug_from_azure_path(p)
        if slug in seen_az:
            parts = p.split("/")
            slug = f"{parts[-2]}_{slug}"
        seen_az[slug] = p
        entries.append({
            "provider": "azure2",
            "slug": slug,
            "label": f"Azure {pathlib.Path(p).stem.replace('_', ' ')}",
            "key": f"azure2:{slug}",
            "style": f"{paz}{p};",
            "path": p,
        })
    pc = cat["cisco19"]["pr_icon_prefix"]
    seen_c = set()
    for slug in cat["cisco19"]["pr_icons"]:
        seen_c.add(slug)
        entries.append({
            "provider": "cisco19",
            "slug": slug,
            "label": f"Cisco {slug.replace('_', ' ')}",
            "key": f"cisco19:{slug}",
            "style": f"{pc}{slug};",
        })
    for slug in cat["cisco19"]["direct_shapes"]:
        if slug in seen_c:
            continue
        entries.append({
            "provider": "cisco19",
            "slug": slug,
            "label": f"Cisco {slug.replace('_', ' ')}",
            "key": f"cisco19:{slug}",
            "style": (
                "sketch=0;html=1;aspect=fixed;pointerEvents=1;"
                f"fillColor=#005073;strokeColor=none;shape=mxgraph.cisco19.{slug};"
            ),
        })
    return entries


def resolve_token(token, by_key, azure_by_path):
    norm = ALIASES.get(token.strip().lower(), token.strip().lower())
    if norm in by_key:
        return by_key[norm]
    if norm.startswith("azure2:") and norm[7:] in azure_by_path:
        return azure_by_path[norm[7:]]
    return None


def validate_style_token(name, val):
    if val is None:
        return None
    val = val.strip()
    if not SAFE_STYLE_VAL_RE.match(val):
        raise ValueError(f"invalid {name} value {val!r}: only [#A-Za-z0-9_.-] allowed")
    return val


def cmd_search(args, entries):
    q = args.query.lower().strip()
    tokens = [t for t in re.split(r"[^a-z0-9]+", q) if t]
    scored = []
    for e in entries:
        if args.provider and e["provider"] != args.provider:
            continue
        hay = f"{e['provider']} {e['slug'].replace('_', ' ')} {e['label'].lower()} {e.get('path', '').lower()}"
        if not all(t in hay for t in tokens):
            continue
        score = 0
        if e["slug"] == "_".join(tokens) or e["key"] == q:
            score += 100
        elif e["slug"].startswith("_".join(tokens)):
            score += 50
        elif any(t == e["slug"] for t in tokens):
            score += 40
        else:
            score += 10
        if not args.provider and not any(p in tokens for p in ("aws", "aws4", "azure", "azure2", "k8s", "kubernetes", "cisco")):
            score += (6 - PROVIDER_PRIORITY[e["provider"]]) * 5
        scored.append((-score, PROVIDER_PRIORITY[e["provider"]], e["slug"], e))
    scored.sort(key=lambda x: (x[0], x[1], x[2]))
    hits = [x[3] for x in scored[: args.limit]]
    if not hits:
        print(f"No icons matched {args.query!r}. Try broader keywords or 'list <provider>'.", file=sys.stderr)
        return 1
    for h in hits:
        extra = f"  [{h['path']}]" if "path" in h else ""
        print(f"{h['key']:36s}  {h['label']}{extra}")
    return 0


def cmd_list(args, entries):
    prov = args.provider.lower()
    if prov not in PROVIDER_PRIORITY:
        print(f"Unknown provider {prov!r}. Choose from: {', '.join(PROVIDER_PRIORITY)}", file=sys.stderr)
        return 2
    items = [e for e in entries if e["provider"] == prov]
    for e in items:
        print(f"{e['key']:38s}  {e['label']}")
    print(f"# Total {prov}: {len(items)}", file=sys.stderr)
    return 0


def apply_overrides(base_style, color=None, extra_parts=None):
    parts = [p.strip() for p in base_style.split(";") if p.strip()]
    if color:
        parts = [p for p in parts if not p.startswith("fillColor=")]
        parts.append(f"fillColor={color}")
    if extra_parts:
        clean_extra = [p.strip() for p in extra_parts if p.strip()]
        override_keys = {p.split("=", 1)[0].strip() for p in clean_extra if "=" in p}
        parts = [p for p in parts if p.split("=", 1)[0].strip() not in override_keys]
        parts.extend(clean_extra)
    return ";".join(parts) + ";"


def cmd_style(args, by_key, azure_by_path):
    try:
        color = validate_style_token("--color", args.color)
    except ValueError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 2
    hit = resolve_token(args.icon, by_key, azure_by_path)
    if not hit:
        sugg = difflib.get_close_matches(args.icon.lower(), list(by_key.keys()), n=5)
        print(f"Unknown icon {args.icon!r}. Closest: {', '.join(sugg) or 'none'}", file=sys.stderr)
        return 1
    print(apply_overrides(hit["style"], color=color))
    return 0


def cmd_card(args, by_key, azure_by_path):
    try:
        border = validate_style_token("--border", args.border)
        color = validate_style_token("--color", args.color)
    except ValueError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 2
    hit = resolve_token(args.icon, by_key, azure_by_path)
    if not hit:
        sugg = difflib.get_close_matches(args.icon.lower(), list(by_key.keys()), n=5)
        print(f"Unknown icon {args.icon!r}. Closest: {', '.join(sugg) or 'none'}", file=sys.stderr)
        return 1

    card_id = args.id or f"card_{re.sub(r'[^a-z0-9_]+', '_', hit['slug'])}"
    title_html = html.escape(args.title).replace("\\n", "<br>")
    if args.subtitle:
        sub_html = html.escape(args.subtitle)
        val = f'<b>{title_html}</b><br><font style="font-size:9.5px;color:#5F6368;">{sub_html}</font>'
    else:
        val = title_html

    shape_prefix = "shape=mxgraph.gcp2.doubleRect;" if args.stacked else ""
    card_style = (
        f"{shape_prefix}rounded=1;absoluteArcSize=1;arcSize=4;whiteSpace=wrap;html=1;"
        "container=1;collapsible=0;recursiveResize=0;fillColor=#FFFFFF;"
        f"strokeColor={border};strokeWidth=1;fontFamily=Helvetica;fontSize=11;"
        "fontColor=#202124;align=left;verticalAlign=middle;spacingLeft=46;spacingRight=8;"
    )
    icon_style = apply_overrides(hit["style"], color=color, extra_parts=["part=1", "connectable=0"])
    iy = max(4, (args.h - 28) // 2)

    card_el = ET.Element("mxCell", {
        "id": card_id,
        "value": val,
        "style": card_style,
        "vertex": "1",
        "parent": args.parent,
    })
    ET.SubElement(card_el, "mxGeometry", {
        "x": str(args.x),
        "y": str(args.y),
        "width": str(args.w),
        "height": str(args.h),
        "as": "geometry",
    })
    icon_el = ET.Element("mxCell", {
        "id": f"{card_id}_icon",
        "value": "",
        "style": icon_style,
        "vertex": "1",
        "parent": card_id,
    })
    ET.SubElement(icon_el, "mxGeometry", {
        "x": "10",
        "y": str(iy),
        "width": "28",
        "height": "28",
        "as": "geometry",
    })
    print(ET.tostring(card_el, encoding="unicode"))
    print(ET.tostring(icon_el, encoding="unicode"))
    return 0


def atomic_write(path, text):
    path = pathlib.Path(path)
    fd, tmp_name = tempfile.mkstemp(prefix=".drawio-tmp-", dir=str(path.parent))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            fh.write(text)
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp_name, path)
    except Exception:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def cmd_resolve(args, by_key, azure_by_path):
    in_path = pathlib.Path(args.file)
    try:
        raw_xml = in_path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError) as exc:
        print(f"ERROR: reading {in_path}: {exc}", file=sys.stderr)
        return 1
    if re.search(r"<!\s*(?:DOCTYPE|ENTITY)\b", raw_xml, re.IGNORECASE) or re.search(r"<\?(?!xml(?:\s|\?>))", raw_xml, re.IGNORECASE):
        print(f"ERROR: reading {in_path}: disallowed DOCTYPE/ENTITY or processing instruction", file=sys.stderr)
        return 1
    try:
        root = ET.fromstring(raw_xml)
    except ET.ParseError as exc:
        print(f"ERROR: reading {in_path}: {exc}", file=sys.stderr)
        return 1
    tree = ET.ElementTree(root)
    resolved_count = 0
    errors = []
    for cell in root.iter("mxCell"):
        style = cell.get("style", "")
        raw_parts = [p.strip() for p in style.split(";") if p.strip()]
        has_icon_key = any(p.split("=", 1)[0].strip() == "icon" and "=" in p for p in raw_parts)
        if not has_icon_key:
            continue
        icon_token = None
        rest = []
        for p in raw_parts:
            if "=" in p and p.split("=", 1)[0].strip() == "icon":
                icon_token = p.split("=", 1)[1].strip()
            else:
                rest.append(p)
        if not icon_token:
            errors.append(f"cell {cell.get('id', '?')}: empty icon= placeholder")
            continue
        hit = resolve_token(icon_token, by_key, azure_by_path)
        if not hit:
            sugg = difflib.get_close_matches(icon_token.lower(), list(by_key.keys()), n=5)
            errors.append(
                f"cell {cell.get('id', '?')}: unknown icon token {icon_token!r}"
                + (f" (closest: {', '.join(sugg)})" if sugg else "")
            )
            continue
        cell.set("style", apply_overrides(hit["style"], extra_parts=rest))
        resolved_count += 1
    if errors:
        for err in errors:
            print(f"ERROR: {err}", file=sys.stderr)
        return 1
    xml_out = ET.tostring(root, encoding="unicode") + "\n"
    try:
        if args.in_place:
            atomic_write(in_path, xml_out)
            print(f"Resolved {resolved_count} icon token(s) in {in_path}")
        elif args.out:
            atomic_write(args.out, xml_out)
            print(f"Resolved {resolved_count} icon token(s) -> {args.out}")
        else:
            sys.stdout.write(xml_out)
    except OSError as exc:
        print(f"ERROR: writing output: {exc}", file=sys.stderr)
        return 1
    return 0


def main():
    parser = argparse.ArgumentParser(description="Search, build, and resolve verified Draw.io icons.")
    sub = parser.add_subparsers(dest="cmd", required=True)

    p_search = sub.add_parser("search", help="Search icons (GCP-preferred ranking)")
    p_search.add_argument("query", help="Search terms (e.g. 'load balancing', 'aws lambda', 'k8s pod')")
    p_search.add_argument("--provider", choices=list(PROVIDER_PRIORITY), help="Restrict to one provider")
    p_search.add_argument("--limit", type=int, default=15, help="Max results (default 15)")

    p_list = sub.add_parser("list", help="List all verified slugs for a provider")
    p_list.add_argument("provider", help="Provider: gcp, gcp3, gcp2, k8s, aws4, azure2, cisco19")

    p_style = sub.add_parser("style", help="Print verified Draw.io style string for <provider>:<slug>")
    p_style.add_argument("icon", help="Icon key (e.g. gcp:cloud_run, k8s:pod, aws4:eks)")
    p_style.add_argument("--color", help="Optional fillColor override (e.g. #202124)")

    p_card = sub.add_parser("card", help="Emit a Google-style white rounded Product Card XML snippet")
    p_card.add_argument("icon", help="Icon key (e.g. gcp:cloud_run, k8s:pod, aws4:rds)")
    p_card.add_argument("--id", default="", help="Cell ID for the outer Product Card (default: card_<slug>)")
    p_card.add_argument("--parent", default="1", help="Parent cell ID (default 1)")
    p_card.add_argument("--x", type=int, default=20)
    p_card.add_argument("--y", type=int, default=50)
    p_card.add_argument("--w", type=int, default=160)
    p_card.add_argument("--h", type=int, default=48)
    p_card.add_argument("--title", required=True, help="Primary card title")
    p_card.add_argument("--subtitle", default="", help="Optional secondary muted subtitle")
    p_card.add_argument("--border", default="#202124", help="Border stroke color (default #202124)")
    p_card.add_argument("--color", help="Optional icon fillColor override")
    p_card.add_argument("--stacked", action="store_true", help="Use mxgraph.gcp2.doubleRect stacked card")

    p_res = sub.add_parser("resolve", help="Expand icon=<provider>:<slug> tokens in a .drawio file")
    p_res.add_argument("file", help="Input .drawio XML file")
    out_grp = p_res.add_mutually_exclusive_group()
    out_grp.add_argument("--out", help="Write resolved XML to output path")
    out_grp.add_argument("--in-place", action="store_true", help="Rewrite input file atomically in place")

    args = parser.parse_args()
    cat = load_catalog()
    entries = build_index(cat)
    by_key = {e["key"]: e for e in entries}
    azure_by_path = {e["path"].lower(): e for e in entries if e["provider"] == "azure2"}

    if args.cmd == "search":
        return cmd_search(args, entries)
    if args.cmd == "list":
        return cmd_list(args, entries)
    if args.cmd == "style":
        return cmd_style(args, by_key, azure_by_path)
    if args.cmd == "card":
        return cmd_card(args, by_key, azure_by_path)
    if args.cmd == "resolve":
        return cmd_resolve(args, by_key, azure_by_path)
    return 2


if __name__ == "__main__":
    sys.exit(main())
