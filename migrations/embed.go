// Package migrations 는 순번 SQL 파일을 바이너리에 포함한다.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
