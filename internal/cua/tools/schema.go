package tools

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

func listWindowsSchema() map[string]any {
	return objSchema(map[string]any{
		"process_name": map[string]any{"type": "string", "description": "Optional process name substring filter (e.g. notepad)."},
		"title":        map[string]any{"type": "string", "description": "Optional window title substring filter."},
		"limit":        map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Maximum number of windows to return."},
	})
}

func inspectTreeSchema() map[string]any {
	return objSchema(map[string]any{
		"hwnd":      map[string]any{"type": "integer", "minimum": 1, "description": "Target window handle from computer.list_windows."},
		"max_depth": map[string]any{"type": "integer", "minimum": 1, "maximum": 12, "description": "Maximum UIA tree depth (default 5)."},
		"max_nodes": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": "Maximum UIA nodes to collect (default 250)."},
	}, "hwnd")
}

func screenshotSchema() map[string]any {
	return objSchema(map[string]any{
		"scope": map[string]any{"type": "string", "enum": []any{"window", "region", "screen"}, "description": "Capture scope (default window when hwnd is provided)."},
		"hwnd":  map[string]any{"type": "integer", "minimum": 1, "description": "Target window handle for window capture."},
		"region": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"x":      map[string]any{"type": "integer"},
				"y":      map[string]any{"type": "integer"},
				"width":  map[string]any{"type": "integer", "minimum": 1},
				"height": map[string]any{"type": "integer", "minimum": 1},
			},
			"required":             []any{"x", "y", "width", "height"},
			"additionalProperties": false,
		},
	})
}

func elementActionSchema() map[string]any {
	return objSchema(map[string]any{
		"hwnd":       map[string]any{"type": "integer", "minimum": 1, "description": "Target window handle."},
		"element_id": map[string]any{"type": "string", "minLength": 1, "description": "Control element_id returned by computer.inspect_tree (e.g. e12)."},
		"action":     map[string]any{"type": "string", "enum": []any{"invoke", "set_value", "toggle", "scroll"}, "description": "UI Automation action to invoke."},
		"value":      map[string]any{"type": "string", "description": "Text value for set_value action."},
		"delta_y":    map[string]any{"type": "integer", "description": "Scroll delta for scroll action."},
	}, "hwnd", "element_id", "action")
}

func clickSchema() map[string]any {
	return objSchema(map[string]any{
		"hwnd":       map[string]any{"type": "integer", "minimum": 1, "description": "Target window handle."},
		"x":          map[string]any{"type": "number", "description": "X coordinate (0..1 when normalized=true, else window-relative pixels)."},
		"y":          map[string]any{"type": "number", "description": "Y coordinate (0..1 when normalized=true, else window-relative pixels)."},
		"normalized": map[string]any{"type": "boolean", "description": "Treat x,y as normalized coordinates in [0,1]."},
		"button":     map[string]any{"type": "string", "enum": []any{"left", "right", "double"}, "description": "Mouse button action (default left)."},
		"background": map[string]any{"type": "boolean", "description": "Attempt non-focus-stealing background message first."},
	}, "hwnd", "x", "y")
}

func typeTextSchema() map[string]any {
	return objSchema(map[string]any{
		"hwnd":       map[string]any{"type": "integer", "minimum": 1, "description": "Target window handle."},
		"text":       map[string]any{"type": "string", "minLength": 1, "description": "Text to type into the target window."},
		"background": map[string]any{"type": "boolean", "description": "Attempt background WM_CHAR input without stealing focus."},
	}, "hwnd", "text")
}

func keyComboSchema() map[string]any {
	return objSchema(map[string]any{
		"hwnd": map[string]any{"type": "integer", "minimum": 1, "description": "Target window handle."},
		"keys": map[string]any{
			"type":     "array",
			"minItems": 1,
			"maxItems": 4,
			"items":    map[string]any{"type": "string", "minLength": 1},
		},
		"background": map[string]any{"type": "boolean"},
	}, "hwnd", "keys")
}

func scrollSchema() map[string]any {
	return objSchema(map[string]any{
		"hwnd":       map[string]any{"type": "integer", "minimum": 1},
		"x":          map[string]any{"type": "number"},
		"y":          map[string]any{"type": "number"},
		"normalized": map[string]any{"type": "boolean"},
		"delta_y":    map[string]any{"type": "integer"},
		"background": map[string]any{"type": "boolean"},
	}, "hwnd", "delta_y")
}

func activateWindowSchema() map[string]any {
	return objSchema(map[string]any{
		"hwnd": map[string]any{"type": "integer", "minimum": 1, "description": "Target window handle to bring to foreground."},
	}, "hwnd")
}
