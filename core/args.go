package core

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// schema is the part of JSON Schema that tools here use: an object with plain fields.
type schema struct {
	Properties map[string]struct {
		Type    string   `json:"type"`
		Enum    []string `json:"enum"`
		Pattern string   `json:"pattern"`
	} `json:"properties"`
	Required []string `json:"required"`
}

// argument reads one text out of the arguments of a call.
func argument(args json.RawMessage, name string) string {
	var got map[string]any
	json.Unmarshal(args, &got)
	text, _ := got[name].(string)
	return strings.TrimSpace(text)
}

// set says whether a model set an argument to true.
func set(args json.RawMessage, name string) bool {
	var got map[string]any
	json.Unmarshal(args, &got)
	yes, _ := got[name].(bool)
	return yes
}

// fits checks the arguments of a call. A server may promise that they fit, but not every server does.
func fits(want, args json.RawMessage) error {
	if len(want) == 0 { // the tool doesn't read them
		return nil
	}
	var s schema
	if err := json.Unmarshal(want, &s); err != nil {
		return fmt.Errorf("the tool has a broken schema: %w", err)
	}
	var got map[string]any
	if err := json.Unmarshal(args, &got); err != nil {
		return fmt.Errorf("the arguments are not a JSON object")
	}
	for _, name := range s.Required {
		if _, ok := got[name]; !ok {
			return fmt.Errorf("%q is missing", name)
		}
	}
	for name, value := range got {
		field, ok := s.Properties[name]
		if !ok {
			return fmt.Errorf("there is no argument %q", name)
		}
		text, isText := value.(string)
		number, isNumber := value.(float64)
		_, isBool := value.(bool)
		switch {
		case field.Type == "string" && !isText, field.Type == "boolean" && !isBool, field.Type == "number" && !isNumber,
			field.Type == "integer" && (!isNumber || number != float64(int64(number))):
			return fmt.Errorf("%q must be of type %s", name, field.Type)
		case len(field.Enum) > 0 && !slices.Contains(field.Enum, text):
			return fmt.Errorf("%q must be one of: %s", name, strings.Join(field.Enum, ", "))
		case field.Pattern != "":
			shape, err := regexp.Compile(field.Pattern)
			if err != nil {
				return fmt.Errorf("the tool has a broken pattern: %w", err)
			}
			if !shape.MatchString(text) {
				return fmt.Errorf("%q does not have the right form", name)
			}
		}
	}
	return nil
}
