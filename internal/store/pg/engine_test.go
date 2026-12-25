package pg

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mochyai/mochy/internal/store/app"

	"github.com/mochyai/mochy/internal/store"
)

func TestParseDSN(t *testing.T) {
	tests := []struct {
		name, dsn string
		maxTx     time.Duration
		flush     time.Duration
		conns     int
		bad       bool
	}{
		{"defaults", "postgres://u:p@h:5432/db?sslmode=disable", app.DefaultLivenessTTL / 4, defaults.hintFlush, defaults.pool.maxOpen, false},
		{"tx bound follows ttl", "postgres://u@h/db?liveness_ttl=6s", 1500 * time.Millisecond, defaults.hintFlush, defaults.pool.maxOpen, false},
		{"store keys", "postgres://u@h/db?max_tx=5s&hint_flush=1ms&max_conns=7", 5 * time.Second, time.Millisecond, 7, false},
		{"bad duration", "postgres://u@h/db?max_tx=later", 0, 0, 0, true},
		{"bad int", "postgres://u@h/db?max_conns=many", 0, 0, 0, true},
		{"one connection", "postgres://u@h/db?max_conns=1", app.DefaultLivenessTTL / 4, defaults.hintFlush, 1, false},
		{"zero is the default", "postgres://u@h/db?max_conns=0", app.DefaultLivenessTTL / 4, defaults.hintFlush, 25, false},
		{"sub-ms max_tx clamps to 1ms", "postgres://u@h/db?max_tx=500us&liveness_ttl=6s", 500 * time.Microsecond, defaults.hintFlush, defaults.pool.maxOpen, false},
	}
	for _, tt := range tests {
		pc, c, err := parseDSN(tt.dsn)
		if tt.bad {
			if err == nil {
				t.Errorf("%s: accepted", tt.name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if c.app.MaxTxDuration != tt.maxTx || c.hintFlush != tt.flush || c.pool.maxOpen != tt.conns {
			t.Errorf("%s: config %+v", tt.name, c)
		}
		for _, k := range []string{"max_tx", "hint_flush", "max_conns"} {
			if _, ok := pc.RuntimeParams[k]; ok {
				t.Errorf("%s: %s reached pgx as a runtime parameter", tt.name, k)
			}
		}
		wantMS := tt.maxTx.Milliseconds()
		if tt.maxTx > 0 && wantMS == 0 {
			wantMS = 1
		}
		if got, want := pc.RuntimeParams["idle_in_transaction_session_timeout"], fmt.Sprint(wantMS); got != want {
			t.Errorf("%s: idle_in_transaction_session_timeout = %q, want %q", tt.name, got, want)
		}
	}
}

// Port of the old conf TestDatabaseWithDefaults: a pool setting left unset
// takes the old server's default (25 connections, idle as many, a 300s
// lifetime, 120s idle reaping); an unset idle limit follows the open limit,
// set or not; a setting given is kept.
func TestPoolDefaults(t *testing.T) {
	for _, tt := range []struct {
		name, query string
		want        pool
		bad         bool
	}{
		{"defaults", "", pool{maxOpen: 25, maxIdle: 25, lifetime: 300 * time.Second, idleTime: 120 * time.Second}, false},
		{"idle follows open", "max_conns=8", pool{maxOpen: 8, maxIdle: 8, lifetime: 300 * time.Second, idleTime: 120 * time.Second}, false},
		{"all set", "max_conns=5&max_idle_conns=2&max_conn_lifetime=60s&max_conn_idle_time=30s",
			pool{maxOpen: 5, maxIdle: 2, lifetime: 60 * time.Second, idleTime: 30 * time.Second}, false},
		{"bad idle", "max_idle_conns=few", pool{}, true},
		{"bad lifetime", "max_conn_lifetime=long", pool{}, true},
		// Negative values keep database/sql's meaning (the old server passed
		// them on): no open limit, no idle kept, no expiry.
		{"negative", "max_conns=-1&max_idle_conns=-1&max_conn_lifetime=-1s&max_conn_idle_time=-1s",
			pool{maxOpen: -1, maxIdle: -1, lifetime: -time.Second, idleTime: -time.Second}, false},
		{"negative open, idle follows", "max_conns=-1", pool{maxOpen: -1, maxIdle: -1, lifetime: 300 * time.Second, idleTime: 120 * time.Second}, false},
	} {
		pc, c, err := parseDSN("postgres://u@h/db?" + tt.query)
		if tt.bad {
			if err == nil {
				t.Errorf("%s: accepted", tt.name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if c.pool != tt.want {
			t.Errorf("%s: pool %+v, want %+v", tt.name, c.pool, tt.want)
		}
		for _, k := range []string{"max_idle_conns", "max_conn_lifetime", "max_conn_idle_time"} {
			if _, ok := pc.RuntimeParams[k]; ok {
				t.Errorf("%s: %s reached pgx as a runtime parameter", tt.name, k)
			}
		}
	}
	db, _ := openPool(&pgx.ConnConfig{}, defaults.pool)
	defer db.Close()
	if got := db.Stats().MaxOpenConnections; got != 25 {
		t.Errorf("pool opens up to %d connections, want 25", got)
	}
	unlimited, _ := openPool(&pgx.ConnConfig{}, pool{maxOpen: -1, maxIdle: -1, lifetime: -time.Second, idleTime: -time.Second})
	defer unlimited.Close()
	if got := unlimited.Stats().MaxOpenConnections; got != 0 {
		t.Errorf("negative max_conns opens up to %d connections, want 0 (no limit)", got)
	}
}

func TestHintChannel(t *testing.T) {
	a, b := hintChannel("public"), hintChannel("replay-1")
	if a == b || len(a) > 63 || hintChannel("public") != a {
		t.Fatalf("channels %q and %q", a, b)
	}
}

func TestClassify(t *testing.T) {
	pgErr := func(code string) error { return fmt.Errorf("exec: %w", &pgconn.PgError{Code: code}) }
	netReset := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
	_, connRefused := pgconn.Connect(context.Background(), "postgres://u:p@127.0.0.1:1/db?sslmode=disable")
	tests := []struct {
		name   string
		err    error
		commit bool
		want   error
	}{
		{"deadlock", pgErr("40P01"), false, store.ErrRetryable},
		{"serialization", pgErr("40001"), false, store.ErrRetryable},
		{"lock timeout", pgErr("55P03"), false, store.ErrRetryable},
		{"statement timeout", pgErr("57014"), false, store.ErrRetryable},
		{"connection failure", pgErr("08006"), false, store.ErrRetryable},
		{"admin shutdown", pgErr("57P01"), false, store.ErrRetryable},
		{"cannot connect now", pgErr("57P03"), false, store.ErrRetryable},
		{"bad conn", driver.ErrBadConn, false, store.ErrRetryable},
		{"unexpected eof", io.ErrUnexpectedEOF, false, store.ErrRetryable},
		{"eof", io.EOF, false, store.ErrRetryable},
		{"net closed", net.ErrClosed, false, store.ErrRetryable},
		{"driver closed the connection", fmt.Errorf("exec: %w", pgconn.ErrConnClosed), false, store.ErrRetryable},
		{"net reset", netReset, false, store.ErrRetryable},
		{"connect refused", connRefused, false, store.ErrRetryable},
		{"auth failure", pgErr("28P01"), false, nil},
		{"protocol violation", pgErr("08P01"), false, nil},
		{"canceled before commit", context.Canceled, false, nil},
		{"deadline before commit", context.DeadlineExceeded, false, nil},
		{"unique violation", pgErr("23505"), false, store.ErrRejected},
		{"not null violation", pgErr("23502"), false, store.ErrRejected},
		{"invalid byte sequence", pgErr("22021"), false, store.ErrRejected},
		{"string too long", pgErr("22001"), false, store.ErrRejected},
		{"undefined table", pgErr("42P01"), false, nil},
		{"commit serialization", pgErr("40001"), true, store.ErrRetryable},
		{"commit connection failure", pgErr("08006"), true, store.ErrCommitUnknown},
		{"commit resolution unknown", pgErr("08007"), true, store.ErrCommitUnknown},
		{"commit admin shutdown", pgErr("57P01"), true, store.ErrCommitUnknown},
		{"commit lost connection", io.ErrUnexpectedEOF, true, store.ErrCommitUnknown},
		{"commit bad conn", driver.ErrBadConn, true, store.ErrCommitUnknown},
		{"commit net reset", netReset, true, store.ErrCommitUnknown},
		{"commit cancelled", context.Canceled, true, store.ErrCommitUnknown},
		{"commit unique violation", pgErr("23505"), true, store.ErrRejected},
		{"commit undefined table", pgErr("42P01"), true, nil},
	}
	for _, tt := range tests {
		f := classify
		if tt.commit {
			f = classifyCommit
		}
		got := f(tt.err)
		for _, class := range []error{store.ErrRetryable, store.ErrCommitUnknown, store.ErrRejected} {
			if is := errors.Is(got, class); is != (class == tt.want) {
				t.Errorf("%s: %v: matches %v = %v", tt.name, got, class, is)
			}
		}
	}
	if classify(nil) != nil || classifyCommit(nil) != nil {
		t.Error("nil classified as non-nil")
	}
}

// TestShutdownPing uses each connection's private data and the same
// error hook that a copy of the config uses for LISTEN.
func TestShutdownPing(t *testing.T) {
	pc := &pgx.ConnConfig{}
	pc.OnPgError = func(_ *pgconn.PgConn, err *pgconn.PgError) bool { return err.Severity != "FATAL" }
	ping := watchShutdown(pc)
	listener := pc.Copy()
	a, b := map[string]any{}, map[string]any{}
	if ping(a, time.Second) || !ping(b, time.Second+1) {
		t.Fatal("changed pgx's normal idle ping threshold")
	}
	if !listener.OnPgError(nil, &pgconn.PgError{Severity: "ERROR", Code: "57P01"}) || ping(a, 0) {
		t.Fatal("ordinary statement error changed connection checks")
	}
	if listener.OnPgError(nil, &pgconn.PgError{Severity: "FATAL", Code: "28P01"}) || ping(b, 0) {
		t.Fatal("unrelated connection failure changed connection checks")
	}
	for _, code := range []string{"57P01", "57P02"} {
		if listener.OnPgError(nil, &pgconn.PgError{Severity: "FATAL", Code: code}) {
			t.Fatal("lost pgx's fatal error handling")
		}
		if !ping(a, 0) || ping(a, 0) || !ping(b, 0) || ping(b, 0) {
			t.Fatalf("each idle connection should be checked once after %s", code)
		}
	}
}
