package fyr_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runPyScriptIsolatedPATH(t *testing.T, pathDir string, args ...string) (string, error) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	cmd := exec.CommandContext(t.Context(), py, append([]string{"-B"}, args...)...)
	env := make([]string, 0, len(os.Environ())+1)
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "PATH=") {
			continue
		}
		env = append(env, e)
	}
	cmd.Env = append(env, "PATH="+pathDir)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func writeFakeShim(t *testing.T, binDir, name, logPath, outFlag string) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	script := fmt.Sprintf(`#!/bin/sh
exec %q -B - "$@" <<'PYEOF'
import json, pathlib, sys
log_path = pathlib.Path(%q)
out_flag = %q
args = sys.argv[1:]
log_path.write_text(json.dumps(args), encoding="utf-8")
target = None
for i, a in enumerate(args):
    if out_flag == "--output" and a == "--output" and i + 1 < len(args):
        target = args[i + 1]
    elif out_flag == "--screenshot=" and a.startswith("--screenshot="):
        target = a[len("--screenshot="):]
if target:
    pathlib.Path(target).write_bytes(b"\x89PNG\r\n\x1a\nFAKEPNG")
PYEOF
`, py, logPath, outFlag)
	p := filepath.Join(binDir, name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake %s shim: %v", name, err)
	}
}

