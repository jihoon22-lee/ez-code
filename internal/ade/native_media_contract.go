package ade

import (
	"encoding/json"
	"slices"
	"strings"
)

// These operations are experimental even in a pinned release. Check the
// pieces the adapters actually read and write, not descriptions, ordering
// or unrelated optional properties of the published OpenAPI document.
func mediaContractProblems(paths map[string]map[string]json.RawMessage, schemas map[string]json.RawMessage) []string {
	if len(schemas) == 0 {
		return []string{"OpenCode media schemas"}
	}
	read := func(raw json.RawMessage) obj {
		var doc obj
		_ = json.Unmarshal(raw, &doc)
		return doc
	}
	var problems []string
	check := func(name string, ok bool) {
		if !ok {
			problems = append(problems, "schema "+name)
		}
	}
	for _, wire := range []struct{ op, input, output string }{
		{"GET /api/model", "", "Model.Info"},
		{"POST /api/experimental/generate/speech", "Generate.SpeechRequest", "binary"},
		{"POST /api/experimental/generate/transcription", "Generate.TranscriptionRequest", "GenerateTranscriptionResponse"},
		{"GET /api/experimental/automation", "", "Automation.Info"},
		{"POST /api/experimental/automation", "Automation.CreatePayload", "Automation.Info"},
		{"PATCH /api/experimental/automation/{}", "Automation.UpdatePayload", "Automation.Info"},
		{"GET /api/experimental/session/{}/asset", "", "SessionAsset.ListResponse"},
		{"GET /api/experimental/blob/{}/content", "", "binary"},
	} {
		method, endpoint, _ := strings.Cut(wire.op, " ")
		var operation obj
		for path, item := range paths {
			if contractPath(path) == endpoint {
				operation = read(item[strings.ToLower(method)])
				break
			}
		}
		if wire.input != "" {
			payload := mediaField(operation, "requestBody", "content", "application/json", "schema")
			check(wire.op+" request", mediaRef(payload, wire.input))
		}
		content := mediaField(operation, "responses", "200", "content")
		if wire.output == "binary" {
			check(wire.op+" response", mediaField(content, "application/octet-stream", "schema")["format"] == "binary")
			continue
		}
		response := mediaField(content, "application/json", "schema")
		if wire.output == "Model.Info" || wire.output == "Automation.Info" {
			check(wire.op+" data", slices.Contains(rows(response["required"]), any("data")))
			response = mediaField(response, "properties", "data")
			if method == "GET" {
				response = object(response["items"])
			}
		}
		check(wire.op+" response", mediaRef(response, wire.output))
	}
	// Inputs must also not acquire a new mandatory field that we don't send.
	for _, shape := range []struct {
		name, required string
		input          bool
	}{
		{"Model.Ref", "providerID id", true},
		{"Generate.SpeechRequest", "model text", true},
		{"Generate.TranscriptionRequest", "model audio", true},
		{"Generate.File", "data mime", true},
		{"GenerateTranscriptionResponse", "data", false},
		{"Generate.TranscriptionResult", "text", false},
		{"Automation.CreatePayload", "name trigger action", true},
		{"Automation.UpdatePayload", "", true},
		{"Automation.PromptActionInput", "type prompt", true},
		{"Automation.ShellActionInput", "type command", true},
		{"Automation.CodeActionInput", "type code", true},
		{"Automation.Trigger.Cron", "type cron", true},
		{"Automation.Info", "id directory action trigger", false},
		{"SessionAsset.ListResponse", "data cursor", false},
		{"SessionAsset.Info", "id key sessionID messageID mime type", false},
		{"Model.Info", "id providerID enabled", false},
	} {
		schema := read(schemas[shape.name])
		actual, want := rows(schema["required"]), strings.Fields(shape.required)
		valid := schema["type"] == "object" && (!shape.input || len(actual) == len(want))
		for _, k := range want {
			valid = valid && slices.Contains(actual, any(k)) && mediaField(schema, "properties", k) != nil
		}
		check(shape.name+" fields", valid)
	}
	prop := func(name, k string) obj { return mediaField(read(schemas[name]), "properties", k) }
	for _, name := range []string{"Generate.SpeechRequest", "Generate.TranscriptionRequest"} {
		check(name+".model", mediaRef(prop(name, "model"), "Model.Ref"))
	}
	check("transcription audio", mediaRef(prop("Generate.TranscriptionRequest", "audio"), "Generate.File") &&
		mediaRef(prop("Generate.File", "data"), "Prompt.Base64") && read(schemas["Prompt.Base64"])["type"] == "string" && prop("Generate.File", "mime")["type"] == "string")
	check("transcription data.text", mediaRef(prop("GenerateTranscriptionResponse", "data"), "Generate.TranscriptionResult") &&
		prop("Generate.TranscriptionResult", "text")["type"] == "string")
	check("automation create timeout", prop("Automation.CreatePayload", "timeout")["type"] == "string")
	var text, clear bool
	for _, choice := range rows(prop("Automation.UpdatePayload", "timeout")["anyOf"]) {
		text = text || object(choice)["type"] == "string"
		clear = clear || slices.Contains(rows(object(choice)["enum"]), any(false))
	}
	check("automation update timeout", text && clear)
	for _, name := range []string{"Automation.CreatePayload", "Automation.UpdatePayload"} {
		check(name+".action", mediaRef(prop(name, "action"), "Automation.ActionInput") && mediaRef(prop(name, "trigger"), "Automation.Trigger"))
	}
	check("automation cron", mediaRef(read(schemas["Automation.Trigger"]), "Automation.Trigger.Cron"))
	for _, tag := range []string{"Prompt", "Shell", "Code"} {
		name := "Automation." + tag + "ActionInput"
		check(name, mediaRef(read(schemas["Automation.ActionInput"]), name) &&
			slices.Contains(rows(prop(name, "type")["enum"]), any(strings.ToLower(tag))))
	}
	check("session asset content", mediaRef(object(prop("SessionAsset.ListResponse", "data")["items"]), "SessionAsset.Info") &&
		mediaRef(prop("SessionAsset.Info", "blobID"), "Blob.ID") && read(schemas["Blob.ID"])["pattern"] == nativeBlobID.String())
	check("model types", mediaRef(prop("Model.Info", "type"), "Model.Type") && prop("Model.Info", "enabled")["type"] == "boolean")
	return problems
}

func mediaField(m obj, keys ...string) obj {
	for _, k := range keys {
		m = object(m[k])
	}
	return m
}

func mediaRef(v obj, name string) bool {
	expected := "#/components/schemas/" + name
	if v["$ref"] == expected {
		return true
	}
	for _, k := range []string{"allOf", "anyOf"} {
		for _, item := range rows(v[k]) {
			if object(item)["$ref"] == expected {
				return true
			}
		}
	}
	return false
}
