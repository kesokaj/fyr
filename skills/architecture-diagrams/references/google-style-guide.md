# Google Cloud Architecture Center Style Guide

Visual specification derived from official Google Cloud Architecture Center blueprints (including the Enterprise Application Blueprint `eab-architecture.svg`) and Draw.io's `gcp2` / `gcp3` libraries. Apply these visual rules to every diagram — GCP, Kubernetes, AWS, Azure, hybrid, or local — so output always looks calm, structured, and executive-ready.

## 1. Visual Hierarchy Principles

1. **White canvas, soft pastel zones, crisp white cards.** Never put dark fills on large containers. Pastel zone tints separate ownership and network boundaries while keeping every Product Card bright white (`#FFFFFF`) so icons and labels pop.
2. **Maximum 4 nesting levels.** Typical clean hierarchy:
   - Level 1: Project / Cloud Account / External Environment (e.g. `Cluster project`, `CI/CD project`, `AWS Account`)
   - Level 2: Region / VPC / Logical Subsystem (e.g. `Region 1 (us-west1)`, `Fleet configuration`)
   - Level 3: Cluster / Subnet / Namespace (e.g. `GKE cluster`, `Namespace (tenant1)`)
   - Level 4: Product Cards / Workload Cards (e.g. `Cloud Load Balancing`, `Service`, `Pod`)
3. **One dominant flow axis.** Flow left-to-right (Users/CI-CD -> Edge/Ingress -> Compute -> Data) or top-to-bottom (Users -> Global Edge -> Regional Compute -> Data/Project). Avoid circular tangles.
4. **Snap everything to a `10px` grid.** Align card left edges in columns and top edges in rows. Uniform spacing signals care more than decorative effects.

## 2. Official Color Palette

### Zone & Container Fills

Two complementary Google Cloud palettes are standard; pick **Blueprint High-Clarity** (matches the Enterprise Application Blueprint) by default, or **Classic Soft Pastel** for very dense 4-level nesting:

| Semantic Zone Role | Blueprint Default (EAB style) | Classic Pastel Alternative | Border Stroke |
|---|---|---|---|
| Primary Project / Cluster Project / App Project | `#AECBFA` | `#E8F0FE` | `#4285F4` (`1px`) |
| Sub-cluster / GKE Cluster inside Region | `#AECBFA` or `#D2E3FC` | `#E3F2FD` | `#4285F4` (`1px`) |
| Region / VPC / Fleet Config Box | `#F8F9FA` or `#FFFFFF` | `#FFFFFF` | `#BDC1C6` (`1px`) |
| Namespace / Tenant / Warm Highlight Zone | `#FFEEBD` or `#FEF7E0` | `#FFF8E1` | `#BDC1C6` or `#F9AB00` (`1px`) |
| CI/CD / Infra / Neutral Project | `#F1F3F4` | `#F5F5F5` | `#BDC1C6` (`1px`) |
| Optional / Gateway / Security Grouping | `#FFFFFF` or `none` | `none` | `#5F6368` or `#4285F4` (`dashed=1`) |
| On-Premises / Datacenter / Colocation | `#EFEBE9` | `#EFEBE9` | `#BDC1C6` (`1px`) |
| External 3rd-Party Cloud / Partner | `#E0F2F1` | `#E0F2F1` | `#BDC1C6` (`1px`) |
| External SaaS / Managed 3rd-Party | `#FFEBEE` | `#FFEBEE` | `#BDC1C6` (`1px`) |
| External Data Sources / Analytics Zone | `#F3E5F5` or `#E8F5E9` | `#EDE7F6` | `#BDC1C6` (`1px`) |
| User / Client Card Container | `#FFFFFF` | `#FFFFFF` | `#202124` or `#DADCE0` (`1px`) |

### Brand, Icon & Ink Colors

- **Primary Ink (titles, labels, primary arrows):** `#202124` (Google Grey 900)
- **Secondary Ink (subtitles, project IDs, edge metadata):** `#5F6368` (Google Grey 700)
- **Hairline Neutral Border:** `#DADCE0` (cards) or `#BDC1C6` (regions/neutral boxes)
- **Crisp Blueprint Card Border (EAB style):** `#202124` (`1px`) when sitting on saturated `#AECBFA` or `#FFEEBD` fills; `#DADCE0` (`1px`) when sitting on white/grey `#F8F9FA`
- **Google Cloud 3-Tone Icon Blues:** `#4285F4` (core), `#669DF6` (mid), `#AECBFA` (light), `#3367D6` (deep)
- **Status / Callout Accents (sparingly):**
  - Primary / Highlight: `#4285F4` (Blue)
  - Healthy / Success: `#34A853` (Green)
  - Warning / Caution: `#F9AB00` / `#FBBC04` (Amber)
  - Failure / Alert / Security Block: `#EA4335` (Red)

## 3. Product Card Anatomy

Every service or workload renders as a **Product Card** (not a floating unframed icon with loose text):

