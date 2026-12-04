package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/ec2rolecreds"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

const secretsTimeout = 10 * time.Second

type Config struct {
	// Server
	ServerPort string
	BaseURL    string

	// PostgreSQL
	DBHost     string
	DBPort     string
	DBUser     string
	DBPassword string
	DBName     string
	DBSSLMode  string

	// Redis
	RedisHost       string
	RedisPort       string
	RedisPassword   string
	RedisDB         int
	RedisTLSEnabled bool

	// RabbitMQ
	RabbitMQHost       string
	RabbitMQPort       string
	RabbitMQUser       string
	RabbitMQPassword   string
	RabbitMQVHost      string
	RabbitMQTLSEnabled bool

	// S3
	AWSRegion          string
	S3Bucket           string
	UseIAMRole         bool
	AWSAccessKeyID     string
	AWSSecretAccessKey string
}

// String redacts all secret fields so accidental `%v` / `%+v` prints during
// debugging don't leak credentials. The DSN helpers (PostgresDSN/RabbitMQURL)
// still inline the real password by design — never log their return values.
func (c *Config) String() string {
	redact := func(s string) string {
		if s == "" {
			return ""
		}
		return "***"
	}
	return fmt.Sprintf(
		"Config{ServerPort:%s BaseURL:%s DBHost:%s DBPort:%s DBUser:%s DBPassword:%s DBName:%s DBSSLMode:%s "+
			"RedisHost:%s RedisPort:%s RedisPassword:%s RedisDB:%d RedisTLSEnabled:%t "+
			"RabbitMQHost:%s RabbitMQPort:%s RabbitMQUser:%s RabbitMQPassword:%s RabbitMQVHost:%s RabbitMQTLSEnabled:%t "+
			"AWSRegion:%s S3Bucket:%s UseIAMRole:%t AWSAccessKeyID:%s AWSSecretAccessKey:%s}",
		c.ServerPort, c.BaseURL, c.DBHost, c.DBPort, c.DBUser, redact(c.DBPassword), c.DBName, c.DBSSLMode,
		c.RedisHost, c.RedisPort, redact(c.RedisPassword), c.RedisDB, c.RedisTLSEnabled,
		c.RabbitMQHost, c.RabbitMQPort, c.RabbitMQUser, redact(c.RabbitMQPassword), c.RabbitMQVHost, c.RabbitMQTLSEnabled,
		c.AWSRegion, c.S3Bucket, c.UseIAMRole, redact(c.AWSAccessKeyID), redact(c.AWSSecretAccessKey),
	)
}

// LoadFromSecretsManager fetches the secret JSON and hydrates each key into
// process env so the rest of the bootstrap can read it via os.Getenv. Returns
// without error when the env vars are already populated (e.g. local dev).
func LoadFromSecretsManager() error {
	region := os.Getenv("AWS_REGION")
	secretName := os.Getenv("SM_SECRET_NAME")

	if region == "" {
		return fmt.Errorf("AWS_REGION must be set to use Secrets Manager")
	}
	if secretName == "" {
		return fmt.Errorf("SM_SECRET_NAME must be set to use Secrets Manager")
	}

	ctx, cancel := context.WithTimeout(context.Background(), secretsTimeout)
	defer cancel()

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion(region),
		awsconfig.WithCredentialsProvider(ec2rolecreds.New()),
	)
	if err != nil {
		return fmt.Errorf("failed to load AWS config for Secrets Manager: %w", err)
	}

	client := secretsmanager.NewFromConfig(awsCfg)

	result, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
		SecretId: aws.String(secretName),
	})
	if err != nil {
		return fmt.Errorf("failed to get secret %q: %w", secretName, err)
	}

	var secrets map[string]string
	if err := json.Unmarshal([]byte(*result.SecretString), &secrets); err != nil {
		return fmt.Errorf("failed to parse secret JSON: %w", err)
	}

	for key, val := range secrets {
		// Only set if the env var isn't already provided (lets local dev
		// override individual keys without round-tripping through Secrets
		// Manager).
		if os.Getenv(key) == "" {
			_ = os.Setenv(key, val)
		}
	}

	return nil
}

