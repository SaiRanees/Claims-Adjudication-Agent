package extraction

import (
	"context"
	"sync"
	"testing"
)

// cassetteDir holds the dev half's recorded model answers, one file per
// request as <job>/<hash>.json. They change only through a record run
// (CLAUDE.md, rule 9), and no test-half request ever has one.
const cassetteDir = "cassettes"

var (
	devOnce    sync.Once
	devPackets []Packet
	devErr     error
)

// preparedDevHalf renders every dev-half packet and prepares its pages, once
// per test binary. It never renders a test-half packet.
func preparedDevHalf(t *testing.T) []Packet {
	t.Helper()
	devOnce.Do(func() { devPackets, devErr = PreparePackets(context.Background(), HalfDev, false) })
	if devErr != nil {
		t.Fatal(devErr)
	}
	return devPackets
}
