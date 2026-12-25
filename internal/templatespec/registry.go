package templatespec

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Snapshot is an immutable, validated view of a templates directory at one point in time.
type Snapshot struct {
	RootDir           string
	Fingerprint       string
	DefaultTemplateID string
	Templates         []Spec
	ByID              map[string]Spec
	BGMCatalog        []BGMEntry
	Assets            *AssetRegistry
}

// ListVisible returns templates with status "ga" or "beta", ordered default-first then ID ascending.
func (s *Snapshot) ListVisible() []Spec {
	if s == nil {
		return nil
	}
	out := make([]Spec, 0, len(s.Templates))
	for _, tpl := range s.Templates {
		if tpl.IsVisibleInPicker() {
			out = append(out, tpl)
		}
	}
	return out
}

// Get returns any template by ID regardless of status (experimental/hidden remain renderable for clones/re-renders).
func (s *Snapshot) Get(id string) (Spec, bool) {
	if s == nil {
		return Spec{}, false
	}
	tpl, ok := s.ByID[strings.TrimSpace(id)]
	return tpl, ok
}

// PremiumIDs returns sorted IDs of visible templates with tier=premium.
func (s *Snapshot) PremiumIDs() []string {
	if s == nil {
		return []string{}
	}
	out := make([]string, 0)
	for _, tpl := range s.Templates {
		if tpl.IsPremium() && tpl.IsVisibleInPicker() {
			out = append(out, tpl.ID)
		}
	}
	sort.Strings(out)
	return out
}

// Bundle returns a deterministic ResolvedBundle suitable for JSON export.
func (s *Snapshot) Bundle() ResolvedBundle {
	if s == nil {
		return ResolvedBundle{SpecVersion: SpecVersion, Templates: []Spec{}}
	}
	cp := make([]Spec, len(s.Templates))
	copy(cp, s.Templates)
	return ResolvedBundle{
		SpecVersion:       SpecVersion,
		DefaultTemplateID: s.DefaultTemplateID,
		Fingerprint:       s.Fingerprint,
		Templates:         cp,
	}
}

// LoadDir scans rootDir, parses _index.yaml, _bases/*.yaml and */template.yaml,
// validates all templates, hashes all referenced and shared assets, and returns an immutable Snapshot.
// Returns an error if the directory does not exist, any template fails validation, or zero templates exist.
func LoadDir(rootDir string) (*Snapshot, error) {
	info, err := os.Stat(rootDir)
	if err != nil {
		return nil, fmt.Errorf("stat templates dir %s: %w", rootDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("templates path %s is not a directory", rootDir)
	}

	fp, err := ComputeDirFingerprint(rootDir)
	if err != nil {
		return nil, err
	}

	idx, err := ParseIndexFile(rootDir)
	if err != nil {
		return nil, err
	}

	assets, err := newAssetRegistry(rootDir)
	if err != nil {
		return nil, err
	}
	if err := assets.indexSharedAssets(); err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil, fmt.Errorf("read templates dir %s: %w", rootDir, err)
	}

	var specs []Spec
	byID := make(map[string]Spec)
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			continue
		}
		yamlPath := filepath.Join(rootDir, name, "template.yaml")
		if _, statErr := os.Stat(yamlPath); os.IsNotExist(statErr) {
			continue
		}
		spec, parseErr := ParseTemplateFile(rootDir, name)
		if parseErr != nil {
			return nil, parseErr
		}
		if err := assets.attachTemplateAssets(&spec); err != nil {
			return nil, err
		}
		specs = append(specs, spec)
		byID[spec.ID] = spec
	}
	if len(specs) == 0 {
		return nil, fmt.Errorf("no valid templates found under %s", rootDir)
	}

	// Default template first, then ID ascending.
	sort.SliceStable(specs, func(i, j int) bool {
		if specs[i].IsDefault != specs[j].IsDefault {
			return specs[i].IsDefault
		}
		return specs[i].ID < specs[j].ID
	})

	defaultID := ""
	for _, sp := range specs {
		if sp.IsDefault && sp.IsVisibleInPicker() {
			defaultID = sp.ID
			break
		}
	}
	if defaultID == "" {
		for _, sp := range specs {
			if sp.IsVisibleInPicker() {
				defaultID = sp.ID
				break
			}
		}
	}
	if defaultID == "" {
		defaultID = specs[0].ID
	}

	return &Snapshot{
		RootDir:           rootDir,
		Fingerprint:       fp,
		DefaultTemplateID: defaultID,
		Templates:         specs,
		ByID:              byID,
		BGMCatalog:        idx.BGMCatalog,
		Assets:            assets,
	}, nil
}

// ComputeDirFingerprint walks every relevant file under rootDir and hashes (relPath, mtimeNano, size).
// Unlike directory mtime, this immediately invalidates the cache on in-place edits to any nested YAML or asset file.
func ComputeDirFingerprint(rootDir string) (string, error) {
	var records []string
	err := filepath.WalkDir(rootDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != rootDir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil {
			return iErr
		}
		rel, rErr := filepath.Rel(rootDir, path)
		if rErr != nil {
			return rErr
		}
		records = append(records, fmt.Sprintf("%s|%d|%d", filepath.ToSlash(rel), info.ModTime().UnixNano(), info.Size()))
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("fingerprint templates dir %s: %w", rootDir, err)
	}
	sort.Strings(records)
	h := sha256.New()
	for _, rec := range records {
		_, _ = h.Write([]byte(rec))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Registry caches a loaded Snapshot and automatically reloads whenever the per-file
// directory fingerprint changes.
type Registry struct {
	mu      sync.RWMutex
	rootDir string
	snap    *Snapshot
}

// NewRegistry constructs a Registry bound to rootDir.
func NewRegistry(rootDir string) *Registry {
	return &Registry{rootDir: rootDir}
}

// Snapshot returns the current up-to-date Snapshot, reloading if any file mtime/size changed.
func (r *Registry) Snapshot() (*Snapshot, error) {
	fp, err := ComputeDirFingerprint(r.rootDir)
	if err != nil {
		return nil, err
	}

	r.mu.RLock()
	if r.snap != nil && r.snap.Fingerprint == fp {
		snap := r.snap
		r.mu.RUnlock()
		return snap, nil
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snap != nil && r.snap.Fingerprint == fp {
		return r.snap, nil
	}
	snap, err := LoadDir(r.rootDir)
	if err != nil {
		return nil, err
	}
	r.snap = snap
	return snap, nil
}
