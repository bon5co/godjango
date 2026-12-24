//go:build integration

package web

import "github.com/bon5co/godjango/internal/testdb"

func init() { sessDialects["postgres"] = testdb.Postgres }