func Load() (*Config, error) {
	required, err := loadRequiredEnv(
		"BASE_URL",
		"DB_HOST", "DB_USER", "DB_PASSWORD", "DB_NAME",
		"REDIS_HOST",
		"RABBITMQ_HOST", "RABBITMQ_USER", "RABBITMQ_PASSWORD", "RABBITMQ_VHOST",
		"AWS_REGION", "S3_BUCKET",
	)
	if err != nil {
		return nil, err
	}

	redisDB, err := parseEnvInt("REDIS_DB", "0")
	if err != nil {
		return nil, err
	}
	useIAMRole, err := parseEnvBool("USE_IAM_ROLE", "false")
	if err != nil {
		return nil, err
	}
	redisTLS, err := parseEnvBool("REDIS_TLS_ENABLED", "false")
	if err != nil {
		return nil, err
	}
	rmqTLS, err := parseEnvBool("RABBITMQ_TLS_ENABLED", "false")
	if err != nil {
		return nil, err
	}

	return &Config{
		ServerPort: getEnv("SERVER_PORT", "8080"),
		BaseURL:    required["BASE_URL"],

		DBHost:     required["DB_HOST"],
		DBPort:     getEnv("DB_PORT", "5432"),
		DBUser:     required["DB_USER"],
		DBPassword: required["DB_PASSWORD"],
		DBName:     required["DB_NAME"],
		DBSSLMode:  getEnv("DB_SSLMODE", "disable"),

		RedisHost:       required["REDIS_HOST"],
		RedisPort:       getEnv("REDIS_PORT", "6379"),
		RedisPassword:   getEnv("REDIS_PASSWORD", ""),
		RedisDB:         redisDB,
		RedisTLSEnabled: redisTLS,

		RabbitMQHost:       required["RABBITMQ_HOST"],
		RabbitMQPort:       getEnv("RABBITMQ_PORT", "5672"),
		RabbitMQUser:       required["RABBITMQ_USER"],
		RabbitMQPassword:   required["RABBITMQ_PASSWORD"],
		RabbitMQVHost:      required["RABBITMQ_VHOST"],
		RabbitMQTLSEnabled: rmqTLS,

		AWSRegion:          required["AWS_REGION"],
		S3Bucket:           required["S3_BUCKET"],
		UseIAMRole:         useIAMRole,
		AWSAccessKeyID:     getEnv("AWS_ACCESS_KEY_ID", ""),
		AWSSecretAccessKey: getEnv("AWS_SECRET_ACCESS_KEY", ""),
	}, nil
}

// loadRequiredEnv reads every named env var and returns a map of resolved
// values. If any are missing the first missing-key error is returned.
func loadRequiredEnv(keys ...string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		v, err := mustGetEnv(k)
		if err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, nil
}

func parseEnvInt(key, defaultVal string) (int, error) {
	v, err := strconv.Atoi(getEnv(key, defaultVal))
	if err != nil {
		return 0, fmt.Errorf("invalid %s value: %w", key, err)
	}
	return v, nil
}

func parseEnvBool(key, defaultVal string) (bool, error) {
	v, err := strconv.ParseBool(getEnv(key, defaultVal))
	if err != nil {
		return false, fmt.Errorf("invalid %s value: %w", key, err)
	}
	return v, nil
}

func (c *Config) PostgresDSN() string {
	return fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		c.DBHost, c.DBPort, c.DBUser, c.DBPassword, c.DBName, c.DBSSLMode,
	)
}

func (c *Config) RedisAddr() string {
	return fmt.Sprintf("%s:%s", c.RedisHost, c.RedisPort)
}

func (c *Config) RabbitMQURL() string {
	scheme := "amqp"
	if c.RabbitMQTLSEnabled {
		scheme = "amqps"
	}
	return fmt.Sprintf(
		"%s://%s:%s@%s:%s/%s",
		scheme,
		c.RabbitMQUser, c.RabbitMQPassword,
		c.RabbitMQHost, c.RabbitMQPort,
		c.RabbitMQVHost,
	)
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func mustGetEnv(key string) (string, error) {
	val := os.Getenv(key)
	if val == "" {
		return "", fmt.Errorf("required environment variable %q is not set", key)
	}
	return val, nil
}
