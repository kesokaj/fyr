# Draw.io (`.drawio`) XML Patterns

Verified uncompressed `<mxfile>` XML patterns for Google Cloud–style architecture diagrams. Always write **uncompressed XML** (plain `<mxGraphModel>` inside `<diagram>`) so diffs are readable in Git and `scripts/validate_drawio.py` and `scripts/preview_drawio.py` inspect every cell directly.

## 1. Document Skeleton

Every `.drawio` file requires `<mxCell id="0"/>` and `<mxCell id="1" parent="0"/>`. Set `grid="1" gridSize="10"` and `background="#FFFFFF"`.

```xml
<mxfile host="app.diagrams.net" modified="2026-12-14T00:00:00.000Z" agent="architecture-diagrams" version="24.7.0" type="device">
  <diagram id="arch-main" name="Architecture">
    <mxGraphModel dx="1200" dy="800" grid="1" gridSize="10" guides="1" tooltips="1" connect="1" arrows="1" fold="1" page="1" pageScale="1" pageWidth="1280" pageHeight="860" background="#FFFFFF" math="0" shadow="0">
      <root>
        <mxCell id="0"/>
        <mxCell id="1" parent="0"/>
        <!-- Zones (containers), Product Cards (groups/vertices), Connectors (edges), Legend -->
      </root>
    </mxGraphModel>
  </diagram>
</mxfile>
```

**XML escaping rule:** In `value="..."`, always escape `&` -> `&amp;`, `<` -> `&lt;`, `>` -> `&gt;`, `"` -> `&quot;`. Because `html=1` is set on labels, write line breaks as `&lt;br&gt;` and styled spans as `&lt;b&gt;Title&lt;/b&gt;&lt;br&gt;&lt;font style=&quot;font-size:9px;color:#5F6368;&quot;&gt;subtitle&lt;/font&gt;`.

## 2. Zone Containers (Parent-Relative Coordinates)

Give every Zone `container=1;collapsible=0;recursiveResize=0;` so child cards move cleanly with the zone without collapsing or resizing unexpectedly.

Child cells of a Zone use **coordinates relative to the Zone's top-left corner `(0, 0)`** — NEVER canvas-absolute coordinates!

### Primary Project Zone (Blue — EAB Style)

```xml
<mxCell id="zone_cluster_proj" value="&lt;b&gt;Cluster project&lt;/b&gt;&lt;br&gt;&lt;font style=&quot;font-size:9px;color:#3C4043;&quot;&gt;eab-gke-&amp;lt;env&amp;gt;&lt;/font&gt;" style="rounded=1;absoluteArcSize=1;arcSize=6;whiteSpace=wrap;html=1;container=1;collapsible=0;recursiveResize=0;fillColor=#AECBFA;strokeColor=#4285F4;strokeWidth=1;verticalAlign=top;align=center;spacingTop=6;fontFamily=Helvetica;fontSize=11;fontColor=#202124;" vertex="1" parent="1">
  <mxGeometry x="300" y="20" width="760" height="620" as="geometry"/>
</mxCell>
```

### Nested Region / Neutral Zone (Light Grey / White)

```xml
<mxCell id="zone_region1" value="&lt;b&gt;Region 1&lt;/b&gt;&lt;br&gt;&lt;font style=&quot;font-size:9px;color:#5F6368;&quot;&gt;us-west1&lt;/font&gt;" style="rounded=1;absoluteArcSize=1;arcSize=4;whiteSpace=wrap;html=1;container=1;collapsible=0;recursiveResize=0;fillColor=#F8F9FA;strokeColor=#BDC1C6;strokeWidth=1;verticalAlign=top;align=center;spacingTop=6;fontFamily=Helvetica;fontSize=11;fontColor=#202124;" vertex="1" parent="zone_cluster_proj">
  <mxGeometry x="20" y="210" width="350" height="390" as="geometry"/>
</mxCell>
```

### Warm Namespace / Tenant Zone (Yellow — EAB Style)

```xml
<mxCell id="zone_ns1" value="&lt;b&gt;Namespace&lt;/b&gt;&lt;br&gt;&lt;font style=&quot;font-size:9px;color:#5F6368;&quot;&gt;tenant1&lt;/font&gt;" style="rounded=1;absoluteArcSize=1;arcSize=4;whiteSpace=wrap;html=1;container=1;collapsible=0;recursiveResize=0;fillColor=#FFEEBD;strokeColor=#D9B85C;strokeWidth=1;verticalAlign=top;align=center;spacingTop=4;fontFamily=Helvetica;fontSize=10;fontColor=#202124;" vertex="1" parent="zone_gke1">
  <mxGeometry x="15" y="40" width="290" height="145" as="geometry"/>
</mxCell>
```

