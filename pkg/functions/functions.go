package functions

import (
	"encoding/json"

	"github.com/mudler/LocalAI/pkg/jsonorder"
	"github.com/mudler/xlog"
)

const (
	defaultFunctionNameKey      = "name"
	defaultFunctionArgumentsKey = "arguments"
)

type Function struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Strict      bool           `json:"strict,omitempty"`
	Parameters  map[string]any `json:"parameters"`
	// ParameterOrder is the JSON the parameters were decoded from. Only its
	// key order is used (see jsonorder), so changes to Parameters are kept.
	ParameterOrder json.RawMessage `json:"-"`
}

func (f *Function) UnmarshalJSON(data []byte) error {
	type plain Function
	if err := json.Unmarshal(data, (*plain)(f)); err != nil {
		return err
	}
	var raw struct {
		Parameters json.RawMessage `json:"parameters"`
	}
	err := json.Unmarshal(data, &raw)
	f.ParameterOrder = raw.Parameters
	return err
}

func (f Function) MarshalJSON() ([]byte, error) {
	type plain Function
	parameters, err := jsonorder.Marshal(f.Parameters, f.ParameterOrder)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		plain
		Parameters json.RawMessage `json:"parameters"`
	}{plain(f), parameters})
}

type Functions []Function

type FunctionName struct {
	Const string `json:"const"`
}

type Argument struct {
	Type       string         `json:"type"`
	Properties map[string]any `json:"properties"`
}

type Tool struct {
	Type     string   `json:"type"`
	Function Function `json:"function,omitempty"`
}
type Tools []Tool

// ToJSONStructure converts a list of functions to a JSON structure that can be parsed to a grammar
// This allows the LLM to return a response of the type: { "name": "function_name", "arguments": { "arg1": "value1", "arg2": "value2" } }
func (f Functions) ToJSONStructure(name, args string) JSONFunctionStructure {
	nameKey := defaultFunctionNameKey
	argsKey := defaultFunctionArgumentsKey
	if name != "" {
		nameKey = name
	}
	if args != "" {
		argsKey = args
	}
	js := JSONFunctionStructure{}
	for _, function := range f {
		//	t := function.Parameters["type"]
		//tt := t.(string)

		properties := function.Parameters["properties"]
		defs := function.Parameters["$defs"]
		dat, _ := json.Marshal(properties)
		dat2, _ := json.Marshal(defs)
		prop := map[string]any{}
		defsD := map[string]any{}

		err := json.Unmarshal(dat, &prop)
		if err != nil {
			xlog.Error("error unmarshalling dat", "error", err)
		}
		err = json.Unmarshal(dat2, &defsD)
		if err != nil {
			xlog.Error("error unmarshalling dat2", "error", err)
		}
		// Each function may bring its own $defs. Keep all of them, the first
		// definition of a name winning, so a $ref in any function resolves.
		for k, v := range defsD {
			if js.Defs == nil {
				js.Defs = map[string]any{}
			}
			if _, exists := js.Defs[k]; !exists {
				js.Defs[k] = v
			}
		}

		property := map[string]any{}
		property[nameKey] = FunctionName{Const: function.Name}
		property[argsKey] = Argument{
			Type:       "object",
			Properties: prop,
		}
		js.OneOf = append(js.OneOf, Item{
			Type:       "object",
			Properties: property,
		})
		/*
			js.AnyOf = append(js.OneOf, Item{
				Type:       "object",
				Properties: property,
			})
		*/
	}
	return js
}

// ToJSONStructure converts functions using the configured property keys.
func (c FunctionsConfig) ToJSONStructure(functions Functions) JSONFunctionStructure {
	return functions.ToJSONStructure(c.FunctionNameKey, c.FunctionArgumentsKey)
}

// Select returns a list of functions containing the function with the given name
func (f Functions) Select(name string) Functions {
	var funcs Functions

	for _, f := range f {
		if f.Name == name {
			funcs = []Function{f}
			break
		}
	}

	return funcs
}
