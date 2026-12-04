package config

import (
	"strings"
	"testing"
)

// ─── Load Tests ─────────────────────────────────────────────────────────────────

func setRequiredEnvVars(t *testing.T) {
	t.Helper()
	t.Setenv("BASE_URL", "https://short.test")
	t.Setenv("DB_HOST", "localhost")
	t.Setenv("DB_USER", "testuser")
	t.Setenv("DB_PASSWORD", "testpass")
	t.Setenv("DB_NAME", "testdb")
	t.Setenv("REDIS_HOST", "localhost")
	t.Setenv("RABBITMQ_HOST", "localhost")
	t.Setenv("RABBITMQ_USER", "guest")
	t.Setenv("RABBITMQ_PASSWORD", "guest")
	t.Setenv("RABBITMQ_VHOST", "/")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("S3_BUCKET", "test-bucket")
}

func TestLoad_AllDefaults(t *testing.T) {
	setRequiredEnvVars(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if cfg.ServerPort != "8080" {
		t.Errorf("expected default server port 8080, got %s", cfg.ServerPort)
	}
	if cfg.DBPort != "5432" {
		t.Errorf("expected default DB port 5432, got %s", cfg.DBPort)
	}
	if cfg.RedisPort != "6379" {
		t.Errorf("expected default Redis port 6379, got %s", cfg.RedisPort)
	}
	if cfg.RedisDB != 0 {
		t.Errorf("expected default Redis DB 0, got %d", cfg.RedisDB)
	}
	if cfg.RabbitMQPort != "5672" {
		t.Errorf("expected default RabbitMQ port 5672, got %s", cfg.RabbitMQPort)
	}
	if cfg.DBSSLMode != "disable" {
		t.Errorf("expected default DB SSL mode disable, got %s", cfg.DBSSLMode)
	}
	if cfg.RedisTLSEnabled {
		t.Error("expected Redis TLS disabled by default")
	}
	if cfg.RabbitMQTLSEnabled {
		t.Error("expected RabbitMQ TLS disabled by default")
	}
	if cfg.UseIAMRole {
		t.Error("expected UseIAMRole false by default")
	}
}

func TestLoad_CustomValues(t *testing.T) {
	setRequiredEnvVars(t)
	t.Setenv("SERVER_PORT", "9090")
	t.Setenv("DB_PORT", "5433")
	t.Setenv("REDIS_PORT", "6380")
	t.Setenv("REDIS_DB", "2")
	t.Setenv("REDIS_PASSWORD", "secret")
	t.Setenv("RABBITMQ_PORT", "5673")
	t.Setenv("DB_SSLMODE", "require")
	t.Setenv("USE_IAM_ROLE", "true")
	t.Setenv("REDIS_TLS_ENABLED", "true")
	t.Setenv("RABBITMQ_TLS_ENABLED", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if cfg.ServerPort != "9090" {
		t.Errorf("expected 9090, got %s", cfg.ServerPort)
	}
	if cfg.DBPort != "5433" {
		t.Errorf("expected 5433, got %s", cfg.DBPort)
	}
	if cfg.RedisPort != "6380" {
		t.Errorf("expected 6380, got %s", cfg.RedisPort)
	}
	if cfg.RedisDB != 2 {
		t.Errorf("expected 2, got %d", cfg.RedisDB)
	}
	if cfg.RedisPassword != "secret" {
		t.Errorf("expected secret, got %s", cfg.RedisPassword)
	}
	if cfg.RabbitMQPort != "5673" {
		t.Errorf("expected 5673, got %s", cfg.RabbitMQPort)
	}
	if cfg.DBSSLMode != "require" {
		t.Errorf("expected require, got %s", cfg.DBSSLMode)
	}
	if !cfg.UseIAMRole {
		t.Error("expected UseIAMRole true")
	}
	if !cfg.RedisTLSEnabled {
		t.Error("expected Redis TLS enabled")
	}
	if !cfg.RabbitMQTLSEnabled {
		t.Error("expected RabbitMQ TLS enabled")
	}
}

func TestLoad_InvalidRedisDB(t *testing.T) {
	setRequiredEnvVars(t)
	t.Setenv("REDIS_DB", "not-a-number")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for invalid REDIS_DB")
	}
}

func TestLoad_InvalidUseIAMRole(t *testing.T) {
	setRequiredEnvVars(t)
	t.Setenv("USE_IAM_ROLE", "not-a-bool")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for invalid USE_IAM_ROLE")
	}
}

func TestLoad_InvalidRedisTLSEnabled(t *testing.T) {
	setRequiredEnvVars(t)
	t.Setenv("REDIS_TLS_ENABLED", "not-a-bool")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for invalid REDIS_TLS_ENABLED")
	}
}

func TestLoad_InvalidRabbitMQTLSEnabled(t *testing.T) {
	setRequiredEnvVars(t)
	t.Setenv("RABBITMQ_TLS_ENABLED", "not-a-bool")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for invalid RABBITMQ_TLS_ENABLED")
	}
}

func TestLoad_MissingRequiredEnvVar(t *testing.T) {
	// mustGetEnv now returns an error instead of panicking.
	// Don't set any required env vars — BASE_URL will be missing.
	t.Setenv("BASE_URL", "")
	t.Setenv("DB_HOST", "")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for missing required env var")
	}
	if !strings.Contains(err.Error(), "BASE_URL") && !strings.Contains(err.Error(), "required environment variable") {
		t.Errorf("expected error to mention missing variable, got: %v", err)
	}
}

// ─── PostgresDSN Tests ──────────────────────────────────────────────────────────

