package llm

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"
)

// cassetteDirs are every place the repository commits cassettes: the dev half's, the fixtures'
// and the smoke cassettes.
var cassetteDirs = []string{
	"../../evals/extraction/cassettes",
	"../../evals/extraction/fixtures/cassettes",
	"../extraction/testdata/cassettes",
}

// TestEveryCommittedCassetteStillHashesToItsName: each committed cassette's recorded request
// summary, decoded into today's RequestSummary (unknown fields refused) and encoded again,
// is the same bytes as recorded and hashes to the cassette's file name. So adding tools and
// turns to the summary moved no recorded request (ADR 0020), whatever the count is today.
func TestEveryCommittedCassetteStillHashesToItsName(t *testing.T) {
	total := 0
	for _, dir := range cassetteDirs {
		n := 0
		fsys := os.DirFS(dir)
		err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || path.Ext(p) != ".json" {
				return err
			}
			raw, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			var file struct {
				Hash    string          `json:"hash"`
				Request json.RawMessage `json:"request"`
			}
			if err := json.Unmarshal(raw, &file); err != nil {
				t.Errorf("%s: %v", p, err)
				return nil
			}
			dec := json.NewDecoder(bytes.NewReader(file.Request))
			dec.DisallowUnknownFields()
			var sum RequestSummary
			if err := dec.Decode(&sum); err != nil {
				t.Errorf("%s: its request doesn't decode into today's summary: %v", p, err)
				return nil
			}
			again, err := json.Marshal(sum)
			if err != nil {
				return err
			}
			var recorded bytes.Buffer
			if err := json.Compact(&recorded, file.Request); err != nil {
				return err
			}
			if !bytes.Equal(again, recorded.Bytes()) {
				t.Errorf("%s: its request encodes differently today:\n recorded %s\n now      %s", p, recorded.Bytes(), again)
			}
			hash, err := sum.Hash()
			if err != nil {
				return err
			}
			name := strings.TrimSuffix(path.Base(p), ".json")
			if hash != name || file.Hash != name {
				t.Errorf("%s: its request hashes to %s and it names %s", p, hash, file.Hash)
			}
			n++
			return nil
		})
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if n == 0 {
			t.Errorf("%s holds no cassette", dir)
		}
		t.Logf("%s: %d cassettes re-hashed", dir, n)
		total += n
	}
	t.Logf("%d committed cassettes in all, each hashing to its own name", total)
}
