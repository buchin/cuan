package config

import (
	"strings"
	"testing"
)

func TestValidateProductionSecrets(t *testing.T) {
	t.Run("non-production allows defaults", func(t *testing.T) {
		cfg := &Config{
			Environment:       "development",
			AuthSecret:        defaultDevAuthSecret,
			RunnerToken:       defaultDevAuthSecret,
			DojoWebhookSecret: defaultDevDojoSecret,
		}
		if err := cfg.ValidateProductionSecrets(); err != nil {
			t.Fatalf("expected nil error in development, got %v", err)
		}
	})

	t.Run("production rejects dev auth and runner defaults", func(t *testing.T) {
		cfg := &Config{
			Environment: "production",
			AuthSecret:  defaultDevAuthSecret,
			RunnerToken: defaultDevAuthSecret,
		}
		err := cfg.ValidateProductionSecrets()
		if err == nil {
			t.Fatal("expected error for dev defaults in production")
		}
		if !strings.Contains(err.Error(), "CUAN_AUTH_SECRET") || !strings.Contains(err.Error(), "CUAN_RUNNER_TOKEN") {
			t.Fatalf("expected missing secret names in error, got %v", err)
		}
	})

	t.Run("production rejects explicit dev dojo placeholder", func(t *testing.T) {
		cfg := &Config{
			Environment:       "production",
			AuthSecret:        "prod-auth-secret-32-bytes-minimum",
			RunnerToken:       "prod-runner-token-32-bytes-minimum",
			DojoWebhookSecret: defaultDevDojoSecret,
		}
		if err := cfg.ValidateProductionSecrets(); err == nil || !strings.Contains(err.Error(), "DOJO_WEBHOOK_SECRET") {
			t.Fatalf("expected DOJO_WEBHOOK_SECRET error, got %v", err)
		}
	})

	t.Run("production accepts strong secrets with optional dojo unset", func(t *testing.T) {
		cfg := &Config{
			Environment:       "production",
			AuthSecret:        "prod-auth-secret-32-bytes-minimum",
			RunnerToken:       "prod-runner-token-32-bytes-minimum",
			DojoWebhookSecret: "",
		}
		if err := cfg.ValidateProductionSecrets(); err != nil {
			t.Fatalf("expected valid production config, got %v", err)
		}
	})
}
