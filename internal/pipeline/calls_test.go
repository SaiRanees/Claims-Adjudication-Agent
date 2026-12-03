package pipeline

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// TestAStoredResponseKeepsItsCalls: an agent turn read back from the object store gives the
// calls the live turn made, signatures included, so the next turn's request is the one the
// live run would have built; a response with no calls encodes as it did before the loop.
func TestAStoredResponseKeepsItsCalls(t *testing.T) {
	tests := []struct {
		name     string
		res      llm.Response
		wantJSON string // a field the encoding must or mustn't hold
		holds    bool
	}{
		{
			name: "an agent turn",
			res: llm.Response{Stop: llm.StopEnd, ModelVersion: "m", Calls: []llm.ToolCall{
				{ID: "call_1", Name: "get_claim_facts", Arguments: json.RawMessage(`{"section":"all"}`), Signature: []byte{1, 2, 3}},
				{ID: "call_2", Name: "flag_for_review", Arguments: json.RawMessage(`{"labels":["B1-L001"],"reason":"other"}`)},
			}},
			wantJSON: `"calls"`, holds: true,
		},
		{
			name:     "a single call's answer",
			res:      llm.Response{Output: `{"lines":[]}`, Stop: llm.StopEnd, ModelVersion: "m"},
			wantJSON: `"calls"`, holds: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := storedResponse{Output: tt.res.Output, Stop: tt.res.Stop, StopDetail: tt.res.StopDetail, Calls: tt.res.Calls,
				Usage: tt.res.Usage, ModelVersion: tt.res.ModelVersion}
			b, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			if got := json.Valid(b) && strings.Contains(string(b), tt.wantJSON); got != tt.holds {
				t.Errorf("encoding %s holds %s: %v, want %v", b, tt.wantJSON, got, tt.holds)
			}
			var back storedResponse
			if err := json.Unmarshal(b, &back); err != nil {
				t.Fatal(err)
			}
			if got := back.response(); !reflect.DeepEqual(got, tt.res) {
				t.Errorf("read back %+v, want %+v", got, tt.res)
			}
		})
	}
}
