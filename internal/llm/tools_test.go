package llm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const lookupParams = `{"type":"object","properties":{"description":{"type":"string"},"limit":{"type":"integer"}},"required":["description","limit"],"additionalProperties":false}`

// toolRequest is a loop turn: the pinned request's job and parts with two tools, a required
// call, and one earlier exchange of a call and its result.
func toolRequest() Request {
	r := pinnedRequest()
	r.Tools = []Tool{
		{Name: "lookup_item_list", Description: "Look an item up in Annexure A.", Parameters: []byte(lookupParams)},
		{Name: "submit_adjudication", Description: "Submit the lines' categories.", Parameters: []byte(`{"type":"object","properties":{"lines":{"type":"array","items":{"type":"string"}}},"required":["lines"],"additionalProperties":false}`)},
	}
	r.ToolChoice = ToolChoiceRequired
	r.Turns = []Turn{
		{Role: RoleModel, Calls: []ToolCall{{ID: "c1", Name: "lookup_item_list", Arguments: json.RawMessage(`{"description":"Nebulisation","limit":3}`), Signature: []byte{1, 2, 3}}}},
		{Role: RoleTool, Results: []ToolResult{{CallID: "c1", Name: "lookup_item_list", Content: json.RawMessage(`{"candidates":[]}`)}}},
	}
	return r
}

