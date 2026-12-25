package catalog

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestFrozenContractSchemasAreValidAndConsistent(t *testing.T) {
	schemasDir := filepath.Join("..", "..", "docs", "schemas")
	expected := []string{
		"highlights.v2.schema.json",
		"master.v2.schema.json",
		"template_spec.v2.schema.json",
		"claim_payload.v2.schema.json",
	}

	parsed := make(map[string]map[string]any, len(expected))
	for _, name := range expected {
		raw, err := os.ReadFile(filepath.Join(schemasDir, name))
		if err != nil {
			t.Fatalf("read schema %s: %v", name, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("invalid JSON in %s: %v", name, err)
		}
		if doc["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
			t.Errorf("%s: unexpected $schema %v", name, doc["$schema"])
		}
		if doc["type"] != "object" {
			t.Errorf("%s: top-level type must be object, got %v", name, doc["type"])
		}
		if doc["additionalProperties"] != false {
			t.Errorf("%s: top-level additionalProperties must be false", name)
		}
		parsed[name] = doc
	}
	for _, name := range expected {
		assertRequiredInProperties(t, name, parsed[name])
		assertRefsResolve(t, parsed, name, parsed[name], parsed[name])
	}

	// 1. Highlights v2: removed legacy fields vs required v2 fields + full camera support
	hlProps := parsed["highlights.v2.schema.json"]["properties"].(map[string]any)
	for _, removed := range []string{"hero_cn", "replay_url"} {
		if _, ok := hlProps[removed]; ok {
			t.Errorf("highlights.v2.schema.json must not contain removed field %q", removed)
		}
	}
	for _, required := range []string{
		"analyzer_version", "player_slot", "tick_rate", "game_start_tick",
		"game_mode", "lobby_type", "role_profile", "kda", "hero_slug",
	} {
		if _, ok := hlProps[required]; !ok {
			t.Errorf("highlights.v2.schema.json missing required v2 field %q", required)
		}
	}
	hlDefs := parsed["highlights.v2.schema.json"]["$defs"].(map[string]any)
	viewModeEnum := hlDefs["ViewMode"].(map[string]any)["enum"].([]any)
	if len(viewModeEnum) != 4 {
		t.Errorf("highlights.v2 ViewMode enum = %v, want 4 modes incl. directed", viewModeEnum)
	}
	cueProps := hlDefs["CameraCue"].(map[string]any)["properties"].(map[string]any)
	for _, reqCue := range []string{"at_sec", "mode", "subject_slot", "shoulder_view"} {
		if _, ok := cueProps[reqCue]; !ok {
			t.Errorf("highlights.v2 CameraCue missing %q", reqCue)
		}
	}
	if _, ok := cueProps["subject_slot"].(map[string]any)["anyOf"]; !ok {
		t.Errorf("highlights.v2 CameraCue.subject_slot must allow both Radiant (0..9) and Dire (128..132) player_slot ranges")
	}
	clipProps := hlDefs["Clip"].(map[string]any)["properties"].(map[string]any)
	for _, removed := range []string{"label_cn", "impact"} {
		if _, ok := clipProps[removed]; ok {
			t.Errorf("highlights.v2.schema.json Clip must not contain removed field %q", removed)
		}
	}
	if _, ok := clipProps["variant"]; !ok {
		t.Errorf("highlights.v2.schema.json Clip missing variant field")
	}

	// 2. master.v2: reuses highlights.v2 CameraPlan & includes capture_stats
	mProps := parsed["master.v2.schema.json"]["properties"].(map[string]any)
	for _, req := range []string{"signature", "recorder_profile", "recorder_profile_hash", "storage_backend", "node_id", "analyzer_version"} {
		if _, ok := mProps[req]; !ok {
			t.Errorf("master.v2.schema.json missing %q", req)
		}
	}
	mcProps := parsed["master.v2.schema.json"]["$defs"].(map[string]any)["MasterClip"].(map[string]any)["properties"].(map[string]any)
	if _, ok := mcProps["capture_stats"]; !ok {
		t.Errorf("master.v2.schema.json MasterClip must preserve capture_stats")
	}
	csProps := parsed["master.v2.schema.json"]["$defs"].(map[string]any)["CaptureStats"].(map[string]any)["properties"].(map[string]any)
	for _, k := range []string{"total_frames", "dup_frames", "dup_ratio", "eff_fps", "max_dup_run"} {
		if _, ok := csProps[k]; !ok {
			t.Errorf("master.v2.schema.json CaptureStats missing production field %q", k)
		}
	}
	if camRef, _ := mcProps["camera"].(map[string]any)["$ref"].(string); camRef != "highlights.v2.schema.json#/$defs/CameraPlan" {
		t.Errorf("master.v2 MasterClip.camera $ref = %q, want highlights.v2.schema.json#/$defs/CameraPlan", camRef)
	}

	// 3. claim_payload.v2: replay_local_path / replay_download_url + allOf conditional requirements
	cpProps := parsed["claim_payload.v2.schema.json"]["properties"].(map[string]any)
	for _, req := range []string{"replay_local_path", "replay_download_url"} {
		if _, ok := cpProps[req]; !ok {
			t.Errorf("claim_payload.v2.schema.json missing %q", req)
		}
	}
	if _, ok := parsed["claim_payload.v2.schema.json"]["allOf"]; !ok {
		t.Errorf("claim_payload.v2.schema.json missing allOf record replay-source requirement")
	}
	md := parsed["claim_payload.v2.schema.json"]["$defs"].(map[string]any)["MasterDirective"].(map[string]any)
	if _, ok := md["allOf"]; !ok {
		t.Errorf("claim_payload.v2.schema.json MasterDirective missing allOf action constraints")
	}
	roProps := parsed["claim_payload.v2.schema.json"]["$defs"].(map[string]any)["RenderOptions"].(map[string]any)["properties"].(map[string]any)
	if _, ok := roProps["show_callout"]; !ok {
		t.Errorf("claim_payload.v2.schema.json RenderOptions missing show_callout")
	}

	// 4. template_spec.v2: lossless representation of ALL 5 existing shipped templates!
	assertShippedTemplatesFitSchemaV2(t, parsed["template_spec.v2.schema.json"])
}

func assertShippedTemplatesFitSchemaV2(t *testing.T, schema map[string]any) {
	t.Helper()
	tsProps := schema["properties"].(map[string]any)
	for _, removed := range []string{"aspect", "is_montage"} {
		if _, ok := tsProps[removed]; ok {
			t.Errorf("template_spec.v2.schema.json must not contain removed field %q", removed)
		}
	}
	editingModeEnum := tsProps["editing"].(map[string]any)["properties"].(map[string]any)["mode"].(map[string]any)["enum"].([]any)
	if len(editingModeEnum) != 2 || editingModeEnum[0] != "none" || editingModeEnum[1] != "montage" {
		t.Errorf("template_spec.v2.schema.json editing.mode enum = %v, want [none montage]", editingModeEnum)
	}

	// Walk every existing templates/*/template.yaml and assert every sub-section key is representable in template_spec.v2!
	tplRoot := filepath.Join("..", "..", "templates")
	entries, err := os.ReadDir(tplRoot)
	if err != nil {
		t.Fatalf("read templates dir: %v", err)
	}
	sections := []string{"layout", "intro", "outro", "transition", "badge", "audio", "watermark", "headline", "effects", "editing", "callout"}
	defs := schema["$defs"].(map[string]any)

	sectionProps := func(sec string) map[string]any {
		node := tsProps[sec].(map[string]any)
		if ref, ok := node["$ref"].(string); ok {
			defName := strings.TrimPrefix(ref, "#/$defs/")
			node = defs[defName].(map[string]any)
		}
		return node["properties"].(map[string]any)
	}

	checkedTemplates := 0
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), "_") {
			continue
		}
		yamlPath := filepath.Join(tplRoot, e.Name(), "template.yaml")
		raw, err := os.ReadFile(yamlPath)
		if err != nil {
			continue
		}
		checkedTemplates++
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal %s: %v", yamlPath, err)
		}
		for _, sec := range sections {
			sub, ok := doc[sec].(map[string]any)
			if !ok {
				continue
			}
			allowed := sectionProps(sec)
			for k := range sub {
				if _, exists := allowed[k]; !exists {
					t.Errorf("template %s section %q uses field %q not present in template_spec.v2.schema.json",
						e.Name(), sec, k)
				}
			}
		}
	}
	if checkedTemplates < 5 {
		t.Fatalf("expected at least 5 shipped templates, checked %d", checkedTemplates)
	}
}

