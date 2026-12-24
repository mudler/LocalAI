package grammars

// a golang port of https://github.com/ggerganov/llama.cpp/pull/1887

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
)

// maxSchemaDepth bounds how deeply visit may recurse into a client-supplied
// schema. A cyclic $ref is caught by refsInProgress, but a deeply nested yet
// acyclic schema (e.g. thousands of nested arrays/objects) could still recurse
// until the goroutine stack is exhausted and crash the whole process. Rejecting
// the request once this depth is exceeded turns that potential crash into an
// ordinary per-request error. The limit is far above any realistic schema.
const (
	maxSchemaDepth       = 256
	maxGrammarRepetition = 2000
)

// schemaBound reads an integer bound such as minLength or maxItems. A value
// that is not a non-negative integer is an error. A value above the
// repetition cap is returned as is; schemaBounds drops it.
func schemaBound(schema map[string]any, key string) (int64, bool, error) {
	raw, ok := schema[key]
	if !ok {
		return 0, false, nil
	}

	invalid := fmt.Errorf("%s must be a non-negative integer", key)
	var value int64
	switch n := raw.(type) {
	case int:
		value = int64(n)
	case int32:
		value = int64(n)
	case int64:
		value = n
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < 0 {
			return 0, false, invalid
		}
		if n > math.MaxInt32 {
			n = math.MaxInt32
		}
		value = int64(n)
	default:
		return 0, false, invalid
	}

	if value < 0 {
		return 0, false, invalid
	}
	return value, true, nil
}

// schemaBounds returns the lower and upper bound of a repetition (-1: no
// upper bound) and whether any bound applies. A bound above
// maxGrammarRepetition cannot be expressed in a grammar the backend accepts,
// so it is dropped: the repetition is unbounded on that side, as it was
// before bounds were honored, instead of failing the whole grammar.
func schemaBounds(schema map[string]any, minKey, maxKey string) (int, int, bool, error) {
	minValue, hasMin, err := schemaBound(schema, minKey)
	if err != nil {
		return 0, 0, false, err
	}
	maxValue, hasMax, err := schemaBound(schema, maxKey)
	if err != nil {
		return 0, 0, false, err
	}
	if hasMin && hasMax && minValue > maxValue {
		return 0, 0, false, fmt.Errorf("%s cannot exceed %s", minKey, maxKey)
	}
	if minValue > maxGrammarRepetition {
		minValue, hasMin = 0, false
	}
	if maxValue > maxGrammarRepetition {
		maxValue, hasMax = 0, false
	}
	if !hasMax {
		maxValue = -1
	}
	return int(minValue), int(maxValue), hasMin || hasMax, nil
}

func buildRepetition(item string, minItems, maxItems int, separator string) string {
	if maxItems == 0 {
		return ""
	}
	if minItems == 0 && maxItems == 1 {
		return item + "?"
	}
	if separator == "" {
		switch {
		case minItems == 0 && maxItems < 0:
			return item + "*"
		case minItems == 1 && maxItems < 0:
			return item + "+"
		case maxItems < 0:
			return fmt.Sprintf("%s{%d,}", item, minItems)
		default:
			return fmt.Sprintf("%s{%d,%d}", item, minItems, maxItems)
		}
	}

	maxTail := maxItems
	if maxTail > 0 {
		maxTail--
	}
	minTail := max(0, minItems-1)
	result := item + " " + buildRepetition("("+separator+" "+item+")", minTail, maxTail, "")
	if minItems == 0 {
		return "(" + result + ")?"
	}
	return result
}

type JSONSchemaConverter struct {
	propOrder map[string]int
	rules     Rules
	// refsInProgress tracks the $ref targets currently on the recursion stack
	// so a self- or mutually-referential schema cannot recurse forever. It is
	// pushed before descending into a referenced schema and popped afterwards,
	// so sibling (non-cyclic) reuse of the same $ref is still allowed.
	refsInProgress map[string]bool
	// depth is the current recursion depth of visit, bounded by maxSchemaDepth
	// to guard against stack exhaustion on deeply nested acyclic schemas.
	depth int
}

