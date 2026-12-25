package templatespec

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var sha256HexRe = regexp.MustCompile(`^[a-f0-9]{64}$`)

// AssetEntry represents a verified, whitelisted file under templates/ addressable by SHA-256.
type AssetEntry struct {
	RelPath     string
	AbsPath     string
	SHA256      string
	SizeBytes   int64
	Kind        string
	ContentType string
}

// AssetRegistry indexes all whitelisted template/shared assets by content SHA-256.
type AssetRegistry struct {
	rootAbs string
	byHash  map[string]AssetEntry
	byRel   map[string]AssetEntry
}

func newAssetRegistry(rootDir string) (*AssetRegistry, error) {
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return &AssetRegistry{
		rootAbs: abs,
		byHash:  make(map[string]AssetEntry),
		byRel:   make(map[string]AssetEntry),
	}, nil
}

// LookupByHash returns a whitelisted asset entry for an exact 64-char lowercase hex SHA-256.
func (r *AssetRegistry) LookupByHash(hash string) (AssetEntry, bool) {
	if r == nil || !sha256HexRe.MatchString(hash) {
		return AssetEntry{}, false
	}
	e, ok := r.byHash[hash]
	return e, ok
}

// LookupByRelPath returns an indexed asset entry by slash-normalized path relative to templates root.
func (r *AssetRegistry) LookupByRelPath(rel string) (AssetEntry, bool) {
	if r == nil {
		return AssetEntry{}, false
	}
	e, ok := r.byRel[filepath.ToSlash(filepath.Clean(rel))]
	return e, ok
}

// Count returns the number of unique whitelisted content hashes.
func (r *AssetRegistry) Count() int {
	if r == nil {
		return 0
	}
	return len(r.byHash)
}

func (r *AssetRegistry) registerFile(relPath, kind string) (AssetRef, error) {
	cleanRel := filepath.ToSlash(filepath.Clean(relPath))
	if cleanRel == "." || cleanRel == "" || strings.HasPrefix(cleanRel, "/") || strings.HasPrefix(cleanRel, "../") || strings.Contains(cleanRel, "/../") {
		return AssetRef{}, fmt.Errorf("asset path %q escapes templates root", relPath)
	}
	if existing, ok := r.byRel[cleanRel]; ok {
		return AssetRef{
			RelPath:   existing.RelPath,
			SHA256:    existing.SHA256,
			SizeBytes: existing.SizeBytes,
			Kind:      existing.Kind,
		}, nil
	}

	absPath := filepath.Join(r.rootAbs, filepath.FromSlash(cleanRel))
	realPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return AssetRef{}, fmt.Errorf("stat asset %s: %w", cleanRel, err)
	}
	relCheck, err := filepath.Rel(r.rootAbs, realPath)
	if err != nil || strings.HasPrefix(relCheck, "..") || filepath.IsAbs(relCheck) {
		return AssetRef{}, fmt.Errorf("asset symlink %q escapes templates root", relPath)
	}

	info, err := os.Stat(realPath)
	if err != nil {
		return AssetRef{}, fmt.Errorf("stat asset %s: %w", cleanRel, err)
	}
	if info.IsDir() {
		return AssetRef{}, fmt.Errorf("asset %s is a directory", cleanRel)
	}
	if info.Size() <= 0 {
		return AssetRef{}, fmt.Errorf("asset %s is empty", cleanRel)
	}
	if info.Size() > MaxAssetBytes {
		return AssetRef{}, fmt.Errorf("asset %s exceeds max size %d bytes (%d)", cleanRel, MaxAssetBytes, info.Size())
	}

	h, err := hashFileSHA256(realPath)
	if err != nil {
		return AssetRef{}, fmt.Errorf("hash asset %s: %w", cleanRel, err)
	}

	entry := AssetEntry{
		RelPath:     cleanRel,
		AbsPath:     realPath,
		SHA256:      h,
		SizeBytes:   info.Size(),
		Kind:        kind,
		ContentType: assetContentType(cleanRel, kind),
	}
	r.byRel[cleanRel] = entry
	if _, exists := r.byHash[h]; !exists {
		r.byHash[h] = entry
	}
	return AssetRef{
		RelPath:   entry.RelPath,
		SHA256:    entry.SHA256,
		SizeBytes: entry.SizeBytes,
		Kind:      entry.Kind,
	}, nil
}

