package symgraph

import (
	"database/sql"
	"path"
	"path/filepath"
	"strings"
)

func CanonicalPkgDir(filePath string) string {
	p := strings.ReplaceAll(strings.TrimSpace(filePath), "\\", "/")
	p = strings.TrimPrefix(path.Clean(p), "./")
	for strings.HasPrefix(p, "../") {
		p = strings.TrimPrefix(p, "../")
	}
	if p == "" || p == "." || p == ".." {
		return "."
	}
	d := path.Dir(p)
	if d == "" || d == "/" {
		return "."
	}
	return d
}

func topLevelLayer(p string) string {
	clean := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "./")
	if clean == "" || clean == "." {
		return "root"
	}
	first, _, hasSlash := strings.Cut(clean, "/")
	if !hasSlash && strings.Contains(clean, ".") {
		return "root"
	}
	return first
}

func IsCodePath(p string) bool {
	return codeExt[strings.ToLower(path.Ext(p))]
}

func IsDocPath(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".mdx":
		return true
	}
	return false
}

func isTSSource(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		return true
	}
	return false
}

func isPySource(p string) bool {
	return strings.ToLower(path.Ext(p)) == ".py"
}

func IsTestPath(p string) bool {
	low := strings.ToLower(strings.ReplaceAll(p, "\\", "/"))
	base := path.Base(low)
	if strings.HasSuffix(base, "_test.go") || strings.HasSuffix(base, "_test.py") || strings.HasPrefix(base, "test_") {
		return true
	}
	for _, suf := range []string{".test.ts", ".spec.ts", ".test.tsx", ".spec.tsx", ".test.js", ".spec.js", ".test.jsx", ".spec.jsx"} {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	return strings.Contains(low, "/__tests__/") || strings.HasPrefix(low, "__tests__/")
}

var excludedASTSegments = map[string]bool{
	"vendor": true, "node_modules": true, "testdata": true,
	"dist": true, "build": true, ".next": true,
	"coverage": true, "third_party": true, "__pycache__": true,
}

const vendoredExtractPrefix = "__vendored__/"

func normalizeASTPath(p string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if norm == "" {
		return ""
	}
	norm = strings.TrimPrefix(path.Clean(norm), "./")
	if norm == "" || norm == "." {
		return ""
	}
	return norm
}

func IsExcludedASTPath(p string) bool {
	return isExcludedASTPathOpt(p, false)
}

func isExcludedASTPathOpt(p string, includeVendored bool) bool {
	norm := normalizeASTPath(p)
	if norm == "" {
		return true
	}
	if !includeVendored && isVendoredSkillPath(norm) {
		return true
	}
	for _, seg := range strings.Split(norm, "/") {
		if excludedASTSegments[seg] {
			return true
		}
	}
	lowBase := strings.ToLower(path.Base(norm))
	for _, suf := range []string{".pb.go", ".pb.gw.go", "_gen.go", ".gen.go", "_generated.go", ".min.js", ".min.css", ".bundle.js", ".d.ts"} {
		if strings.HasSuffix(lowBase, suf) {
			return true
		}
	}
	return false
}

// IsVendoredSkillPath reports whether p is inside a skill's vendored
// references/ or assets/ subtree while excluding SKILL.md and scripts/.
func IsVendoredSkillPath(p string) bool {
	norm := normalizeASTPath(p)
	return norm != "" && isVendoredSkillPath(norm)
}

func VendoredExtractAlias(p string) (string, string, bool) {
	norm := normalizeASTPath(p)
	if norm == "" || !isVendoredSkillPath(norm) || isExcludedASTPathOpt(norm, true) {
		return "", "", false
	}
	return norm, vendoredExtractPrefix + norm, true
}

func stripVendoredExtractPrefix(p string) string {
	if strings.HasPrefix(p, "./"+vendoredExtractPrefix) {
		return "./" + strings.TrimPrefix(p, "./"+vendoredExtractPrefix)
	}
	return strings.TrimPrefix(p, vendoredExtractPrefix)
}

// isVendoredSkillPath excludes third-party reference docs/code and assets
// shipped under skills/<name>/{references,assets}/... or
// .agents/skills/<name>/{references,assets}/... while preserving SKILL.md and scripts/.
func isVendoredSkillPath(norm string) bool {
	segs := strings.Split(norm, "/")
	start := 0
	if len(segs) >= 5 && segs[0] == ".agents" {
		start = 1
	}
	rest := segs[start:]
	return len(rest) >= 4 && rest[0] == "skills" && rest[1] != "" && (rest[2] == "references" || rest[2] == "assets") && rest[3] != ""
}

func isGeneratedGoText(text string) bool {
	for i, line := range SplitLines(text) {
		if i > 40 {
			break
		}
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "package ") {
			return false
		}
		if strings.HasPrefix(trim, "// Code generated ") && strings.HasSuffix(trim, " DO NOT EDIT.") {
			return true
		}
	}
	return false
}

func LoadGoModules(sc *Scope) map[string]string {
	if sc == nil {
		return map[string]string{}
	}
	return LoadGoModulesFromDB(sc.DB, sc.Projects)
}

func LoadGoModulesFromDB(db *sql.DB, projects []string) map[string]string {
	out := map[string]string{}
	for _, root := range projects {
		ReadGoModAt(root, "go.mod", out)
	}
	if db == nil || len(projects) == 0 {
		return out
	}
	inSQL, args := projectsInClause(projects)
	q := `SELECT project, path FROM files WHERE project IN ` + inSQL + ` AND (path = 'go.mod' OR path LIKE '%/go.mod') ORDER BY length(path), path`
	rows, err := db.Query(q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var proj, relPath string
		if rows.Scan(&proj, &relPath) == nil && !IsExcludedASTPath(relPath) {
			ReadGoModAt(proj, relPath, out)
		}
	}
	return out
}