// subschema returns the schema object at a oneOf/anyOf alternative or a
// property. JSON Schema also allows boolean schemas (true / false), and a
// client can send any JSON value there; the converters only understand schema
// objects, so anything else is reported as an error for this request instead of
// panicking on the type assertion.
func subschema(v any, where string) (map[string]any, error) {
	if m, ok := v.(map[string]any); ok {
		return m, nil
	}
	if _, ok := v.(bool); ok {
		return nil, fmt.Errorf("unsupported boolean schema at %s: use a schema object", where)
	}
	return nil, fmt.Errorf("invalid schema at %s: expected an object, got %T", where, v)
}

func NewJSONSchemaConverter(propOrder string) *JSONSchemaConverter {
	propOrderSlice := strings.Split(propOrder, ",")
	propOrderMap := make(map[string]int)
	for idx, name := range propOrderSlice {
		propOrderMap[name] = idx
	}

	rules := make(map[string]string)
	rules["space"] = SPACE_RULE

	return &JSONSchemaConverter{
		propOrder:      propOrderMap,
		rules:          rules,
		refsInProgress: make(map[string]bool),
	}
}

func (sc *JSONSchemaConverter) formatLiteral(literal any) (string, error) {
	jLiteral, err := jsonString(literal)
	if err != nil {
		return "", err
	}
	escaped := GRAMMAR_LITERAL_ESCAPE_RE.ReplaceAllStringFunc(jLiteral, func(match string) string {
		return GRAMMAR_LITERAL_ESCAPES[match]
	})
	return fmt.Sprintf(`"%s"`, escaped), nil
}

func (sc *JSONSchemaConverter) addRule(name, rule string) string {
	escName := INVALID_RULE_CHARS_RE.ReplaceAllString(name, "-")
	key := escName
	if existingRule, ok := sc.rules[escName]; ok && existingRule != rule {
		i := 0
		for {
			key = fmt.Sprintf("%s%d", escName, i)
			if _, ok := sc.rules[key]; !ok {
				break
			}
			i++
		}
	}
	sc.rules[key] = rule
	return key
}

