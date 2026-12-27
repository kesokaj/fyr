package telemetry

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kesokaj/fyr/internal/vet"
)

const (
	maxHookConvDBBytes     = 8 << 20
	modelDisplayMetaPrefix = "model_display:"
	convModelMetaPrefix    = "conv_model:"
	modelDisplayCacheTTL   = 6 * time.Hour
)

// ConvInput carries the conversation metadata fields needed for telemetry and model resolution.
type ConvInput struct {
	ConversationID        string
	ArtifactDirectoryPath string
	TranscriptPath        string
	ModelName             string
}

// ProtoField represents one decoded protobuf wire field from conversation gen_metadata.
type ProtoField struct {
	Path   []int
	Wire   int
	Varint uint64
	Bytes  []byte
}

// ConvDeps supplies database and protobuf callbacks for conversation metadata queries.
type ConvDeps struct {
	MetaDB      *sql.DB
	RODSN       func(path string) string
	ProtoFields func(msg []byte) []ProtoField
}

// EffectiveHookSessionModel resolves the concrete session model ID or falls back to ModelName.
func EffectiveHookSessionModel(home string, in ConvInput, deps ConvDeps) string {
	if m := ResolveHookSessionModelForHome(home, in, deps); m != "" {
		return m
	}
	return strings.TrimSpace(in.ModelName)
}

// ResolveHookSessionModelForHome resolves a non-auto concrete model ID from hook input or conversation DB.
func ResolveHookSessionModelForHome(home string, in ConvInput, deps ConvDeps) string {
	if m := CleanRawModelID(in.ModelName); m != "" {
		return m
	}
	id, _ := resolveHookConvModelInfo(context.Background(), home, in, "", deps)
	return CleanRawModelID(id)
}

func resolveHookConvModelInfo(ctx context.Context, home string, in ConvInput, wantID string, deps ConvDeps) (string, string) {
	if ctx == nil {
		ctx = context.Background()
	} else if ctx.Err() != nil {
		return "", ""
	}
	cleanWant := CleanRawModelID(wantID)
	convID := resolveConvCacheID(home, in)
	if cleanWant == "" {
		if cachedID, cachedDisp, fresh := readCachedConvModel(ctx, deps.MetaDB, convID); fresh {
			return cachedID, cachedDisp
		}
	}
	dbPath, _ := ResolveHookConvDBPathForHome(home, in)
	if dbPath == "" {
		return "", ""
	}
	id, disp := queryConvGenMetadataModelInfo(ctx, dbPath, cleanWant, deps)
	if cleanWant == "" && CleanRawModelID(id) != "" {
		writeCachedConvModel(ctx, deps.MetaDB, convID, id, disp)
	}
	return id, disp
}

// ResolvePreInvocationModelInfo resolves model ID, display name, and thinking effort for a pre-invocation turn.
func ResolvePreInvocationModelInfo(ctx context.Context, home string, cat ModelsCatalogFile, hasCat bool, in ConvInput, deps ConvDeps) ResolvedModelInfo {
	if raw := CleanRawModelID(in.ModelName); raw != "" {
		id, disp, think := ResolveModelDetailsWithCatalog(cat, hasCat, raw)
		if disp == "" {
			disp = resolveNonCatalogDisplay(ctx, home, in, id, deps)
		}
		if strings.EqualFold(disp, id) {
			disp = ""
		}
		refreshCachedConvModel(ctx, deps.MetaDB, resolveConvCacheID(home, in), id, disp)
		return ResolvedModelInfo{ID: id, Display: disp, Thinking: think}
	}
	convID, convDisp := resolveHookConvModelInfo(ctx, home, in, "", deps)
	id, disp, think := ResolveModelDetailsWithCatalog(cat, hasCat, convID)
	if disp == "" {
		disp = fillEmptyAutoDisplay(ctx, deps.MetaDB, id, convDisp)
	}
	if strings.EqualFold(disp, id) {
		disp = ""
	}
	return ResolvedModelInfo{ID: id, Display: disp, Thinking: think}
}

func resolveNonCatalogDisplay(ctx context.Context, home string, in ConvInput, id string, deps ConvDeps) string {
	cached, fresh := readCachedModelDisplay(ctx, deps.MetaDB, id)
	if fresh {
		return cached
	}
	if _, convDisp := resolveHookConvModelInfo(ctx, home, in, id, deps); convDisp != "" {
		writeCachedModelDisplay(ctx, deps.MetaDB, id, convDisp)
		return convDisp
	}
	return cached
}

func fillEmptyAutoDisplay(ctx context.Context, metaDB *sql.DB, id, convDisp string) string {
	if convDisp != "" {
		writeCachedModelDisplay(ctx, metaDB, id, convDisp)
		return convDisp
	}
	if id != "" {
		cached, _ := readCachedModelDisplay(ctx, metaDB, id)
		return cached
	}
	return ""
}

