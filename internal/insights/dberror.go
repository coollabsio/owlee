package insights

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"

	"github.com/coollabsio/owlee/internal/app"
)

// mapDB is 409 for a unique or foreign-key violation, as sqlx's
// is_unique_violation and is_foreign_key_violation see them. (map_db)
func mapDB(err error) error {
	if err == nil {
		return nil
	}
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) && (pgError.Code == "23505" || pgError.Code == "23503") {
		return conflict()
	}
	var sqliteError *sqlite.Error
	if errors.As(err, &sqliteError) {
		switch sqliteError.Code() {
		// SQLITE_CONSTRAINT_UNIQUE, SQLITE_CONSTRAINT_PRIMARYKEY, SQLITE_CONSTRAINT_FOREIGNKEY
		case 2067, 1555, 787:
			return conflict()
		}
	}
	return err
}

func conflict() error {
	return app.Conflict("That value is already in use, or it points at a missing record.")
}
