---
name: architecture-diagrams
description: "Google Cloud-style Draw.io (.drawio) & SVG architecture diagrams: zones, cards, GCP-first + K8s/AWS/Azure/generic icons. Not Mermaid."
---

# Architecture diagrams (Google Cloud style)

- **Visual language (always Google Cloud Architecture Center):** White canvas, soft pastel Zone containers, crisp white rounded Product Cards (icon left, 1–2 line title/subtitle right), orthogonal arrows (`solid` = traffic/data plane, `dashed` = control plane/CI-CD/async), and a compact bottom-left Legend.
- **Stack priority (GCP first, works for any stack):** Prefer Google Cloud services and icons when the stack is GCP or unspecified. For Kubernetes, AWS, Azure, Cisco/on-prem, or local apps, place that stack's verified Draw.io icons inside the **same** Google-style white Product Cards and Zone containers so every diagram shares one calm, coherent aesthetic.
- **Format choice:** Default to uncompressed **Draw.io XML (`.drawio`)** for rich icons, git diffs, and editing in `app.diagrams.net` / VS Code Draw.io. Use **standalone `.svg` mode** (`references/svg-mode.md`) only when embedding directly in GitHub Markdown, PRs, or static docs where `.drawio` does not render.
- **Zero hallucinated icons & verified layout:** Look up icons and expand `icon=<provider>:<slug>` tokens via `scripts/drawio_icons.py`, validate structure/geometry/icons via `scripts/validate_drawio.py`, and render a visual check via `scripts/preview_drawio.py` before handover.

## Workflow

1. **Plan topology before XML.** List: (a) actors/external systems on the left or top-left, (b) nested Zones (Project/Cloud -> Region/VPC -> Cluster/Namespace/Subnet), (c) Product Cards inside each Zone, (d) Data-plane vs Control-plane flows, and (e) Legend entries. Keep flow direction consistent (left-to-right or top-to-bottom).
2. **Pick verified icons (`GCP` -> `K8s` -> `Generic` -> `AWS`/`Azure`/`Cisco`).** Query the upstream-verified Draw.io catalog instead of guessing `mxgraph.*` names:
   ```bash
   python3 <SKILL_DIR>/scripts/drawio_icons.py search "load balancing"
   python3 <SKILL_DIR>/scripts/drawio_icons.py card gcp:cloud_run --id card_api --title "API Service" --subtitle "Cloud Run"
   ```
   Full token & provider guide: `references/icon-catalog.md`.
3. **Author `.drawio` XML (or standalone `.svg`).** Start from `assets/starter-gcp-blueprint.drawio`, `assets/starter-multicloud-k8s.drawio`, or `assets/starter-google-style.svg`. Follow `references/google-style-guide.md` and `references/drawio-xml-patterns.md` (10 px grid, generous zone padding, parent-relative coordinates, explicit edge anchors, bottom-left Legend).
4. **Resolve semantic icon tokens.** Replace `icon=<provider>:<slug>` placeholders with verified Draw.io multi-tone GCP SVGs or native stencils:
   ```bash
   python3 <SKILL_DIR>/scripts/drawio_icons.py resolve diagram.drawio --in-place
   ```
5. **Validate structurally and semantically.** Fix every error and warning before previewing:
   ```bash
   python3 <SKILL_DIR>/scripts/validate_drawio.py --strict diagram.drawio
   ```
   Checks XML integrity, `0`/`1` root cells, dangling references, child-outside-parent overflows, sibling overlaps, non-orthogonal edges, unexpanded `icon=` tokens, and unknown Draw.io shape IDs against `references/icon-catalog.json`.
6. **Render and visually inspect.** Generate a structural SVG preview (or PNG via headless Chrome / `drawio --export` when installed) into `.agents/scratch/` and inspect it with `read_file`:
   ```bash
   python3 <SKILL_DIR>/scripts/preview_drawio.py diagram.drawio --out .agents/scratch/diagram-preview.svg
   ```
   Confirm zero clipped labels, zero arrow crossings through cards, balanced whitespace, and clear hierarchy (`references/anti-patterns-and-checklist.md`).

## Google Cloud visual tokens (quick reference)

Exact tokens measured from Google Cloud Architecture Center blueprints (`references/google-style-guide.md`):