func (sc *JSONSchemaConverter) visit(schema map[string]any, name string, rootSchema map[string]any) (string, error) {
	sc.depth++
	defer func() { sc.depth-- }()
	if sc.depth > maxSchemaDepth {
		return "", fmt.Errorf("schema nesting exceeds maximum depth %d while building grammar", maxSchemaDepth)
	}
	st, existType := schema["type"]
	var schemaType string
	var schemaTypes []string
	if existType {
		// Handle both single type strings and arrays of types (e.g., ["string", "null"])
		switch v := st.(type) {
		case string:
			// Single type: "type": "string"
			schemaType = v
			schemaTypes = []string{v}
		case []any:
			// Multiple types: "type": ["string", "null"]
			for _, item := range v {
				if typeStr, ok := item.(string); ok {
					schemaTypes = append(schemaTypes, typeStr)
				}
			}
			// Use the first type as the primary schema type for compatibility
			if len(schemaTypes) > 0 {
				schemaType = schemaTypes[0]
			}
		}
	}
	// A type list whose schema also has properties, items or a length bound
	// is a union: the branches below would build a rule for the first type
	// only, so ["object", "null"] with properties could never be null.
	if len(schemaTypes) > 1 && hasTypedKeyword(schema) && !hasCombinator(schema) {
		unionName := name
		if unionName == "" {
			unionName = "root"
		}
		return sc.visitTypeUnion(schema, schemaTypes, unionName, rootSchema)
	}
	ruleName := name
	if name == "" {
		ruleName = "root"
	}
	_, oneOfExists := schema["oneOf"]
	_, anyOfExists := schema["anyOf"]
	if oneOfExists || anyOfExists {
		var alternatives []string
		oneOfSchemas, oneOfExists := schema["oneOf"].([]any)
		anyOfSchemas, anyOfExists := schema["anyOf"].([]any)

		if oneOfExists {
			for i, altSchema := range oneOfSchemas {
				alt, err := subschema(altSchema, fmt.Sprintf("oneOf[%d]", i))
				if err != nil {
					return "", err
				}
				alternative, err := sc.visit(alt, fmt.Sprintf("%s-%d", ruleName, i), rootSchema)
				if err != nil {
					return "", err
				}
				alternatives = append(alternatives, alternative)
			}
		} else if anyOfExists {
			for i, altSchema := range anyOfSchemas {
				alt, err := subschema(altSchema, fmt.Sprintf("anyOf[%d]", i))
				if err != nil {
					return "", err
				}
				alternative, err := sc.visit(alt, fmt.Sprintf("%s-%d", ruleName, i), rootSchema)
				if err != nil {
					return "", err
				}
				alternatives = append(alternatives, alternative)
			}
		}

		rule := strings.Join(alternatives, " | ")
		return sc.addRule(ruleName, rule), nil
	} else if allOf, exists := schema["allOf"].([]any); exists {
		merged, err := sc.mergeAllOf(schema, allOf, rootSchema)
		if err != nil {
			return "", err
		}
		return sc.visit(merged, name, rootSchema)
	} else if ref, exists := schema["$ref"].(string); exists {
		// A client-supplied schema may contain a cyclic $ref (e.g. a $def that
		// references itself directly or through a chain). Without this guard the
		// recursion below never terminates and exhausts the goroutine stack,
		// crashing the whole process rather than just failing the request.
		if sc.refsInProgress[ref] {
			return "", fmt.Errorf("cyclic $ref detected while building grammar: %s", ref)
		}
		referencedSchema, err := sc.resolveReference(ref, rootSchema)
		if err != nil {
			return "", err
		}
		sc.refsInProgress[ref] = true
		result, err := sc.visit(referencedSchema, name, rootSchema)
		delete(sc.refsInProgress, ref)
		return result, err
	} else if constVal, exists := schema["const"]; exists {
		literal, err := sc.formatLiteral((constVal))
		if err != nil {
			return "", err
		}
		return sc.addRule(ruleName, literal), nil
	} else if enumVals, exists := schema["enum"].([]any); exists {
		var enumRules []string
		for _, enumVal := range enumVals {
			enumRule, err := sc.formatLiteral(enumVal)
			if err != nil {
				return "", err
			}
			enumRules = append(enumRules, enumRule)
		}
		rule := strings.Join(enumRules, " | ")
		return sc.addRule(ruleName, rule), nil
	} else if properties, exists := schema["properties"].(map[string]any); (schemaType == "object" || schemaType == "") && exists {
		propOrder := sc.propOrder
		var propPairs []struct {
			propName   string
			propSchema map[string]any
		}

		for propName, rawPropSchema := range properties {
			propSchema, err := subschema(rawPropSchema, fmt.Sprintf("properties.%s", propName))
			if err != nil {
				return "", err
			}
			propPairs = append(propPairs, struct {
				propName   string
				propSchema map[string]any
			}{propName: propName, propSchema: propSchema})
		}

		slices.SortFunc(propPairs, func(a, b struct {
			propName   string
			propSchema map[string]any
		}) int {
			// Use presence in the order map (not a non-zero sentinel) so that
			// the first listed key — index 0 — is honored. Keys present in
			// properties_order sort by their index and ahead of any key that
			// isn't listed; unlisted keys keep a stable alphabetical order.
			aOrder, aOK := propOrder[a.propName]
			bOrder, bOK := propOrder[b.propName]
			switch {
			case aOK && bOK:
				return cmp.Compare(aOrder, bOrder)
			case aOK:
				return -1
			case bOK:
				return 1
			default:
				return cmp.Compare(a.propName, b.propName)
			}
		})

		var rule strings.Builder
		rule.WriteString(`"{" space`)

		for i, propPair := range propPairs {
			propName := propPair.propName
			propSchema := propPair.propSchema
			propRuleName, err := sc.visit(propSchema, fmt.Sprintf("%s-%s", ruleName, propName), rootSchema)
			if err != nil {
				return "", err
			}
			lPropName, err := sc.formatLiteral(propName)
			if err != nil {
				return "", err
			}
			if i > 0 {
				rule.WriteString(` "," space`)
			}

			rule.WriteString(fmt.Sprintf(` %s space ":" space %s`, lPropName, propRuleName))
		}

		rule.WriteString(` "}" space`)
		return sc.addRule(ruleName, rule.String()), nil
	} else if items, exists := schema["items"].(map[string]any); (schemaType == "array" || schemaType == "") && exists {
		itemRuleName, err := sc.visit(items, fmt.Sprintf("%s-item", ruleName), rootSchema)
		if err != nil {
			return "", err
		}
		minItems, maxItems, _, err := schemaBounds(schema, "minItems", "maxItems")
		if err != nil {
			return "", err
		}
		itemsRule := buildRepetition(itemRuleName, minItems, maxItems, `"," space`)
		rule := `"[" space`
		if itemsRule != "" {
			rule += " " + itemsRule
		}
		rule += ` "]" space`
		return sc.addRule(ruleName, rule), nil
	} else if properties, _ := schema["properties"].(map[string]any); (schemaType == "object" || schemaType == "") && len(properties) == 0 {
		// Handle empty object schema (no properties)
		rule := `"{" space "}" space`
		return sc.addRule(ruleName, rule), nil
	} else {
		if schemaType == "string" {
			minLength, maxLength, bounded, err := schemaBounds(schema, "minLength", "maxLength")
			if err != nil {
				return "", err
			}
			if bounded {
				charRule := sc.addRule("char", PRIMITIVE_RULES["char"])
				rule := `"\"" ` + buildRepetition(charRule, minLength, maxLength, "") + ` "\"" space`
				return sc.addRule(ruleName, rule), nil
			}
		}
		if schemaType == "array" && len(schemaTypes) <= 1 {
			rule, err := sc.anyArrayRule(schema)
			if err != nil {
				return "", err
			}
			return sc.addRule(ruleName, rule), nil
		}
		// Handle primitive types, including multi-type arrays like ["string", "null"]
		if len(schemaTypes) > 1 {
			// Generate a union of multiple primitive types
			var typeRules []string
			for _, t := range schemaTypes {
				if t == "array" {
					rule, err := sc.anyArrayRule(schema)
					if err != nil {
						return "", err
					}
					typeRules = append(typeRules, sc.addRule(ruleName+"-array", rule))
					continue
				}
				primitiveRule, exists := PRIMITIVE_RULES[t]
				if !exists {
					return "", fmt.Errorf("unrecognized type in multi-type schema: %s (schema: %v)", t, schema)
				}
				typeRules = append(typeRules, primitiveRule)
			}
			rule := "(" + strings.Join(typeRules, " | ") + ")"
			return sc.addRule(ruleName, rule), nil
		} else {
			// Single type
			primitiveRule, exists := PRIMITIVE_RULES[schemaType]
			if !exists {
				return "", fmt.Errorf("unrecognized schema: %v (type: %s)", schema, schemaType)
			}
			if ruleName == "root" {
				schemaType = "root"
			}
			return sc.addRule(schemaType, primitiveRule), nil
		}
	}
}

