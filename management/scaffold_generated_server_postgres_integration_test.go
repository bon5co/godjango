//go:build integration

package management

import "testing"

func TestGeneratedHomePageSaysWhoIsSignedInOnPostgreSQL(t *testing.T) {
	schema := newPostgresSchema(t)
	root := generateShape(t, projectShape{"postgres", false})
	genExerciseHomePage(t, root, []string{"DATABASE_URL=" + schema.dsn})
}
