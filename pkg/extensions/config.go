package extensions

import (
	"encoding/json"
	"errors"
	"fmt"
)

// ConfigFieldType is the host-renderable type of one configuration field.
type ConfigFieldType string

const (
	ConfigText     ConfigFieldType = "text"
	ConfigTextList ConfigFieldType = "text_list"
	ConfigBool     ConfigFieldType = "bool"
	ConfigNumber   ConfigFieldType = "number"
)

// ConfigField declares one typed configuration field. Manifest.Config is the
// extension's schema; the host renders it and the plugin validates it with
// DecodeConfig. Options restricts an accepted value when non-empty.
type ConfigField struct {
	Key      string          `json:"key"`
	Label    string          `json:"label"`
	Type     ConfigFieldType `json:"type"`
	Required bool            `json:"required,omitempty"`
	Options  []string        `json:"options,omitempty"`
	Default  any             `json:"default,omitempty"`
}

// ValidateConfig checks a raw config object against the declared schema. It
// rejects undeclared fields, missing required fields, wrong types and values
// outside Options; it never mutates host state.
func ValidateConfig(fields []ConfigField, raw json.RawMessage) error {
	if len(raw) == 0 {
		for _, field := range fields {
			if field.Required {
				return fmt.Errorf("missing required config field %q", field.Key)
			}
		}
		return nil
	}
	values := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &values); err != nil {
		return fmt.Errorf("config must be a JSON object: %w", err)
	}
	declared := map[string]ConfigField{}
	for _, field := range fields {
		if field.Key == "" || declared[field.Key].Key != "" {
			return errors.New("invalid or duplicate config field")
		}
		declared[field.Key] = field
	}
	for key := range values {
		if _, ok := declared[key]; !ok {
			return fmt.Errorf("unknown config field %q", key)
		}
	}
	for _, field := range fields {
		value, ok := values[field.Key]
		if !ok {
			if field.Required {
				return fmt.Errorf("missing required config field %q", field.Key)
			}
			continue
		}
		if err := validateField(field, value); err != nil {
			return err
		}
	}
	return nil
}

// DecodeConfig validates raw against the declared schema and decodes it into
// the plugin's typed config. Unknown fields are rejected.
func DecodeConfig[T any](fields []ConfigField, raw json.RawMessage) (T, error) {
	var out T
	if err := ValidateConfig(fields, raw); err != nil {
		return out, err
	}
	if len(raw) == 0 {
		return out, nil
	}
	if err := decodeStrict(raw, &out); err != nil {
		return out, fmt.Errorf("invalid config: %w", err)
	}
	return out, nil
}

func validateField(field ConfigField, raw json.RawMessage) error {
	switch field.Type {
	case ConfigText:
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return fmt.Errorf("config field %q must be text", field.Key)
		}
		if !allowed(field.Options, value) {
			return fmt.Errorf("config field %q has unsupported value %q", field.Key, value)
		}
	case ConfigTextList:
		var value []string
		if err := json.Unmarshal(raw, &value); err != nil {
			return fmt.Errorf("config field %q must be a text list", field.Key)
		}
		for _, item := range value {
			if !allowed(field.Options, item) {
				return fmt.Errorf("config field %q has unsupported value %q", field.Key, item)
			}
		}
	case ConfigBool:
		var value bool
		if err := json.Unmarshal(raw, &value); err != nil {
			return fmt.Errorf("config field %q must be a boolean", field.Key)
		}
	case ConfigNumber:
		var value float64
		if err := json.Unmarshal(raw, &value); err != nil {
			return fmt.Errorf("config field %q must be a number", field.Key)
		}
	default:
		return fmt.Errorf("config field %q has unsupported type %q", field.Key, field.Type)
	}
	return nil
}

func allowed(options []string, value string) bool {
	if len(options) == 0 {
		return true
	}
	for _, option := range options {
		if option == value {
			return true
		}
	}
	return false
}