// anyArrayRule returns the rule of an array schema that gives no item schema
// object ("items" left out, or a list of schemas): any JSON value is an item,
// within minItems and maxItems.
func (sc *JSONSchemaConverter) anyArrayRule(schema map[string]any) (string, error) {
	minItems, maxItems, _, err := schemaBounds(schema, "minItems", "maxItems")
	if err != nil {
		return "", err
	}
	value := sc.addAnyValueRules()
	rule := `"[" space`
	if items := buildRepetition(value, minItems, maxItems, `"," space`); items != "" {
		rule += " " + items
	}
	return rule + ` "]" space`, nil
}

// addAnyValueRules adds the rules of a JSON value of any type and returns the
// name of the value rule.
func (sc *JSONSchemaConverter) addAnyValueRules() string {
	str := sc.addRule("string", PRIMITIVE_RULES["string"])
	value := "any-value"
	object := sc.addRule("any-object", fmt.Sprintf(`"{" space (%s ":" space %s ("," space %s ":" space %s)*)? "}" space`, str, value, str, value))
	array := sc.addRule("any-array", fmt.Sprintf(`"[" space (%s ("," space %s)*)? "]" space`, value, value))
	primitives := []string{str}
	for _, t := range []string{"number", "boolean", "null"} {
		primitives = append(primitives, sc.addRule(t, PRIMITIVE_RULES[t]))
	}
	return sc.addRule(value, strings.Join(append([]string{object, array}, primitives...), " | "))
}

// hasTypedKeyword reports whether schema has a keyword that applies to one
// type only and that visit reads for that type.
func hasTypedKeyword(schema map[string]any) bool {
	for _, k := range []string{"properties", "items", "minLength", "maxLength"} {
		if _, ok := schema[k]; ok {
			return true
		}
	}
	return false
}

// hasCombinator reports whether schema is handled by a branch of visit that
// does not look at its type.
func hasCombinator(schema map[string]any) bool {
	for _, k := range []string{"oneOf", "anyOf", "$ref", "const", "enum"} {
		if _, ok := schema[k]; ok {
			return true
		}
	}
	return false
}

