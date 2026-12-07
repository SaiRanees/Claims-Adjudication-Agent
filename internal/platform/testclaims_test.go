package platform_test

import (
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// TestSkipTestClaimsSetting: the API and the relay read SKIP_TEST_CLAIMS alike, it is off
// unless set, and a value that is neither true nor false stops the service (ADR 0026).
func TestSkipTestClaimsSetting(t *testing.T) {
	relayEnv := map[string]string{"DATABASE_URL": "postgres://claims_app@db:5432/claims", "TEMPORAL_ADDRESS": "temporal:7233", "TEMPORAL_NAMESPACE": "claims"}
	for _, tt := range []struct {
		value    string
		want     bool
		errNames []string
	}{
		{value: "", want: false},
		{value: "false", want: false},
		{value: "true", want: true},
		{value: "yes", errNames: []string{"SKIP_TEST_CLAIMS"}},
		{value: "TRUE ", errNames: []string{"SKIP_TEST_CLAIMS"}},
		{value: "1", errNames: []string{"SKIP_TEST_CLAIMS"}},
	} {
		t.Run(tt.value, func(t *testing.T) {
			relayCfg, err := platform.LoadRelayConfig(env(setVar(relayEnv, "SKIP_TEST_CLAIMS", tt.value)))
			checkErr(t, err, tt.errNames)
			if err == nil && relayCfg.SkipTestClaims != tt.want {
				t.Errorf("relay SkipTestClaims = %v, want %v", relayCfg.SkipTestClaims, tt.want)
			}
			apiCfg, err := platform.LoadAPIConfig(apiEnv(map[string]string{"DATABASE_URL": "postgres://claims_app@db:5432/claims", "SKIP_TEST_CLAIMS": tt.value}))
			checkErr(t, err, tt.errNames)
			if err == nil && apiCfg.SkipTestClaims != tt.want {
				t.Errorf("api SkipTestClaims = %v, want %v", apiCfg.SkipTestClaims, tt.want)
			}
		})
	}
}
