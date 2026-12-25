package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/j9kkk/dotamoment/internal/catalog"
	"github.com/j9kkk/dotamoment/internal/templatespec"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "catalogctl: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: catalogctl <verify|export|gen-ts|resolve-templates> [flags]")
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "verify":
		return runVerify(rest)
	case "export":
		return runExport(rest)
	case "gen-ts":
		return runGenTS(rest)
	case "resolve-templates":
		return runResolveTemplates(rest)
	default:
		return fmt.Errorf("unknown subcommand %q (want verify|export|gen-ts|resolve-templates)", sub)
	}
}

func runVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	checkJSON := fs.String("check-json", "", "optional path to exported catalog.json to assert exact byte match")
	checkTS := fs.String("check-ts", "", "optional path to generated catalog.gen.ts to assert exact byte match")
	templatesDir := fs.String("templates-dir", "", "optional path to templates/ directory to validate")
	checkTemplates := fs.String("check-templates", "", "optional path to resolved_templates.json to assert exact sync")
	dotaDataDir := fs.String("dota-data", "", "optional directory containing Valve npc_heroes.json / npc_abilities.json")
	if err := fs.Parse(args); err != nil {
		return err
	}

	c := catalog.Default()
	if *checkJSON != "" {
		want, err := c.MarshalExportJSON()
		if err != nil {
			return fmt.Errorf("marshal export json: %w", err)
		}
		got, err := os.ReadFile(*checkJSON)
		if err != nil {
			return fmt.Errorf("read %s: %w", *checkJSON, err)
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("%s is out of sync with embedded catalog (re-run: catalogctl export -out %s)", *checkJSON, *checkJSON)
		}
	}
	if *checkTS != "" {
		want := []byte(c.GenerateTypeScript())
		got, err := os.ReadFile(*checkTS)
		if err != nil {
			return fmt.Errorf("read %s: %w", *checkTS, err)
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("%s is out of sync with embedded catalog (re-run: catalogctl gen-ts -out %s)", *checkTS, *checkTS)
		}
	}
	if *templatesDir != "" || *checkTemplates != "" {
		tDir := strings.TrimSpace(*templatesDir)
		if tDir == "" {
			tDir = "templates"
		}
		snap, err := templatespec.LoadDir(tDir)
		if err != nil {
			return fmt.Errorf("validate templates dir %s: %w", tDir, err)
		}
		if *checkTemplates != "" {
			want, err := marshalResolvedTemplatesJSON(snap)
			if err != nil {
				return fmt.Errorf("marshal resolved templates: %w", err)
			}
			got, err := os.ReadFile(*checkTemplates)
			if err != nil {
				return fmt.Errorf("read %s: %w", *checkTemplates, err)
			}
			if !bytes.Equal(got, want) {
				return fmt.Errorf("%s is out of sync with %s (re-run: catalogctl resolve-templates -templates-dir %s -out %s)",
					*checkTemplates, tDir, tDir, *checkTemplates)
			}
		}
	}
	if *dotaDataDir != "" {
		if err := verifyAgainstDotaData(c, *dotaDataDir); err != nil {
			return err
		}
	}

	fmt.Printf("catalogctl verify OK: hash=%s heroes=%d abilities=%d scenes=%d variants=%d tags=%d\n",
		c.ShortHash(), len(c.Heroes()), len(c.AllAbilities()), len(c.AllScenes()), len(c.AllVariants()), len(c.AllTags()))
	return nil
}

func runResolveTemplates(args []string) error {
	fs := flag.NewFlagSet("resolve-templates", flag.ContinueOnError)
	templatesDir := fs.String("templates-dir", "templates", "path to templates directory")
	outPath := fs.String("out", "", "output JSON path (stdout if omitted)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	snap, err := templatespec.LoadDir(*templatesDir)
	if err != nil {
		return err
	}
	data, err := marshalResolvedTemplatesJSON(snap)
	if err != nil {
		return err
	}
	return writeOutput(*outPath, data)
}

func marshalResolvedTemplatesJSON(snap *templatespec.Snapshot) ([]byte, error) {
	bundle := snap.Bundle()
	// Omit wall-clock/mtime-based Fingerprint from committed bundle so output is 100% content-deterministic.
	bundle.Fingerprint = ""
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func runExport(args []string) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	outPath := fs.String("out", "", "output JSON path (stdout if omitted)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	data, err := catalog.Default().MarshalExportJSON()
	if err != nil {
		return err
	}
	return writeOutput(*outPath, data)
}

func runGenTS(args []string) error {
	fs := flag.NewFlagSet("gen-ts", flag.ContinueOnError)
	outPath := fs.String("out", "", "output TypeScript path (stdout if omitted)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	data := []byte(catalog.Default().GenerateTypeScript())
	return writeOutput(*outPath, data)
}

func writeOutput(path string, data []byte) error {
	if strings.TrimSpace(path) == "" {
		_, err := os.Stdout.Write(data)
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

func verifyAgainstDotaData(c *catalog.Catalog, dir string) error {
	// 1. Verify heroes against Valve npc_heroes.json
	heroesPath := filepath.Join(dir, "npc_heroes.json")
	rawHeroes, err := os.ReadFile(heroesPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", heroesPath, err)
	}
	var parsedHeroes map[string]any
	if err := json.Unmarshal(rawHeroes, &parsedHeroes); err != nil {
		return fmt.Errorf("parse %s: %w", heroesPath, err)
	}
	if nested, ok := parsedHeroes["DOTAHeroes"].(map[string]any); ok {
		parsedHeroes = nested
	}
	var missingHeroes []string
	for _, h := range c.Heroes() {
		if _, ok := parsedHeroes[h.NPC]; !ok {
			missingHeroes = append(missingHeroes, h.NPC)
		}
	}
	if len(missingHeroes) > 0 {
		return fmt.Errorf("heroes missing from %s: %s", heroesPath, strings.Join(missingHeroes, ", "))
	}

	// 2. Verify abilities against Valve npc_abilities.json
	abilitiesPath := filepath.Join(dir, "npc_abilities.json")
	rawAbilities, err := os.ReadFile(abilitiesPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", abilitiesPath, err)
	}
	var parsedAbilities map[string]any
	if err := json.Unmarshal(rawAbilities, &parsedAbilities); err != nil {
		return fmt.Errorf("parse %s: %w", abilitiesPath, err)
	}
	if nested, ok := parsedAbilities["DOTAAbilities"].(map[string]any); ok {
		parsedAbilities = nested
	}
	var missingAbilities []string
	for _, ab := range c.AllAbilities() {
		if strings.HasPrefix(ab.Name, "item_") {
			continue
		}
		if _, ok := parsedAbilities[ab.Name]; !ok {
			missingAbilities = append(missingAbilities, ab.Name)
		}
	}
	if len(missingAbilities) > 0 {
		return fmt.Errorf("abilities missing from %s: %s", abilitiesPath, strings.Join(missingAbilities, ", "))
	}
	return nil
}
