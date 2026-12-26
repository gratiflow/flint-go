package gouploads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
)

// CheckUploadStorage inspects the host database for GoUploads table presence and
// verifies that files_slug_idx (when present) is unique, surfacing compatibility
// issues to flint:doctor without modifying schema or stored files.
func (b *Bridge) CheckUploadStorage(ctx context.Context, strict bool) []resource.UploadDoctorCheck {
	return inspectGoUploadsStorage(ctx, strict)
}

func (u *Uploads) doctorChecks(ctx context.Context, strict bool) []flint.DoctorCheck {
	raw := inspectGoUploadsStorage(ctx, strict)
	checks := make([]flint.DoctorCheck, 0, len(raw))
	for _, c := range raw {
		checks = append(checks, flint.DoctorCheck{
			ID:      c.ID,
			Status:  c.Status,
			Message: c.Message,
			Details: c.Details,
		})
	}
	return checks
}

const (
	doctorSchemaCheckID = "storage.gouploads.schema"
	doctorIndexCheckID  = "storage.gouploads.index"
	doctorStatusOK      = "ok"
	doctorStatusWarn    = "warn"
	doctorStatusFail    = "fail"
)

func inspectGoUploadsStorage(ctx context.Context, strict bool) []resource.UploadDoctorCheck {
	conn := optionalDB(ctx)
	if conn == nil {
		return nil
	}
	hasFiles, err := schema.HasTable(ctx, "files")
	if err != nil {
		return []resource.UploadDoctorCheck{{
			ID:      doctorSchemaCheckID,
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("Could not inspect GoUploads files table: %v", err),
		}}
	}
	if !hasFiles {
		status := doctorStatusWarn
		if strict {
			status = doctorStatusFail
		}
		return []resource.UploadDoctorCheck{{
			ID:      doctorSchemaCheckID,
			Status:  status,
			Message: "GoUploads table \"files\" does not exist yet (run migrations before uploading)",
		}}
	}
	unique, found, err := checkFilesSlugIndexUnique(ctx, conn)
	if err != nil {
		return []resource.UploadDoctorCheck{{
			ID:      doctorIndexCheckID,
			Status:  doctorStatusWarn,
			Message: fmt.Sprintf("Could not verify files_slug_idx uniqueness: %v", err),
		}}
	}
	if found && !unique {
		status := doctorStatusWarn
		if strict {
			status = doctorStatusFail
		}
		return []resource.UploadDoctorCheck{{
			ID:      doctorIndexCheckID,
			Status:  status,
			Message: "Existing index files_slug_idx on table \"files\" is not UNIQUE; recreate it as a unique index before adoption",
		}}
	}
	return []resource.UploadDoctorCheck{{
		ID:      doctorSchemaCheckID,
		Status:  doctorStatusOK,
		Message: fmt.Sprintf("GoUploads \"files\" table verified (%s)", conn.Dialect()),
	}}
}

func optionalDB(ctx context.Context) (conn *db.DB) {
	defer func() {
		if recover() != nil {
			conn = nil
		}
	}()
	return db.From(ctx).Writer()
}

func checkFilesSlugIndexUnique(ctx context.Context, conn *db.DB) (unique, found bool, err error) {
	pool := conn.Pool()
	if pool == nil {
		return false, false, nil
	}
	switch conn.Dialect() {
	case db.Postgres:
		var isUnique bool
		err = pool.QueryRowContext(ctx, `
			SELECT i.indisunique
			FROM pg_index i
			JOIN pg_class idx ON idx.oid = i.indexrelid
			JOIN pg_class tbl ON tbl.oid = i.indrelid
			WHERE tbl.relname = 'files' AND idx.relname = 'files_slug_idx' AND pg_table_is_visible(tbl.oid)
			LIMIT 1
		`).Scan(&isUnique)
		if errors.Is(err, sql.ErrNoRows) {
			return false, false, nil
		}
		return isUnique, err == nil, err
	case db.SQLite:
		rows, qErr := pool.QueryContext(ctx, `PRAGMA index_list('files')`)
		if qErr != nil {
			return false, false, qErr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var seq int
			var name, origin string
			var u, partial int
			if scanErr := rows.Scan(&seq, &name, &u, &origin, &partial); scanErr != nil {
				return false, false, scanErr
			}
			if strings.EqualFold(name, "files_slug_idx") {
				return u != 0, true, nil
			}
		}
		return false, false, rows.Err()
	case db.MySQL:
		var nonUnique int
		err = pool.QueryRowContext(ctx, `
			SELECT NON_UNIQUE
			FROM information_schema.STATISTICS
			WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'files' AND INDEX_NAME = 'files_slug_idx'
			LIMIT 1
		`).Scan(&nonUnique)
		if errors.Is(err, sql.ErrNoRows) {
			return false, false, nil
		}
		return nonUnique == 0, err == nil, err
	default:
		return false, false, nil
	}
}
