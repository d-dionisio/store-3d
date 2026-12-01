package postgres

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultMaxConns          = 10
	defaultMinConns          = 2
	defaultConnectTimeout    = 5 * time.Second
	defaultHealthCheckPeriod = time.Minute
)

// Config contains the database pool settings used by the API.
type Config struct {
	DatabaseURL       string
	MaxConns          int32
	MinConns          int32
	ConnectTimeout    time.Duration
	MaxConnLifetime   time.Duration
	MaxConnIdleTime   time.Duration
	HealthCheckPeriod time.Duration
}

// LoadConfig reads and validates PostgreSQL settings from the environment.
func LoadConfig() (Config, error) {
	return LoadConfigFromEnv("DATABASE_URL")
}

// LoadConfigFromEnv loads a pool configuration from exactly one named DSN
// variable. It deliberately never falls back to DATABASE_URL or another DSN.
func LoadConfigFromEnv(dsnEnv string) (Config, error) {
	if strings.TrimSpace(dsnEnv) == "" {
		return Config{}, errors.New("database DSN variable name is required")
	}
	return loadConfigFromEnv(os.Getenv, dsnEnv)
}

// LoadConfigFromLookup is intended for deterministic configuration tests and
// launchers that already own an environment lookup function.
func LoadConfigFromLookup(dsnEnv string, getenv func(string) string) (Config, error) {
	if strings.TrimSpace(dsnEnv) == "" || getenv == nil {
		return Config{}, errors.New("database DSN configuration is invalid")
	}
	return loadConfigFromEnv(getenv, dsnEnv)
}

// ValidateHomologationDatabaseURL accepts only the isolated local test database.
// It parses the URL with pgx so URL query overrides are checked as the pool sees them.
func ValidateHomologationDatabaseURL(databaseURL string) error {
	if strings.TrimSpace(databaseURL) == "" {
		return errors.New("DATABASE_URL is required for homologation")
	}

	parsedURL, err := url.Parse(databaseURL)
	if err != nil || (parsedURL.Scheme != "postgres" && parsedURL.Scheme != "postgresql") {
		return errors.New("homologation DATABASE_URL must be a PostgreSQL URL")
	}
	if parsedURL.User == nil || parsedURL.User.Username() == "" || parsedURL.Path != "/loja_3d_test" {
		return errors.New("homologation DATABASE_URL must identify the test database and user")
	}

	parsedConfig, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		// pgx parse errors may include connection input; do not propagate it to logs.
		return errors.New("homologation DATABASE_URL is invalid")
	}
	return ValidateHomologationPoolConfig(&pgxpool.Config{ConnConfig: parsedConfig})
}

// ValidateHomologationPoolConfig checks the already parsed target that will be
// handed to pgxpool, preventing attestation and pool configuration from drifting.
func ValidateHomologationPoolConfig(config *pgxpool.Config) error {
	if config == nil || config.ConnConfig == nil {
		return errors.New("homologation database configuration is invalid")
	}
	conn := config.ConnConfig
	if conn.Database != "loja_3d_test" || conn.User != "formo3d_test" {
		return errors.New("homologation DATABASE_URL must use the isolated test database and user")
	}
	if !isLoopbackHost(conn.Host) || conn.Port != 5433 {
		return errors.New("homologation DATABASE_URL must target loopback on port 5433")
	}
	for _, fallback := range conn.Fallbacks {
		if !isLoopbackHost(fallback.Host) || fallback.Port != 5433 {
			return errors.New("homologation DATABASE_URL contains a non-loopback fallback")
		}
	}
	return nil
}

