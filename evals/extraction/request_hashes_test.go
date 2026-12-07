package extraction

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"flag"
	"os"
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

var updateRequestHashes = flag.Bool("update-request-hashes", false,
	"write testdata/request-hashes.golden.json from the replay instead of comparing; only when a change to a request is meant, since it needs a recording")

//go:embed testdata/request-hashes.golden.json
var requestHashesGolden []byte

// claimRequests are one dev claim's request hashes, in the order they were
// asked.
type claimRequests struct {
	Classifier []string `json:"classifier"`
	Loop       []string `json:"loop"`
}

// TestDevRequestHashes pins every request the line classifier and the agent
// loop make for the dev half's 57 claims (week 7, session 3). A change that
// reaches a request, such as to normalisation or the projection, shows here by
// claim, before it is only a cassette miss.
func TestDevRequestHashes(t *testing.T) {
	items, _ := devClassifierItems(t)
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassetteDir), Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	single, err := ClassifyAll(t.Context(), client, cfg, items)
	if err != nil {
		t.Fatal(err)
	}
	loops, _ := replayLoops(t, agent.DefaultLimits)
	if len(single.Misses) != pendingLineClassifier || len(loops.Misses) != pendingAgentLoop {
		t.Fatalf("%d classifier and %d loop misses on %s and %s: the hashes of an unanswered claim aren't all known",
			len(single.Misses), len(loops.Misses), jobs.JobLineClassifier, agent.JobAgentLoop)
	}

	got := map[string]claimRequests{}
	for _, r := range single.Results {
		c := got[r.Item.Packet]
		for _, a := range r.Got.Attempts {
			c.Classifier = append(c.Classifier, a.Hash)
		}
		got[r.Item.Packet] = c
	}
	for _, r := range loops.Results {
		c := got[r.Item.Packet]
		c.Loop = slices.Clone(r.Run.Hashes)
		got[r.Item.Packet] = c
	}
	if len(got) != 57 {
		t.Fatalf("%d dev claims, want 57", len(got))
	}
	encoded, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	if *updateRequestHashes {
		if err := os.WriteFile("testdata/request-hashes.golden.json", encoded, 0o644); err != nil { //nolint:gosec // a committed test fixture, world-readable like the others
			t.Fatal(err)
		}
		t.Logf("wrote testdata/request-hashes.golden.json (%d bytes)", len(encoded))
		return
	}
	if bytes.Equal(encoded, requestHashesGolden) {
		return
	}
	var want map[string]claimRequests
	if err := json.Unmarshal(requestHashesGolden, &want); err != nil {
		t.Fatal(err)
	}
	for id, g := range got {
		w := want[id]
		if !slices.Equal(g.Classifier, w.Classifier) {
			t.Errorf("%s: the classifier's requests moved", id)
		}
		if !slices.Equal(g.Loop, w.Loop) {
			t.Errorf("%s: the loop's requests moved", id)
		}
	}
	for id := range want {
		if _, ok := got[id]; !ok {
			t.Errorf("%s is pinned and no longer asked about", id)
		}
	}
	if !t.Failed() {
		t.Error("testdata/request-hashes.golden.json isn't in its canonical encoding")
	}
}
