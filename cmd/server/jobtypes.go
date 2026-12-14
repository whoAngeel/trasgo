package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/storage/sqlite"
)

// enabledJobTypesEnv configura los tipos de job habilitados en el despliegue.
const enabledJobTypesEnv = "COORDINATOR_ENABLED_JOB_TYPES"

// defaultEnabledJobTypes se usa cuando la variable no está definida.
var defaultEnabledJobTypes = []job.Type{job.TypeSimulation, job.TypeMatmul}

// errInvalidEnabledJobTypes envuelve cualquier error de configuración de
// COORDINATOR_ENABLED_JOB_TYPES; el coordinador no arranca si ocurre.
var errInvalidEnabledJobTypes = errors.New("invalid enabled job types")

// configError conserva un mensaje explícito para el operador y permite
// identificar la categoría con errors.Is.
type configError struct{ msg string }

func (e *configError) Error() string { return e.msg }

func (e *configError) Is(target error) bool {
	return target == errInvalidEnabledJobTypes
}

func invalidEnabledJobTypes(format string, args ...any) error {
	return &configError{msg: fmt.Sprintf(format, args...)}
}

// loadEnabledJobTypes lee COORDINATOR_ENABLED_JOB_TYPES mediante lookup.
//
// Si la variable no existe se usan los tipos por defecto (simulation,
// matmul). Si existe se exige una lista separada por comas, sin entradas
// vacías, sin duplicados y solo con tipos conocidos por el dominio. Un valor
// vacío explícito es un error: deshabilitar todos los tipos no es una
// configuración útil y suele indicar un error de despliegue.
func loadEnabledJobTypes(lookup func(string) (string, bool)) ([]job.Type, error) {
	raw, ok := lookup(enabledJobTypesEnv)
	if !ok {
		out := make([]job.Type, len(defaultEnabledJobTypes))
		copy(out, defaultEnabledJobTypes)
		return out, nil
	}

	if strings.TrimSpace(raw) == "" {
		return nil, invalidEnabledJobTypes("%s is set but empty", enabledJobTypesEnv)
	}

	parts := strings.Split(raw, ",")
	types := make([]job.Type, 0, len(parts))
	seen := make(map[job.Type]struct{}, len(parts))

	for i, part := range parts {
		t := job.Type(strings.TrimSpace(part))

		if t == "" {
			return nil, invalidEnabledJobTypes(
				"%s: empty entry at position %d", enabledJobTypesEnv, i+1,
			)
		}
		if !job.IsKnownType(t) {
			return nil, invalidEnabledJobTypes(
				"%s: unknown job type %q (known: %s)",
				enabledJobTypesEnv, t, joinTypes(job.KnownTypes(), ", "),
			)
		}
		if _, dup := seen[t]; dup {
			return nil, invalidEnabledJobTypes(
				"%s: duplicate job type %q", enabledJobTypesEnv, t,
			)
		}

		seen[t] = struct{}{}
		types = append(types, t)
	}

	return types, nil
}

func joinTypes(types []job.Type, sep string) string {
	parts := make([]string, len(types))
	for i, t := range types {
		parts[i] = string(t)
	}

	return strings.Join(parts, sep)
}

// nonTerminalTypeCounter es la consulta de solo lectura que usa el reporte de
// arranque.
type nonTerminalTypeCounter interface {
	CountNonTerminalJobsOutsideTypes(
		ctx context.Context,
		enabled []job.Type,
	) ([]sqlite.TypeCount, error)
}

// incompatibleJobWarnings describe los jobs no terminales cuyo tipo no está
// habilitado. Solo reporta: no cambia estados, no marca jobs como failed ni
// confirma mensajes de JetStream. Resolverlos requiere una política durable
// explícita que todavía no existe.
func incompatibleJobWarnings(
	ctx context.Context,
	counter nonTerminalTypeCounter,
	enabled []job.Type,
) ([]string, error) {
	counts, err := counter.CountNonTerminalJobsOutsideTypes(ctx, enabled)
	if err != nil {
		return nil, err
	}

	warnings := make([]string, 0, len(counts))
	for _, c := range counts {
		warnings = append(warnings, fmt.Sprintf(
			"inconsistent configuration: %d non-terminal job(s) of type %q "+
				"are not enabled by %s=%s; they are left untouched "+
				"(no state change, no JetStream ack) and may block the "+
				"shared queue until resolved manually",
			c.Count, c.Type, enabledJobTypesEnv, joinTypes(enabled, ","),
		))
	}

	return warnings, nil
}
