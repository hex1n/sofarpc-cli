package mcp

func invokeInputSchema() map[string]any {
	return objectSchema(map[string]any{
		"cwd":                  stringSchema("Optional current working directory used to resolve project-relative paths."),
		"project":              stringSchema("Optional project root. When set, project-scoped target config and contract information are loaded for this root."),
		"service":              stringSchema("Fully-qualified Java facade interface name."),
		"method":               stringSchema("Java method name."),
		"types":                stringArraySchema("Optional Java parameter type list used to disambiguate overloads."),
		"args":                 argsArraySchema(),
		"version":              stringSchema("Optional SOFARPC service version."),
		"targetAppName":        stringSchema("Optional target app name hint."),
		"invocationProperties": invocationPropertiesSchema("Gateway-carried SOFARPC request baggage. Each key declares exactly one of value, env, or unset."),
		"profile":              stringSchema("Select a Target Profile for this call. Outranks the session profile and the project's defaultProfile; empty falls back to them. A named-but-undefined profile is a hard error."),
		"directUrl":            stringSchema("Optional direct BOLT URL, for example bolt://host:12200."),
		"timeoutMs":            integerSchema("Optional invoke timeout in milliseconds."),
		"dryRun":               booleanSchema("When true, return the resolved plan and local execution checks without contacting the target."),
		"trusted":              booleanSchema("When true, force trusted mode and require service, method, types, and args from the caller."),
		"contractMode":         stringSchema("Contract behavior: auto (default), strict, or trusted."),
		"sessionId":            stringSchema("Optional session id used for project/session-scoped contract loading and plan capture."),
		"view":                 resultViewSchema(),
	})
}

func resultViewSchema() map[string]any {
	return map[string]any{
		"type":        "string",
		"enum":        []string{"compact", "full"},
		"description": "Report of a successful executed call. compact (default): ok, target, profile, traceId, planId, and the result as plain JSON without Java type names (BigDecimal, BigInteger and longs beyond the JavaScript safe range as decimal strings). full: the plan, all diagnostics, and the result with every Java object as {type, fields, fieldNames}. Failures and dry runs always report in full.",
	}
}

func replayInputSchema() map[string]any {
	return objectSchema(map[string]any{
		"cwd":       stringSchema("Optional current working directory used as replay safety context when payload is supplied."),
		"project":   stringSchema("Optional project root used as replay safety context when payload is supplied."),
		"sessionId": stringSchema("Replay this session's captured plan, or when payload is supplied, use this session as project/safety context."),
		"planId":    stringSchema("Replay a specific plan from this session's captured history instead of the most recent one. Requires sessionId; planIds are returned by sofarpc_invoke's sessionPlanCapture diagnostics and the session resource."),
		"payload":   objectPropertySchema("Plan payload returned by sofarpc_invoke dryRun. May be combined with sessionId, cwd, or project for safety context."),
		"dryRun":    booleanSchema("When true, validate and summarize the replay plan without executing it."),
		"view":      resultViewSchema(),
	})
}

func invokeOutputSchema() map[string]any {
	return objectSchema(map[string]any{
		"ok":          booleanSchema("True when the invocation or dry-run plan was produced successfully."),
		"plan":        objectPropertySchema("Resolved invocation plan, present for dry-runs, failed execution attempts that reached planning, and successes in the full view."),
		"preflight":   preflightOutputSchema(),
		"target":      stringSchema("Compact view: the resolved target address of the executed plan."),
		"profile":     stringSchema("Compact view: the Target Profile the plan was built under."),
		"traceId":     stringSchema("Compact view: the SOFATracer trace ID sent with the request."),
		"planId":      stringSchema("Compact view: the session plan handle sofarpc_replay accepts."),
		"result":      anyPropertySchema("Result returned by the target service: plain JSON in the compact view, Java objects as {type, fields, fieldNames} in the full view."),
		"diagnostics": objectPropertySchema("Execution policy, capture, and transport diagnostics. Absent from a compact success."),
		"error":       objectPropertySchema("Structured error details when invocation planning or execution fails."),
	})
}