func assertCSSXMLValidationContract(t *testing.T, skillDir, validateScript, previewScript string) {
	t.Helper()
	pyCheck := strings.Join([]string{
		"import ast, base64, json, pathlib, runpy, sys",
		"cat = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding='utf-8'))",
		"assert len(cat['gcp_svg']) == 48, f\"expected 48 gcp_svg icons, got {len(cat['gcp_svg'])}\"",
		"bad_payloads = [",
		`    ("css_comment_smuggle_style_tag", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{content:"/*";fill:url(evil.svg);content:"*/"}</style><rect width="10" height="10"/></svg>'),`,
		`    ("css_comment_smuggle_style_attr", b'<svg xmlns="http://www.w3.org/2000/svg"><rect style=\'content:"/*";fill:url(evil.svg);content:"*/"\' width="10" height="10"/></svg>'),`,
		`    ("css_unclosed_eof_url_style", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(evil.svg</style><rect width="10" height="10"/></svg>'),`,
		`    ("css_unclosed_eof_url_attr", b'<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(evil.svg" width="10" height="10"/></svg>'),`,
		`    ("css_empty_url", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url()}</style><rect width="10" height="10"/></svg>'),`,
		`    ("css_empty_quoted_url_dquote", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url("")}</style><rect width="10" height="10"/></svg>'),`,
		`    ("css_empty_quoted_url_squote", b'<svg xmlns="http://www.w3.org/2000/svg"><rect fill="url(\'\')" width="10" height="10"/></svg>'),`,
		`    ("css_mixed_quotes_sd", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(\'"#frag"\')}</style><rect width="10" height="10"/></svg>'),`,
		`    ("css_mixed_quotes_ds", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url("\'#frag\'")}</style><rect width="10" height="10"/></svg>'),`,
		`    ("funciri_marker", b'<svg xmlns="http://www.w3.org/2000/svg"><path d="M0 0 L10 10" marker="url(arrows.svg#a)"/></svg>'),`,
		`    ("funciri_mask_image", b'<svg xmlns="http://www.w3.org/2000/svg"><rect mask-image="url(mask.svg#m)" width="10" height="10"/></svg>'),`,
		`    ("funciri_color_profile", b'<svg xmlns="http://www.w3.org/2000/svg"><rect color-profile="url(profile.icc)" width="10" height="10"/></svg>'),`,
		`    ("css_image_set", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{background-image:image-set("a.png" 1x)}</style><rect width="10" height="10"/></svg>'),`,
		`    ("css_webkit_image_set", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{background-image:-webkit-image-set("a.png" 1x)}</style><rect width="10" height="10"/></svg>'),`,
		`    ("css_src_func", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{background-image:src("a.png")}</style><rect width="10" height="10"/></svg>'),`,
		`    ("xml_foreign_ns_descendant", b'<svg xmlns="http://www.w3.org/2000/svg" xmlns:xhtml="http://www.w3.org/1999/xhtml"><xhtml:meta http-equiv="refresh" content="0"/></svg>'),`,
		`    ("xml_xmlns_reset", b'<svg xmlns="http://www.w3.org/2000/svg"><g xmlns=""><rect width="10" height="10"/></g></svg>'),`,
		`    ("css_crlf_hex_url_style", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:u\\72&#13;&#10;l(evil.svg)}</style><rect width="10" height="10"/></svg>'),`,
		`    ("css_crlf_hex_url_attr", b'<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:u\\72&#x0d;&#x0a;l(evil.svg)" width="10" height="10"/></svg>'),`,
		`    ("css_crlf_hex_import", b'<svg xmlns="http://www.w3.org/2000/svg"><style>@imp\\6f&#13;&#10;rt "evil.css";</style><rect width="10" height="10"/></svg>'),`,
		`    ("css_crlf_hex_image_set", b'<svg xmlns="http://www.w3.org/2000/svg"><style>rect{background-image:image-s\\65&#13;&#10;t("a.png" 1x)}</style><rect width="10" height="10"/></svg>'),`,
		"]",
		"good_payloads = [",
		`    ("url_bare_frag", b'<svg xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="grad"/></defs><style>rect{fill:url(#grad)}</style><rect width="10" height="10" fill="url(#grad)"/></svg>'),`,
		`    ("url_dquote_frag", b'<svg xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="grad"/></defs><style>rect{fill:url("#grad")}</style><rect width="10" height="10" marker="url(&quot;#grad&quot;)"/></svg>'),`,
		`    ("url_squote_frag", b'<svg xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="grad"/></defs><style>rect{fill:url(\'#grad\')}</style><rect width="10" height="10" mask-image="url(\'#grad\')"/></svg>'),`,
		"]",
		"for script_path in sys.argv[2:]:",
		"    tree = ast.parse(pathlib.Path(script_path).read_text(encoding='utf-8'), filename=script_path)",
		"    defined = {n.name for n in tree.body if isinstance(n, ast.FunctionDef)}",
		"    if pathlib.Path(script_path).name != 'svg_validate.py':",
		"        for dup in ('validate_inline_svg_xml', '_css_unescape', '_svg_has_disallowed_css'):",
		"            assert dup not in defined, f'{script_path}: duplicated {dup} (must share svg_validate.py)'",
		"    ns = runpy.run_path(script_path)",
		"    fn = ns['validate_inline_svg_xml']",
		"    attrs = ns['SVG_FUNCIRI_ATTRS']",
		"    for req in ('marker', 'mask-image', 'color-profile'):",
		"        assert req in attrs, f'{script_path}: SVG_FUNCIRI_ATTRS missing {req!r}'",
		"    for name, payload in bad_payloads:",
		"        ok, reason = fn(payload)",
		"        assert not ok and reason, f'{script_path}: accepted disallowed payload {name}: {payload!r}'",
		"    for name, payload in good_payloads:",
		"        ok, reason = fn(payload)",
		"        assert ok, f'{script_path}: rejected valid payload {name}: {reason}'",
		"    for slug, item in cat['gcp_svg'].items():",
		"        raw = base64.b64decode(item['svg_b64'], validate=True)",
		"        ok, reason = fn(raw)",
		"        assert ok, f'{script_path}: rejected gcp_svg {slug}: {reason}'",
	}, "\n")
	if out, err := runPyScript(t, "-c", pyCheck,
		filepath.Join(skillDir, "references", "icon-catalog.json"),
		filepath.Join(skillDir, "scripts", "svg_validate.py"),
		validateScript,
		previewScript,
	); err != nil {
		t.Fatalf("CSS/XML inline SVG hardening contract failed: %v\n%s", err, out)
	}
}

