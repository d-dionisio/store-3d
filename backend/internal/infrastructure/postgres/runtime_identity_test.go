package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

type runtimeIdentityRow struct {
	database, user string
	version        int
	err            error
}

func (r runtimeIdentityRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*string) = r.database
	*dest[1].(*string) = r.user
	*dest[2].(*int) = r.version
	return nil
}

type runtimeIdentityReader struct{ row pgx.Row }

func (r runtimeIdentityReader) QueryRow(context.Context, string, ...any) pgx.Row { return r.row }

func TestVerifyRuntimeIdentityChecksEffectiveDatabaseRoleAndVersion(t *testing.T) {
	target := DatabaseTarget{Host: "127.0.0.1", Port: 5433, Database: "loja_3d_test", User: "formo3d_payment_worker"}
	valid := runtimeIdentityRow{database: target.Database, user: target.User, version: 170006}
	if err := VerifyRuntimeIdentity(context.Background(), runtimeIdentityReader{valid}, target, "homologation", target.User); err != nil {
		t.Fatalf("valid runtime identity rejected: %v", err)
	}
	for _, row := range []runtimeIdentityRow{
		{database: "loja_3d", user: target.User, version: 170006},
		{database: target.Database, user: "formo3d_test", version: 170006},
		{database: target.Database, user: "formo3d_privilege_admin", version: 170006},
		{database: target.Database, user: target.User, version: 160000},
		{database: target.Database, user: target.User, version: 180000},
		{err: errors.New("private connection details")},
	} {
		err := VerifyRuntimeIdentity(context.Background(), runtimeIdentityReader{row}, target, "homologation", target.User)
		if err == nil || errors.Is(err, row.err) {
			t.Fatal("invalid or unverifiable identity was accepted or leaked")
		}
	}
}

func TestVerifyRuntimeIdentityAcceptsOnlyExplicitHomologationTuples(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target DatabaseTarget
		valid  bool
	}{
		{"commercial homologation", DatabaseTarget{Host: "127.0.0.1", Port: 5433, Database: "loja_3d_test", User: "formo3d_api"}, true},
		{"disposable privilege homologation", DatabaseTarget{Host: "127.0.0.1", Port: 5434, Database: "formo3d_privilege_test", User: "formo3d_api"}, true},
		{"wrong database", DatabaseTarget{Host: "127.0.0.1", Port: 5434, Database: "other_test", User: "formo3d_api"}, false},
		{"wrong port", DatabaseTarget{Host: "127.0.0.1", Port: 5433, Database: "formo3d_privilege_test", User: "formo3d_api"}, false},
		{"wrong host", DatabaseTarget{Host: "192.0.2.8", Port: 5434, Database: "formo3d_privilege_test", User: "formo3d_api"}, false},
		{"administrative role", DatabaseTarget{Host: "127.0.0.1", Port: 5434, Database: "formo3d_privilege_test", User: "formo3d_privilege_admin"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := runtimeIdentityRow{database: tc.target.Database, user: tc.target.User, version: 170006}
			err := VerifyRuntimeIdentity(context.Background(), runtimeIdentityReader{row}, tc.target, "homologation", tc.target.User)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
}
