package service

import (
	"encoding/json"
	"strings"
)

// Repair only provider metadata on history parts. Tool schemas, inputs and
// results may themselves contain a user field named thoughtSignature.
func repairAntigravityHistorySignatures(body []byte) ([]byte, bool) {
	var root map[string]json.RawMessage
	if json.Unmarshal(body, &root) != nil {
		return body, false
	}
	var turns []map[string]json.RawMessage
	if json.Unmarshal(root["contents"], &turns) != nil {
		return body, false
	}
	changed := false
	for _, turn := range turns {
		var role string
		if json.Unmarshal(turn["role"], &role) != nil || role != "model" {
			continue
		}
		var parts []map[string]json.RawMessage
		if json.Unmarshal(turn["parts"], &parts) != nil {
			continue
		}
		firstCall, turnChanged := true, false
		for _, part := range parts {
			call := part["functionCall"] != nil || part["function_call"] != nil
			for _, key := range []string{"thoughtSignature", "thought_signature"} {
				if raw, ok := part[key]; ok {
					var sig string
					_ = json.Unmarshal(raw, &sig)
					if call && firstCall && strings.TrimSpace(sig) == geminiDummyThoughtSignature {
						continue
					}
					delete(part, key)
					turnChanged = true
				}
			}
			if call && firstCall {
				if part["thoughtSignature"] == nil && part["thought_signature"] == nil {
					part["thoughtSignature"], _ = json.Marshal(geminiDummyThoughtSignature)
					turnChanged = true
				}
				firstCall = false
			}
		}
		if turnChanged {
			turn["parts"], _ = json.Marshal(parts)
			changed = true
		}
	}
	if !changed {
		return body, false
	}
	root["contents"], _ = json.Marshal(turns)
	out, err := json.Marshal(root)
	if err != nil {
		return body, false
	}
	return out, true
}
