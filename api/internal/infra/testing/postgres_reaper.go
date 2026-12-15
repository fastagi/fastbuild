package testing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

const (
	// postgresStaleAge is how old a helper-owned resource must be before another
	// process may reap it. It is far above any normal test run, so resources of
	// runs that started before this helper held a liveness lock stay safe too.
	postgresStaleAge = time.Hour
	// postgresLivenessLockClass is the advisory lock namespace ("fbtg") in which
	// every test process holds a shared lock on its own pid.
	postgresLivenessLockClass = 0x66627467
)

// postgresResourcePattern matches only names produced by postgresResourceName:
// fastbuild_<kind>_<pid>_<unix nanos>_<sequence>.
var postgresResourcePattern = regexp.MustCompile(`^fastbuild_(database|schema|template)_(\d+)_(\d+)_(\d+)$`)

type postgresResource struct {
	name      string
	kind      string
	pid       int
	createdAt time.Time
}

func parsePostgresResourceName(name string) (postgresResource, bool) {
	match := postgresResourcePattern.FindStringSubmatch(name)
	if match == nil {
		return postgresResource{}, false
	}
	pid, err := strconv.ParseInt(match[2], 10, 32)
	if err != nil {
		return postgresResource{}, false
	}
	nanos, err := strconv.ParseInt(match[3], 10, 64)
	if err != nil {
		return postgresResource{}, false
	}
	return postgresResource{name: name, kind: match[1], pid: int(pid), createdAt: time.Unix(0, nanos)}, true
}

// holdPostgresLiveness pins one session that holds a shared advisory lock on pid.
// The lock lives as long as that session: closing the returned handle only returns
// the session to its pool, so the lock is released when the pool closes or the
// process dies. PostgreSQL does that by itself, so a killed run never looks alive.
func holdPostgresLiveness(ctx context.Context, pool *sql.DB, pid int) (*sql.Conn, error) {
	conn, err := pool.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("pin PostgreSQL liveness session: %w", err)
	}
	if _, err := conn.ExecContext(
		ctx, `SELECT pg_advisory_lock_shared($1::integer, $2::integer)`, postgresLivenessLockClass, pid,
	); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("hold PostgreSQL liveness lock: %w", err)
	}
	return conn, nil
}

// reapStalePostgresResources drops test databases, templates, and schemas left by
// killed runs and returns the names it dropped. A resource is dropped only when
// all of these hold:
//
//   - its name has exactly the shape this helper generates;
//   - it is not the DSN's own database and does not belong to this process;
//   - the timestamp in its name is older than staleAge;
//   - no live process holds the liveness lock for the pid in its name;
//   - for a database, nobody is connected to it (the drop is not forced).
func reapStalePostgresResources(
	ctx context.Context,
	pool *sql.DB,
	dsnDatabase string,
	selfPID int,
	now time.Time,
	staleAge time.Duration,
) ([]string, error) {
	conn, err := pool.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("pin PostgreSQL reaper session: %w", err)
	}
	defer func() { _ = conn.Close() }()

	databases, err := queryPostgresNames(ctx, conn, `SELECT datname FROM pg_database WHERE datname LIKE 'fastbuild\_%'`)
	if err != nil {
		return nil, err
	}
	schemas, err := queryPostgresNames(ctx, conn, `SELECT nspname FROM pg_namespace WHERE nspname LIKE 'fastbuild\_schema\_%'`)
	if err != nil {
		return nil, err
	}

	staleByPID := map[int][]postgresResource{}
	stale := append(
		stalePostgresResources(databases, false, dsnDatabase, selfPID, now, staleAge),
		stalePostgresResources(schemas, true, dsnDatabase, selfPID, now, staleAge)...,
	)
	for _, resource := range stale {
		staleByPID[resource.pid] = append(staleByPID[resource.pid], resource)
	}

	var dropped []string
	var failures []error
	for pid, resources := range staleByPID {
		var free bool
		if err := conn.QueryRowContext(
			ctx, `SELECT pg_try_advisory_lock($1::integer, $2::integer)`, postgresLivenessLockClass, pid,
		).Scan(&free); err != nil {
			return dropped, fmt.Errorf("probe PostgreSQL liveness lock: %w", err)
		}
		if !free {
			continue
		}
		for _, resource := range resources {
			statement := `DROP SCHEMA IF EXISTS "` + resource.name + `" CASCADE`
			if resource.kind != postgresKindSchema {
				// A database somebody is connected to is in use whatever its name says.
				// Checking first also avoids the seconds DROP DATABASE waits on sessions.
				var sessions int
				if err := conn.QueryRowContext(
					ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = $1`, resource.name,
				).Scan(&sessions); err != nil {
					failures = append(failures, fmt.Errorf("count sessions on stale %s: %w", resource.name, err))
					continue
				}
				if sessions > 0 {
					continue
				}
				statement = `DROP DATABASE IF EXISTS "` + resource.name + `"`
			}
			if _, err := conn.ExecContext(ctx, statement); err != nil {
				failures = append(failures, fmt.Errorf("drop stale %s: %w", resource.name, err))
				continue
			}
			dropped = append(dropped, resource.name)
		}
		if _, err := conn.ExecContext(
			ctx, `SELECT pg_advisory_unlock($1::integer, $2::integer)`, postgresLivenessLockClass, pid,
		); err != nil {
			return dropped, fmt.Errorf("release PostgreSQL liveness probe: %w", err)
		}
	}
	return dropped, errors.Join(failures...)
}

// stalePostgresResources is the reaper's whole selection rule. Names come from
// either pg_database or pg_namespace; a name whose kind belongs to the other
// catalog is ignored, so a schema-kind name is never dropped as a database.
func stalePostgresResources(
	names []string,
	schemas bool,
	dsnDatabase string,
	selfPID int,
	now time.Time,
	staleAge time.Duration,
) []postgresResource {
	var stale []postgresResource
	for _, name := range names {
		resource, ok := parsePostgresResourceName(name)
		if !ok || (resource.kind == postgresKindSchema) != schemas {
			continue
		}
		if name == dsnDatabase || resource.pid == selfPID || now.Sub(resource.createdAt) < staleAge {
			continue
		}
		stale = append(stale, resource)
	}
	return stale
}

func queryPostgresNames(ctx context.Context, conn *sql.Conn, query string) ([]string, error) {
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list PostgreSQL test resources: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan PostgreSQL test resource: %w", err)
		}
		names = append(names, name)
	}
	return names, rows.Err()
}
