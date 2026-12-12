package configs

import _ "embed"

// DefaultCatalogYAML is the built-in declarative engine & model catalog.
//
//go:embed catalog.yaml
var DefaultCatalogYAML []byte
