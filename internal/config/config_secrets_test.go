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

func TestSecretHealth(t *testing.T) {
	t.Run("distinct strong secrets", func(t *testing.T) {
		cfg := &Config{
			AuthSecret:        strings.Repeat("a", 32),
			RunnerToken:       strings.Repeat("b", 32),
			DojoWebhookSecret: strings.Repeat("c", 32),
		}
		got := cfg.SecretHealth()
		if !got.AuthSecretStrong || !got.RunnerTokenConfigured || !got.RunnerTokenStrong || !got.RunnerTokenDistinct || !got.DojoWebhookConfigured || !got.ProductionReady {
			t.Fatalf("expected all flags true, got %+v", got)
		}
	})

	t.Run("distinct strong secrets with optional dojo unset", func(t *testing.T) {
		cfg := &Config{
			AuthSecret:  strings.Repeat("a", 32),
			RunnerToken: strings.Repeat("b", 32),
		}
		got := cfg.SecretHealth()
		if !got.AuthSecretStrong || !got.RunnerTokenConfigured || !got.RunnerTokenStrong || !got.RunnerTokenDistinct || got.DojoWebhookConfigured || !got.ProductionReady {
			t.Fatalf("expected production ready with optional dojo unset, got %+v", got)
		}
	})

	t.Run("shared auth and runner secret is not production ready", func(t *testing.T) {
		shared := strings.Repeat("x", 32)
		cfg := &Config{AuthSecret: shared, RunnerToken: shared}
		got := cfg.SecretHealth()
		if !got.AuthSecretStrong || !got.RunnerTokenConfigured || !got.RunnerTokenStrong || got.RunnerTokenDistinct || got.DojoWebhookConfigured || got.ProductionReady {
			t.Fatalf("unexpected health status: %+v", got)
		}
	})

	t.Run("short distinct runner token is not strong or production ready", func(t *testing.T) {
		cfg := &Config{
			AuthSecret:  strings.Repeat("a", 32),
			RunnerToken: "short-runner-token",
		}
		got := cfg.SecretHealth()
		if !got.AuthSecretStrong || !got.RunnerTokenConfigured || got.RunnerTokenStrong || !got.RunnerTokenDistinct || got.ProductionReady {
			t.Fatalf("expected short runner token to fail readiness, got %+v", got)
		}
	})

	t.Run("dev placeholders are not ready", func(t *testing.T) {
		cfg := &Config{AuthSecret: defaultDevAuthSecret, RunnerToken: defaultDevAuthSecret, DojoWebhookSecret: defaultDevDojoSecret}
		got := cfg.SecretHealth()
		if got.AuthSecretStrong || got.RunnerTokenConfigured || got.RunnerTokenStrong || got.RunnerTokenDistinct || got.DojoWebhookConfigured || got.ProductionReady {
			t.Fatalf("expected all flags false for dev defaults, got %+v", got)
		}
	})
}