1. **Standard Product Card (`160x52` to `180x56`):**
   - White rounded rectangle (`fillColor=#FFFFFF`, `rounded=1;absoluteArcSize=1;arcSize=4;`, `strokeWidth=1`).
   - Left icon slot: `28x28` to `32x32` centered vertically at `x=12` inside the card.
   - Right text slot: left-aligned, vertically centered, starting at `x=52`:
     - **Single-line or 2-line service name:** `11px` regular/medium `#202124` (e.g. `Cloud Load Balancing`).
     - **Named instance variant:** Bold primary name (`11px`, `#202124`) + line break + muted product/type (`10px`, `#5F6368`), e.g. `<b>orders-api</b><br><font color="#5F6368">Cloud Run</font>`.
2. **Compact / Square Workload Card (`76x56` to `96x56`):**
   - Used inside tight containers (like `Pod` inside a `Service` box, or `User` top-left card).
   - Icon centered or left-aligned with concise 1-word label (`Pod`, `us-west1`).
3. **Stacked / Multi-Instance Card (`shape=mxgraph.gcp2.doubleRect`):**
   - Represents replicated instances, fleets, or multi-region clusters without drawing five identical cards.
4. **User / Actor Card (`56x56` or `70x74`):**
   - Crisp white card with dark silhouette icon (`mxgraph.gcp2.users`, `fillColor=#202124`) placed top-left or far-left outside cloud boundaries.

## 4. Typography

- **Font stack:** `Roboto, Google Sans, Helvetica, Arial, sans-serif` (in Draw.io use `fontFamily=Helvetica;` or `fontFamily=Roboto;` — both render crisply everywhere).
- **Zone title:** `11px–12px`, `fontStyle=1` (bold) or regular `#202124`, top-centered (EAB style) or top-left with `spacingTop=4;spacingLeft=8;`.
- **Zone subtitle (project/region/namespace ID):** `9px–10px`, `#5F6368`, monospace or regular directly beneath the zone title (`eab-gke-&lt;env&gt;`, `us-west1`, `tenant1`).
- **Product card label:** `11px`, `#202124` (secondary line `10px`, `#5F6368`).
- **Edge & Legend labels:** `9px–10px`, `#202124` (or `#5F6368`), with white label background (`labelBackgroundColor=#FFFFFF;`) so text never collides with lines.

## 5. Connectors & Legend

- **Routing:** Strictly orthogonal (`edgeStyle=orthogonalEdgeStyle;rounded=0;orthogonalLoop=1;jettySize=auto;`). Never use messy curved splines or overlapping diagonal arrows.
- **Line semantics (mandatory consistency):**
  - **Solid `#202124` (`strokeWidth=1.5;dashed=0;`)** -> **Traffic flow / Data plane** (HTTP/gRPC requests, DB reads/writes, event streams).
  - **Dashed `#202124` or `#5F6368` (`strokeWidth=1.5;dashed=1;dashPattern=6 4;`)** -> **Control plane / CI-CD / IaC / Management / Telemetry** (deployments, Terraform apply, policy sync, metrics/logs).
  - **Colored status paths (only when semantically essential):** `#4285F4` primary highlight, `#34A853` allow/healthy, `#EA4335` deny/error.
- **Arrowheads:** `endArrow=block;endFill=1;endSize=6;` (clean sharp Google arrowhead; use `startArrow=block;startFill=1;` for true bidirectional links).
- **Legend box (required whenever 2+ line styles or special borders appear):**
  - Compact white rounded box (`strokeColor=#202124` or `#BDC1C6`) at the **bottom-left** showing each connector style (`Traffic flow`, `Control plane`, plus any custom dashed boundary meaning).

## 6. Spacing & Grid Rules

- **Canvas outer margin:** `20px–30px` on all sides.
- **Zone header reserve:** `36px` top height for a 1-line title, `44px–48px` for title + subtitle (`Cluster project` + `eab-gke-<env>`). Never place children inside the header strip!
- **Zone inner padding:** Minimum `16px–20px` left/right/bottom around child cards and nested zones.
- **Gap between sibling cards:** Minimum `16px` horizontal, `14px–16px` vertical (leave `24px–40px` when orthogonal arrows route between columns/rows).
- **Gap between top-level zones:** `30px–40px` so inter-project arrows have clean routing channels.

## 7. Non-Google Stack Harmonization

When the operator builds on Kubernetes, AWS, Azure, Cloudflare, GitHub Actions, Docker, or bare Linux:
1. Keep **100% of Sections 1–6** unchanged (same Google zone palette, white Product Cards, orthogonal `#202124` connectors, bottom-left Legend).
2. Swap only the `28x28` icon inside each white Product Card to the matching verified icon (`kubernetes`, `aws4`, `azure2`, `cisco19`, or `gcp2` generic devices).
3. For AWS/Azure icons that normally carry vivid orange/purple/cyan backgrounds (`mxgraph.aws4.resourceIcon`), keep them cleanly sized (`28x28`) inside the white Google Product Card so the card's white frame buffers the color and preserves calm visual balance.
4. Name zones using the target platform's authentic boundaries (`AWS Account`, `VPC`, `Availability Zone`, `Kubernetes Cluster`, `Namespace`, `On-Premises DC`) rendered with Google's zone styling.
