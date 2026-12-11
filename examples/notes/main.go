// notes is the sample tenant service for databases (ADR 0021). It reads the
// connection files Aegis mounts from the application's CloudNativePG
// database and connects over TLS, verifying the server against the mounted
// CA certificate and its host name.
//
//	notes migrate   creates the schema, under an advisory lock, idempotently
//	notes           serves:
//	                POST /notes         stores the request body as a note
//	                GET  /notes/summary the count, the last id and a checksum
//	                GET  /tls           whether this connection uses TLS
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// dir is where Aegis mounts the database's connection files
// (platform.DatabaseMountDir).
const dir = "/var/run/secrets/aegis/database"

// migrationLock is the advisory lock every Pod's migration takes, so
// replicas starting together migrate one at a time.
const migrationLock = 4242

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := connect(ctx)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if err := migrate(ctx, pool); err != nil {
			log.Fatal(err)
		}
		log.Print("migrated")
		return
	}
	if err := serve(ctx, pool); err != nil {
		log.Fatal(err)
	}
}

func read(name string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	return strings.TrimSpace(string(b)), err
}

// connect builds the connection from the mounted files, with TLS that
// verifies the server's certificate and host name (sslmode=verify-full).
func connect(ctx context.Context) (*pgxpool.Pool, error) {
	values := map[string]string{}
	for _, name := range []string{"host", "port", "dbname", "username", "password"} {
		v, err := read(name)
		if err != nil {
			return nil, err
		}
		values[name] = v
	}
	cfg, err := pgxpool.ParseConfig("")
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(values["port"], 10, 16)
	if err != nil {
		return nil, fmt.Errorf("port: %w", err)
	}
	ca, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("ca.crt holds no certificate")
	}
	c := cfg.ConnConfig
	c.Host, c.Port, c.Database, c.User, c.Password = values["host"], uint16(port), values["dbname"], values["username"], values["password"]
	c.TLSConfig = &tls.Config{RootCAs: roots, ServerName: values["host"], MinVersion: tls.VersionTLS12}
	c.Fallbacks = nil // never retry without TLS
	c.ConnectTimeout = 5 * time.Second
	cfg.MaxConns = 4
	return pgxpool.NewWithConfig(ctx, cfg)
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLock); err != nil {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLock) //nolint:errcheck // released with the session anyway
	_, err = conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS notes (
		id         bigserial PRIMARY KEY,
		body       text NOT NULL,
		created_at timestamptz NOT NULL DEFAULT clock_timestamp()
	)`)
	return err
}

type summary struct {
	Count    int64  `json:"count"`
	LastID   int64  `json:"lastID"`
	Checksum string `json:"checksum"`
	// LastCreated is when the newest note was committed, in RFC 3339 with
	// microseconds: a restore's data loss is measured against it.
	LastCreated string `json:"lastCreated"`
}

func serve(ctx context.Context, pool *pgxpool.Pool) error {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /notes", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil || len(body) == 0 {
			http.Error(w, "a note needs a body", http.StatusBadRequest)
			return
		}
		var id int64
		var created time.Time
		if err := pool.QueryRow(r.Context(), "INSERT INTO notes (body) VALUES ($1) RETURNING id, created_at", string(body)).Scan(&id, &created); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, map[string]any{"id": id, "created": created.UTC().Format(time.RFC3339Nano)})
	})
	mux.HandleFunc("GET /notes/summary", func(w http.ResponseWriter, r *http.Request) {
		var s summary
		var last *time.Time
		err := pool.QueryRow(r.Context(), `SELECT count(*), coalesce(max(id), 0),
			md5(coalesce(string_agg(id::text || ':' || body, ',' ORDER BY id), '')), max(created_at) FROM notes`).Scan(&s.Count, &s.LastID, &s.Checksum, &last)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if last != nil {
			s.LastCreated = last.UTC().Format(time.RFC3339Nano)
		}
		writeJSON(w, s)
	})
	mux.HandleFunc("GET /tls", func(w http.ResponseWriter, r *http.Request) {
		var ssl bool
		var version string
		if err := pool.QueryRow(r.Context(), "SELECT ssl, coalesce(version, '') FROM pg_stat_ssl WHERE pid = pg_backend_pid()").Scan(&ssl, &version); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, map[string]any{"ssl": ssl, "version": version})
	})
	srv := &http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown) //nolint:errcheck // exiting anyway
	}()
	log.Print("serving on :8080")
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the client went away
}
