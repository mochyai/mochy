package newsys

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// DefaultAdminDSN is the dedicated tmpfs test server.
const DefaultAdminDSN = "postgres://test:test@127.0.0.1:55460/mochy?sslmode=disable"

// ErrSharedServer refuses the shared development server on port 55449.
var ErrSharedServer = errors.New("newsys: refusing the shared PostgreSQL on port 55449")

// CheckAdminDSN fails fast for a DSN that names the shared server or does
// not parse.
func CheckAdminDSN(dsn string) error {
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return fmt.Errorf("newsys: bad admin DSN %q", dsn)
	}
	if u.Port() == "55449" {
		return ErrSharedServer
	}
	return nil
}

// DBName is the database a DSN names, or "" for one that does not parse.
func DBName(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Path, "/")
}

// AdminDSNFromEnv is DIFFTEST_PG_ADMIN_DSN, or DefaultAdminDSN, checked for
// the shared server.
func AdminDSNFromEnv() (string, error) {
	dsn := os.Getenv("DIFFTEST_PG_ADMIN_DSN")
	if dsn == "" {
		dsn = DefaultAdminDSN
	}
	if err := CheckAdminDSN(dsn); err != nil {
		return "", err
	}
	return dsn, nil
}

// withDB returns dsn with its database replaced.
func withDB(dsn, db string) string {
	u, _ := url.Parse(dsn)
	u.Path = "/" + db
	return u.String()
}

// CreateDB creates difftest_<name>_<rand> and returns its DSN and a
// drop function that removes it WITH (FORCE).
func CreateDB(ctx context.Context, admin, name string) (string, func(context.Context) error, error) {
	if err := CheckAdminDSN(admin); err != nil {
		return "", nil, err
	}
	var r [4]byte
	_, _ = rand.Read(r[:])
	db := "difftest_" + sanitize(name) + "_" + hex.EncodeToString(r[:])
	if err := adminExec(ctx, admin, `CREATE DATABASE "`+db+`"`); err != nil {
		return "", nil, err
	}
	drop := func(ctx context.Context) error {
		return adminExec(ctx, admin, `DROP DATABASE IF EXISTS "`+db+`" WITH (FORCE)`)
	}
	return withDB(admin, db), drop, nil
}

func adminExec(ctx context.Context, admin, sql string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		return fmt.Errorf("newsys: connect admin: %w", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("newsys: %s: %w", sql, err)
	}
	return nil
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, strings.ToLower(s))
}