func modelDisplayMetaKey(id string) string {
	clean := strings.ToLower(CleanRawModelID(id))
	if clean == "" {
		return ""
	}
	return modelDisplayMetaPrefix + clean
}

func readCachedModelDisplay(ctx context.Context, metaDB *sql.DB, id string) (string, bool) {
	if metaDB == nil {
		return "", false
	}
	if ctx == nil {
		ctx = context.Background()
	} else if ctx.Err() != nil {
		return "", false
	}
	key := modelDisplayMetaKey(id)
	if key == "" {
		return "", false
	}
	var val string
	if err := metaDB.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&val); err != nil {
		return "", false
	}
	return parseCachedModelDisplayValue(val)
}

func parseCachedModelDisplayValue(val string) (string, bool) {
	tsStr, disp, ok := strings.Cut(val, "\t")
	if !ok {
		return "", false
	}
	disp = vet.CollapseOneLine(Printable(disp), 120)
	if disp == "" {
		return "", false
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(tsStr), 10, 64)
	if err != nil {
		return disp, false
	}
	age := time.Since(time.Unix(ts, 0))
	return disp, age >= 0 && age < modelDisplayCacheTTL
}

func writeCachedModelDisplay(ctx context.Context, metaDB *sql.DB, id, disp string) {
	if metaDB == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	} else if ctx.Err() != nil {
		return
	}
	key := modelDisplayMetaKey(id)
	cleanDisp := vet.CollapseOneLine(Printable(disp), 120)
	if key == "" || cleanDisp == "" {
		return
	}
	val := strconv.FormatInt(time.Now().Unix(), 10) + "\t" + cleanDisp
	_, _ = metaDB.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, val)
}

func stripConvCacheField(s string, maxLen int) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '\t' {
			continue
		}
		if unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if unicode.Is(unicode.Variation_Selector, r) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) {
			continue
		}
		b.WriteRune(r)
	}
	return vet.CollapseOneLine(b.String(), maxLen)
}

