package ade

import (
	"encoding/json"
	"slices"
	"testing"
)

// Called for each pinned binary with these features by scripts/test-stack
// contract. Keep all paths and methods intact while breaking one body.
func checkMediaContractDrift(t *testing.T, raw []byte) {
	t.Helper()
	var doc struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	schemas := doc.Components.Schemas
	if problems := mediaContractProblems(doc.Paths, schemas); len(problems) > 0 {
		t.Fatalf("media contract: %v", problems)
	}
	for _, change := range []struct{ name, field, problem string }{
		{"Generate.SpeechRequest", "model", "Generate.SpeechRequest.model"},
		{"Generate.TranscriptionRequest", "audio", "transcription audio"},
		{"Generate.TranscriptionResult", "text", "transcription data.text"},
		{"Automation.CreatePayload", "timeout", "automation create timeout"},
		{"Automation.UpdatePayload", "timeout", "automation update timeout"},
		{"Automation.CreatePayload", "trigger", "Automation.CreatePayload.action"},
		{"Automation.ShellActionInput", "type", "Automation.ShellActionInput"},
		{"SessionAsset.Info", "blobID", "session asset content"},
		{"Model.Info", "enabled", "model types"},
	} {
		original := schemas[change.name]
		var definition obj
		if err := json.Unmarshal(original, &definition); err != nil {
			t.Fatal(err)
		}
		object(definition["properties"])[change.field] = obj{"type": "number"}
		schemas[change.name], _ = json.Marshal(definition)
		problems := mediaContractProblems(doc.Paths, schemas)
		if !slices.Contains(problems, "schema "+change.problem) {
			t.Errorf("accepted incompatible %s.%s, problems %v", change.name, change.field, problems)
		}
		schemas[change.name] = original
	}
	saved := doc.Paths[nativeAutomationPath]["post"]
	doc.Paths[nativeAutomationPath]["post"] = doc.Paths[nativeAutomationPath]["get"]
	if !slices.Contains(mediaContractProblems(doc.Paths, schemas), "schema POST "+nativeAutomationPath+" request") {
		t.Error("accepted an automation operation without its request body")
	}
	doc.Paths[nativeAutomationPath]["post"] = saved
}