// TestNoToolsEncodesAsBefore: a request with no tools, tool choice or turns has none of the
// new keys in its summary, so its hash is the one every committed cassette was named by.
func TestNoToolsEncodesAsBefore(t *testing.T) {
	s, err := Summarize(pinnedRequest())
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"tools"`, `"tool_choice"`, `"turns"`} {
		if strings.Contains(string(b), key) {
			t.Errorf("a request without tools encodes %s: %s", key, b)
		}
	}
	if h, _ := s.Hash(); h != pinnedHash {
		t.Errorf("hash %s, pinned %s", h, pinnedHash)
	}
}

// TestToolsAndTurnsJoinTheHash: two requests that differ only in a tool, the tool choice or an
// earlier turn hash differently; two that differ in neither hash alike, however their JSON is
// spaced or its keys ordered.
func TestToolsAndTurnsJoinTheHash(t *testing.T) {
	base, err := RequestHash(toolRequest())
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := RequestHash(toolRequest()); again != base {
		t.Fatal("the same request hashed twice gives two hashes")
	}
	if plain, _ := RequestHash(pinnedRequest()); plain == base {
		t.Fatal("tools and turns left the hash unchanged")
	}
	changes := map[string]func(*Request){
		"a tool's description": func(r *Request) { r.Tools[0].Description = "Look an item up." },
		"a tool's argument type": func(r *Request) {
			r.Tools[0].Parameters = []byte(strings.Replace(lookupParams, `"type":"integer"`, `"type":"string"`, 1))
		},
		"a tool's name":   func(r *Request) { r.Tools[1].Name = "submit" },
		"one tool fewer":  func(r *Request) { r.Tools = r.Tools[:1] },
		"the tool order":  func(r *Request) { r.Tools[0], r.Tools[1] = r.Tools[1], r.Tools[0] },
		"the tool choice": func(r *Request) { r.ToolChoice = ToolChoiceAuto },
		"a call's arguments": func(r *Request) {
			r.Turns[0].Calls[0].Arguments = json.RawMessage(`{"description":"Nebulisation","limit":4}`)
		},
		"a call's ID":          func(r *Request) { r.Turns[0].Calls[0].ID, r.Turns[1].Results[0].CallID = "c2", "c2" },
		"a call's signature":   func(r *Request) { r.Turns[0].Calls[0].Signature = []byte{1, 2, 4} },
		"a result":             func(r *Request) { r.Turns[1].Results[0].Content = json.RawMessage(`{"candidates":["List I/1"]}`) },
		"a result as an error": func(r *Request) { r.Turns[1].Results[0].IsError = true },
		"no earlier turns":     func(r *Request) { r.Turns = nil },
	}
	for name, change := range changes {
		r := toolRequest()
		change(&r)
		h, err := RequestHash(r)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if h == base {
			t.Errorf("%s: changing it left the hash unchanged", name)
		}
	}

	// The same values, keys reordered and spaced: the same hash.
	r := toolRequest()
	r.Turns[0].Calls[0].Arguments = json.RawMessage("{ \"limit\": 3,\n \"description\": \"Nebulisation\" }")
	r.Tools[0].Parameters = []byte(`{"required":["description","limit"],"type":"object","additionalProperties":false,"properties":{"limit":{"type":"integer"},"description":{"type":"string"}}}`)
	r.Turns[1].Results[0].Content = json.RawMessage(`{ "candidates" : [ ] }`)
	if h, _ := RequestHash(r); h != base {
		t.Error("reordering and spacing the same JSON changed the hash")
	}
}

func TestValidateTools(t *testing.T) {
	for name, change := range map[string]func(*Request){
		"a bad tool name":            func(r *Request) { r.Tools[0].Name = "look up" },
		"a tool declared twice":      func(r *Request) { r.Tools[1].Name = r.Tools[0].Name },
		"no description":             func(r *Request) { r.Tools[0].Description = "" },
		"parameters not an object":   func(r *Request) { r.Tools[0].Parameters = []byte(`{"type":"string"}`) },
		"parameters with anyOf":      func(r *Request) { r.Tools[0].Parameters = []byte(`{"type":"object","anyOf":[]}`) },
		"an unknown tool choice":     func(r *Request) { r.ToolChoice = "any" },
		"turns without tools":        func(r *Request) { r.Tools = nil; r.ToolChoice = "" },
		"a turn starting with tools": func(r *Request) { r.Turns = r.Turns[1:] },
		"an unknown role":            func(r *Request) { r.Turns[0].Role = "user" },
		"a call to an undeclared tool": func(r *Request) {
			r.Turns[0].Calls[0].Name, r.Turns[1].Results[0].Name = "get_claim_facts", "get_claim_facts"
		},
		"arguments that aren't an object": func(r *Request) { r.Turns[0].Calls[0].Arguments = json.RawMessage(`[1]`) },
		"a model turn with no call":       func(r *Request) { r.Turns[0].Calls = nil },
		"a result for another call":       func(r *Request) { r.Turns[1].Results[0].CallID = "c9" },
		"a missing result": func(r *Request) {
			r.Turns[0].Calls = append(r.Turns[0].Calls, ToolCall{Name: "submit_adjudication", Arguments: json.RawMessage(`{"lines":[]}`)})
		},
		"a result that isn't an object": func(r *Request) { r.Turns[1].Results[0].Content = json.RawMessage(`"none"`) },
	} {
		r := toolRequest()
		change(&r)
		if err := r.Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := toolRequest().Validate(); err != nil {
		t.Errorf("a good tool request: %v", err)
	}
	// Calls and results come in pairs: a conversation ending in a model turn, its calls
	// unanswered, is refused for that reason, whether it is the first turn or a later one.
	for name, change := range map[string]func(*Request){
		"only the model's first turn": func(r *Request) { r.Turns = r.Turns[:1] },
		"a later model turn unanswered": func(r *Request) {
			r.Turns = append(r.Turns, Turn{Role: RoleModel, Calls: []ToolCall{{ID: "c2", Name: "lookup_item_list", Arguments: json.RawMessage(`{"description":"Nebulisation","limit":3}`)}}})
		},
	} {
		r := toolRequest()
		change(&r)
		err := r.Validate()
		if err == nil || !strings.Contains(err.Error(), "its calls have no results") {
			t.Errorf("%s: got %v, want the unanswered calls refused", name, err)
		}
	}
	// A request with tools may leave the schema out; one without may not.
	r := toolRequest()
	r.Schema = Schema{}
	if err := r.Validate(); err != nil {
		t.Errorf("a tool request with no schema: %v", err)
	}
	if _, err := RequestHash(r); err != nil {
		t.Errorf("hashing a tool request with no schema: %v", err)
	}
	r = pinnedRequest()
	r.Schema = Schema{}
	if err := r.Validate(); err == nil {
		t.Error("a request with no tools and no schema: no error")
	}
}

func TestCheckCalls(t *testing.T) {
	req := toolRequest()
	good := []ToolCall{{Name: "lookup_item_list", Arguments: json.RawMessage(`{"description":"Oxygen","limit":1}`)}}
	if err := CheckCalls(req, good); err != nil {
		t.Errorf("a good call: %v", err)
	}
	for name, calls := range map[string][]ToolCall{
		"an undeclared tool":   {{Name: "get_claim_facts", Arguments: json.RawMessage(`{}`)}},
		"a missing argument":   {{Name: "lookup_item_list", Arguments: json.RawMessage(`{"description":"Oxygen"}`)}},
		"an extra argument":    {{Name: "lookup_item_list", Arguments: json.RawMessage(`{"description":"Oxygen","limit":1,"amount":5}`)}},
		"a wrong type":         {{Name: "lookup_item_list", Arguments: json.RawMessage(`{"description":"Oxygen","limit":"one"}`)}},
		"arguments not JSON":   {{Name: "lookup_item_list", Arguments: json.RawMessage(`{"description":`)}},
		"the second call only": {good[0], {Name: "submit_adjudication", Arguments: json.RawMessage(`{}`)}},
	} {
		if err := CheckCalls(req, calls); !errors.Is(err, ErrMalformedCall) {
			t.Errorf("%s: %v, want ErrMalformedCall", name, err)
		}
	}
}

// TestClientRefusesToolsWithoutStrictInputs: a request with tools to a provider that doesn't
// declare strict tool inputs fails before any call.
func TestClientRefusesToolsWithoutStrictInputs(t *testing.T) {
	cfg := testConfig(t)
	lim, err := NewLimiter(cfg.Limits(), "")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeProvider{resp: Response{Stop: StopEnd}}
	live, err := NewClient(Options{Mode: ModeLive, Provider: fake, Limiter: lim, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Call(context.Background(), toolRequest()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("tools without strict inputs: %v, want ErrUnsupported", err)
	}
	if fake.calls != 0 {
		t.Errorf("%d calls; the request should fail before any", fake.calls)
	}
}

// TestACassetteKeepsATurnsCalls: a recorded turn's calls, signatures included, come back from
// its cassette exactly, so the next turn's request hashes as it did live.
func TestACassetteKeepsATurnsCalls(t *testing.T) {
	store := NewCassetteStore(t.TempDir())
	sum, err := Summarize(toolRequest())
	if err != nil {
		t.Fatal(err)
	}
	hash, err := sum.Hash()
	if err != nil {
		t.Fatal(err)
	}
	calls := []ToolCall{{ID: "c2", Name: "submit_adjudication", Arguments: json.RawMessage(`{"lines":["B1-L001"]}`), Signature: []byte("opaque")}}
	if err := store.Save(Cassette{Format: CassetteFormat, Hash: hash, Request: sum, Stop: StopEnd, StopDetail: "STOP", Calls: calls}); err != nil {
		t.Fatal(err)
	}
	c, err := store.Load(sum, hash)
	if err != nil {
		t.Fatal(err)
	}
	got := c.Response().Calls
	if len(got) != 1 || got[0].ID != "c2" || got[0].Name != calls[0].Name || string(got[0].Arguments) != string(calls[0].Arguments) || string(got[0].Signature) != "opaque" {
		t.Errorf("calls %+v, want %+v", got, calls)
	}
}
