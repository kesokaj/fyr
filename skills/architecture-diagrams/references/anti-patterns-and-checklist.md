# Anti-Patterns and Pre-Ship Checklist

Avoid the failure modes that make AI-generated architecture diagrams look amateur or break when opened in Draw.io.

## Common Failure Modes

1. **Hallucinated `mxgraph.gcp2.<service>` shapes (CRITICAL):**
   - **Wrong:** `shape=mxgraph.gcp2.cloud_run`, `shape=mxgraph.gcp2.cloud_build`, `shape=mxgraph.gcp2.artifact_registry`, `shape=mxgraph.gcp2.load_balancing`. Draw.io renders these as blank white boxes because those stencils do NOT exist in `gcp2`!
   - **Right:** Use `icon=gcp:<slug>` + `drawio_icons.py resolve` (official Draw.io multi-tone SVGs) or verified `shape=mxgraph.gcp3.<slug>` (2026 native stencils, e.g. `cloudrun`, `gke`, `cloudsql`, `bigquery`, `vertexai`).
2. **Absolute coordinates inside child containers:**
   - **Wrong:** Placing a child of `zone_cluster` (at `x=300, y=20`) at `x=340, y=80`. Draw.io offsets child geometry relative to its parent, pushing the card off-screen to `(640, 100)`.
   - **Right:** Place the child at `x=40, y=60` relative to `zone_cluster`, and verify zero overflows via `scripts/validate_drawio.py`.
3. **Unframed floating icons & inconsistent vendor styling:**
   - **Wrong:** Dropping bare AWS orange icons, Azure blue icons, and GCP cards side-by-side with different font sizes, drop shadows, and rainbow arrows.
   - **Right:** Put every provider's icon inside the **same** Google-style white rounded Product Card (`160x48`–`180x56`, `arcSize=4`) inside calm Google pastel Zones with `#202124` orthogonal arrows.
4. **Diagonal spaghetti arrows or edges crossing cards:**
   - **Wrong:** `edgeStyle=none` straight diagonals slicing across unrelated zones and card labels.
   - **Right:** Always use `edgeStyle=orthogonalEdgeStyle;rounded=0;`, set explicit `exitX`/`exitY`/`entryX`/`entryY`, route long cross-zone edges through inter-zone gutters with `<Array as="points">`, and attach edges to `parent="1"`.
5. **Zone title collisions:**
   - **Wrong:** Placing the first row of cards at `y=15` inside a Zone whose title occupies the top header strip.
   - **Right:** Reserve at least `>= 28px` for a 1-line header (`y >= 28` enforced by `validate_drawio.py --strict`) or `y=0..44`–`48` for title + subtitle before placing the first child row.
6. **Missing Legend or ambiguous line styles:**
   - **Wrong:** Mixing solid and dashed arrows without explaining which is traffic vs control plane.
   - **Right:** Solid = Traffic/Data plane, Dashed = Control plane/CI-CD/Async, always documented in a compact bottom-left Legend box.
7. **Unescaped XML entities in `value`:**
   - **Wrong:** `value="API & UI <v2>"` (breaks XML parser completely!).
   - **Right:** `value="API &amp; UI &amp;lt;v2&amp;gt;"` (or `&lt;br&gt;` for HTML line breaks when `html=1`).
8. **External URLs inside standalone `.svg`:**
   - **Wrong:** `<image href="https://.../icon.svg"/>` (blocked by GitHub CSP / offline viewers).
   - **Right:** Embed inline vector `<path>` or `data:image/svg+xml` directly.

## Pre-Ship Verification Checklist

Before presenting any `.drawio` or `.svg` diagram to the user:

- [ ] Icons selected from verified catalog (`python3 <SKILL_DIR>/scripts/drawio_icons.py search` / `references/icon-catalog.md`), preferring Google Cloud icons when stack is GCP or unspecified
- [ ] All `icon=<provider>:<slug>` tokens resolved via `python3 <SKILL_DIR>/scripts/drawio_icons.py resolve` (zero raw `icon=` left in `.drawio`)
- [ ] `python3 <SKILL_DIR>/scripts/validate_drawio.py --strict <file>.drawio` exits `0` with `0` errors and `0` warnings
- [ ] Structural SVG preview generated via `python3 <SKILL_DIR>/scripts/preview_drawio.py <file>.drawio --out .agents/scratch/preview.svg` and visually inspected with `read_file`
- [ ] Zone hierarchy <= 4 levels deep (5-tier EAB exception allowed only for `Service -> Pod` inside a `Namespace`, as in `assets/starter-gcp-blueprint.drawio`) with `>= 16px` inner padding and `>= 28px` reserved header strip
- [ ] Every service sits inside a crisp white rounded Product Card with zero clipped labels
- [ ] All connectors are orthogonal with consistent solid (traffic/data) vs dashed (control/CI-CD) semantics
- [ ] Compact bottom-left Legend matches every connector and dashed-border style used in the diagram
- [ ] Non-Google components harmonize seamlessly inside the Google Cloud Architecture Center visual grammar
