package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/crypto"
	sdk "github.com/buchin/cuan/pkg/extensions"
)

// extensionSecretEnvelopePrefix marks a secret field value encrypted at rest.
// The versioned prefix keeps the stored value a JSON string and lets the host
// distinguish encrypted secrets from legacy plaintext without a migration.
const extensionSecretEnvelopePrefix = "enc:v1:"

// extensionConfigFields returns the registered manifest config fields for an
// extension, or nil when the extension is not registered.
func (s *Server) extensionConfigFields(extensionID string) []sdk.ConfigField {
	if s == nil || s.extensions == nil {
		return nil
	}
	for _, status := range s.extensions.List() {
		if status.Manifest.ID == extensionID {
			return status.Manifest.Config
		}
	}
	return nil
}

// encryptExtensionConfig returns a copy of raw where every non-empty secret
// field value is encrypted with the server master secret. Non-secret fields and
// configs without an actual secret value are returned unchanged. The master
// secret is only resolved when a secret value is present.
func (s *Server) encryptExtensionConfig(fields []sdk.ConfigField, raw json.RawMessage) (json.RawMessage, error) {
	secrets := sdk.SecretFields(fields)
	if len(secrets) == 0 || len(raw) == 0 {
		return raw, nil
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	masterSecret := ""
	changed := false
	for _, field := range secrets {
		rv, ok := values[field.Key]
		if !ok {
			continue
		}
		var plain string
		if err := json.Unmarshal(rv, &plain); err != nil || plain == "" {
			continue
		}
		if masterSecret == "" {
			secret, err := s.remoteMCPSecret()
			if err != nil {
				return nil, err
			}
			masterSecret = secret
		}
		ciphertext, err := crypto.EncryptStringAES256GCM(plain, masterSecret)
		if err != nil {
			return nil, fmt.Errorf("encrypt extension field %q: %w", field.Key, err)
		}
		encoded, err := json.Marshal(extensionSecretEnvelopePrefix + ciphertext)
		if err != nil {
			return nil, err
		}
		values[field.Key] = encoded
		changed = true
	}
	if !changed {
		return raw, nil
	}
	out, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// decryptExtensionConfig reverses encryptExtensionConfig for runtime use.
// Values without the encrypted envelope are left untouched so legacy configs
// load without migration. It returns an error only when an encrypted value
// cannot be decrypted (missing/wrong master secret or corrupt data); callers
// must not Apply ciphertext as runtime config in that case.
func (s *Server) decryptExtensionConfig(fields []sdk.ConfigField, raw json.RawMessage) (json.RawMessage, error) {
	secrets := sdk.SecretFields(fields)
	if len(secrets) == 0 || len(raw) == 0 {
		return raw, nil
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	masterSecret := ""
	changed := false
	for _, field := range secrets {
		rv, ok := values[field.Key]
		if !ok {
			continue
		}
		var stored string
		if err := json.Unmarshal(rv, &stored); err != nil {
			continue
		}
		if !strings.HasPrefix(stored, extensionSecretEnvelopePrefix) {
			continue
		}
		if masterSecret == "" {
			secret, err := s.remoteMCPSecret()
			if err != nil {
				return nil, err
			}
			masterSecret = secret
		}
		plain, err := crypto.DecryptStringAES256GCM(strings.TrimPrefix(stored, extensionSecretEnvelopePrefix), masterSecret)
		if err != nil {
			return nil, fmt.Errorf("decrypt extension field %q: %w", field.Key, err)
		}
		encoded, err := json.Marshal(plain)
		if err != nil {
			return nil, err
		}
		values[field.Key] = encoded
		changed = true
	}
	if !changed {
		return raw, nil
	}
	out, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ExtensionStdioEnv is the production host bridge that maps an extension's
// persisted, encrypted secret config to the environment of a stdio MCP
// subprocess. It loads the installation-wide extension state, decrypts the
// secret fields and maps them to the env names declared by the extension via
// BuildSecretEnv. The returned map is passed only to the child process
// environment (and the existing encrypted connector store); it is never
// logged, written to argv or files, or returned by an API. Extensions without
// secret fields, saved state or a decryptable config return an empty map (or
// an error for a genuinely undecryptable stored secret) so generic connectors
// and legacy configs are unaffected.
func (s *Server) ExtensionStdioEnv(ctx context.Context, extensionID string) (map[string]string, error) {
	extensionID = strings.TrimSpace(extensionID)
	empty := map[string]string{}
	if extensionID == "" || s == nil || s.extensionStateRepo == nil || s.extensions == nil {
		return empty, nil
	}
	fields := s.extensionConfigFields(extensionID)
	if len(sdk.SecretFields(fields)) == 0 {
		return empty, nil
	}
	state, err := s.extensionStateRepo.GetExtensionState(ctx, extensionID, "")
	if err != nil {
		if errors.Is(err, cuanDB.ErrExtensionStateNotFound) {
			return empty, nil
		}
		return nil, err
	}
	if state == nil || len(state.Config) == 0 {
		return empty, nil
	}
	decrypted, err := s.decryptExtensionConfig(fields, state.Config)
	if err != nil {
		return nil, err
	}
	return sdk.BuildSecretEnv(fields, decrypted)
}