func replayOutputSchema() map[string]any {
	return objectSchema(map[string]any{
		"ok":          booleanSchema("True when the replay dry-run or execution completed successfully."),
		"source":      stringSchema("Where the replay plan came from: session or payload. Absent from a compact success."),
		"plan":        objectPropertySchema("Replayable invocation plan. Absent from a compact success."),
		"preflight":   preflightOutputSchema(),
		"target":      stringSchema("Compact view: the resolved target address of the executed plan."),
		"profile":     stringSchema("Compact view: the Target Profile the plan was built under."),
		"traceId":     stringSchema("Compact view: the SOFATracer trace ID sent with the request."),
		"result":      anyPropertySchema("Result returned by the target service: plain JSON in the compact view, Java objects as {type, fields, fieldNames} in the full view."),
		"diagnostics": objectPropertySchema("Execution policy and transport diagnostics. Absent from a compact success."),
		"error":       objectPropertySchema("Structured error details when replay planning or execution fails."),
	})
}

func preflightOutputSchema() map[string]any {
	return objectSchema(map[string]any{
		"ready":          booleanSchema("The local policy, plan, and target address checks passed. Does not test TCP reachability, resolve baggage env values, or encode the wire request."),
		"policyError":    objectPropertySchema("Local execution policy rejected the plan."),
		"executionError": objectPropertySchema("Local plan or direct transport check failed."),
	})
}

func initProjectInputSchema() map[string]any {
	return objectSchema(map[string]any{
		"cwd":              stringSchema("Optional current working directory used to resolve the project root. When omitted with project/sessionId, init_project attempts safe Java project auto-discovery."),
		"project":          stringSchema("Optional project root to initialize. Preferred for write operations when the caller already knows the workspace root."),
		"sessionId":        stringSchema("Optional session id whose project root should be initialized."),
		"config":           stringSchema("Project config file to write: local (default) or shared."),
		"force":            booleanSchema("When true, overwrite an existing .sofarpc config file."),
		"dryRun":           booleanSchema("When true, preview the config and gitignore changes without writing files."),
		"profile":          stringSchema("When set, write the target/wire fields into profiles[name], merged into the existing file (replacing only that profile key) rather than the base settings. Force is needed only to overwrite an existing same-named profile."),
		"setDefault":       booleanSchema("When true with profile set, also record defaultProfile=profile in this file so calls that select no profile use it."),
		"directUrl":        stringSchema("Optional direct BOLT URL to persist, for example bolt://host:12200."),
		"protocol":         stringSchema("Optional wire protocol to persist."),
		"serialization":    stringSchema("Optional wire serialization to persist."),
		"uniqueId":         stringSchema("Optional SOFA service uniqueId to persist."),
		"timeoutMs":        integerSchema("Optional request timeout in milliseconds."),
		"connectTimeoutMs": integerSchema("Optional connect timeout in milliseconds."),
	})
}

func objectSchema(properties map[string]any) map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": properties,
	}
}

func stringSchema(description string) map[string]any {
	return map[string]any{
		"type":        "string",
		"description": description,
	}
}

func integerSchema(description string) map[string]any {
	return map[string]any{
		"type":        "integer",
		"description": description,
	}
}

func booleanSchema(description string) map[string]any {
	return map[string]any{
		"type":        "boolean",
		"description": description,
	}
}

func stringArraySchema(description string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": description,
		"items": map[string]any{
			"type": "string",
		},
	}
}

func argsArraySchema() map[string]any {
	return map[string]any{
		"type":        "array",
		"description": "Argument vector. Provide one item per Java method parameter; single-parameter methods still use a one-item array.",
		"items": map[string]any{
			"description": "Any JSON value accepted by the target Java parameter.",
		},
	}
}

func objectPropertySchema(description string) map[string]any {
	return map[string]any{
		"type":        "object",
		"description": description,
	}
}

func anyPropertySchema(description string) map[string]any {
	return map[string]any{
		"description": description,
	}
}

func invocationPropertiesSchema(description string) map[string]any {
	return map[string]any{
		"type":        "object",
		"description": description,
		"additionalProperties": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"value": stringSchema("Literal string property value. Empty string is a valid explicit value."),
				"env":   stringSchema("Environment variable name resolved only for real invoke or replay."),
				"unset": booleanSchema("When true, masks a lower-priority project default for this key."),
			},
		},
	}
}