func quarantinedDrawioFixtures() []struct {
	name string
	xml  string
} {
	badInline := `<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(evil.svg</style><rect width="10" height="10"/></svg>`
	return []struct {
		name string
		xml  string
	}{
		{
			name: "disallowed_image",
			xml: wrapDrawioCells(
				`<mxCell id="c1" value="" style="shape=image;image=file:///etc/passwd;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="28" height="28" as="geometry"/></mxCell>`,
			),
		},
		{
			name: "rejected_inline_svg",
			xml: wrapDrawioCells(
				`<mxCell id="c1" value="" style="shape=image;image=` + b64InlineSVG(badInline) + `;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="28" height="28" as="geometry"/></mxCell>`,
			),
		},
		{
			name: "unsafe_userobject_link",
			xml: wrapDrawioCells(
				`<UserObject id="u1" label="Bad" link="javascript:alert(1)"><mxCell style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell></UserObject>`,
			),
		},
		{
			name: "disallowed_root_elem",
			xml: wrapDrawioCells(
				`<script>alert(1)</script><mxCell id="c1" value="Box" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>`,
			),
		},
		{
			name: "compressed_secondary_diagram",
			xml: `<mxfile>` +
				`<diagram id="d1" name="Page-1"><mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/>` +
				`<mxCell id="c1" value="OK" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>` +
				`</root></mxGraphModel></diagram>` +
				`<diagram id="d2" name="Page-2">eJzT0yMAAGTvBe8=</diagram>` +
				`</mxfile>`,
		},
		{
			name: "second_mxgraphmodel",
			xml: `<mxfile><diagram id="d1" name="Page-1">` +
				`<mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="c1" value="OK" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell></root></mxGraphModel>` +
				`<mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="c2" value="" style="shape=image;image=https://evil.example/x.png;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="28" height="28" as="geometry"/></mxCell></root></mxGraphModel>` +
				`</diagram></mxfile>`,
		},
		{
			name: "second_root",
			xml: `<mxfile><diagram id="d1" name="Page-1"><mxGraphModel>` +
				`<root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="c1" value="OK" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell></root>` +
				`<root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="c2" value="" style="shape=image;image=https://evil.example/x.png;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="28" height="28" as="geometry"/></mxCell></root>` +
				`</mxGraphModel></diagram></mxfile>`,
		},
		{
			name: "diagram_sibling_script",
			xml: `<mxfile><diagram id="d1" name="Page-1">` +
				`<mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="c1" value="OK" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell></root></mxGraphModel>` +
				`<script>alert(1)</script></diagram></mxfile>`,
		},
		{
			name: "mxcell_nested_script",
			xml: wrapDrawioCells(
				`<mxCell id="c1" value="OK" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/><script>alert(1)</script></mxCell>`,
			),
		},
		{
			name: "unallowlisted_azure2_path",
			xml: wrapDrawioCells(
				`<mxCell id="c1" value="" style="shape=image;image=img/lib/azure2/fake/not_in_catalog.svg;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="28" height="28" as="geometry"/></mxCell>`,
			),
		},
		{
			name: "html_label_img_external",
			xml: wrapDrawioCells(
				`<mxCell id="c1" value="&lt;img src=&quot;https://evil.example/p.png&quot;&gt;" style="rounded=1;html=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>`,
			),
		},
		{
			name: "html_label_css_url",
			xml: wrapDrawioCells(
				`<mxCell id="c1" value="&lt;span style=&quot;background:url(evil.png)&quot;&gt;Hi&lt;/span&gt;" style="rounded=1;html=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>`,
			),
		},
		{
			name: "model_background_image",
			xml: `<mxfile><diagram id="d1" name="Page-1"><mxGraphModel backgroundImage="https://evil.example/bg.png"><root><mxCell id="0"/><mxCell id="1" parent="0"/>` +
				`<mxCell id="c1" value="OK" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>` +
				`</root></mxGraphModel></diagram></mxfile>`,
		},
		{
			name: "model_background_css_url",
			xml: `<mxfile><diagram id="d1" name="Page-1"><mxGraphModel background="url(evil.png)"><root><mxCell id="0"/><mxCell id="1" parent="0"/>` +
				`<mxCell id="c1" value="OK" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>` +
				`</root></mxGraphModel></diagram></mxfile>`,
		},
		{
			name: "userobject_placeholders",
			xml: wrapDrawioCells(
				`<UserObject id="u1" label="%p%" placeholders="1" p="&lt;img src=&quot;https://evil.example/p.png&quot;&gt;"><mxCell style="rounded=1;html=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell></UserObject>`,
			),
		},
		{
			name: "userobject_uppercase_link",
			xml: wrapDrawioCells(
				`<UserObject id="u1" label="Bad" LINK="javascript:alert(1)"><mxCell style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell></UserObject>`,
			),
		},
		{
			name: "shape_stencil_compressed",
			xml: wrapDrawioCells(
				`<mxCell id="c1" value="" style="shape=stencil(rZJBCsIwEEVv07kD);" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>`,
			),
		},
		{
			name: "cell_style_placeholders",
			xml: wrapDrawioCells(
				`<mxCell id="c1" value="%p%" style="rounded=1;html=1;placeholders=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>`,
			),
		},
	}
}

