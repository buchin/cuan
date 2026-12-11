package extensions

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ConfigFieldType is the host-renderable type of one configuration field.
type ConfigFieldType string

const (
	ConfigText     ConfigFieldType = "text"
	ConfigTextList ConfigFieldType = "text_list"
	ConfigBool     ConfigFieldType = "bool"
	ConfigNumber   ConfigFieldType = "number"
	// ConfigSecret is a sensitive string (for example a session cookie or API
	// token). The host renders it masked, encrypts it at rest and never returns
	// the stored value to API/UI clients. Env optionally names the subprocess
	// environment variable the decrypted value is injected into for stdio
	// extensions; the name is defined by the extension, never by the host.
	ConfigSecret ConfigFieldType = "secret"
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
	// Env names the stdio subprocess environment variable that receives a
	// decrypted secret value. Only used for ConfigSecret fields.
	Env string `json:"env,omitempty"`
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
	case ConfigSecret:
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return fmt.Errorf("config field %q must be a secret string", field.Key)
		}
		if field.Env != "" && !isValidEnvName(field.Env) {
			return fmt.Errorf("config field %q has invalid env name %q", field.Key, field.Env)
		}
	default:
		return fmt.Errorf("config field %q has unsupported type %q", field.Key, field.Type)
	}
	return nil
}

func isValidEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z':
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// SecretFields returns the secret-typed fields declared in fields.
func SecretFields(fields []ConfigField) []ConfigField {
	var out []ConfigField
	for _, field := range fields {
		if field.Type == ConfigSecret {
			out = append(out, field)
		}
	}
	return out
}

// BuildSecretEnv maps decrypted secret config values to the stdio subprocess
// environment variables named by each field's Env attribute. The env names come
// from the extension definition; non-secret fields and secrets without an Env
// name are not included. The input must be the decrypted, plaintext config.
func BuildSecretEnv(fields []ConfigField, config json.RawMessage) (map[string]string, error) {
	env := map[string]string{}
	secrets := SecretFields(fields)
	if len(secrets) == 0 || len(config) == 0 {
		return env, nil
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(config, &values); err != nil {
		return nil, err
	}
	for _, field := range secrets {
		name := strings.TrimSpace(field.Env)
		if name == "" {
			continue
		}
		raw, ok := values[field.Key]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			continue
		}
		if value = strings.TrimSpace(value); value != "" {
			env[name] = value
		}
	}
	return env, nil
}

// ConfigSecretMask is the non-sensitive placeholder returned to API/UI clients
// in place of a stored or submitted secret value.
const ConfigSecretMask = "********"

// MaskConfig returns a copy of config with every declared secret field value
// replaced by a non-sensitive mask, so neither plaintext nor ciphertext leaves
// the host. Configurations without secret fields are returned unchanged.
func MaskConfig(fields []ConfigField, config json.RawMessage) json.RawMessage {
	secrets := SecretFields(fields)
	if len(secrets) == 0 || len(config) == 0 {
		return config
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(config, &values); err != nil {
		return config
	}
	mask, _ := json.Marshal(ConfigSecretMask)
	changed := false
	for _, field := range secrets {
		if _, ok := values[field.Key]; !ok {
			continue
		}
		values[field.Key] = append(json.RawMessage{}, mask...)
		changed = true
	}
	if !changed {
		return config
	}
	out, err := json.Marshal(values)
	if err != nil {
		return config
	}
	return out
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
