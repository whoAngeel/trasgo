package sqlite

import (
	"context"
	"fmt"
	"strings"

	"github.com/whoAngeel/worker/internal/job"
)

// TypeCount es el número de jobs de un tipo.
type TypeCount struct {
	Type  job.Type
	Count int
}

// CountNonTerminalJobsOutsideTypes cuenta, agrupados por tipo y ordenados por
// nombre, los jobs no terminales (pending, assigned, running) cuyo tipo no
// está en enabled.
//
// Es una consulta de solo lectura: sirve para reportar configuraciones
// inconsistentes durante el arranque. No cambia estados ni toca el outbox.
func (s *JobStore) CountNonTerminalJobsOutsideTypes(
	ctx context.Context,
	enabled []job.Type,
) ([]TypeCount, error) {
	query := `
		SELECT type, COUNT(*)
		FROM jobs
		WHERE state IN (?, ?, ?)`

	args := []any{
		string(job.StatePending),
		string(job.StateAssigned),
		string(job.StateRunning),
	}

	if len(enabled) > 0 {
		placeholders := strings.TrimSuffix(
			strings.Repeat("?, ", len(enabled)), ", ",
		)
		query += ` AND type NOT IN (` + placeholders + `)`

		for _, t := range enabled {
			args = append(args, string(t))
		}
	}

	query += ` GROUP BY type ORDER BY type`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("count non-terminal jobs by type: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var counts []TypeCount
	for rows.Next() {
		var (
			typ   string
			count int
		)
		if err := rows.Scan(&typ, &count); err != nil {
			return nil, fmt.Errorf("scan job type count: %w", err)
		}
		counts = append(counts, TypeCount{Type: job.Type(typ), Count: count})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate job type counts: %w", err)
	}

	return counts, nil
}