func assertExportPNGFakeDrawioOnly(t *testing.T, previewScript, tmp string) {
	t.Helper()
	binDir := filepath.Join(tmp, "bin_drawio_only")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	drawioLog := filepath.Join(tmp, "drawio_only.log")
	writeFakeShim(t, binDir, "drawio", drawioLog, "--output")

	for _, tc := range quarantinedDrawioFixtures() {
		_ = os.Remove(drawioLog)
		inPath := filepath.Join(tmp, "q_only_"+tc.name+".drawio")
		svgPath := filepath.Join(tmp, "q_only_"+tc.name+".svg")
		pngPath := filepath.Join(tmp, "q_only_"+tc.name+".png")
		if err := os.WriteFile(inPath, []byte(tc.xml), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runPyScriptIsolatedPATH(t, binDir, previewScript, inPath, "--out", svgPath, "--png", pngPath)
		if err == nil {
			t.Errorf("quarantined %s with fake drawio only exited 0; want non-zero:\n%s", tc.name, out)
		}
		if _, statErr := os.Stat(drawioLog); statErr == nil {
			t.Errorf("quarantined %s invoked fake drawio CLI despite quarantine", tc.name)
		}
		if _, statErr := os.Stat(pngPath); statErr == nil {
			t.Errorf("quarantined %s unexpectedly wrote PNG %s", tc.name, pngPath)
		}
	}

	_ = os.Remove(drawioLog)
	cleanPath := filepath.Join(tmp, "clean.drawio")
	cleanSVG := filepath.Join(tmp, "clean.svg")
	cleanPNG := filepath.Join(tmp, "clean.png")
	cleanXML := wrapDrawioCells(
		`<mxCell id="c1" value="Clean" style="rounded=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>`,
	)
	if err := os.WriteFile(cleanPath, []byte(cleanXML), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runPyScriptIsolatedPATH(t, binDir, previewScript, cleanPath, "--out", cleanSVG, "--png", cleanPNG); err != nil {
		t.Fatalf("clean .drawio with fake drawio only failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(drawioLog); err != nil {
		t.Errorf("clean .drawio did not invoke fake drawio CLI: %v", err)
	}
	if _, err := os.Stat(cleanPNG); err != nil {
		t.Errorf("clean .drawio did not produce PNG: %v", err)
	}
}

func assertExportPNGFakeDrawioAndChromium(t *testing.T, previewScript, tmp string) {
	t.Helper()
	binDir := filepath.Join(tmp, "bin_drawio_chrome")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	drawioLog := filepath.Join(tmp, "drawio_chrome_d.log")
	chromeLog := filepath.Join(tmp, "drawio_chrome_c.log")
	writeFakeShim(t, binDir, "drawio", drawioLog, "--output")
	writeFakeShim(t, binDir, "chromium", chromeLog, "--screenshot=")

	for _, tc := range quarantinedDrawioFixtures() {
		_ = os.Remove(drawioLog)
		_ = os.Remove(chromeLog)
		inPath := filepath.Join(tmp, "q_chrome_"+tc.name+".drawio")
		svgPath := filepath.Join(tmp, "q_chrome_"+tc.name+".svg")
		pngPath := filepath.Join(tmp, "q_chrome_"+tc.name+".png")
		if err := os.WriteFile(inPath, []byte(tc.xml), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runPyScriptIsolatedPATH(t, binDir, previewScript, inPath, "--out", svgPath, "--png", pngPath)
		if err != nil {
			t.Fatalf("quarantined %s with fake drawio + chromium failed: %v\n%s", tc.name, err, out)
		}
		if _, statErr := os.Stat(drawioLog); statErr == nil {
			t.Errorf("quarantined %s invoked fake drawio CLI despite quarantine", tc.name)
		}
		chromeArgsBytes, err := os.ReadFile(chromeLog)
		if err != nil {
			t.Fatalf("quarantined %s did not invoke fake chromium: %v", tc.name, err)
		}
		resolvedSVG, err := filepath.EvalSymlinks(svgPath)
		if err != nil {
			resolvedSVG = svgPath
		}
		wantURI := "file://" + filepath.ToSlash(resolvedSVG)
		if !strings.Contains(string(chromeArgsBytes), wantURI) {
			t.Errorf("quarantined %s chromium args %s missing sanitized out_svg URI %q", tc.name, string(chromeArgsBytes), wantURI)
		}
		if _, err := os.Stat(pngPath); err != nil {
			t.Errorf("quarantined %s did not produce PNG via chromium fallback: %v", tc.name, err)
		}
	}
}

func TestArchitectureDiagramsCSSXMLAndExportPNGHardening(t *testing.T) {
	t.Parallel()
	skillDir := filepath.Join("skills", "architecture-diagrams")
	validateScript := filepath.Join(skillDir, "scripts", "validate_drawio.py")
	previewScript := filepath.Join(skillDir, "scripts", "preview_drawio.py")
	tmp := t.TempDir()

	assertCSSXMLValidationContract(t, skillDir, validateScript, previewScript)
	assertExportPNGFakeDrawioOnly(t, previewScript, tmp)
	assertExportPNGFakeDrawioAndChromium(t, previewScript, tmp)

	// Verify backwards-compatible 3-tuple render_diagram_svg, starter files, and cataloged azure2 pass unquarantined.
	cleanPath := filepath.Join(tmp, "compat.drawio")
	if err := os.WriteFile(cleanPath, []byte(wrapDrawioCells(
		`<mxCell id="c1" value="&lt;b&gt;Compat&lt;/b&gt;&lt;br&gt;&lt;font style=&quot;font-size:9px;color:#5F6368;&quot;&gt;OK&lt;/font&gt;" style="rounded=1;html=1;" vertex="1" parent="1"><mxGeometry x="20" y="20" width="80" height="40" as="geometry"/></mxCell>`+
			`<mxCell id="c2" value="" style="shape=image;image=img/lib/azure2/web/SignalR.svg;" vertex="1" parent="1"><mxGeometry x="120" y="20" width="28" height="28" as="geometry"/></mxCell>`,
	)), 0o600); err != nil {
		t.Fatal(err)
	}
	pyCompat := strings.Join([]string{
		"import runpy, sys",
		"ns = runpy.run_path(sys.argv[1])",
		"svg3, w3, h3 = ns['render_diagram_svg'](sys.argv[2])",
		"svg4, w4, h4, q = ns['render_diagram_svg_checked'](sys.argv[2])",
		"assert (svg3, w3, h3) == (svg4, w4, h4) and q == [], f'mismatch: {(w3, h3)} vs {(w4, h4, q)}'",
		"for starter in sys.argv[3:]:",
		"    _, _, _, qs = ns['render_diagram_svg_checked'](starter)",
		"    assert qs == [], f'starter {starter} unexpectedly quarantined: {qs}'",
	}, "\n")
	if out, err := runPyScript(t, "-c", pyCompat, previewScript, cleanPath,
		filepath.Join(skillDir, "assets", "starter-gcp-blueprint.drawio"),
		filepath.Join(skillDir, "assets", "starter-multicloud-k8s.drawio"),
	); err != nil {
		t.Fatalf("render_diagram_svg compatibility check failed: %v\n%s", err, out)
	}
}
