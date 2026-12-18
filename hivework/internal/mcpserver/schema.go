package mcpserver

// The JSON schema helpers below keep the tool input schemas declarative and
// consistent: every tool describes its object arguments, their types and
// whether they are required.

// objectSchema builds an object schema from its properties and required keys.
func objectSchema(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

// stringProperty describes a free-form string argument.
func stringProperty(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

// enumProperty describes a string argument restricted to values.
func enumProperty(description string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": description, "enum": values}
}

// integerProperty describes an integer argument.
func integerProperty(description string) map[string]any {
	return map[string]any{"type": "integer", "description": description}
}

// numberProperty describes a floating point argument.
func numberProperty(description string) map[string]any {
	return map[string]any{"type": "number", "description": description}
}

// booleanProperty describes a boolean argument.
func booleanProperty(description string) map[string]any {
	return map[string]any{"type": "boolean", "description": description}
}

// stringArrayProperty describes an array of strings.
func stringArrayProperty(description string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": description,
		"items":       map[string]any{"type": "string"},
	}
}

// integerArrayProperty describes an array of integers.
func integerArrayProperty(description string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": description,
		"items":       map[string]any{"type": "integer"},
	}
}

// numberArrayProperty describes an array of numbers, such as an embedding.
func numberArrayProperty(description string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": description,
		"items":       map[string]any{"type": "number"},
	}
}

// objectProperty describes a nested object argument.
func objectProperty(description string, properties map[string]any) map[string]any {
	return map[string]any{
		"type":        "object",
		"description": description,
		"properties":  properties,
	}
}

// evidenceArrayProperty describes the shared evidence input array.
func evidenceArrayProperty(description string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": description,
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":       stringProperty("Evidence kind, for example note, review or test."),
				"actor":      stringProperty("Identity that produced the evidence."),
				"actorModel": stringProperty("Model that produced the evidence."),
				"summary":    stringProperty("One line summary."),
				"command":    stringProperty("Command that produced the evidence."),
				"output":     stringProperty("Captured output."),
				"outputPath": stringProperty("Path of the captured output."),
				"exitCode":   integerProperty("Exit code of the command."),
				"details":    objectProperty("Structured details.", map[string]any{}),
			},
			"required": []string{"kind"},
		},
	}
}
