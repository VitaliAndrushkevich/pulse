package config

import (
	"os"
	"strconv"
	"strings"
)

const (
	defaultPulsePort        = "8080"
	defaultDatabaseURL      = "postgres://pulse:pulse@localhost:5432/pulse?sslmode=disable"
	defaultMigrationsURI    = "file://migrations"
	defaultSchedulerWorkers = 50 // dev-friendly default; production deploys should set PULSE_SCHEDULER_WORKERS=200
	defaultJWTExpiry        = "24h"

	defaultDiscoveryWorkers = 4
)

// App stores runtime configuration for the Pulse API process.
type App struct {
	Port             string
	DatabaseURL      string
	SchedulerWorkers int
	JWTSecret        string
	JWTExpiry        string
	DevMode          bool
	OpenAPIDir       string
	BaseURL          string // Public base URL for links in notifications (e.g. "https://pulse.example.com")
	MetricsUser      string // Basic Auth username for /metrics (empty = no auth)
	MetricsPassword  string // Basic Auth password for /metrics (empty = no auth)
	ResetAdmin       bool   // PULSE_RESET_ADMIN — re-enables setup flow for credential reset

	// AWSAllowAmbientCredentials (PULSE_AWS_ALLOW_AMBIENT_CREDENTIALS) permits the
	// AWS SDK default credential chain when no stored credential is selected.
	// Exactly "true" enables it; default is false.
	AWSAllowAmbientCredentials bool

	// DiscoveryWorkers (PULSE_DISCOVERY_WORKERS) bounds concurrent ALB/NLB
	// discovery scans. Valid range 1-32; anything else falls back to 4.
	DiscoveryWorkers int
}

// Migrate stores runtime configuration for the migration command.
type Migrate struct {
	DatabaseURL    string
	MigrationsPath string
}

// LoadApp reads all environment variables used by cmd/pulse.
func LoadApp() App {
	return App{
		Port:             getEnv("PULSE_PORT", defaultPulsePort),
		DatabaseURL:      getEnv("DATABASE_URL", defaultDatabaseURL),
		SchedulerWorkers: getEnvInt("PULSE_SCHEDULER_WORKERS", defaultSchedulerWorkers),
		JWTSecret:        getEnv("PULSE_JWT_SECRET", ""),
		JWTExpiry:        getEnv("PULSE_JWT_EXPIRY", defaultJWTExpiry),
		DevMode:          getEnv("PULSE_DEV", "") == "true",
		OpenAPIDir:       getEnv("PULSE_OPENAPI_DIR", "api"),
		BaseURL:          strings.TrimRight(getEnv("PULSE_BASE_URL", ""), "/"),
		MetricsUser:      getEnv("PULSE_METRICS_USER", ""),
		MetricsPassword:  getEnv("PULSE_METRICS_PASSWORD", ""),
		ResetAdmin:       strings.EqualFold(getEnv("PULSE_RESET_ADMIN", ""), "true"),

		AWSAllowAmbientCredentials: getEnv("PULSE_AWS_ALLOW_AMBIENT_CREDENTIALS", "") == "true",
		DiscoveryWorkers:           getEnvIntRange("PULSE_DISCOVERY_WORKERS", defaultDiscoveryWorkers, 1, 32),
	}
}

// LoadMigrate reads all environment variables used by cmd/migrate.
func LoadMigrate() Migrate {
	return Migrate{
		DatabaseURL:    getEnv("DATABASE_URL", defaultDatabaseURL),
		MigrationsPath: getEnv("MIGRATIONS_PATH", defaultMigrationsURI),
	}
}

func getEnv(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func getEnvInt(name string, fallback int) int {
	if value := os.Getenv(name); value != "" {
		if n, err := strconv.Atoi(value); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

// getEnvIntRange reads an integer within [min, max]; anything else yields fallback.
func getEnvIntRange(name string, fallback, min, max int) int {
	if value := os.Getenv(name); value != "" {
		if n, err := strconv.Atoi(value); err == nil && n >= min && n <= max {
			return n
		}
	}
	return fallback
}