func ReadGoModAt(root, relPath string, out map[string]string) {
	if root == "" || relPath == "" {
		return
	}
	rel := filepath.Clean(filepath.FromSlash(relPath))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return
	}
	data, ok := readBoundedRootFile(root, rel)
	if !ok {
		return
	}
	if mod := parseGoModModule(string(data)); mod != "" {
		if _, exists := out[mod]; !exists {
			out[mod] = CanonicalPkgDir(relPath)
		}
	}
}

func parseGoModModule(text string) string {
	for _, line := range SplitLines(text) {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			return strings.Trim(fields[1], `"`)
		}
	}
	return ""
}

func ResolveImportTarget(fromPath, toPkg string, goMods map[string]string, pkgSet map[string]bool, fileByStem map[string]string) (string, string, bool) {
	if toPkg == "" {
		return "", "", false
	}
	if isGoSource(fromPath) {
		pkg, ok := resolveGoImportTarget(toPkg, goMods, pkgSet)
		return pkg, "", ok
	}
	if isTSSource(fromPath) {
		return resolveTSImportTarget(toPkg, pkgSet, fileByStem)
	}
	if isPySource(fromPath) {
		return resolvePyImportTarget(fromPath, toPkg, fileByStem)
	}
	if pkgSet[toPkg] {
		return toPkg, "", true
	}
	return "", "", false
}

func resolveGoImportTarget(toPkg string, goMods map[string]string, pkgSet map[string]bool) (string, bool) {
	if len(goMods) == 0 {
		return "", false
	}
	bestMod, bestRel := "", ""
	for mod, modDir := range goMods {
		if (toPkg == mod || strings.HasPrefix(toPkg, mod+"/")) && len(mod) > len(bestMod) {
			bestMod, bestRel = mod, modDir
		}
	}
	if bestMod == "" {
		return "", false
	}
	sub := strings.TrimPrefix(strings.TrimPrefix(toPkg, bestMod), "/")
	cand := bestRel
	if sub != "" {
		if bestRel == "" || bestRel == "." {
			cand = sub
		} else {
			cand = bestRel + "/" + sub
		}
	}
	if cand == "" {
		cand = "."
	}
	return cand, pkgSet[cand]
}

func resolveTSImportTarget(toPkg string, pkgSet map[string]bool, fileByStem map[string]string) (string, string, bool) {
	if !strings.HasPrefix(toPkg, "./") && !strings.HasPrefix(toPkg, "../") {
		return "", "", false
	}
	clean := strings.TrimPrefix(path.Clean(toPkg), "./")
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", "", false
	}
	if f, ok := fileByStem[clean]; ok {
		return CanonicalPkgDir(f), f, true
	}
	stem := trimTSExtension(clean)
	if f, ok := fileByStem[stem]; ok {
		return CanonicalPkgDir(f), f, true
	}
	if f, ok := fileByStem[stem+"/index"]; ok {
		return CanonicalPkgDir(f), f, true
	}
	if pkgSet[clean] {
		return clean, "", true
	}
	return "", "", false
}

func trimTSExtension(p string) string {
	low := strings.ToLower(p)
	for _, ext := range []string{".tsx", ".ts", ".jsx", ".js", ".mjs"} {
		if strings.HasSuffix(low, ext) {
			return p[:len(p)-len(ext)]
		}
	}
	return p
}

// LoadGoModulesForDir reads go.mod files along relPkgDir's ancestor chain up to root.
func LoadGoModulesForDir(root, relPkgDir string) map[string]string {
	mods := map[string]string{}
	cur := normalizeASTPath(relPkgDir)
	for cur != "" && cur != "." && !strings.HasPrefix(cur, "..") {
		ReadGoModAt(root, path.Join(cur, "go.mod"), mods)
		next := path.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	ReadGoModAt(root, "go.mod", mods)
	return mods
}

// MatchQualifiedPkgRef reports whether a symbol reference from peerPath targeting
// toPkg matches a symbol defined in relPath (package defPkg).
func MatchQualifiedPkgRef(relPath, defPkg, peerPath, toPkg string, goMods map[string]string) bool {
	if toPkg == "" {
		return true
	}
	peerIsGo := isGoSource(peerPath)
	if peerIsGo && !isGoSource(relPath) {
		return false
	}
	if defPkg == toPkg && (!peerIsGo || len(goMods) == 0) {
		return true
	}
	relPkgDir := CanonicalPkgDir(relPath)
	pkgSet := map[string]bool{relPkgDir: true}
	if defPkg != "" {
		pkgSet[defPkg] = true
	}
	fileByStem := map[string]string{relPath: relPath}
	if isTSSource(relPath) {
		fileByStem[trimTSExtension(relPath)] = relPath
	}
	if targetPkg, _, ok := ResolveImportTarget(peerPath, toPkg, goMods, pkgSet, fileByStem); ok {
		return pkgSet[targetPkg]
	}
	if peerIsGo {
		return len(goMods) == 0 && (pkgHasImportSuffix(toPkg, defPkg) || pkgHasImportSuffix(toPkg, relPkgDir))
	}
	return pkgHasImportSuffix(toPkg, defPkg) || pkgHasImportSuffix(defPkg, toPkg) ||
		(relPkgDir != "" && relPkgDir != "." && path.Base(relPkgDir) == toPkg)
}

func pkgHasImportSuffix(full, suffix string) bool {
	return suffix != "" && suffix != "." && strings.HasSuffix(full, "/"+suffix)
}
