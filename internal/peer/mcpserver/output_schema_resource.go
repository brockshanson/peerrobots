package mcpserver

import (
	"encoding/json"
	"strings"
)

const outputSchemaMetaKey = "io.peerrobots/outputSchema"

func outputSchemaURI(tool string) string { return "peer://tools/" + tool + "/output-schema" }

func modernTools(tools []tool) []tool {
	out := make([]tool, len(tools))
	for i, t := range tools {
		if t.OutputSchema != nil {
			meta := map[string]interface{}{}
			for k, v := range t.Meta {
				meta[k] = v
			}
			meta[outputSchemaMetaKey] = outputSchemaURI(t.Name)
			t.Meta = meta
			t.OutputSchema = nil
		}
		out[i] = t
	}
	return out
}

func schemaTools() []tool {
	return []tool{peerAskTool, peerStatusTool, peerResultTool, peerSteerTool, peerJudgeTool, peerDoctorTool, peerAckTool, peerAccessTool, peerHireTool, peerHireReviewTool, peerHireLandTool, peerHireAbandonTool, peerConfirmProbeTool, peerInspectTool, peerInspectorReadTool}
}

func (s *Server) outputSchemaResources() []interface{} {
	listed := s.listedTools(false)
	out := []interface{}{}
	for _, t := range listed {
		if t.OutputSchema == nil {
			continue
		}
		out = append(out, map[string]interface{}{
			"uri":         outputSchemaURI(t.Name),
			"name":        t.Name + " output schema",
			"description": "The JSON Schema 2020-12 document that " + t.Name + "'s structuredContent conforms to. Self-contained: it compiles with no network access.",
			"mimeType":    "application/schema+json",
		})
	}
	return out
}

func readOutputSchema(uri string) (interface{}, bool) {
	name, ok := strings.CutPrefix(uri, "peer://tools/")
	if !ok {
		return nil, false
	}
	name, ok = strings.CutSuffix(name, "/output-schema")
	if !ok {
		return nil, false
	}
	for _, t := range schemaTools() {
		if t.Name == name && t.OutputSchema != nil {
			text, _ := json.MarshalIndent(t.OutputSchema, "", "  ")
			return map[string]interface{}{"contents": []map[string]interface{}{{"uri": uri, "mimeType": "application/schema+json", "text": string(text)}}}, true
		}
	}
	return nil, false
}
