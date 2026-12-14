# Standalone SVG Mode (Google Cloud Style)

Use standalone `.svg` mode **only** when the diagram must render directly in GitHub Markdown (`![Architecture](docs/arch.svg)`), pull requests, or static HTML pages without Draw.io installed. When the user wants an editable source diagram or does not specify SVG, author `.drawio` XML first (you can still render an SVG preview via `scripts/preview_drawio.py`).

## 1. SVG Shell & Reusable `<defs>`

Use explicit `viewBox`, white background `<rect>`, Roboto/Helvetica CSS classes, and reusable `<marker>` arrowheads:

```xml
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1120 680" width="1120" height="680" role="img" aria-labelledby="diagram-title">
  <title id="diagram-title">System Architecture</title>
  <defs>
    <style>
      text { font-family: 'Roboto', 'Google Sans', Helvetica, Arial, sans-serif; fill: #202124; }
      .zone-title { font-size: 12px; font-weight: 600; text-anchor: middle; }
      .zone-sub { font-size: 10px; fill: #5F6368; text-anchor: middle; }
      .card-title { font-size: 11px; font-weight: 500; }
      .card-sub { font-size: 9.5px; fill: #5F6368; }
      .edge-label { font-size: 9.5px; fill: #202124; text-anchor: middle; }
      .legend-text { font-size: 10px; fill: #202124; }
    </style>
    <marker id="arrow-solid" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
      <path d="M 0 1 L 9 5 L 0 9 z" fill="#202124"/>
    </marker>
    <marker id="arrow-ctrl" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
      <path d="M 0 1 L 9 5 L 0 9 z" fill="#5F6368"/>
    </marker>
  </defs>
  <rect x="0" y="0" width="1120" height="680" fill="#FFFFFF"/>
</svg>
```

## 2. Identical Visual Tokens

Reuse the exact colors from `references/google-style-guide.md`:
- **Primary Project / Cluster Zone:** `fill="#AECBFA" stroke="#4285F4" stroke-width="1" rx="6"`
- **Region / VPC Zone:** `fill="#F8F9FA" stroke="#BDC1C6" stroke-width="1" rx="4"`
- **Namespace / Tenant Zone:** `fill="#FFEEBD" stroke="#D9B85C" stroke-width="1" rx="4"`
- **CI/CD / Neutral Project Zone:** `fill="#F1F3F4" stroke="#BDC1C6" stroke-width="1" rx="4"`
- **Dashed Gateway / Edge Box:** `fill="#FFFFFF" fill-opacity="0.65" stroke="#5F6368" stroke-width="1" stroke-dasharray="6 4" rx="4"`
- **Product Card:** `fill="#FFFFFF" stroke="#202124" stroke-width="1" rx="4"` (`stroke="#DADCE0"` on white/grey zones)
- **Data Plane Path:** `<polyline fill="none" stroke="#202124" stroke-width="1.5" marker-end="url(#arrow-solid)" points="..."/>`
- **Control Plane Path:** `<polyline fill="none" stroke="#5F6368" stroke-width="1.2" stroke-dasharray="6 4" marker-end="url(#arrow-ctrl)" points="..."/>`

## 3. Clean Inline Product Icons in Standalone SVG

- **Google Cloud services:** Embed crisp 3-tone `#4285F4` / `#669DF6` / `#AECBFA` vector glyphs inside a `<g transform="translate(x,y)">` (`24x24` or `28x28`), or copy verified icon paths from `references/icon-catalog.json`.
- **Scope copied SVG classes and IDs:** Many `gcp_svg` payloads in `references/icon-catalog.json` reuse generic `<style>` class names (`.st0`, `.st1`, `.st2`, `.D`) and `<defs>`/`<mask>`/`<filter>` IDs (`id="A"`, `id="B"`, `url(#A)`). When embedding multiple icons directly in one standalone `.svg`, rename classes/IDs per icon (or inline `fill="..."`) so styles and filter/mask IDs do not collide.
- **Non-Google services:** Use clean, flat single-accent geometric icons (`#326CE5` K8s hexagon, `#ED7100` AWS badge, `#0078D4` Azure badge, `#5F6368` generic DB/user/browser/queue) inside the exact same white rounded Product Card.
- **Zero external `<image href="https://...">` URLs!** Standalone SVGs must be 100% self-contained so GitHub's image proxy (`camo`) and offline viewers render every icon without broken links.

## 4. Visual Verification of Standalone SVG

Validate XML well-formedness (`python3 -c 'import xml.etree.ElementTree as ET; ET.parse("diagram.svg")'`) and inspect the rendered `.svg` directly (or convert to PNG via headless Chrome into `.agents/scratch/` and open with `read_file`) to confirm zero clipped labels and clean right-angle arrow paths. Starter template: `assets/starter-google-style.svg`.
