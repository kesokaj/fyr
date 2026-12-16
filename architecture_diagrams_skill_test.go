package fyr_test

import (
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io/fs"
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

func runBarePy(t *testing.T, dir string, extraEnv []string, args ...string) (string, error) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	cmd := exec.CommandContext(t.Context(), py, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	env := make([]string, 0, len(os.Environ())+len(extraEnv))
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "PYTHONDONTWRITEBYTECODE=") {
			continue
		}
		env = append(env, e)
	}
	cmd.Env = append(env, extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func wrapDrawioCells(cells string) string {
	return `<mxfile><diagram id="d" name="Test"><mxGraphModel><root>` +
		`<mxCell id="0"/><mxCell id="1" parent="0"/>` +
		cells +
		`</root></mxGraphModel></diagram></mxfile>`
}

func b64InlineSVG(svg string) string {
	return "data:image/svg+xml," + base64.StdEncoding.EncodeToString([]byte(svg))
}

func TestArchitectureDiagramsLicenseAndCatalogHygiene(t *testing.T) {
	t.Parallel()
	skillDir := filepath.Join("skills", "architecture-diagrams")
	licPath := filepath.Join(skillDir, "references", "LICENSE")
	licBytes, err := os.ReadFile(licPath)
	if err != nil {
		t.Fatalf("read %s: %v", licPath, err)
	}
	licText := string(licBytes)
	for _, want := range []string{
		"Apache License",
		"Version 2.0, January 2004",
		"jgraph/drawio",
		"9d42d1cbb3b3043971f8fbebf5b2e932db154897",
	} {
		if !strings.Contains(licText, want) {
			t.Errorf("%s missing %q", licPath, want)
		}
	}

	rawCat, err := os.ReadFile(filepath.Join(skillDir, "references", "icon-catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var catObj map[string]any
	if err := json.Unmarshal(rawCat, &catObj); err != nil {
		t.Fatal(err)
	}
	gcp2, ok := catObj["gcp2"].(map[string]any)
	if !ok {
		t.Fatal("icon-catalog.json missing gcp2 object")
	}
	if _, hasDevices := gcp2["devices"]; hasDevices {
		t.Error("icon-catalog.json gcp2 must not retain unused 'devices' key")
	}
	if _, hasShapes := gcp2["shapes"]; !hasShapes {
		t.Error("icon-catalog.json gcp2 missing 'shapes' key")
	}

	vendoredBytes, err := os.ReadFile(filepath.Join("skills", "VENDORED.md"))
	if err != nil {
		t.Fatal(err)
	}
	vendoredText := string(vendoredBytes)
	forksIdx := strings.Index(vendoredText, "## Forks")
	notesIdx := strings.Index(vendoredText, "## Notes")
	if forksIdx < 0 || notesIdx < 0 || notesIdx <= forksIdx {
		t.Fatalf("unexpected skills/VENDORED.md section structure")
	}
	forksSec := vendoredText[forksIdx:notesIdx]
	notesSec := vendoredText[notesIdx:]
	if strings.Contains(forksSec, "architecture-diagrams") {
		t.Error("skills/VENDORED.md must not list architecture-diagrams under ## Forks")
	}
	for _, want := range []string{"architecture-diagrams", "jgraph/drawio", "9d42d1cbb3b3043971f8fbebf5b2e932db154897", "Apache-2.0"} {
		if !strings.Contains(notesSec, want) {
			t.Errorf("skills/VENDORED.md ## Notes missing %q", want)
		}
	}
}

func TestArchitectureDiagramsImageAndSVGXMLHardening(t *testing.T) {
	t.Parallel()
	skillDir := filepath.Join("skills", "architecture-diagrams")
	validateScript := filepath.Join(skillDir, "scripts", "validate_drawio.py")
	previewScript := filepath.Join(skillDir, "scripts", "preview_drawio.py")
	tmp := t.TempDir()

	// 1. Unallowlisted image= schemes rejected by validator and rendered as BAD badge (never falling through to GCP badge).
	badImgDrawio := filepath.Join(tmp, "bad_images.drawio")
	if err := os.WriteFile(badImgDrawio, []byte(wrapDrawioCells(
		`<mxCell id="c_file" value="" style="shape=image;image=file:///etc/passwd;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="28" height="28" as="geometry"/></mxCell>`+
			`<mxCell id="c_proto" value="" style="shape=image;image=//evil.example/x.svg;" vertex="1" parent="1"><mxGeometry x="70" y="20" width="28" height="28" as="geometry"/></mxCell>`+
			`<mxCell id="c_html" value="" style="shape=image;image=data:text/html,hi;" vertex="1" parent="1"><mxGeometry x="120" y="20" width="28" height="28" as="geometry"/></mxCell>`+
			`<mxCell id="c_gcp_file" value="" style="shape=mxgraph.gcp3.cloudrun;image=file:///etc/passwd;" vertex="1" parent="1"><mxGeometry x="170" y="20" width="28" height="28" as="geometry"/></mxCell>`,
	)), 0o600); err != nil {
		t.Fatal(err)
	}
	valOut, valErr := runPyScript(t, validateScript, "--strict", badImgDrawio)
	if valErr == nil {
		t.Fatalf("validate_drawio passed unallowlisted image= schemes:\n%s", valOut)
	}
	for _, id := range []string{"c_file", "c_proto", "c_html", "c_gcp_file"} {
		if !strings.Contains(valOut, id) {
			t.Errorf("validate_drawio missing rejection for %s in:\n%s", id, valOut)
		}
	}

	badImgSVG := filepath.Join(tmp, "bad_images.svg")
	if out, err := runPyScript(t, previewScript, badImgDrawio, "--out", badImgSVG); err != nil {
		t.Fatalf("preview_drawio failed on bad_images.drawio: %v\n%s", err, out)
	}
	svgBytes, err := os.ReadFile(badImgSVG)
	if err != nil {
		t.Fatal(err)
	}
	assertValidXML(t, "bad_images preview SVG", svgBytes)
	svgStr := string(svgBytes)
	if count := strings.Count(svgStr, ">BAD</text>"); count != 4 {
		t.Errorf("expected 4 BAD badges for unallowlisted image= cells, got %d in:\n%s", count, svgStr)
	}
	if strings.Contains(svgStr, ">CLOU<") || strings.Contains(svgStr, "file:///etc/passwd") || strings.Contains(svgStr, "evil.example") || strings.Contains(svgStr, "data:text/html") {
		t.Errorf("preview_drawio leaked unallowlisted image or fell through to GCP badge:\n%s", svgStr)
	}

	// 2. XML-evading inline SVG payloads rejected by both validate_drawio.py and preview_drawio.py.
	evasions := []struct {
		id  string
		svg string
	}{
		{"ev_ns_script", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:svg="http://www.w3.org/2000/svg"><svg:script>alert(1)</svg:script></svg>`},
		{"ev_foreign", `<svg xmlns="http://www.w3.org/2000/svg"><foreignObject width="10" height="10"/></svg>`},
		{"ev_ent_js", `<svg xmlns="http://www.w3.org/2000/svg"><a href="&#106;avascript:alert(1)"><rect width="10" height="10"/></a></svg>`},
		{"ev_ent_html", `<svg xmlns="http://www.w3.org/2000/svg"><a href="&#100;ata:text/html,hi"><rect width="10" height="10"/></a></svg>`},
		{"ev_ext_href", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><image xlink:href="https://evil.example/x.png" width="10" height="10"/></svg>`},
		{"ev_style_url", `<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(https://evil.example/x.svg)}</style><rect width="10" height="10"/></svg>`},
		{"ev_style_child_url", `<svg xmlns="http://www.w3.org/2000/svg"><style><x/>rect{fill:url(https://evil.example/x.svg)}</style><rect width="10" height="10"/></svg>`},
		{"ev_style_child_css_js", `<svg xmlns="http://www.w3.org/2000/svg"><style><x/>rect{background:url(\6a avascript:alert(1))}</style><rect width="10" height="10"/></svg>`},
		{"ev_style_child_only", `<svg xmlns="http://www.w3.org/2000/svg"><style><x/></style><rect width="10" height="10"/></svg>`},
		{"ev_data_xhtml", `<svg xmlns="http://www.w3.org/2000/svg"><a href="data:application/xhtml+xml,%3Chtml/%3E"><rect width="10" height="10"/></a></svg>`},
		{"ev_data_nested_svg", `<svg xmlns="http://www.w3.org/2000/svg"><image href="data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciPjxzY3JpcHQ+YWxlcnQoMSk8L3NjcmlwdD48L3N2Zz4=" width="10" height="10"/></svg>`},
		{"ev_doctype", `<!DOCTYPE svg [<!ENTITY x "a">]><svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`},
		{"ev_non_svg_root", `<html xmlns="http://www.w3.org/1999/xhtml"><svg xmlns="http://www.w3.org/2000/svg"/></html>`},
		{"ev_rel_href", `<svg xmlns="http://www.w3.org/2000/svg"><a href="relative.html"><rect width="10" height="10"/></a></svg>`},
		{"ev_rel_xlink_href", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><use xlink:href="sprites.svg#icon"/></svg>`},
		{"ev_rel_src", `<svg xmlns="http://www.w3.org/2000/svg"><image src="/local/x.png" width="10" height="10"/></svg>`},
		{"ev_scheme_href", `<svg xmlns="http://www.w3.org/2000/svg"><a href="about:blank"><rect width="10" height="10"/></a></svg>`},
	}
	var evCells strings.Builder
	for i, tc := range evasions {
		evCells.WriteString(fmt.Sprintf(`<mxCell id="%s" value="" style="shape=image;image=%s;" vertex="1" parent="1"><mxGeometry x="%d" y="20" width="28" height="28" as="geometry"/></mxCell>`, tc.id, b64InlineSVG(tc.svg), 20+i*40))
	}
	evDrawio := filepath.Join(tmp, "evasions.drawio")
	if err := os.WriteFile(evDrawio, []byte(wrapDrawioCells(evCells.String())), 0o600); err != nil {
		t.Fatal(err)
	}
	evValOut, evValErr := runPyScript(t, validateScript, "--strict", evDrawio)
	if evValErr == nil {
		t.Fatalf("validate_drawio passed XML-evading inline SVG payloads:\n%s", evValOut)
	}
	for _, tc := range evasions {
		if !strings.Contains(evValOut, tc.id) {
			t.Errorf("validate_drawio did not reject %s in:\n%s", tc.id, evValOut)
		}
	}

	evPreview := filepath.Join(tmp, "evasions.svg")
	if out, err := runPyScript(t, previewScript, evDrawio, "--out", evPreview); err != nil {
		t.Fatalf("preview_drawio failed on evasions.drawio: %v\n%s", err, out)
	}
	evSVGBytes, err := os.ReadFile(evPreview)
	if err != nil {
		t.Fatal(err)
	}
	assertValidXML(t, "evasions preview SVG", evSVGBytes)
	evSVG := string(evSVGBytes)
	if count := strings.Count(evSVG, ">BAD</text>"); count != len(evasions) {
		t.Errorf("expected %d BAD badges for XML-evading inline SVGs, got %d in:\n%s", len(evasions), count, evSVG)
	}
	if strings.Contains(evSVG, "data:image/svg+xml;base64,") {
		t.Errorf("preview_drawio embedded rejected inline SVG payload:\n%s", evSVG)
	}

	// 3. Must-pass counterpart: safe inline SVG (with xmlns:v) and catalog azure2 path succeed.
	goodSVG := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:v="https://vecta.io/nano" viewBox="0 0 20 20"><style>.st0{fill:#4285F4;}</style><rect class="st0" width="20" height="20"/></svg>`
	goodDrawio := filepath.Join(tmp, "good_images.drawio")
	if err := os.WriteFile(goodDrawio, []byte(wrapDrawioCells(
		`<mxCell id="c_ok_svg" value="" style="shape=image;image=`+b64InlineSVG(goodSVG)+`;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="28" height="28" as="geometry"/></mxCell>`+
			`<mxCell id="c_ok_az" value="" style="image;aspect=fixed;html=1;image=img/lib/azure2/containers/Kubernetes_Services.svg;" vertex="1" parent="1"><mxGeometry x="70" y="20" width="28" height="28" as="geometry"/></mxCell>`,
	)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runPyScript(t, validateScript, "--strict", goodDrawio); err != nil {
		t.Fatalf("validate_drawio rejected valid inline SVG / azure2 icon: %v\n%s", err, out)
	}
	goodPreview := filepath.Join(tmp, "good_images.svg")
	if out, err := runPyScript(t, previewScript, goodDrawio, "--out", goodPreview); err != nil {
		t.Fatalf("preview_drawio failed on good_images.drawio: %v\n%s", err, out)
	}
	goodBytes, err := os.ReadFile(goodPreview)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(goodBytes), ">BAD</text>") || !strings.Contains(string(goodBytes), "data:image/svg+xml;base64,") {
		t.Errorf("preview_drawio misrendered valid inline SVG / azure2:\n%s", string(goodBytes))
	}

	// 4. Direct validate_inline_svg_xml(raw_bytes) contract across both scripts + all 48 gcp_svg catalog entries.
	pyDirect := strings.Join([]string{
		"import base64, json, pathlib, runpy, sys",
		"cat = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding='utf-8'))",
		"bad_payloads = [",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><animate attributeName=\"x\" to=\"10\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><set attributeName=\"x\" to=\"10\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><iframe src=\"about:blank\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><object data=\"x\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><embed src=\"x\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\" onload=\"alert(1)\"/>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><text>&#106;avascript:alert(1)</text></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><text>&#100;ata:text/html,hi</text></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><style>rect{fill:url(//evil.example/x)}</style></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><style><x/>rect{fill:url(https://evil.example/x.svg)}</style></svg>',",
		`    br'<svg xmlns="http://www.w3.org/2000/svg"><style><x/>rect{background:url(\6a avascript:alert(1))}</style></svg>',`,
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><style><x/></style></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><a href=\"data:application/xhtml+xml,%3Chtml/%3E\"><rect width=\"10\" height=\"10\"/></a></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><image href=\"data:image/svg+xml;base64,PHN2Zy8+\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><image href=\"data:image/png;base64,AAAA//8=\"/></svg>',",
		`    br'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{background:url(\64 ata:image/svg+xml;base64,PHN2Zy8+)}</style></svg>',`,
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><image href=\"file:///etc/passwd\"/></svg>',",
		`    b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{background:url("java\\\nscript:alert(1)")}</style></svg>',`,
		`    b'<svg xmlns="http://www.w3.org/2000/svg"><style>@import "https:/\\\n/evil.example/x.css";</style></svg>',`,
		`    b'<svg xmlns="http://www.w3.org/2000/svg"><rect style="background:url(&apos;https:/\\&#10;/evil.example/x.png&apos;)"/></svg>',`,
		`    b'<svg xmlns="http://www.w3.org/2000/svg"><style>@import "local.css";</style></svg>',`,
		`    b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url("relative.svg")}</style></svg>',`,
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><a href=\"relative.svg\"><rect width=\"10\" height=\"10\"/></a></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><use href=\"./local.svg#g1\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><image href=\"/etc/passwd\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><a href=\"about:blank\"><rect width=\"10\" height=\"10\"/></a></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><a href=\"mailto:user@example.com\"><rect width=\"10\" height=\"10\"/></a></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><use href=\"%23g1\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\" xmlns:xlink=\"http://www.w3.org/1999/xlink\"><use xlink:href=\"local.svg#part\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\" xmlns:xlink=\"http://www.w3.org/1999/xlink\"><image xlink:href=\"relative.png\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\" xmlns:x=\"http://www.w3.org/1999/xlink\"><use x:href=\"relative.svg\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><image src=\"relative.png\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><image src=\"/abs/path.png\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><image src=\"about:blank\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><a HREF=\"relative.svg\"><rect width=\"10\" height=\"10\"/></a></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><image SRC=\"relative.png\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><rect fill=\"url(other.svg#g1)\" width=\"10\" height=\"10\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><rect filter=\"url(/local.svg#f)\" width=\"10\" height=\"10\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><rect clip-path=\"url(sprites.svg#c)\" width=\"10\" height=\"10\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><path d=\"M0 0 L10 10\" marker-end=\"url(arrows.svg#a)\"/></svg>',",
		"    b'<not-xml',",
		"]",
		"good_extra = [",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><defs><linearGradient id=\"g1\"/></defs><style>rect{fill:url(#g1)}</style><rect width=\"10\" height=\"10\" style=\"fill:url(#g1)\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\"><defs><linearGradient id=\"g1\"/><filter id=\"f1\"/></defs><rect width=\"10\" height=\"10\" fill=\"url(#g1)\" filter=\"url(#f1)\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\" xmlns:xlink=\"http://www.w3.org/1999/xlink\"><defs><rect id=\"g1\" width=\"10\" height=\"10\"/></defs><use href=\"#g1\"/><use xlink:href=\"#g1\"/><use href=\" #g1 \"/><a href=\"#g1\"><rect width=\"5\" height=\"5\"/></a><image src=\"#g1\"/></svg>',",
		"    b'<svg xmlns=\"http://www.w3.org/2000/svg\" xmlns:xlink=\"http://www.w3.org/1999/xlink\"><a href=\"\"><rect width=\"5\" height=\"5\"/></a><use xlink:href=\"  \"/><image src=\"\"/></svg>',",
		"]",
		"for script_path in sys.argv[2:]:",
		"    ns = runpy.run_path(script_path)",
		"    fn = ns.get('validate_inline_svg_xml')",
		"    assert callable(fn), f'{script_path}: missing validate_inline_svg_xml'",
		"    for slug, item in cat['gcp_svg'].items():",
		"        raw = base64.b64decode(item['svg_b64'], validate=True)",
		"        ok, reason = fn(raw)",
		"        assert ok, f'{script_path}: rejected catalog gcp_svg {slug}: {reason}'",
		"    for payload in good_extra:",
		"        ok, reason = fn(payload)",
		"        assert ok, f'{script_path}: rejected valid inline SVG {payload!r}: {reason}'",
		"    for payload in bad_payloads:",
		"        ok, reason = fn(payload)",
		"        assert not ok and reason, f'{script_path}: accepted unsafe SVG {payload!r}'",
	}, "\n")
	if out, err := runPyScript(t, "-c", pyDirect,
		filepath.Join(skillDir, "references", "icon-catalog.json"),
		validateScript,
		previewScript,
	); err != nil {
		t.Fatalf("direct validate_inline_svg_xml contract failed: %v\n%s", err, out)
	}

	// 5. <UserObject>/<object>-wrapped <mxCell>, unsafe wrapper link, unexpected <root> child, and outer <!DOCTYPE> must fail closed.
	wrapperCases := []struct {
		name string
		xml  string
	}{
		{
			name: "userobject_bad_image",
			xml: wrapDrawioCells(
				`<UserObject id="u1" label="Wrapped"><mxCell style="shape=image;image=file:///etc/passwd;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="28" height="28" as="geometry"/></mxCell></UserObject>`,
			),
		},
		{
			name: "object_bad_link",
			xml: wrapDrawioCells(
				`<object id="o1" label="BadLink" link="javascript:alert(1)"><mxCell style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell></object>`,
			),
		},
		{
			name: "unexpected_root_child",
			xml: wrapDrawioCells(
				`<script>alert(1)</script>`,
			),
		},
		{
			name: "outer_doctype",
			xml:  `<!DOCTYPE mxfile><mxfile host="app.diagrams.net"><diagram id="d1" name="Page-1"><mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/></root></mxGraphModel></diagram></mxfile>`,
		},
	}
	for _, tc := range wrapperCases {
		p := filepath.Join(tmp, tc.name+".drawio")
		if err := os.WriteFile(p, []byte(tc.xml), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := runPyScript(t, validateScript, "--strict", p); err == nil {
			t.Fatalf("validate_drawio accepted %s:\n%s", tc.name, out)
		}
	}
	// Valid <UserObject> wrapper with safe https link and valid azure2 icon must pass.
	goodWrapper := filepath.Join(tmp, "userobject_ok.drawio")
	if err := os.WriteFile(goodWrapper, []byte(wrapDrawioCells(
		`<UserObject id="u_ok" label="Wrapped OK" link="https://cloud.google.com"><mxCell style="image;aspect=fixed;html=1;image=img/lib/azure2/containers/Kubernetes_Services.svg;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="28" height="28" as="geometry"/></mxCell></UserObject>`,
	)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runPyScript(t, validateScript, "--strict", goodWrapper); err != nil {
		t.Fatalf("validate_drawio rejected valid UserObject: %v\n%s", err, out)
	}
}

func TestArchitectureDiagramsAWS4DirectAndZoneClearance(t *testing.T) {
	t.Parallel()
	skillDir := filepath.Join("skills", "architecture-diagrams")
	validateScript := filepath.Join(skillDir, "scripts", "validate_drawio.py")
	tmp := t.TempDir()

	// 1. aws4_direct must reject resource-icon-only shape used directly (shape=mxgraph.aws4.lambda),
	// while allowing resourceIcon;resIcon=mxgraph.aws4.lambda, direct_shapes, and layout helpers.
	awsBad := filepath.Join(tmp, "aws_bad.drawio")
	if err := os.WriteFile(awsBad, []byte(wrapDrawioCells(
		`<mxCell id="bad_res_direct" value="Lambda" style="shape=mxgraph.aws4.lambda;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="40" height="40" as="geometry"/></mxCell>`,
	)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runPyScript(t, validateScript, "--strict", awsBad); err == nil {
		t.Fatalf("validate_drawio accepted resource-icon-only mxgraph.aws4.lambda as direct shape:\n%s", out)
	}

	awsGood := filepath.Join(tmp, "aws_good.drawio")
	if err := os.WriteFile(awsGood, []byte(wrapDrawioCells(
		`<mxCell id="ok_res" value="Lambda" style="shape=mxgraph.aws4.resourceIcon;resIcon=mxgraph.aws4.lambda;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="40" height="40" as="geometry"/></mxCell>`+
			`<mxCell id="ok_dir" value="ALB" style="shape=mxgraph.aws4.application_load_balancer;" vertex="1" parent="1"><mxGeometry x="80" y="20" width="40" height="40" as="geometry"/></mxCell>`+
			`<mxCell id="ok_grp" value="VPC" style="container=1;shape=mxgraph.aws4.group;" vertex="1" parent="1"><mxGeometry x="20" y="80" width="120" height="80" as="geometry"/></mxCell>`,
	)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runPyScript(t, validateScript, "--strict", awsGood); err != nil {
		t.Fatalf("validate_drawio rejected valid aws4 shapes: %v\n%s", err, out)
	}

	// 2. 28px zone header clearance: y=25 inside labeled top-aligned container fails --strict, y=28 passes --strict.
	zoneTight := filepath.Join(tmp, "zone_y25.drawio")
	if err := os.WriteFile(zoneTight, []byte(wrapDrawioCells(
		`<mxCell id="z1" value="Zone" style="container=1;verticalAlign=top;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="200" height="120" as="geometry"/></mxCell>`+
			`<mxCell id="c_y25" value="Card" style="rounded=1;" vertex="1" parent="z1"><mxGeometry x="20" y="25" width="120" height="48" as="geometry"/></mxCell>`,
	)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runPyScript(t, validateScript, "--strict", zoneTight); err == nil || !strings.Contains(out, "reserve >= 28px for zone title") {
		t.Fatalf("validate_drawio --strict did not flag y=25 inside labeled zone: err=%v\n%s", err, out)
	}

	zoneOK := filepath.Join(tmp, "zone_y28.drawio")
	if err := os.WriteFile(zoneOK, []byte(wrapDrawioCells(
		`<mxCell id="z1" value="Zone" style="container=1;verticalAlign=top;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="200" height="120" as="geometry"/></mxCell>`+
			`<mxCell id="c_y28" value="Card" style="rounded=1;" vertex="1" parent="z1"><mxGeometry x="20" y="28" width="120" height="48" as="geometry"/></mxCell>`,
	)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runPyScript(t, validateScript, "--strict", zoneOK); err != nil {
		t.Fatalf("validate_drawio --strict rejected y=28 boundary: %v\n%s", err, out)
	}
}

func TestArchitectureDiagramsNoPycacheBarePython(t *testing.T) {
	t.Parallel()
	skillDir := filepath.Join("skills", "architecture-diagrams")
	tmp := t.TempDir()
	for _, sub := range []string{"scripts", "references", "assets", "probe"} {
		if err := os.MkdirAll(filepath.Join(tmp, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	scripts := []string{"drawio_icons.py", "validate_drawio.py", "preview_drawio.py", "svg_validate.py"}
	for _, s := range scripts {
		b, err := os.ReadFile(filepath.Join(skillDir, "scripts", s))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", s), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		filepath.Join("references", "icon-catalog.json"),
		filepath.Join("assets", "starter-gcp-blueprint.drawio"),
	} {
		b, err := os.ReadFile(filepath.Join(skillDir, rel))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, rel), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, "probe", "probe_mod.py"), []byte("PROBE = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. AST check: top-level sys.dont_write_bytecode = True and zero cross-script imports.
	astProbe := strings.Join([]string{
		"import ast, pathlib, sys",
		"scripts = {'drawio_icons', 'validate_drawio', 'preview_drawio', 'svg_validate'}",
		"for p in sys.argv[1:]:",
		"    tree = ast.parse(pathlib.Path(p).read_text(encoding='utf-8'), filename=p)",
		"    has_flag = False",
		"    for node in tree.body:",
		"        if isinstance(node, ast.Assign):",
		"            for tgt in node.targets:",
		"                if isinstance(tgt, ast.Attribute) and isinstance(tgt.value, ast.Name) and tgt.value.id == 'sys' and tgt.attr == 'dont_write_bytecode':",
		"                    if isinstance(node.value, ast.Constant) and node.value.value is True:",
		"                        has_flag = True",
		"    if not has_flag:",
		"        raise SystemExit(f'{p}: missing top-level sys.dont_write_bytecode = True')",
		"    for node in ast.walk(tree):",
		"        if isinstance(node, ast.Import):",
		"            for alias in node.names:",
		"                if alias.name.split('.')[0] in scripts:",
		"                    raise SystemExit(f'{p}: forbidden cross-script import {alias.name}')",
		"        elif isinstance(node, ast.ImportFrom) and node.module:",
		"            if node.module.split('.')[0] in scripts:",
		"                raise SystemExit(f'{p}: forbidden cross-script from-import {node.module}')",
	}, "\n")
	if out, err := runPyScript(t, "-c", astProbe,
		filepath.Join(tmp, "scripts", "drawio_icons.py"),
		filepath.Join(tmp, "scripts", "validate_drawio.py"),
		filepath.Join(tmp, "scripts", "preview_drawio.py"),
		filepath.Join(tmp, "scripts", "svg_validate.py"),
	); err != nil {
		t.Fatalf("AST bytecode/standalone check failed: %v\n%s", err, out)
	}

	// 2. Direct execution under bare python3 (no -B) and PYTHONSAFEPATH=1 / -I.
	directCmds := [][]string{
		{filepath.Join(tmp, "scripts", "drawio_icons.py"), "search", "cloud run"},
		{"-I", filepath.Join(tmp, "scripts", "drawio_icons.py"), "style", "gcp:cloud_run"},
		{filepath.Join(tmp, "scripts", "validate_drawio.py"), "--strict", filepath.Join(tmp, "assets", "starter-gcp-blueprint.drawio")},
		{"-I", filepath.Join(tmp, "scripts", "validate_drawio.py"), "--strict", filepath.Join(tmp, "assets", "starter-gcp-blueprint.drawio")},
		{filepath.Join(tmp, "scripts", "preview_drawio.py"), filepath.Join(tmp, "assets", "starter-gcp-blueprint.drawio"), "--out", filepath.Join(tmp, "out1.svg")},
		{"-I", filepath.Join(tmp, "scripts", "preview_drawio.py"), filepath.Join(tmp, "assets", "starter-gcp-blueprint.drawio"), "--out", filepath.Join(tmp, "out2.svg")},
	}
	for _, args := range directCmds {
		if out, err := runBarePy(t, tmp, []string{"PYTHONSAFEPATH=1"}, args...); err != nil {
			t.Fatalf("bare python3 %v failed: %v\n%s", args, err, out)
		}
	}

	// 3. Imported execution via runpy.run_path under bare python3 (no -B) sets sys.dont_write_bytecode
	// and prevents subsequent module imports from creating __pycache__.
	importProbe := strings.Join([]string{
		"import importlib, runpy, sys",
		"sys.path.insert(0, sys.argv[1])",
		"for i, script in enumerate(sys.argv[2:]):",
		"    sys.dont_write_bytecode = False",
		"    runpy.run_path(script)",
		"    assert sys.dont_write_bytecode is True, f'{script} did not set sys.dont_write_bytecode = True'",
		"    importlib.invalidate_caches()",
		"    mod = importlib.import_module('probe_mod')",
		"    importlib.reload(mod)",
	}, "\n")
	if out, err := runBarePy(t, tmp, nil, "-c", importProbe,
		filepath.Join(tmp, "probe"),
		filepath.Join(tmp, "scripts", "drawio_icons.py"),
		filepath.Join(tmp, "scripts", "validate_drawio.py"),
		filepath.Join(tmp, "scripts", "preview_drawio.py"),
		filepath.Join(tmp, "scripts", "svg_validate.py"),
	); err != nil {
		t.Fatalf("bare python3 import/dont_write_bytecode probe failed: %v\n%s", err, out)
	}

	// 4. Verify zero __pycache__ or .pyc/.pyo in both tmp and skills/architecture-diagrams.
	for _, root := range []string{tmp, skillDir} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "__pycache__" {
				t.Errorf("unexpected __pycache__ directory at %s", path)
			}
			if strings.HasSuffix(d.Name(), ".pyc") || strings.HasSuffix(d.Name(), ".pyo") {
				t.Errorf("unexpected bytecode file at %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