| Role | Fill | Stroke / Border | Text |
|---|---|---|---|
| Canvas background | `#FFFFFF` | none | `#202124` |
| Cloud / Cluster / Application Project | `#AECBFA` or `#E8F0FE` | `#4285F4` (`1px`) | `#202124` (sub `#5F6368`) |
| Region / VPC / Logical Group | `#F8F9FA` or `#FFFFFF` | `#BDC1C6` (`1px`) | `#202124` |
| Cluster / Compute Sub-zone | `#D2E3FC` or `#AECBFA` | `#4285F4` (`1px`) | `#202124` |
| Namespace / Tenant / Data Zone | `#FEF7E0` (`#FFEEBD` EAB) | `#F9AB00` or `#BDC1C6` (`1px`) | `#202124` |
| CI/CD / Infra / Neutral Project | `#F1F3F4` | `#BDC1C6` (`1px`) | `#202124` |
| Optional / Edge / Mesh Boundary | `#FFFFFF` or `none` | `#5F6368` or `#4285F4` (`dashed=1`) | `#202124` |
| On-Premises / External 3rd Party | `#EFEBE9` / `#E0F2F1` | `#BDC1C6` (`1px`) | `#202124` |
| Product Card (all providers) | `#FFFFFF` | `#DADCE0` or `#202124` (`1px`, `arcSize=4`) | `#202124` / `#5F6368` |
| Data / Traffic Flow arrow | none | `#202124` (`1.5px`, solid) | `#202124` (`10px`) |
| Control Plane / CI-CD / Async arrow | none | `#202124` or `#5F6368` (`1.2px–1.5px`, `dashed=1`) | `#5F6368` (`10px`) |

## Non-Google harmonization rule

When diagramming AWS, Azure, Kubernetes, Docker, on-prem Linux, or hybrid architectures:
1. Keep the **exact** Google Cloud zone palette, white rounded Product Cards (`160x48` default from `drawio_icons.py card`, `160x52`–`180x56` when 2-line wrapped, `arcSize=4`), Roboto/Helvetica typography, orthogonal `#202124` / `#5F6368` connectors, and bottom-left Legend.
2. Put the native provider icon (`kubernetes`, `aws4`, `azure2`, `cisco19`, or `gcp2` generic devices) in the card's left `28x28` icon slot — never switch the canvas to vendor-specific dark themes, heavy orange/cyan outlines, or inconsistent arrow colors.
3. Prefer `gcp` / `gcp3` icons when the architecture is cloud-agnostic or explicitly GCP; switch icon provider per component only when the component genuinely runs on that platform.

## Boundary with sibling skills

- Use `mermaid-syntax` for lightweight inline Markdown flowcharts, sequence diagrams, ERDs, and state machines embedded directly in prose.
- Use `frontend-ui-economist` for data charts, editorial web pages, and HTML/CSS UI design.
- Use `architecture-diagrams` for system, cloud, Kubernetes, network, and deployment architecture diagrams in Google Cloud Architecture Center style.

## Files in this skill

| Path | Purpose | Read when |
|---|---|---|
| `references/google-style-guide.md` | Full Google Cloud visual system, colors, typography, spacing, and multi-cloud harmonization | setting palette, layout, or card sizes |
| `references/drawio-xml-patterns.md` | Verified uncompressed `.drawio` XML snippets for zones, cards, edges, waypoints, and legends | writing `.drawio` XML |
| `references/icon-catalog.md` | Top verified icons by provider (`gcp`, `gcp3`, `gcp2`, `k8s`, `aws4`, `azure2`, `cisco19`) | choosing icons |
| `references/icon-catalog.json` | Machine-verified Draw.io icon registry (from `jgraph/drawio`, Apache-2.0) | read by `scripts/*.py` |
| `references/svg-mode.md` | Standalone Google-style `.svg` rules and templates for Markdown/PR embeds | user asks for `.svg` directly |
| `references/anti-patterns-and-checklist.md` | Hallucinated-icon traps, layout smells, and pre-ship checklist | before finalizing any diagram |
| `assets/starter-gcp-blueprint.drawio` | Enterprise Application Blueprint–style multi-region GCP `.drawio` reference | starting a GCP diagram |
| `assets/starter-multicloud-k8s.drawio` | Hybrid Kubernetes + AWS + On-Prem diagram in Google Cloud style | starting a non-GCP diagram |
| `assets/starter-google-style.svg` | Standalone Google-style `.svg` reference diagram | starting a Markdown/PR SVG |
| `scripts/drawio_icons.py` | Search verified icons, emit Product Card XML, resolve `icon=` tokens | Steps 2 & 4 |
| `scripts/validate_drawio.py` | Validate XML, bounds, overlaps, orthogonal routing, and verified Draw.io shapes | Step 5 |
| `scripts/preview_drawio.py` | Render structural SVG preview (and optional Chrome/Draw.io PNG) for visual inspection | Step 6 |
| `scripts/svg_validate.py` | Shared inline SVG XML and CSS validation helpers loaded by `validate_drawio.py` and `preview_drawio.py` | Steps 5–6 |
