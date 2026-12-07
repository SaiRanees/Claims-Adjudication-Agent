package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// TestTheDevSubjectsAreNotTestPrincipals (ADR 0026): `dev app` runs with SKIP_TEST_CLAIMS on, so
// a claim made by web-test, the demo or a `dev token` default must not start with the test
// prefix, or its workflow would never start and the queue would not show it.
func TestTheDevSubjectsAreNotTestPrincipals(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), ".env")
	secret := []byte("0123456789abcdef0123456789abcdef")
	if err := os.WriteFile(envFile, append([]byte("AUTH_JWT_SECRET="), secret...), 0o600); err != nil {
		t.Fatal(err)
	}
	auth, err := platform.NewAuthenticator(secret, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	subjects := []string{webTestSubject, webReviewerSubject, demoSubject}
	for _, role := range []platform.Role{platform.RoleSubmitter, platform.RoleReviewer, platform.RoleAdmin} {
		var out strings.Builder
		if err := mintToken(envFile, []string{string(role)}, &out, time.Now); err != nil {
			t.Fatal(err)
		}
		p, err := auth.Authenticate(strings.TrimSpace(out.String()))
		if err != nil {
			t.Fatal(err)
		}
		subjects = append(subjects, p.Subject)
	}
	for _, s := range subjects {
		if s == "" || strings.HasPrefix(s, platform.TestPrincipalPrefix) {
			t.Errorf("subject %q would be treated as a test principal", s)
		}
	}
}

// TestOnlyTheAPIAndRelaySkipTestClaims (ADR 0026): compose.yaml, the dev stack, turns
// SKIP_TEST_CLAIMS on for the api and relay services and no other.
func TestOnlyTheAPIAndRelaySkipTestClaims(t *testing.T) {
	compose, err := os.ReadFile(filepath.Join("..", "..", "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var service string
	set := map[string]string{}
	for _, line := range strings.Split(toLF(string(compose)), "\n") {
		if name, ok := strings.CutSuffix(line, ":"); ok && strings.HasPrefix(name, "  ") && !strings.HasPrefix(name, "   ") {
			service = strings.TrimSpace(name)
		}
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "SKIP_TEST_CLAIMS:"); ok {
			set[service] = strings.TrimSpace(v)
		}
	}
	const want = "${SKIP_TEST_CLAIMS:-true}"
	if len(set) != 2 || set["api"] != want || set["relay"] != want {
		t.Errorf("compose.yaml sets SKIP_TEST_CLAIMS as %v, want %s on api and relay only", set, want)
	}
}
