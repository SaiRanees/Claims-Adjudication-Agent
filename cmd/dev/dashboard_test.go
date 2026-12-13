package main

import (
	"os"
	"path/filepath"
	"regexp"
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

// Grafana's files (ADR 0027): each is mounted on its own, so the image's provisioning stays;
// every query reads a reporting view through the one data source; and a broken query or a
// missing row never reads as all clear.
func TestGrafanaProvisioning(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		return toLF(string(b))
	}
	compose := read("compose.yaml")
	for file, target := range map[string]string{
		"datasource.yaml":       "/otel-lgtm/grafana/conf/provisioning/datasources/claims.yaml",
		"dashboards.yaml":       "/otel-lgtm/grafana/conf/provisioning/dashboards/claims.yaml",
		"alerts.yaml":           "/otel-lgtm/grafana/conf/provisioning/alerting/claims.yaml",
		"claims-dashboard.json": "/otel-lgtm/claims-dashboards/claims.json",
	} {
		if mount := "./deploy/grafana/" + file + ":" + target + ":ro"; !strings.Contains(compose, mount) {
			t.Errorf("compose.yaml doesn't mount %s", mount)
		}
	}
	source := read("deploy/grafana/datasource.yaml")
	for _, want := range []string{"uid: claims-postgres", "user: claims_dashboard", "password: $CLAIMS_DASHBOARD_PASSWORD"} {
		if !strings.Contains(source, want) {
			t.Errorf("datasource.yaml lacks %q", want)
		}
	}
	alerts := read("deploy/grafana/alerts.yaml")
	if n := strings.Count(alerts, "\n      - uid: "); n != 4 {
		t.Errorf("alerts.yaml has %d rules, want 4", n)
	}
	// Each rule links to a panel of the dashboard, and the panel must be there.
	dashboard := read("deploy/grafana/claims-dashboard.json")
	for _, m := range regexp.MustCompile(`__panelId__: "(\d+)"`).FindAllStringSubmatch(alerts, -1) {
		if !strings.Contains(dashboard, `"id": `+m[1]+",") {
			t.Errorf("alerts.yaml links to panel %s, which claims-dashboard.json lacks", m[1])
		}
	}
	for _, bad := range []string{"noDataState: OK", "execErrState: OK", "KeepLast"} {
		if strings.Contains(alerts, bad) {
			t.Errorf("alerts.yaml has %q, which would read a broken query as all clear", bad)
		}
	}
	tables := regexp.MustCompile(`(?i)\b(?:from|join)\s+([a-z_.]+)`)
	for _, file := range []string{"deploy/grafana/alerts.yaml", "deploy/grafana/claims-dashboard.json"} {
		found := tables.FindAllStringSubmatch(read(file), -1)
		if len(found) == 0 {
			t.Errorf("%s has no query", file)
		}
		for _, m := range found {
			if !strings.HasPrefix(m[1], "reporting.") {
				t.Errorf("%s reads %s, not a reporting view", file, m[1])
			}
		}
	}
}