func TestGeneratedCatalogArtifactsInSync(t *testing.T) {
	c := Default()

	jsonPath := filepath.Join("..", "..", "renderer", "catalog.json")
	wantJSON, err := c.MarshalExportJSON()
	if err != nil {
		t.Fatalf("MarshalExportJSON: %v", err)
	}
	gotJSON, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read %s: %v", jsonPath, err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("%s is out of sync with embedded catalog (run catalogctl export -out renderer/catalog.json)", jsonPath)
	}

	tsPath := filepath.Join("..", "..", "frontend", "src", "types", "catalog.gen.ts")
	wantTS := []byte(c.GenerateTypeScript())
	gotTS, err := os.ReadFile(tsPath)
	if err != nil {
		t.Fatalf("read %s: %v", tsPath, err)
	}
	if !bytes.Equal(gotTS, wantTS) {
		t.Fatalf("%s is out of sync with embedded catalog (run catalogctl gen-ts -out frontend/src/types/catalog.gen.ts)", tsPath)
	}
}

func assertRequiredInProperties(t *testing.T, path string, node any) {
	t.Helper()
	obj, ok := node.(map[string]any)
	if !ok {
		return
	}
	// Skip conditional if/then/anyOf sub-schemas which intentionally omit properties or declare partial required.
	if reqRaw, hasReq := obj["required"]; hasReq {
		if props, hasProps := obj["properties"].(map[string]any); hasProps {
			for _, r := range reqRaw.([]any) {
				name := r.(string)
				if _, exists := props[name]; !exists {
					t.Errorf("%s: required field %q not declared in properties", path, name)
				}
			}
		}
	}
	for k, v := range obj {
		if k == "if" || k == "then" || k == "else" {
			continue
		}
		switch child := v.(type) {
		case map[string]any:
			assertRequiredInProperties(t, path+"."+k, child)
		case []any:
			for _, elem := range child {
				assertRequiredInProperties(t, path+"."+k, elem)
			}
		}
	}
}