// indexSharedAssets registers shared _assets/{bgm,heroes,fonts,luts,sfx} files into the whitelist.
func (r *AssetRegistry) indexSharedAssets() error {
	sharedDirs := []struct {
		subDir string
		kind   string
		exts   map[string]bool
	}{
		{"_assets/bgm", "bgm", map[string]bool{".mp3": true, ".wav": true, ".ogg": true, ".m4a": true}},
		{"_assets/bgm", "beats", map[string]bool{".json": true}},
		{"_assets/heroes", "portrait", map[string]bool{".png": true, ".jpg": true, ".webp": true}},
		{"_assets/fonts", "font", map[string]bool{".ttf": true, ".otf": true, ".ttc": true}},
		{"_assets/luts", "lut", map[string]bool{".cube": true}},
		{"_assets/sfx", "sfx", map[string]bool{".wav": true, ".mp3": true, ".ogg": true}},
	}
	for _, sd := range sharedDirs {
		absDir := filepath.Join(r.rootAbs, filepath.FromSlash(sd.subDir))
		if _, err := os.Stat(absDir); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		err := filepath.WalkDir(absDir, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if !sd.exts[ext] {
				return nil
			}
			rel, relErr := filepath.Rel(r.rootAbs, p)
			if relErr != nil {
				return relErr
			}
			if _, err := r.registerFile(filepath.ToSlash(rel), sd.kind); err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// attachTemplateAssets resolves, hashes, and attaches all assets referenced by spec,
// then computes spec.TemplateHash deterministically.
func (r *AssetRegistry) attachTemplateAssets(spec *Spec) error {
	var refs []AssetRef
	seen := make(map[string]bool)
	addRef := func(ref AssetRef) {
		if !seen[ref.RelPath] {
			seen[ref.RelPath] = true
			refs = append(refs, ref)
		}
	}

	// 1. BGM + optional sibling .beats.json
	if bgm := strings.TrimSpace(spec.Audio.BGMFile); bgm != "" {
		relBGM, err := r.resolveBGMAsset(spec.ID, bgm)
		if err != nil {
			return formatValidationError(spec.ID, "audio.bgm_file", err.Error())
		}
		ref, err := r.registerFile(relBGM, "bgm")
		if err != nil {
			return formatValidationError(spec.ID, "audio.bgm_file", err.Error())
		}
		addRef(ref)

		stem := strings.TrimSuffix(relBGM, filepath.Ext(relBGM))
		beatsRel := stem + ".beats.json"
		if _, err := os.Stat(filepath.Join(r.rootAbs, filepath.FromSlash(beatsRel))); err == nil {
			bRef, bErr := r.registerFile(beatsRel, "beats")
			if bErr != nil {
				return formatValidationError(spec.ID, "audio.bgm_file", bErr.Error())
			}
			addRef(bRef)
		}
	}

	// 2. Optional LUT file (.cube)
	if lut := strings.TrimSpace(spec.Effects.LUTFile); lut != "" {
		relLUT, err := r.resolveTemplateOrAssetFile(spec.ID, "_assets/luts", lut)
		if err != nil {
			return formatValidationError(spec.ID, "effects.lut_file", err.Error())
		}
		ref, err := r.registerFile(relLUT, "lut")
		if err != nil {
			return formatValidationError(spec.ID, "effects.lut_file", err.Error())
		}
		addRef(ref)
	}

	// 3. Optional SFX pack directory
	if pack := strings.TrimSpace(spec.Audio.SFXPack); pack != "" {
		if !baseNameRe.MatchString(pack) {
			return formatValidationError(spec.ID, "audio.sfx_pack", fmt.Sprintf("invalid sfx_pack %q", pack))
		}
		packDir := filepath.Join(r.rootAbs, "_assets", "sfx", pack)
		entries, err := os.ReadDir(packDir)
		if err != nil {
			return formatValidationError(spec.ID, "audio.sfx_pack", fmt.Sprintf("read sfx_pack %q: %v", pack, err))
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			if ext != ".wav" && ext != ".mp3" && ext != ".ogg" {
				continue
			}
			rel := filepath.ToSlash(filepath.Join("_assets", "sfx", pack, ent.Name()))
			ref, err := r.registerFile(rel, "sfx")
			if err != nil {
				return formatValidationError(spec.ID, "audio.sfx_pack", err.Error())
			}
			addRef(ref)
		}
	}

	sort.Slice(refs, func(i, j int) bool {
		return refs[i].RelPath < refs[j].RelPath
	})
	if refs == nil {
		refs = []AssetRef{}
	}
	spec.Assets = refs

	hash, err := computeTemplateHash(*spec)
	if err != nil {
		return err
	}
	spec.TemplateHash = hash
	return nil
}

func (r *AssetRegistry) resolveBGMAsset(templateID, raw string) (string, error) {
	if filepath.IsAbs(raw) || strings.Contains(raw, "..") {
		return "", fmt.Errorf("invalid bgm path %q", raw)
	}
	candidates := []string{}
	if strings.ContainsAny(raw, `/\`) {
		candidates = append(candidates, filepath.ToSlash(raw))
		candidates = append(candidates, filepath.ToSlash(filepath.Join(templateID, raw)))
	} else {
		stem := NormalizeBGMStem(raw)
		if strings.Contains(raw, ".") {
			candidates = append(candidates, filepath.ToSlash(filepath.Join(templateID, raw)))
			candidates = append(candidates, filepath.ToSlash(filepath.Join("_assets", "bgm", raw)))
		}
		if stem != "" {
			for _, ext := range []string{".mp3", ".wav", ".ogg", ".m4a"} {
				candidates = append(candidates, filepath.ToSlash(filepath.Join("_assets", "bgm", stem+ext)))
				candidates = append(candidates, filepath.ToSlash(filepath.Join(templateID, stem+ext)))
			}
		}
	}
	for _, rel := range candidates {
		abs := filepath.Join(r.rootAbs, filepath.FromSlash(rel))
		if st, err := os.Stat(abs); err == nil && !st.IsDir() && st.Size() > 0 {
			return rel, nil
		}
	}
	return "", fmt.Errorf("bgm asset %q not found under %s", raw, r.rootAbs)
}

func (r *AssetRegistry) resolveTemplateOrAssetFile(templateID, sharedSubDir, raw string) (string, error) {
	if filepath.IsAbs(raw) || strings.Contains(raw, "..") {
		return "", fmt.Errorf("invalid asset path %q", raw)
	}
	candidates := []string{
		filepath.ToSlash(filepath.Join(templateID, raw)),
		filepath.ToSlash(filepath.Join(sharedSubDir, raw)),
		filepath.ToSlash(raw),
	}
	for _, rel := range candidates {
		abs := filepath.Join(r.rootAbs, filepath.FromSlash(rel))
		if st, err := os.Stat(abs); err == nil && !st.IsDir() && st.Size() > 0 {
			return rel, nil
		}
	}
	return "", fmt.Errorf("asset %q not found under %s", raw, r.rootAbs)
}

func computeTemplateHash(spec Spec) (string, error) {
	spec.TemplateHash = ""
	canonical, err := spec.MarshalCanonicalJSON()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func assetContentType(relPath, kind string) string {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	case ".m4a":
		return "audio/mp4"
	case ".json":
		return "application/json; charset=utf-8"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".cube":
		return "text/plain; charset=utf-8"
	default:
		if kind == "beats" {
			return "application/json; charset=utf-8"
		}
		return "application/octet-stream"
	}
}