// visitTypeUnion builds one rule per listed type from the same schema and
// joins them: each type keeps the keywords that apply to it.
func (sc *JSONSchemaConverter) visitTypeUnion(schema map[string]any, types []string, ruleName string, rootSchema map[string]any) (string, error) {
	alternatives := make([]string, 0, len(types))
	for _, t := range types {
		single := make(map[string]any, len(schema))
		for k, v := range schema {
			single[k] = v
		}
		single["type"] = t
		alt, err := sc.visit(single, fmt.Sprintf("%s-%s", ruleName, t), rootSchema)
		if err != nil {
			return "", err
		}
		alternatives = append(alternatives, alt)
	}
	return sc.addRule(ruleName, "("+strings.Join(alternatives, " | ")+")"), nil
}

// mergeAllOf returns schema with its allOf parts folded in, so visit can
// build one rule for it. Generators wrap a $ref in allOf when the property has
// other keywords such as a description (Pydantic v1 and older v2 releases
// do this for a nested model or enum field), and split a model into parts
// with allOf. The properties of every part are joined; any other
// keyword is taken from the first schema that has it, the outer one first.
func (sc *JSONSchemaConverter) mergeAllOf(schema map[string]any, allOf []any, rootSchema map[string]any) (map[string]any, error) {
	merged := make(map[string]any, len(schema))
	for k, v := range schema {
		if k != "allOf" {
			merged[k] = v
		}
	}
	properties := map[string]any{}
	if outer, ok := schema["properties"].(map[string]any); ok {
		for k, v := range outer {
			properties[k] = v
		}
	}
	for i, rawPart := range allOf {
		part, err := subschema(rawPart, fmt.Sprintf("allOf[%d]", i))
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for {
			ref, ok := part["$ref"].(string)
			if !ok {
				break
			}
			if seen[ref] || sc.refsInProgress[ref] {
				return nil, fmt.Errorf("cyclic $ref detected while building grammar: %s", ref)
			}
			seen[ref] = true
			if part, err = sc.resolveReference(ref, rootSchema); err != nil {
				return nil, err
			}
		}
		for k, v := range part {
			if k == "properties" {
				if props, ok := v.(map[string]any); ok {
					for name, prop := range props {
						if _, exists := properties[name]; !exists {
							properties[name] = prop
						}
					}
				}
				continue
			}
			if _, exists := merged[k]; !exists {
				merged[k] = v
			}
		}
	}
	if len(properties) > 0 {
		merged["properties"] = properties
	}
	return merged, nil
}

func (sc *JSONSchemaConverter) resolveReference(ref string, rootSchema map[string]any) (map[string]any, error) {
	return resolveLocalReference(ref, rootSchema)
}

// resolveLocalReference resolves a "$ref" that points into the same document,
// such as "#/$defs/Item" or "#/definitions/Item". "definitions" is what draft-07
// and older generators emit (Pydantic v1, many OpenAPI-derived tool schemas),
// and the llguidance backend already accepts it, so the GBNF converters follow
// the reference as a JSON Pointer (RFC 6901) instead of only accepting $defs.
func resolveLocalReference(ref string, rootSchema map[string]any) (map[string]any, error) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("invalid reference format: %s", ref)
	}
	var node any = rootSchema
	for _, token := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		// RFC 6901: "~1" is "/" and "~0" is "~", decoded in that order.
		token = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
		parent, ok := node.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("definition not found: %s", ref)
		}
		if node, ok = parent[token]; !ok {
			return nil, fmt.Errorf("definition not found: %s", ref)
		}
	}
	def, ok := node.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("reference %s does not point to a schema object", ref)
	}
	return def, nil
}

func (sc *JSONSchemaConverter) Grammar(schema map[string]any, options ...func(*GrammarOption)) (string, error) {
	sc.addRule("freestring", PRIMITIVE_RULES["freestring"])
	_, err := sc.visit(schema, "", schema)
	if err != nil {
		return "", err
	}
	return sc.rules.ToGrammar(options...), nil
}

func (sc *JSONSchemaConverter) GrammarFromBytes(b []byte, options ...func(*GrammarOption)) (string, error) {
	var schema map[string]any
	err := json.Unmarshal(b, &schema)
	if err != nil {
		return "", err
	}
	return sc.Grammar(schema, options...)
}