func TestPostgresDSN(t *testing.T) {
	cfg := &Config{
		DBHost:     "dbhost",
		DBPort:     "5432",
		DBUser:     "admin",
		DBPassword: "secret",
		DBName:     "mydb",
		DBSSLMode:  "require",
	}

	expected := "host=dbhost port=5432 user=admin password=secret dbname=mydb sslmode=require"
	got := cfg.PostgresDSN()
	if got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

// ─── RedisAddr Tests ────────────────────────────────────────────────────────────

func TestRedisAddr(t *testing.T) {
	cfg := &Config{RedisHost: "redis.local", RedisPort: "6380"}
	expected := "redis.local:6380"
	got := cfg.RedisAddr()
	if got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

// ─── RabbitMQURL Tests ──────────────────────────────────────────────────────────

func TestRabbitMQURL_NoTLS(t *testing.T) {
	cfg := &Config{
		RabbitMQHost:       "rmq.local",
		RabbitMQPort:       "5672",
		RabbitMQUser:       "user",
		RabbitMQPassword:   "pass",
		RabbitMQVHost:      "myvhost",
		RabbitMQTLSEnabled: false,
	}

	expected := "amqp://user:pass@rmq.local:5672/myvhost"
	got := cfg.RabbitMQURL()
	if got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

func TestRabbitMQURL_WithTLS(t *testing.T) {
	cfg := &Config{
		RabbitMQHost:       "rmq.local",
		RabbitMQPort:       "5671",
		RabbitMQUser:       "user",
		RabbitMQPassword:   "pass",
		RabbitMQVHost:      "/",
		RabbitMQTLSEnabled: true,
	}

	expected := "amqps://user:pass@rmq.local:5671//"
	got := cfg.RabbitMQURL()
	if got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

// ─── getEnv / mustGetEnv Tests ──────────────────────────────────────────────────

func TestGetEnv_WithValue(t *testing.T) {
	t.Setenv("TEST_KEY_123", "custom_value")
	got := getEnv("TEST_KEY_123", "default")
	if got != "custom_value" {
		t.Errorf("expected custom_value, got %s", got)
	}
}

func TestGetEnv_Default(t *testing.T) {
	// Don't set the env var
	t.Setenv("TEST_KEY_NONEXIST", "")
	got := getEnv("TEST_KEY_TOTALLY_NONEXIST_XYZ", "fallback")
	if got != "fallback" {
		t.Errorf("expected fallback, got %s", got)
	}
}

func TestMustGetEnv_MissingReturnsError(t *testing.T) {
	t.Setenv("TEST_MUST_NONEXIST", "")
	_, err := mustGetEnv("TEST_MUST_NONEXIST")
	if err == nil {
		t.Fatal("expected error for missing env var")
	}
	if !strings.Contains(err.Error(), "TEST_MUST_NONEXIST") {
		t.Errorf("error should mention the key name, got: %v", err)
	}
}

func TestMustGetEnv_Success(t *testing.T) {
	t.Setenv("TEST_MUST_EXISTS", "hello")
	got, err := mustGetEnv("TEST_MUST_EXISTS")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if got != "hello" {
		t.Errorf("expected hello, got %s", got)
	}
}

// ─── String() Redaction Tests ───────────────────────────────────────────────────

func TestConfigString_RedactsSecrets(t *testing.T) {
	cfg := &Config{
		ServerPort:         "8080",
		DBHost:             "db.local",
		DBUser:             "admin",
		DBPassword:         "supersecretdb",
		RedisPassword:      "supersecretredis",
		RabbitMQPassword:   "supersecretrmq",
		AWSAccessKeyID:     "AKIAEXAMPLE",
		AWSSecretAccessKey: "supersecretaws",
	}

	s := cfg.String()
	for _, secret := range []string{"supersecretdb", "supersecretredis", "supersecretrmq", "AKIAEXAMPLE", "supersecretaws"} {
		if strings.Contains(s, secret) {
			t.Errorf("String() leaked secret %q in output: %s", secret, s)
		}
	}
	// Non-secret fields should still appear.
	for _, want := range []string{"8080", "db.local", "admin"} {
		if !strings.Contains(s, want) {
			t.Errorf("String() missing expected non-secret %q: %s", want, s)
		}
	}
	// Each non-empty secret should be replaced with the placeholder.
	if !strings.Contains(s, "***") {
		t.Errorf("expected redaction placeholder *** in output: %s", s)
	}
}

func TestConfigString_EmptySecretsStayEmpty(t *testing.T) {
	cfg := &Config{ServerPort: "8080"} // all secret fields zero
	s := cfg.String()
	// Should not print "***" for fields that were never set, to avoid
	// implying a value exists where there isn't one.
	if strings.Contains(s, "***") {
		t.Errorf("empty secrets should not be redacted to ***: %s", s)
	}
}

// ─── LoadFromSecretsManager Preflight Tests ─────────────────────────────────────

func TestLoadFromSecretsManager_MissingAWSRegion(t *testing.T) {
	t.Setenv("AWS_REGION", "")
	t.Setenv("SM_SECRET_NAME", "any")
	err := LoadFromSecretsManager()
	if err == nil {
		t.Fatal("expected error when AWS_REGION is unset")
	}
	if !strings.Contains(err.Error(), "AWS_REGION") {
		t.Errorf("error should mention AWS_REGION, got: %v", err)
	}
}

func TestLoadFromSecretsManager_MissingSecretName(t *testing.T) {
	t.Setenv("AWS_REGION", "ap-southeast-3")
	t.Setenv("SM_SECRET_NAME", "")
	err := LoadFromSecretsManager()
	if err == nil {
		t.Fatal("expected error when SM_SECRET_NAME is unset")
	}
	if !strings.Contains(err.Error(), "SM_SECRET_NAME") {
		t.Errorf("error should mention SM_SECRET_NAME, got: %v", err)
	}
}
