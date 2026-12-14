package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migrate aplica las migraciones pendientes sobre db.
//
// Debe invocarse una sola vez al arrancar el coordinador, después de Open.
func Migrate(ctx context.Context, db *sql.DB) error {
	return runMigrations(ctx, db, func(ctx context.Context, p *goose.Provider) error {
		_, err := p.Up(ctx)
		return err
	})
}

// newMigrationProvider arma el provider de goose con las migraciones SQL
// embebidas y las migraciones Go del paquete. No usa el registro global de
// goose.
func newMigrationProvider(db *sql.DB) (*goose.Provider, error) {
	fsys, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("open embedded migrations: %w", err)
	}

	provider, err := goose.NewProvider(
		goose.DialectSQLite3,
		db,
		fsys,
		goose.WithDisableGlobalRegistry(true),
		goose.WithGoMigrations(addMatmulJobTypeMigration()),
	)
	if err != nil {
		return nil, fmt.Errorf("create goose provider: %w", err)
	}

	return provider, nil
}

// runMigrations ejecuta run con foreign_keys desactivado y lo restaura
// siempre, también ante errores o cancelación de ctx.
//
// Reconstruir una tabla referenciada (procedimiento de 12 pasos de SQLite)
// exige foreign_keys=OFF, y ese PRAGMA no tiene efecto dentro de una
// transacción, así que se fija antes de que goose abra la suya. goose no
// acepta un *sql.Conn: depende de que db tenga una sola conexión
// (SetMaxOpenConns(1) en Open), de modo que el PRAGMA, la conexión que goose
// fija para la corrida y la restauración usan la misma conexión. Si la
// conexión se reemplazara, la nueva nace con foreign_keys=ON y la migración
// que lo requiere falla sin aplicar nada.
//
// Cada migración transaccional se confirma junto con su fila de versión o
// se revierte entera, por lo que tras un fallo basta con quitar la causa y
// volver a llamar a Migrate.
func runMigrations(
	ctx context.Context,
	db *sql.DB,
	run func(ctx context.Context, p *goose.Provider) error,
) (err error) {
	if maxOpen := db.Stats().MaxOpenConnections; maxOpen != 1 {
		return fmt.Errorf("migrate: database must use exactly one connection, got max open %d", maxOpen)
	}

	provider, err := newMigrationProvider(db)
	if err != nil {
		return err
	}

	defer func() {
		// Restaurar aunque ctx esté cancelado.
		restoreCtx := context.WithoutCancel(ctx)
		if restoreErr := setForeignKeys(restoreCtx, db, true); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore foreign keys: %w", restoreErr))
		}
	}()

	if err := setForeignKeys(ctx, db, false); err != nil {
		return fmt.Errorf("disable foreign keys: %w", err)
	}

	if err := run(ctx, provider); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	return nil
}

// setForeignKeys fija PRAGMA foreign_keys y verifica el valor leído. Un
// PRAGMA emitido dentro de una transacción abierta se ignora, y la lectura lo
// detecta.
func setForeignKeys(ctx context.Context, db *sql.DB, enabled bool) error {
	want := 0
	if enabled {
		want = 1
	}

	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA foreign_keys = %d", want)); err != nil {
		return err
	}

	var got int
	if err := db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&got); err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("foreign_keys = %d, want %d", got, want)
	}

	return nil
}