// ValidateRuntimePoolConfig enforces distinct runtime identities. Homologation
// is additionally pinned to the local isolated database. Production refuses
// the known test superuser/database target rather than silently reusing it.
func ValidateRuntimePoolConfig(config *pgxpool.Config, appEnv, expectedUser string) error {
	if config == nil || config.ConnConfig == nil || expectedUser == "" {
		return errors.New("runtime database configuration is invalid")
	}
	conn := config.ConnConfig
	if conn.User != expectedUser || !isRuntimeRole(conn.User) {
		return errors.New("runtime database identity does not match this process")
	}
	switch appEnv {
	case "homologation":
		if !isAllowedHomologationTarget(conn.Database, conn.Host, conn.Port) {
			return errors.New("homologation runtime must use one of the explicitly approved isolated local databases")
		}
		for _, fallback := range conn.Fallbacks {
			if !isAllowedHomologationTarget(conn.Database, fallback.Host, fallback.Port) {
				return errors.New("homologation runtime contains an unapproved fallback destination")
			}
		}
	case "production":
		if conn.Database == "loja_3d_test" || conn.Database == "formo3d_privilege_test" ||
			(isLoopbackHost(conn.Host) && (conn.Port == 5433 || conn.Port == 5434)) {
			return errors.New("production runtime cannot use the homologation database")
		}
	default:
		if appEnv != "development" {
			return errors.New("APP_ENV is not supported for database runtime")
		}
	}
	return nil
}

// Runtime identities are explicitly enumerated so bootstrap, migrator, restore,
// and superuser roles can never be used by an application process.
func isRuntimeRole(role string) bool {
	switch role {
	case "formo3d_api", "formo3d_payment_api", "formo3d_webhook_ingress", "formo3d_payment_worker", "formo3d_email_worker":
		return true
	default:
		return false
	}
}

// Homologation has two explicit loopback targets: the existing shared
// homologation database and the separately provisioned privilege-test DB.
// Database, address, and port are checked together; arbitrary local databases
// or alternate ports are not accepted.
func isAllowedHomologationTarget(database, host string, port uint16) bool {
	hosts := strings.Split(host, ",")
	if len(hosts) == 0 {
		return false
	}
	for _, candidate := range hosts {
		if strings.TrimSpace(candidate) != "127.0.0.1" {
			return false
		}
	}
	switch {
	case database == "loja_3d_test" && port == 5433:
		return true
	case database == "formo3d_privilege_test" && port == 5434:
		return true
	case database == "formo3d_privilege_test" && port == 5435:
		return true
	default:
		return false
	}
}

// ValidateHomologationRuntimeTarget validates the effective, already parsed
// target used by a runtime pool or its post-connect identity check.
func ValidateHomologationRuntimeTarget(target DatabaseTarget) error {
	if !isAllowedHomologationTarget(target.Database, target.Host, target.Port) {
		return errors.New("homologation runtime target is not explicitly approved")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func loadConfig(getenv func(string) string) (Config, error) {
	return loadConfigFromEnv(getenv, "DATABASE_URL")
}

func loadConfigFromEnv(getenv func(string) string, dsnEnv string) (Config, error) {
	databaseURL := getenv(dsnEnv)
	if databaseURL == "" {
		return Config{}, fmt.Errorf("%s is required; no database URL fallback is available", dsnEnv)
	}

	maxConns, err := parseInt32(getenv("DB_MAX_CONNS"), defaultMaxConns, "DB_MAX_CONNS")
	if err != nil {
		return Config{}, err
	}
	minConns, err := parseInt32(getenv("DB_MIN_CONNS"), defaultMinConns, "DB_MIN_CONNS")
	if err != nil {
		return Config{}, err
	}
	if minConns > maxConns {
		return Config{}, errors.New("DB_MIN_CONNS cannot be greater than DB_MAX_CONNS")
	}

	connectTimeout, err := parseDuration(getenv("DB_CONNECT_TIMEOUT"), defaultConnectTimeout, "DB_CONNECT_TIMEOUT")
	if err != nil {
		return Config{}, err
	}

	return Config{
		DatabaseURL:       databaseURL,
		MaxConns:          maxConns,
		MinConns:          minConns,
		ConnectTimeout:    connectTimeout,
		MaxConnLifetime:   30 * time.Minute,
		MaxConnIdleTime:   5 * time.Minute,
		HealthCheckPeriod: defaultHealthCheckPeriod,
	}, nil
}

func parseInt32(raw string, fallback int32, name string) (int32, error) {
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return int32(value), nil
}

func parseDuration(raw string, fallback time.Duration, name string) (time.Duration, error) {
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", name)
	}
	return value, nil
}