func convModelMetaKey(convID string) string {
	clean := stripConvCacheField(convID, 120)
	if clean == "" || strings.EqualFold(clean, "default") || strings.ContainsAny(clean, `/\`) {
		return ""
	}
	return convModelMetaPrefix + clean
}

func resolveConvCacheID(home string, in ConvInput) string {
	if id := strings.TrimSpace(in.ConversationID); id != "" {
		return id
	}
	if strings.TrimSpace(home) != "" {
		if target := ResolveProcessArtifactPathForHome(home, in); target != "" {
			return filepath.Base(filepath.Dir(target))
		}
	}
	return ""
}

func parseCachedConvModelValue(val string) (string, string, bool) {
	tsStr, rest, ok := strings.Cut(val, "\t")
	if !ok {
		return "", "", false
	}
	rawID, rawDisp, ok := strings.Cut(rest, "\t")
	if !ok {
		return "", "", false
	}
	modelID := CleanRawModelID(stripConvCacheField(rawID, 120))
	if modelID == "" {
		return "", "", false
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(tsStr), 10, 64)
	if err != nil {
		return "", "", false
	}
	if age := time.Since(time.Unix(ts, 0)); age < 0 || age >= modelDisplayCacheTTL {
		return "", "", false
	}
	return modelID, stripConvCacheField(rawDisp, 120), true
}

func readCachedConvModel(ctx context.Context, metaDB *sql.DB, convID string) (string, string, bool) {
	if metaDB == nil {
		return "", "", false
	}
	if ctx == nil {
		ctx = context.Background()
	} else if ctx.Err() != nil {
		return "", "", false
	}
	key := convModelMetaKey(convID)
	if key == "" {
		return "", "", false
	}
	var val string
	if err := metaDB.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&val); err != nil {
		return "", "", false
	}
	return parseCachedConvModelValue(val)
}

func refreshCachedConvModel(ctx context.Context, metaDB *sql.DB, convID, modelID, disp string) {
	if metaDB == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	} else if ctx.Err() != nil {
		return
	}
	key := convModelMetaKey(convID)
	cleanID := CleanRawModelID(stripConvCacheField(modelID, 120))
	if key == "" || cleanID == "" {
		return
	}
	var existing string
	if err := metaDB.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&existing); err != nil {
		return
	}
	cleanDisp := stripConvCacheField(disp, 120)
	if id, d, ok := parseCachedConvModelValue(existing); ok && id == cleanID && d == cleanDisp {
		return
	}
	val := strconv.FormatInt(time.Now().Unix(), 10) + "\t" + cleanID + "\t" + cleanDisp
	_, _ = metaDB.ExecContext(ctx, `UPDATE meta SET value = ? WHERE key = ?`, val, key)
}

func writeCachedConvModel(ctx context.Context, metaDB *sql.DB, convID, modelID, disp string) {
	if metaDB == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	} else if ctx.Err() != nil {
		return
	}
	key := convModelMetaKey(convID)
	cleanID := CleanRawModelID(stripConvCacheField(modelID, 120))
	if key == "" || cleanID == "" {
		return
	}
	cleanDisp := stripConvCacheField(disp, 120)
	if cachedID, cachedDisp, fresh := readCachedConvModel(ctx, metaDB, convID); fresh && cachedID == cleanID && cachedDisp == cleanDisp {
		return
	}
	val := strconv.FormatInt(time.Now().Unix(), 10) + "\t" + cleanID + "\t" + cleanDisp
	_, _ = metaDB.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, val)
}

// ResolveHookConvDBPathForHome locates the bounded conversation SQLite DB and its anchored brain subdir.
func ResolveHookConvDBPathForHome(home string, in ConvInput) (string, string) {
	if strings.TrimSpace(home) == "" {
		return "", ""
	}
	target := ResolveProcessArtifactPathForHome(home, in)
	if target == "" {
		return "", ""
	}
	brainSubdir := filepath.Dir(target)
	convID := strings.TrimSpace(in.ConversationID)
	if convID == "" {
		convID = filepath.Base(brainSubdir)
	}
	if convID == "" || strings.ContainsAny(convID, `/\`) || !filepath.IsLocal(convID+".db") {
		return "", ""
	}
	appDataDir := filepath.Dir(filepath.Dir(brainSubdir))
	convDir := filepath.Join(appDataDir, "conversations")
	if st, err := os.Lstat(convDir); err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return "", ""
	}
	dbPath := filepath.Join(convDir, convID+".db")
	if !regularBoundedSQLiteFile(dbPath, maxHookConvDBBytes) {
		return "", ""
	}
	return dbPath, brainSubdir
}

func regularBoundedSQLiteFile(dbPath string, maxBytes int64) bool {
	st, err := os.Lstat(dbPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxBytes {
		return false
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		cst, cerr := os.Lstat(dbPath + suffix)
		if errors.Is(cerr, os.ErrNotExist) {
			continue
		}
		if cerr != nil || !cst.Mode().IsRegular() || cst.Size() > maxBytes {
			return false
		}
	}
	return true
}

func queryConvGenMetadataModelInfo(ctx context.Context, dbPath, wantID string, deps ConvDeps) (string, string) {
	if ctx.Err() != nil {
		return "", ""
	}
	id, disp, err := readConvGenMetadataModelInfoOnce(ctx, dbPath, CleanRawModelID(wantID), deps)
	if err != nil {
		return "", ""
	}
	return id, disp
}

func readConvGenMetadataModelInfoOnce(ctx context.Context, dbPath, wantID string, deps ConvDeps) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if deps.RODSN == nil || !regularBoundedSQLiteFile(dbPath, maxHookConvDBBytes) {
		return "", "", os.ErrNotExist
	}
	db, err := sql.Open("sqlite", deps.RODSN(dbPath))
	if err != nil {
		return "", "", err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	limit := 4
	if wantID != "" {
		limit = 16
	}
	rows, err := db.QueryContext(ctx, `SELECT data FROM gen_metadata ORDER BY idx DESC LIMIT ?`, limit)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	return scanGenMetadataModelRows(rows, wantID, deps.ProtoFields)
}

func scanGenMetadataModelRows(rows *sql.Rows, wantID string, parseProto func([]byte) []ProtoField) (string, string, error) {
	for rows.Next() {
		var blob []byte
		if err := rows.Scan(&blob); err != nil {
			return "", "", err
		}
		id, disp := ExtractGenMetadataModelInfo(blob, parseProto)
		if wantID == "" {
			if id != "" {
				return id, disp, nil
			}
			continue
		}
		if disp != "" && strings.EqualFold(CleanRawModelID(id), wantID) {
			return id, disp, nil
		}
	}
	return "", "", rows.Err()
}

// ExtractGenMetadataModelInfo decodes concrete model ID and display name from a gen_metadata protobuf blob.
func ExtractGenMetadataModelInfo(blob []byte, parseProto func([]byte) []ProtoField) (string, string) {
	if parseProto == nil {
		return "", ""
	}
	var concID, fbID, disp string
	for _, f := range parseProto(blob) {
		if f.Wire != 2 || len(f.Path) != 2 {
			continue
		}
		val := strings.TrimSpace(Printable(string(f.Bytes)))
		if val == "" || strings.EqualFold(val, "auto") {
			continue
		}
		switch {
		case f.Path[0] == 3 && f.Path[1] == 28 && concID == "":
			concID = val
		case f.Path[0] == 1 && f.Path[1] == 19 && fbID == "":
			fbID = val
		case f.Path[0] == 1 && f.Path[1] == 21 && disp == "":
			disp = vet.CollapseOneLine(val, 120)
		}
	}
	if concID != "" {
		return concID, disp
	}
	return fbID, disp
}
