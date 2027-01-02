package browsertools

func objSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		req := make([]any, 0, len(required))
		for _, r := range required {
			req = append(req, r)
		}
		s["required"] = req
	}
	return s
}

func genericOutputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"success":  map[string]any{"type": "boolean"},
			"output":   map[string]any{"type": "string"},
			"error":    map[string]any{"type": "string"},
			"data":     map[string]any{"type": "object"},
			"metadata": map[string]any{"type": "object"},
		},
	}
}

func listTargetsSchema() map[string]any {
	return objSchema(map[string]any{
		"endpoint": map[string]any{"type": "string", "minLength": 1, "description": "Local or remote CDP endpoint (e.g. 9222, http://127.0.0.1:9222, ws://host:port/...)."},
	}, "endpoint")
}

func attachSchema() map[string]any {
	return objSchema(map[string]any{
		"endpoint":      map[string]any{"type": "string", "minLength": 1, "description": "Local or remote CDP endpoint."},
		"target_id":     map[string]any{"type": "string", "description": "Optional target id from browser.list_targets."},
		"daily_profile": map[string]any{"type": "boolean", "description": "Set true when attaching to a user's daily browser profile."},
	}, "endpoint")
}

func launchSchema() map[string]any {
	return objSchema(map[string]any{
		"browser":           map[string]any{"type": "string", "enum": []any{"edge", "chrome", ""}, "description": "Browser binary to launch (auto if omitted)."},
		"executable_path":   map[string]any{"type": "string"},
		"use_daily_profile": map[string]any{"type": "boolean", "description": "Reuse the user's daily browser profile (requires L3 approval)."},
		"profile_dir":       map[string]any{"type": "string"},
		"headless":          map[string]any{"type": "boolean"},
		"url":               map[string]any{"type": "string"},
		"debug_port":        map[string]any{"type": "integer", "minimum": 1, "maximum": 65535},
	})
}

func sessionOnlySchema() map[string]any {
	return objSchema(map[string]any{
		"session_id": map[string]any{"type": "string", "minLength": 1},
	}, "session_id")
}

func snapshotSchema() map[string]any {
	return objSchema(map[string]any{
		"session_id": map[string]any{"type": "string", "minLength": 1},
		"max_nodes":  map[string]any{"type": "integer", "minimum": 1, "maximum": 600},
	}, "session_id")
}

func screenshotSchema() map[string]any {
	return objSchema(map[string]any{
		"session_id": map[string]any{"type": "string", "minLength": 1},
		"full_page":  map[string]any{"type": "boolean"},
	}, "session_id")
}

func navigateSchema() map[string]any {
	return objSchema(map[string]any{
		"session_id": map[string]any{"type": "string", "minLength": 1},
		"url":        map[string]any{"type": "string", "minLength": 1},
	}, "session_id", "url")
}

func clickSchema() map[string]any {
	return objSchema(map[string]any{
		"session_id": map[string]any{"type": "string", "minLength": 1},
		"ref":        map[string]any{"type": "string", "minLength": 1, "description": "Short element ref returned by browser.snapshot (e.g. r3)."},
	}, "session_id", "ref")
}

func typeTextSchema() map[string]any {
	return objSchema(map[string]any{
		"session_id": map[string]any{"type": "string", "minLength": 1},
		"ref":        map[string]any{"type": "string", "minLength": 1},
		"text":       map[string]any{"type": "string", "minLength": 1},
	}, "session_id", "ref", "text")
}

func scrollSchema() map[string]any {
	return objSchema(map[string]any{
		"session_id": map[string]any{"type": "string", "minLength": 1},
		"delta_y":    map[string]any{"type": "integer"},
	}, "session_id", "delta_y")
}

func keyPressSchema() map[string]any {
	return objSchema(map[string]any{
		"session_id": map[string]any{"type": "string", "minLength": 1},
		"key":        map[string]any{"type": "string", "minLength": 1},
	}, "session_id", "key")
}

func limitSchema() map[string]any {
	return objSchema(map[string]any{
		"session_id": map[string]any{"type": "string", "minLength": 1},
		"limit":      map[string]any{"type": "integer", "minimum": 1, "maximum": 200},
	}, "session_id")
}

func evaluateSchema() map[string]any {
	return objSchema(map[string]any{
		"session_id":    map[string]any{"type": "string", "minLength": 1},
		"expression":    map[string]any{"type": "string", "minLength": 1},
		"await_promise": map[string]any{"type": "boolean"},
	}, "session_id", "expression")
}
