package fyr_test

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/vet"
)

func runPyScript(t *testing.T, args ...string) (string, error) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	cmd := exec.CommandContext(t.Context(), py, append([]string{"-B"}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func assertValidXML(t *testing.T, name string, data []byte) {
	t.Helper()
	var doc any
	if err := xml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s is not well-formed XML: %v", name, err)
	}
}

func TestArchitectureDiagramsSkillMatchesPromptsAndRespectsMermaidBoundary(t *testing.T) {
	t.Parallel()
	inv, err := harness.LoadInventory(harness.DirSource("."))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	catalog := make([]vet.SkillMeta, 0, len(inv.Skills))
	found := false
	for _, s := range inv.Skills {
		if s.Name == "architecture-diagrams" {
			found = true
		}
		catalog = append(catalog, vet.SkillMeta{
			Name:        s.Name,
			Description: s.Description,
			Path:        "~/.gemini/config/skills/" + s.Name + "/SKILL.md",
		})
	}
	if !found {
		t.Fatal("architecture-diagrams skill not discovered in inventory")
	}

	got, _ := vet.MatchSkills(
		"Generate a Google Cloud style Draw.io architecture diagram with zones and product cards",
		vet.IntentTask,
		[]string{"docs/arch.drawio"},
		catalog,
	)
	if len(got) == 0 || got[0].Name != "architecture-diagrams" {
		t.Fatalf("expected architecture-diagrams first for draw.io architecture prompt, got %+v", got)
	}

	gotMermaid, _ := vet.MatchSkills(
		"Fix Mermaid v11 flowchart and sequence diagram quoting and escaping",
		vet.IntentTask,
		nil,
		catalog,
	)
	for _, s := range gotMermaid {
		if s.Name == "architecture-diagrams" {
			t.Errorf("Mermaid-only prompt matched architecture-diagrams: %+v", gotMermaid)
		}
	}
}

func TestArchitectureDiagramsCatalogParityAndUniqueness(t *testing.T) {
	t.Parallel()
	skillDir := filepath.Join("skills", "architecture-diagrams")
	rawCat, err := os.ReadFile(filepath.Join(skillDir, "references", "icon-catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cat struct {
		GCP3   struct{ Products, Categories []string } `json:"gcp3"`
		GCP2   struct{ Shapes []string }               `json:"gcp2"`
		GCPSVG map[string]struct {
			Label  string `json:"label"`
			SVGB64 string `json:"svg_b64"`
		} `json:"gcp_svg"`
		Kubernetes struct {
			PRIcons []string `json:"pr_icons"`
		} `json:"kubernetes"`
		AWS4 struct {
			ResourceIcons []string `json:"resource_icons"`
			DirectShapes  []string `json:"direct_shapes"`
		} `json:"aws4"`
		Azure2 struct {
			SVGPaths []string `json:"svg_paths"`
		} `json:"azure2"`
		Cisco19 struct {
			PRIcons      []string `json:"pr_icons"`
			DirectShapes []string `json:"direct_shapes"`
		} `json:"cisco19"`
	}
	if err := json.Unmarshal(rawCat, &cat); err != nil {
		t.Fatalf("unmarshal icon-catalog.json: %v", err)
	}
	seenB64 := map[string]string{}
	for slug, item := range cat.GCPSVG {
		if prev, dup := seenB64[item.SVGB64]; dup {
			t.Errorf("gcp_svg duplicate SVG payload shared by %q and %q", prev, slug)
		}
		seenB64[item.SVGB64] = slug
	}

	// Verify every curated backticked slug/path listed in references/icon-catalog.md exists in icon-catalog.json.
	mdBytes, err := os.ReadFile(filepath.Join(skillDir, "references", "icon-catalog.md"))
	if err != nil {
		t.Fatal(err)
	}
	sets := map[string]map[string]bool{
		"gcp":     {},
		"gcp3":    {},
		"gcp2":    {},
		"k8s":     {},
		"aws4":    {},
		"azure2":  {},
		"cisco19": {},
	}
	for k := range cat.GCPSVG {
		sets["gcp"][k] = true
	}
	for _, s := range append(append([]string{}, cat.GCP3.Products...), cat.GCP3.Categories...) {
		sets["gcp3"][s] = true
	}
	for _, s := range cat.GCP2.Shapes {
		sets["gcp2"][s] = true
	}
	for _, s := range cat.Kubernetes.PRIcons {
		sets["k8s"][s] = true
	}
	for _, s := range append(append([]string{}, cat.AWS4.ResourceIcons...), cat.AWS4.DirectShapes...) {
		sets["aws4"][s] = true
	}
	for _, s := range cat.Azure2.SVGPaths {
		sets["azure2"][s] = true
	}
	for _, s := range append(append([]string{}, cat.Cisco19.PRIcons...), cat.Cisco19.DirectShapes...) {
		sets["cisco19"][s] = true
	}

	sectionByHeading := map[string]string{
		"### Google Cloud — Modern Multi-Tone SVGs": "gcp",
		"### Google Cloud — 2026 Native Stencils":   "gcp3",
		"### Generic Users, Devices & Systems":      "gcp2",
		"### Kubernetes":                            "k8s",
		"### AWS4":                                  "aws4",
		"### Azure2":                                "azure2",
		"### Cisco / On-Prem Networking":            "cisco19",
	}
	tickRe := regexp.MustCompile("`([^`]+)`")
	curProvider := ""
	checked := 0
	for _, line := range strings.Split(string(mdBytes), "\n") {
		if strings.HasPrefix(line, "### ") {
			curProvider = ""
			for prefix, prov := range sectionByHeading {
				if strings.HasPrefix(line, prefix) {
					curProvider = prov
					break
				}
			}
			continue
		}
		if curProvider == "" || strings.HasPrefix(line, "| Category |") {
			continue
		}
		for _, m := range tickRe.FindAllStringSubmatch(line, -1) {
			tok := m[1]
			if strings.ContainsAny(tok, " <>:") || strings.HasSuffix(tok, ".json") || tok == "prIcon" {
				continue
			}
			if curProvider == "azure2" && !strings.HasPrefix(tok, "img/lib/azure2/") {
				continue
			}
			checked++
			if !sets[curProvider][tok] {
				t.Errorf("icon-catalog.md curated %s entry %q not found in icon-catalog.json", curProvider, tok)
			}
		}
	}
	if checked < 100 {
		t.Errorf("expected >= 100 curated entries checked in icon-catalog.md, checked %d", checked)
	}
}

func TestArchitectureDiagramsIconsCLI(t *testing.T) {
	t.Parallel()
	skillDir := filepath.Join("skills", "architecture-diagrams")
	iconsScript := filepath.Join(skillDir, "scripts", "drawio_icons.py")
	tmp := t.TempDir()

	// 1. GCP-first search, list, and style.
	out, err := runPyScript(t, iconsScript, "search", "cloud run")
	if err != nil || !strings.HasPrefix(strings.TrimSpace(out), "gcp:cloud_run") {
		t.Fatalf("search 'cloud run' = %q, err=%v; want gcp:cloud_run first", out, err)
	}
	if out, err := runPyScript(t, iconsScript, "list", "k8s"); err != nil || !strings.Contains(out, "k8s:pod") {
		t.Fatalf("list k8s failed: %v\n%s", err, out)
	}
	if out, err := runPyScript(t, iconsScript, "style", "gcp3:cloudrun"); err != nil || !strings.Contains(out, "shape=mxgraph.gcp3.cloudrun;") {
		t.Fatalf("style gcp3:cloudrun failed: %v\n%s", err, out)
	}

	// 2. card with default --id and with XML-special chars in --id / --title produces valid XML.
	cardDefault, err := runPyScript(t, iconsScript, "card", "gcp:cloud_run", "--title", "API Service", "--subtitle", "Cloud Run")
	if err != nil {
		t.Fatalf("card without --id failed: %v\n%s", err, cardDefault)
	}
	assertValidXML(t, "card default", []byte("<root>"+cardDefault+"</root>"))

	cardEsc, err := runPyScript(t, iconsScript, "card", "k8s:pod", "--id", `card_"<x>"`, "--title", `A & B <1>`, "--border", "#202124")
	if err != nil {
		t.Fatalf("card with special chars failed: %v\n%s", err, cardEsc)
	}
	assertValidXML(t, "card escaped", []byte("<root>"+cardEsc+"</root>"))

	// Must-fail: style injection via semicolon in --border.
	if out, err := runPyScript(t, iconsScript, "card", "gcp:cloud_run", "--title", "Bad", "--border", "#000;fillColor=#f00"); err == nil {
		t.Fatalf("card accepted semicolon injection in --border:\n%s", out)
	}

	// 3. resolve handles leading whitespace before icon= and writes atomically (--in-place / --out).
	draftPath := filepath.Join(tmp, "draft.drawio")
	draftXML := `<mxfile><diagram id="d" name="D"><mxGraphModel><root>` +
		`<mxCell id="0"/><mxCell id="1" parent="0"/>` +
		`<mxCell id="i1" value="" style="part=1; icon=gcp:cloud_build; connectable=0;" vertex="1" parent="1"><mxGeometry x="10" y="10" width="28" height="28" as="geometry"/></mxCell>` +
		`</root></mxGraphModel></diagram></mxfile>`
	if err := os.WriteFile(draftPath, []byte(draftXML), 0o600); err != nil {
		t.Fatal(err)
	}
	resolvedOut := filepath.Join(tmp, "resolved.drawio")
	if out, err := runPyScript(t, iconsScript, "resolve", draftPath, "--out", resolvedOut); err != nil {
		t.Fatalf("resolve --out failed: %v\n%s", err, out)
	}
	if b, err := os.ReadFile(resolvedOut); err != nil || strings.Contains(string(b), "icon=") || !strings.Contains(string(b), "data:image/svg+xml,") {
		t.Fatalf("resolved --out missing expanded SVG: err=%v", err)
	}
	if out, err := runPyScript(t, iconsScript, "resolve", draftPath, "--in-place"); err != nil {
		t.Fatalf("resolve --in-place failed: %v\n%s", err, out)
	}
	// Must-fail: --in-place and --out together rejected.
	if _, err := runPyScript(t, iconsScript, "resolve", draftPath, "--in-place", "--out", resolvedOut); err == nil {
		t.Error("resolve accepted mutually exclusive --in-place and --out")
	}
	// Must-fail: unknown icon token refused.
	badTokPath := filepath.Join(tmp, "badtok.drawio")
	if err := os.WriteFile(badTokPath, []byte(strings.ReplaceAll(draftXML, "gcp:cloud_build", "gcp:nonexistent_xyz")), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runPyScript(t, iconsScript, "resolve", badTokPath); err == nil || !strings.Contains(out, "unknown icon token") {
		t.Errorf("resolve unknown token: err=%v, out=%q; want non-zero with 'unknown icon token'", err, out)
	}
}

func TestArchitectureDiagramsValidateAndPreviewHardening(t *testing.T) {
	t.Parallel()
	skillDir := filepath.Join("skills", "architecture-diagrams")
	validateScript := filepath.Join(skillDir, "scripts", "validate_drawio.py")
	previewScript := filepath.Join(skillDir, "scripts", "preview_drawio.py")
	tmp := t.TempDir()

	// 1. Starter .drawio assets pass --strict + --json and render well-formed SVG previews.
	for _, asset := range []string{"starter-gcp-blueprint.drawio", "starter-multicloud-k8s.drawio"} {
		p := filepath.Join(skillDir, "assets", asset)
		jsonOut, err := runPyScript(t, validateScript, "--strict", "--json", p)
		if err != nil {
			t.Fatalf("validate_drawio --strict --json %s failed: %v\n%s", asset, err, jsonOut)
		}
		var parsed []struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal([]byte(jsonOut), &parsed); err != nil || len(parsed) != 1 || !parsed[0].OK {
			t.Fatalf("validate --json unexpected output: %v\n%s", err, jsonOut)
		}
		svgOut := filepath.Join(tmp, asset+".svg")
		if out, err := runPyScript(t, previewScript, p, "--out", svgOut); err != nil {
			t.Fatalf("preview_drawio %s failed: %v\n%s", asset, err, out)
		}
		b, err := os.ReadFile(svgOut)
		if err != nil {
			t.Fatal(err)
		}
		assertValidXML(t, asset+" preview SVG", b)
	}

	// 2. Standalone starter-google-style.svg is valid XML with zero double-escaped entities or external URLs.
	standaloneSVG, err := os.ReadFile(filepath.Join(skillDir, "assets", "starter-google-style.svg"))
	if err != nil {
		t.Fatal(err)
	}
	assertValidXML(t, "starter-google-style.svg", standaloneSVG)
	if strings.Contains(string(standaloneSVG), "&amp;amp;") || strings.Contains(string(standaloneSVG), "href=\"http") {
		t.Error("starter-google-style.svg has double-escaped entity or external URL")
	}

	// 3. Must-fail validator matrix (hallucinated gcp2/k8s, external URL, NaN, cycle, overlap, dup ID, missing file).
	badDrawio := filepath.Join(tmp, "bad.drawio")
	badXML := `<mxfile><diagram id="d" name="Bad"><mxGraphModel><root>` +
		`<mxCell id="0"/><mxCell id="1" parent="0"/>` +
		`<mxCell id="z" value="Zone" style="container=1;" vertex="1" parent="1"><mxGeometry x="10" y="10" width="100" height="80" as="geometry"/></mxCell>` +
		`<mxCell id="c1" value="Run" style="shape=mxgraph.gcp2.cloud_run;" vertex="1" parent="z"><mxGeometry x="90" y="10" width="60" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="c2" value="Raw" style="icon=gcp:cloud_build;" vertex="1" parent="1"><mxGeometry x="200" y="10" width="40" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="c3" value="K8s" style="shape=mxgraph.kubernetes.pod;" vertex="1" parent="1"><mxGeometry x="260" y="10" width="40" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="c4" value="Ext" style="shape=image;image=https://evil.example/x.svg;" vertex="1" parent="1"><mxGeometry x="320" y="10" width="40" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="c5" value="NaN" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="380" y="10" width="NaN" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="cycA" value="" style="rounded=1;" vertex="1" parent="cycB"><mxGeometry x="0" y="0" width="40" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="cycB" value="" style="rounded=1;" vertex="1" parent="cycA"><mxGeometry x="0" y="0" width="40" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="ov1" value="" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="10" y="200" width="80" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="ov2" value="" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="30" y="210" width="80" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="e1" value="" style="edgeStyle=none;" edge="1" parent="1" source="ov1" target="missing_tgt"><mxGeometry relative="1" as="geometry"/></mxCell>` +
		`</root></mxGraphModel></diagram></mxfile>`
	if err := os.WriteFile(badDrawio, []byte(badXML), 0o600); err != nil {
		t.Fatal(err)
	}
	badOut, badErr := runPyScript(t, validateScript, "--strict", badDrawio)
	if badErr == nil {
		t.Fatalf("validate_drawio passed broken diagram:\n%s", badOut)
	}
	for _, want := range []string{
		"unknown mxgraph.gcp2 shape 'cloud_run'",
		"overflow parent z",
		"unresolved placeholder icon=gcp:cloud_build",
		"unsupported kubernetes shape 'mxgraph.kubernetes.pod'",
		"external image URL",
		"missing valid finite <mxGeometry>",
		"parent cycle detected",
		"sibling overlap between ov1 and ov2",
		"edge target 'missing_tgt' does not exist",
	} {
		if !strings.Contains(badOut, want) {
			t.Errorf("validate_drawio missing expected failure %q in:\n%s", want, badOut)
		}
	}
	if _, err := runPyScript(t, validateScript, filepath.Join(tmp, "does-not-exist.drawio")); err == nil {
		t.Error("validate_drawio exited 0 on missing file")
	}

	// 4. Preview security & resilience: crafted arcSize/b64 cannot inject <script>, and cycle/no-geom do not crash.
	injDrawio := filepath.Join(tmp, "inj.drawio")
	injXML := `<mxfile><diagram id="d" name="Inj"><mxGraphModel><root>` +
		`<mxCell id="0"/><mxCell id="1" parent="0"/>` +
		`<mxCell id="a" value="X" style="rounded=1;arcSize=4&quot;/&gt;&lt;script&gt;alert(1)&lt;/script&gt;&lt;rect x=&quot;0;" vertex="1" parent="1"><mxGeometry x="10" y="10" width="80" height="40" as="geometry"/></mxCell>` +
		`<mxCell id="b" value="" style="shape=image;image=data:image/svg+xml,AAA&quot;/&gt;&lt;script&gt;alert(2)&lt;/script&gt;;" vertex="1" parent="1"><mxGeometry x="110" y="10" width="30" height="30" as="geometry"/></mxCell>` +
		`<mxCell id="nogeom" value="NoGeom" style="rounded=1;" vertex="1" parent="1"/>` +
		`<mxCell id="ca" value="" style="rounded=1;" vertex="1" parent="cb"><mxGeometry x="0" y="0" width="20" height="20" as="geometry"/></mxCell>` +
		`<mxCell id="cb" value="" style="rounded=1;" vertex="1" parent="ca"><mxGeometry x="0" y="0" width="20" height="20" as="geometry"/></mxCell>` +
		`</root></mxGraphModel></diagram></mxfile>`
	if err := os.WriteFile(injDrawio, []byte(injXML), 0o600); err != nil {
		t.Fatal(err)
	}
	injSVG := filepath.Join(tmp, "inj.svg")
	if out, err := runPyScript(t, previewScript, injDrawio, "--out", injSVG); err != nil {
		t.Fatalf("preview_drawio crashed on malformed/injection fixture: %v\n%s", err, out)
	}
	svgBytes, err := os.ReadFile(injSVG)
	if err != nil {
		t.Fatal(err)
	}
	assertValidXML(t, "injection preview SVG", svgBytes)
	if strings.Contains(strings.ToLower(string(svgBytes)), "<script") {
		t.Fatalf("preview_drawio emitted injected <script> tag:\n%s", string(svgBytes))
	}
}
