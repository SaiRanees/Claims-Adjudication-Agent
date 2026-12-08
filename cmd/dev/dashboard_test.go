package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The dashboard role has one definition (ADR 0027): 01-roles.sql includes it on an empty volume
// and in CI, and `dev up` and `dev migrate` run the same file, as compose.yaml mounts it, on a
// volume that already exists. No password is on that command line.
func TestDashboardRoleHasOneDefinition(t *testing.T) {
	read := func(path ...string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, path...)...))
		if err != nil {
			t.Fatal(err)
		}
		return toLF(string(b))
	}
	if !strings.Contains(read("db", "init", "01-roles.sql"), "\n\\ir dashboard/role.sql\n") {
		t.Error("01-roles.sql doesn't include dashboard/role.sql")
	}
	if !strings.Contains(read("compose.yaml"), "./db/init:/docker-entrypoint-initdb.d:ro") {
		t.Error("compose.yaml doesn't mount db/init where the dev tool runs the role script")
	}
	read("db", "init", "dashboard", "role.sql")

	want := []string{"exec", "-T", "postgres", "psql", "-X", "-q", "-U", "postgres", "-d", "postgres",
		"-f", "/docker-entrypoint-initdb.d/dashboard/role.sql"}
	if !slices.Equal(dashboardRoleArgs, want) {
		t.Errorf("dashboardRoleArgs = %v, want %v", dashboardRoleArgs, want)
	}
}
