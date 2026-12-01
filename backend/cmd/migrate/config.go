package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
)

// migrationURL requires a dedicated migrator credential and requests a
// connection-time SET ROLE. The PostgreSQL driver's `options` startup setting
// applies to every connection opened by golang-migrate's database/sql pool.
func migrationURL(getenv func(string) string) (string, error) {
	raw := strings.TrimSpace(getenv("MIGRATOR_DATABASE_URL"))
	if raw == "" {
		return "", errors.New("MIGRATOR_DATABASE_URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" || u.Path == "" {
		return "", errors.New("MIGRATOR_DATABASE_URL is invalid")
	}
	poolConfig, err := pgx.ParseConfig(raw)
	if err != nil || poolConfig.User != "formo3d_migrator" || poolConfig.Database == "" || poolConfig.User == "formo3d_test" {
		return "", errors.New("MIGRATOR_DATABASE_URL must use the dedicated migrator identity")
	}
	appEnv := strings.TrimSpace(getenv("APP_ENV"))
	if appEnv == "" {
		return "", errors.New("APP_ENV is required for migrations")
	}
	query := u.Query()
	for key := range query {
		switch strings.ToLower(key) {
		case "host", "hostaddr", "port", "dbname", "database", "user", "username", "service", "servicefile", "target_session_attrs", "load_balance_hosts", "options":
			return "", errors.New("MIGRATOR_DATABASE_URL contains a prohibited connection override")
		}
	}
	switch appEnv {
	case "privilege-test":
		if poolConfig.Database != "formo3d_privilege_test" || poolConfig.Port != 5434 || poolConfig.Host != "127.0.0.1" {
			return "", errors.New("privilege-test migrations must target 127.0.0.1:5434/formo3d_privilege_test")
		}
		for _, fallback := range poolConfig.Fallbacks {
			if fallback == nil || fallback.Host != "127.0.0.1" || fallback.Port != 5434 {
				return "", errors.New("privilege-test migrator URL contains an unapproved fallback")
			}
		}
	case "privilege-test-run":
		if poolConfig.Database != "formo3d_privilege_test" || poolConfig.Port != 5435 || poolConfig.Host != "127.0.0.1" {
			return "", errors.New("run-scoped privilege-test migrations must target 127.0.0.1:5435/formo3d_privilege_test")
		}
		for _, fallback := range poolConfig.Fallbacks {
			if fallback == nil || fallback.Host != "127.0.0.1" || fallback.Port != 5435 {
				return "", errors.New("run-scoped privilege-test migrator URL contains an unapproved fallback")
			}
		}
	case "development":
		if !loopback(poolConfig.Host) || poolConfig.Port == 5433 || poolConfig.Database == "loja_3d" || poolConfig.Database == "loja_3d_test" || poolConfig.Database == "loja_3d_integration_test" {
			return "", errors.New("development migrations must target a non-test local PostgreSQL database")
		}
	case "homologation":
		if poolConfig.Database != "loja_3d_test" || poolConfig.Port != 5433 || !loopback(poolConfig.Host) {
			return "", errors.New("homologation migrations must target the isolated local test database")
		}
		for _, fallback := range poolConfig.Fallbacks {
			if fallback.Port != 5433 || !loopback(fallback.Host) {
				return "", errors.New("homologation migrator URL contains an unapproved fallback")
			}
		}
	case "production":
		if poolConfig.Database != "loja_3d" || loopback(poolConfig.Host) || poolConfig.Port == 5433 {
			return "", errors.New("production migrator must target the approved non-local production database")
		}
		for _, fallback := range poolConfig.Fallbacks {
			if loopback(fallback.Host) || fallback.Port == 5433 {
				return "", errors.New("production migrator URL contains an unapproved fallback")
			}
		}
	default:
		return "", fmt.Errorf("unsupported APP_ENV %q for migration command", appEnv)
	}
	q := u.Query()
	q.Set("options", "-c role=formo3d_owner")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func loopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}
