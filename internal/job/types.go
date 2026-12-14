package job

// knownTypes enumera los tipos de job que conoce el dominio, en orden
// estable. Un tipo conocido no implica que esté habilitado en un despliegue
// ni que algún worker conectado lo anuncie como capacidad.
var knownTypes = []Type{
	TypeSimulation,
	TypeOCR,
	TypeDetection,
	TypeMatmul,
}

// KnownTypes devuelve una copia de los tipos conocidos por el dominio.
func KnownTypes() []Type {
	out := make([]Type, len(knownTypes))
	copy(out, knownTypes)

	return out
}

// IsKnownType indica si t es un tipo conocido por el dominio. La comparación
// es exacta: no recorta espacios ni ignora mayúsculas.
func IsKnownType(t Type) bool {
	for _, known := range knownTypes {
		if t == known {
			return true
		}
	}

	return false
}