func assertRefsResolve(t *testing.T, parsed map[string]map[string]any, name string, root, node any) {
	t.Helper()
	obj, ok := node.(map[string]any)
	if !ok {
		return
	}
	if ref, hasRef := obj["$ref"].(string); hasRef {
		if strings.HasPrefix(ref, "#/$defs/") {
			defName := strings.TrimPrefix(ref, "#/$defs/")
			defs, _ := root.(map[string]any)["$defs"].(map[string]any)
			if _, exists := defs[defName]; !exists {
				t.Errorf("%s: unresolved local $ref %q", name, ref)
			}
		} else {
			filePart, fragPart, hasFrag := strings.Cut(ref, "#")
			targetDoc, exists := parsed[filePart]
			if !exists {
				t.Errorf("%s: unresolved external $ref file %q", name, ref)
			} else if hasFrag && strings.HasPrefix(fragPart, "/$defs/") {
				defName := strings.TrimPrefix(fragPart, "/$defs/")
				defs, _ := targetDoc["$defs"].(map[string]any)
				if _, ok := defs[defName]; !ok {
					t.Errorf("%s: unresolved external $ref fragment %q", name, ref)
				}
			}
		}
	}
	for _, v := range obj {
		switch child := v.(type) {
		case map[string]any:
			assertRefsResolve(t, parsed, name, root, child)
		case []any:
			for _, elem := range child {
				assertRefsResolve(t, parsed, name, root, elem)
			}
		}
	}
}
