package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
)

// restoreForeignKeysTimeout acota la restauración de foreign_keys. Se
// desacopla de la cancelación de ctx para restaurar siempre, pero no puede
// quedar bloqueada sin límite si la conexión no responde.
const restoreForeignKeysTimeout = 5 * time.Second

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migrate aplica las migraciones pendientes sobre db.
//
// Debe invocarse una sola vez al arrancar el coordinador, después de Open y
// antes de iniciar cualquier componente que use db (servidores, relay del
// outbox, reaper): desactiva foreign_keys en la única conexión del pool
// mientras corre. Tras migrar verifica foreign_key_check y quick_check, y
// falla si la base no está íntegra.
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
		// Restaurar aunque ctx esté cancelado, con un plazo propio.
		restoreCtx, cancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			restoreForeignKeysTimeout,
		)
		defer cancel()

		if restoreErr := setForeignKeys(restoreCtx, db, true); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore foreign keys: %w", restoreErr))
			return
		}

		// Solo se declara lista una base migrada y coherente: la comprobación
		// corre con foreign_keys ya restaurado y cubre también las corridas
		// sin migraciones pendientes.
		if err == nil {
			err = verifyDatabase(ctx, db)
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

// maxReportedProblems limita cuántos problemas de integridad se incluyen en
// el error para que el mensaje siga siendo legible.
const maxReportedProblems = 5

// verifyDatabase comprueba la base completa antes de declararla lista.
//
// PRAGMA foreign_key_check detecta filas huérfanas, que pueden existir porque
// las migraciones corren con foreign_keys desactivado o porque se insertaron
// fuera de la aplicación. PRAGMA quick_check valida la estructura de páginas
// y registros en O(N); a diferencia de integrity_check no verifica que el
// contenido de cada índice coincida con su tabla, lo que lo hace bastante más
// barato en un arranque que se repite en cada reinicio del coordinador.
func verifyDatabase(ctx context.Context, db *sql.DB) error {
	if err := checkDatabaseForeignKeys(ctx, db); err != nil {
		return err
	}

	return quickCheck(ctx, db)
}

// checkDatabaseForeignKeys reutiliza checkForeignKeys (la misma comprobación
// que usa la migración 00003) dentro de una transacción de solo lectura.
func checkDatabaseForeignKeys(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("integrity check: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := checkForeignKeys(ctx, tx); err != nil {
		return fmt.Errorf("integrity check: foreign key violation: %w", err)
	}

	return nil
}

func quickCheck(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA quick_check(%d)", maxReportedProblems))
	if err != nil {
		return fmt.Errorf("integrity check: quick_check: %w", err)
	}
	defer rows.Close()

	var results []string
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return fmt.Errorf("integrity check: quick_check: %w", err)
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("integrity check: quick_check: %w", err)
	}

	if len(results) != 1 || results[0] != "ok" {
		return fmt.Errorf("integrity check: quick_check failed: %s", strings.Join(results, "; "))
	}

	return nil
}