### Dashed Boundary / Edge Group (Gateway / Security / Optional)

```xml
<mxCell id="zone_edge_mesh" value="" style="rounded=1;absoluteArcSize=1;arcSize=4;whiteSpace=wrap;html=1;container=1;collapsible=0;recursiveResize=0;fillColor=#FFFFFF;fillOpacity=40;strokeColor=#5F6368;strokeWidth=1;dashed=1;dashPattern=6 4;" vertex="1" parent="zone_cluster_proj">
  <mxGeometry x="70" y="130" width="520" height="64" as="geometry"/>
</mxCell>
```

## 3. Product Cards (Unified Pattern for ALL Providers)

Use a 2-cell group (`card_bg` + `card_icon` child, or 3-cell `card_bg` + `card_icon` + `card_label` for pixel-exact wrapping). The **2-cell card** (matching Draw.io's `addGCP2UserProductCard`) is compact and easy to connect: connect edges to the **outer `card_bg` ID** so arrows terminate cleanly on the card border!

### Variant A — Semantic `icon=` Placeholder (Resolved by `scripts/drawio_icons.py resolve`)

Write readable semantic tokens during authoring, then run `drawio_icons.py resolve <file> --in-place` to stamp verified official multi-tone GCP SVGs or native stencils:

```xml
<!-- Card frame (connect edges to id="card_lb") -->
<mxCell id="card_lb" value="Cloud Load&lt;br&gt;Balancing" style="rounded=1;absoluteArcSize=1;arcSize=4;whiteSpace=wrap;html=1;container=1;collapsible=0;recursiveResize=0;fillColor=#FFFFFF;strokeColor=#202124;strokeWidth=1;fontFamily=Helvetica;fontSize=11;fontColor=#202124;align=left;verticalAlign=middle;spacingLeft=46;spacingRight=8;" vertex="1" parent="zone_edge_mesh">
  <mxGeometry x="180" y="10" width="160" height="44" as="geometry"/>
</mxCell>
<mxCell id="card_lb_icon" value="" style="icon=gcp:cloud_load_balancing;part=1;connectable=0;" vertex="1" parent="card_lb">
  <mxGeometry x="10" y="8" width="28" height="28" as="geometry"/>
</mxCell>
```

Putting the label on `card_bg` with `spacingLeft=46;align=left;verticalAlign=middle;` and the icon as an unconnectable child (`part=1;connectable=0;`) at `(10, 8, 28, 28)` guarantees:
1. Text wraps cleanly inside the card width (`whiteSpace=wrap;html=1;`) and never overflows past the right border!
2. Edges attach to `card_bg` cleanly on all four sides!
3. Every icon provider (`gcp`, `gcp3`, `gcp2`, `k8s`, `aws4`, `azure2`, `cisco19`) uses the **exact same card geometry**!

### Variant B — Direct Native Draw.io Stencil Icons (No Resolution Needed)

Swap only the inner `*_icon` cell's `style`:

- **GCP3 (2026 native vector stencil):**
  `sketch=0;html=1;aspect=fixed;strokeColor=none;fillColor=#4285F4;shape=mxgraph.gcp3.cloudrun;part=1;connectable=0;`
- **GCP2 device / actor icon:**
  `sketch=0;html=1;aspect=fixed;strokeColor=none;fillColor=#202124;shape=mxgraph.gcp2.users;part=1;connectable=0;`
- **Kubernetes (`mxgraph.kubernetes.icon2`):**
  `sketch=0;html=1;aspect=fixed;dashed=0;fillColor=#326CE5;strokeColor=#FFFFFF;shape=mxgraph.kubernetes.icon2;prIcon=pod;part=1;connectable=0;`
- **AWS4 (`mxgraph.aws4.resourceIcon`):**
  `sketch=0;outlineConnect=0;gradientColor=none;strokeColor=#FFFFFF;fillColor=#ED7100;aspect=fixed;html=1;shape=mxgraph.aws4.resourceIcon;resIcon=mxgraph.aws4.eks;part=1;connectable=0;`
- **Azure2 (`img/lib/azure2/...`):**
  `image;aspect=fixed;html=1;points=[];image=img/lib/azure2/containers/Kubernetes_Services.svg;part=1;connectable=0;`
- **Cisco19 (`mxgraph.cisco19.rect`):**
  `sketch=0;html=1;aspect=fixed;fillColor=#005073;strokeColor=none;shape=mxgraph.cisco19.rect;prIcon=firewall;part=1;connectable=0;`

### Variant C — Stacked / Replicated Card (`mxgraph.gcp2.doubleRect`)

Use `shape=mxgraph.gcp2.doubleRect;` on `card_bg` (add `+8px` to width & height) to depict replicated clusters, worker pools, or multi-instance services.

## 4. Orthogonal Connectors & Anchor Control

Always specify explicit `exitX`/`exitY`/`entryX`/`entryY` (values `0`, `0.25`, `0.5`, `0.75`, `1`) on dense diagrams so arrows leave cleanly from the right/bottom/left/top side instead of colliding at a single midpoint!

### Data Plane / Traffic Flow (Solid)

```xml
<mxCell id="edge_user_lb" value="" style="edgeStyle=orthogonalEdgeStyle;rounded=0;orthogonalLoop=1;jettySize=auto;html=1;strokeColor=#202124;strokeWidth=1.5;endArrow=block;endFill=1;endSize=6;exitX=1;exitY=0.5;exitDx=0;exitDy=0;entryX=0.5;entryY=0;entryDx=0;entryDy=0;" edge="1" parent="1" source="card_user" target="card_lb">
  <mxGeometry relative="1" as="geometry"/>
</mxCell>
```

### Control Plane / CI-CD / IaC Flow (Dashed with Label)

```xml
<mxCell id="edge_deploy" value="Deploy" style="edgeStyle=orthogonalEdgeStyle;rounded=0;orthogonalLoop=1;jettySize=auto;html=1;strokeColor=#202124;strokeWidth=1.2;dashed=1;dashPattern=6 4;endArrow=block;endFill=1;endSize=6;fontFamily=Helvetica;fontSize=9;fontColor=#202124;labelBackgroundColor=#FFFFFF;exitX=1;exitY=0.5;exitDx=0;exitDy=0;entryX=0;entryY=0.5;entryDx=0;entryDy=0;" edge="1" parent="1" source="card_cloud_deploy" target="zone_gke1">
  <mxGeometry relative="1" as="geometry"/>
</mxCell>
```

*Note:* Always attach `edge="1"` cells to `parent="1"` (the root layer) so cross-zone connectors draw **on top** of zone fills and never clip behind sibling containers. Use `<Array as="points"><mxPoint x="..." y="..."/></Array>` inside `<mxGeometry relative="1" as="geometry">` when routing around intermediate zones.

## 5. Compact Bottom-Left Legend

Place a clean legend box at bottom-left (`parent="1"`) containing two short edge-sample lines and labels:

```xml
<mxCell id="legend_box" value="" style="rounded=1;absoluteArcSize=1;arcSize=4;whiteSpace=wrap;html=1;container=1;collapsible=0;recursiveResize=0;fillColor=#FFFFFF;strokeColor=#202124;strokeWidth=1;" vertex="1" parent="1">
  <mxGeometry x="20" y="700" width="240" height="36" as="geometry"/>
</mxCell>
<mxCell id="legend_data_line" value="" style="endArrow=block;endFill=1;endSize=5;html=1;strokeColor=#202124;strokeWidth=1.5;" edge="1" parent="legend_box">
  <mxGeometry width="36" relative="1" as="geometry">
    <mxPoint x="12" y="18" as="sourcePoint"/>
    <mxPoint x="48" y="18" as="targetPoint"/>
  </mxGeometry>
</mxCell>
<mxCell id="legend_data_lbl" value="Traffic flow" style="text;html=1;align=left;verticalAlign=middle;fontFamily=Helvetica;fontSize=10;fontColor=#202124;" vertex="1" parent="legend_box">
  <mxGeometry x="52" y="8" width="66" height="20" as="geometry"/>
</mxCell>
<mxCell id="legend_ctrl_line" value="" style="endArrow=block;endFill=1;endSize=5;html=1;strokeColor=#202124;strokeWidth=1.2;dashed=1;dashPattern=5 3;" edge="1" parent="legend_box">
  <mxGeometry width="36" relative="1" as="geometry">
    <mxPoint x="122" y="18" as="sourcePoint"/>
    <mxPoint x="158" y="18" as="targetPoint"/>
  </mxGeometry>
</mxCell>
<mxCell id="legend_ctrl_lbl" value="Control plane" style="text;html=1;align=left;verticalAlign=middle;fontFamily=Helvetica;fontSize=10;fontColor=#202124;" vertex="1" parent="legend_box">
  <mxGeometry x="162" y="8" width="74" height="20" as="geometry"/>
</mxCell>
```
