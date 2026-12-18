package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// PrefixHash returns the SHA-256 hex digest of the locked prompt prefix: the
// model, the system prompt and the ordered tool definitions.
//
// Providers cache that prefix and reuse it for every later turn, as long as it
// stays byte identical. A run therefore locks the prefix when the session opens
// and re-hashes it before every request, so an unexpected change is counted as
// prompt prefix drift instead of silently invalidating the cache.
func PrefixHash(model, system string, tools []llm.ToolDef) string {
	digest := sha256.New()
	writeField := func(label, value string) {
		fmt.Fprintf(digest, "%s:%d:", label, len(value))
		_, _ = digest.Write([]byte(value))
		_, _ = digest.Write([]byte("\n"))
	}
	writeField("model", model)
	writeField("system", system)
	// Tools are hashed in name order, so the digest only depends on the tool
	// set and not on the order in which a provider adapter serialises it.
	ordered := make([]llm.ToolDef, len(tools))
	copy(ordered, tools)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Name < ordered[j].Name })
	for _, tool := range ordered {
		writeField("tool.name", tool.Name)
		writeField("tool.description", tool.Description)
		writeField("tool.parameters", canonicalJSON(tool.Parameters))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// canonicalJSON renders a JSON document with a stable member order so equal
// tool schemas always hash the same. Invalid or empty input is hashed verbatim.
func canonicalJSON(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ""
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return trimmed
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		return trimmed
	}
	return string(encoded)
}
