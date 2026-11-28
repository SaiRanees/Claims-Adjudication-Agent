package main

import "testing"

// TestCallsModel: the eval gets the key only for a record or live run.
func TestCallsModel(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--check"}, false},
		{[]string{"--mode", "replay"}, false},
		{[]string{"--mode", "record"}, true},
		{[]string{"-mode", "live"}, true},
		{[]string{"--mode=live"}, true},
		{[]string{"--mode=replay", "record"}, false},
		{[]string{"--half", "dev", "--mode"}, false},
		{[]string{"mode", "live"}, false},
	} {
		if got := callsModel(tc.args); got != tc.want {
			t.Errorf("callsModel(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
}
