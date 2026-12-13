package app

import (
	_ "embed"
	"strings"
)

// sourceVersion is the version reported by source builds. The version
// guard requires this file to increase with every production-code change.
//
//go:embed VERSION
var sourceVersion string

func buildVersion() string {
	return strings.TrimSpace(sourceVersion)
}
