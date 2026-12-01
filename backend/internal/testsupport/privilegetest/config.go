// Package privilegetest provides a fail-closed harness for the disposable
// PostgreSQL privilege-test database. It is intentionally separate from the
// shared integration TestSupport package.
package privilegetest

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	ExpectedHost = "127.0.0.1"
	// Privilege-test runs use a fresh UUID-owned container on 5435. The legacy
	// shared privilege-test target on 5434 is intentionally not accepted here.
	ExpectedPort       = uint16(5435)
	ExpectedDatabase   = "formo3d_privilege_test"
	ExpectedVersionNum = 170006 // PostgreSQL 17.6
	ExpectedMigration  = int64(31)
)

type LookupEnv func(string) (string, bool)

type Identity uint8

const (
	Setup Identity = iota + 1
	Migrator
	API
	PaymentAPI
	WebhookIngress
	PaymentWorker
	EmailWorker
	Integration
)

var identityEnv = map[Identity]string{
	Setup:          "PRIVILEGE_TEST_SETUP_DATABASE_URL",
	Migrator:       "PRIVILEGE_TEST_MIGRATOR_DATABASE_URL",
	API:            "PRIVILEGE_TEST_API_DATABASE_URL",
	PaymentAPI:     "PRIVILEGE_TEST_PAYMENT_API_DATABASE_URL",
	WebhookIngress: "PRIVILEGE_TEST_WEBHOOK_INGRESS_DATABASE_URL",
	PaymentWorker:  "PRIVILEGE_TEST_PAYMENT_WORKER_DATABASE_URL",
	EmailWorker:    "PRIVILEGE_TEST_EMAIL_WORKER_DATABASE_URL",
	Integration:    "PRIVILEGE_TEST_INTEGRATION_DATABASE_URL",
}

var identityUser = map[Identity]string{
	Setup:          "formo3d_privilege_admin",
	Migrator:       "formo3d_migrator",
	API:            "formo3d_api",
	PaymentAPI:     "formo3d_payment_api",
	WebhookIngress: "formo3d_webhook_ingress",
	PaymentWorker:  "formo3d_payment_worker",
	EmailWorker:    "formo3d_email_worker",
	Integration:    "formo3d_integration_test",
}

// Config contains a parsed connection target without exposing its DSN or
// password. The pgx config is returned only to this package's pool opener.
type Config struct {
	identity Identity
	pool     *pgxpool.Config
}

func (c Config) Identity() Identity { return c.identity }
func (c Config) Username() string   { return identityUser[c.identity] }
func (c Config) Variable() string   { return identityEnv[c.identity] }

func ConfigFromLookup(lookup LookupEnv, id Identity) (Config, error) {
	if lookup == nil || identityEnv[id] == "" {
		return Config{}, errors.New("privilege-test environment lookup or identity is invalid")
	}
	name := identityEnv[id]
	dsn, ok := lookup(name)
	if !ok || strings.TrimSpace(dsn) == "" {
		return Config{}, errors.New(name + " is required; no fallback is available")
	}
	return ParseDSN(dsn, id)
}

func ParseDSN(dsn string, id Identity) (Config, error) {
	if identityEnv[id] == "" || strings.TrimSpace(dsn) == "" {
		return Config{}, errors.New("privilege-test DSN or identity is invalid")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.User == nil || u.Path != "/"+ExpectedDatabase {
		return Config{}, errors.New("privilege-test DSN must identify the approved PostgreSQL target")
	}
	if u.Hostname() != ExpectedHost || u.Port() != strconv.Itoa(int(ExpectedPort)) || u.User.Username() != identityUser[id] {
		return Config{}, errors.New("privilege-test DSN host, port, database, or role is not approved")
	}
	for key := range u.Query() {
		switch strings.ToLower(key) {
		case "host", "hostaddr", "port", "dbname", "database", "user", "username", "service", "servicefile", "target_session_attrs", "load_balance_hosts", "options":
			return Config{}, errors.New("privilege-test DSN contains a prohibited connection override")
		}
	}
	parsed, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return Config{}, errors.New("privilege-test DSN is invalid")
	}
	c := parsed.ConnConfig
	if c.Host != ExpectedHost || c.Port != ExpectedPort || c.Database != ExpectedDatabase || c.User != identityUser[id] {
		return Config{}, errors.New("effective privilege-test destination is not approved")
	}
	for _, fb := range c.Fallbacks {
		if fb == nil || fb.Host != ExpectedHost || fb.Port != ExpectedPort {
			return Config{}, errors.New("privilege-test DSN has an unapproved fallback destination")
		}
	}
	for k, v := range c.RuntimeParams {
		if strings.EqualFold(k, "role") || strings.EqualFold(k, "session_authorization") {
			return Config{}, errors.New("privilege-test DSN contains a prohibited identity override")
		}
		if strings.EqualFold(k, "search_path") && v != "public" {
			return Config{}, errors.New("privilege-test DSN must use only the public schema")
		}
	}
	if c.RuntimeParams == nil {
		c.RuntimeParams = map[string]string{}
	}
	c.RuntimeParams["search_path"] = "public"
	return Config{identity: id, pool: parsed}, nil
}

func IdentityForEnvironmentVariable(name string) (Identity, bool) {
	for id, env := range identityEnv {
		if env == name {
			return id, true
		}
	}
	return 0, false
}

func IdentityForUsername(user string) (Identity, bool) {
	for id, username := range identityUser {
		if isRuntimeIdentity(id) && username == user {
			return id, true
		}
	}
	return 0, false
}

func isRuntimeIdentity(id Identity) bool {
	return id >= API && id <= EmailWorker
}
