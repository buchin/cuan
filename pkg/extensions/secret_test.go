package extensions

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSecretFieldValidation(t *testing.T) {
	fields := []ConfigField{{Key: "sid", Label: "Cookie", Type: ConfigSecret, Required: true, Env: "SUBSTACK_SID"}}

	if err := ValidateConfig(fields, json.RawMessage(`{"sid":"session-cookie"}`)); err != nil {
		t.Fatalf("valid secret config rejected: %v", err)
	}
	if err := ValidateConfig(fields, json.RawMessage(`{"sid":12345}`)); err == nil {
		t.Fatal("non-string secret value accepted")
	}
	if err := ValidateConfig(fields, json.RawMessage(`{}`)); err == nil {
		t.Fatal("missing required secret accepted")
	}
	if err := ValidateConfig(fields, json.RawMessage(`{"sid":"x","unknown":1}`)); err == nil {
		t.Fatal("unknown field accepted alongside secret")
	}

	invalidEnv := []ConfigField{{Key: "sid", Type: ConfigSecret, Env: "BAD-NAME"}}
	if err := ValidateConfig(invalidEnv, json.RawMessage(`{"sid":"x"}`)); err == nil {
		t.Fatal("invalid env var name accepted")
	}

	for _, name := range []string{"SUBSTACK_SID", "_PRIVATE", "A1", "a_b_c", "API_TOKEN2"} {
		ok := []ConfigField{{Key: "k", Type: ConfigSecret, Env: name}}
		if err := ValidateConfig(ok, json.RawMessage(`{"k":"v"}`)); err != nil {
			t.Fatalf("env name %q should be valid: %v", name, err)
		}
	}

	// A secret without an Env name is valid (in-process secret); only the
	// format of a provided name is checked.
	noEnv := []ConfigField{{Key: "k", Type: ConfigSecret}}
	if err := ValidateConfig(noEnv, json.RawMessage(`{"k":"v"}`)); err != nil {
		t.Fatalf("secret without env mapping rejected: %v", err)
	}
}

func TestBuildSecretEnvMapsOnlyDeclaredSecrets(t *testing.T) {
	fields := []ConfigField{
		{Key: "sid", Type: ConfigSecret, Env: "SUBSTACK_SID"},
		{Key: "token", Type: ConfigSecret, Env: "API_TOKEN"},
		{Key: "region", Type: ConfigText},
		{Key: "inprocess", Type: ConfigSecret},
	}
	raw := json.RawMessage(`{"sid":"cookie123","token":"tok","region":"us-east","inprocess":"x"}`)

	env, err := BuildSecretEnv(fields, raw)
	if err != nil {
		t.Fatal(err)
	}
	if env["SUBSTACK_SID"] != "cookie123" {
		t.Fatalf("SUBSTACK_SID not mapped: %+v", env)
	}
	if env["API_TOKEN"] != "tok" {
		t.Fatalf("API_TOKEN not mapped: %+v", env)
	}
	if _, ok := env["REGION"]; ok {
		t.Fatal("non-secret text field must not become an env var")
	}
	if _, ok := env["INPROCESS"]; ok {
		t.Fatal("secret without an Env name must not be mapped")
	}
	if len(env) != 2 {
		t.Fatalf("expected exactly 2 secret env entries, got %+v", env)
	}

	// Empty secret values are not injected.
	empty, err := BuildSecretEnv(fields, json.RawMessage(`{"sid":"  ","token":"tok"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := empty["SUBSTACK_SID"]; ok {
		t.Fatal("blank secret must not be injected into env")
	}
}

func TestMaskConfigHidesSecretsAndPreservesOtherFields(t *testing.T) {
	fields := []ConfigField{
		{Key: "sid", Type: ConfigSecret, Env: "SUBSTACK_SID"},
		{Key: "region", Type: ConfigText},
	}
	raw := json.RawMessage(`{"sid":"cookie123","region":"us-east"}`)

	masked := string(MaskConfig(fields, raw))
	if strings.Contains(masked, "cookie123") {
		t.Fatalf("plaintext secret survived masking: %s", masked)
	}
	if !strings.Contains(masked, ConfigSecretMask) {
		t.Fatalf("mask placeholder missing: %s", masked)
	}
	if !strings.Contains(masked, `"region":"us-east"`) {
		t.Fatalf("non-secret field altered: %s", masked)
	}

	// Configs without secret fields are returned byte-for-byte unchanged.
	plainFields := []ConfigField{{Key: "events", Type: ConfigTextList}}
	plain := json.RawMessage(`{"events":["task.completed"]}`)
	if got := MaskConfig(plainFields, plain); string(got) != string(plain) {
		t.Fatalf("non-secret config changed: %s", got)
	}

	// Empty config is a no-op.
	if got := MaskConfig(fields, nil); len(got) != 0 {
		t.Fatalf("empty config should stay empty, got %s", got)
	}
}
