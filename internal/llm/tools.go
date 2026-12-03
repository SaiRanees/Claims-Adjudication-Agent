package llm

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
)

// Tools and turns (week 5, session 5; ADR 0020): a request may declare functions the model can
// call and carry the conversation so far, so the agent loop can be driven one model turn at a
// time. Every job before the loop sends neither, and its request hashes exactly as before.

// Tool is a function the model may call: its name, what it does, and the JSON Schema of its
// arguments object, in the subset CheckSchema accepts.
type Tool struct {
	Name        string
	Description string
	Parameters  []byte
}

// ToolChoice says whether a turn must end in a call.
type ToolChoice string

// The tool choices. Required is the setting that makes every turn end in a call, so a loop can
// end only through a tool, a turn limit or a budget.
const (
	ToolChoiceAuto     ToolChoice = ""
	ToolChoiceRequired ToolChoice = "required"
)

// ToolCall is one call a model's turn made. Arguments is a JSON object. Signature is an opaque
// value the provider attaches to a call and needs sent back with it on the next turn (Gemini's
// thought signature), or nil; it is kept as returned.
type ToolCall struct {
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Signature []byte          `json:"signature,omitempty"`
}

// ToolResult answers one call: the call it answers, and a JSON object. IsError marks a result
// that reports the call as refused, such as arguments that name an unknown clause.
type ToolResult struct {
	CallID  string          `json:"call_id,omitempty"`
	Name    string          `json:"name"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error,omitempty"`
}

// The roles of an earlier turn.
const (
	RoleModel = "model" // the calls a model's turn made
	RoleTool  = "tool"  // the results that answer them
)

// Turn is one earlier turn of a conversation. The request's parts are its first turn, the
// user's; after them the turns alternate, a model turn's calls and then a tool turn's results
// answering every one of them, in order.
type Turn struct {
	Role    string
	Calls   []ToolCall
	Results []ToolResult
}

// ErrMalformedCall: a model's call names no declared tool, or its arguments don't fit the
// tool's schema.
var ErrMalformedCall = errors.New("llm: the model made a call that doesn't fit its tools")

// toolName is a function name every provider accepts.
var toolName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,63}$`)

// validateTools checks a request's tools, tool choice and earlier turns.
func (r Request) validateTools() error {
	if len(r.Tools) == 0 && (r.ToolChoice != ToolChoiceAuto || len(r.Turns) > 0) {
		return errors.New("llm: a tool choice or earlier turns need tools")
	}
	switch r.ToolChoice {
	case ToolChoiceAuto, ToolChoiceRequired:
	default:
		return fmt.Errorf("llm: unknown tool choice %q", r.ToolChoice)
	}
	declared := map[string]bool{}
	for i, t := range r.Tools {
		if !toolName.MatchString(t.Name) {
			return fmt.Errorf("llm: tool %d: %q isn't a valid name", i, t.Name)
		}
		if declared[t.Name] {
			return fmt.Errorf("llm: tool %s is declared twice", t.Name)
		}
		declared[t.Name] = true
		if t.Description == "" {
			return fmt.Errorf("llm: tool %s has no description", t.Name)
		}
		if err := objectSchema(t.Parameters); err != nil {
			return fmt.Errorf("llm: tool %s: %w", t.Name, err)
		}
	}
	// Calls and their results come in pairs: a conversation that ends on a model turn has calls
	// nobody answered, and no provider can take the next turn from it.
	if len(r.Turns)%2 == 1 {
		return fmt.Errorf("llm: the last of %d turns is the model's: its calls have no results", len(r.Turns))
	}
	var calls []ToolCall
	for i, turn := range r.Turns {
		want := RoleModel
		if i%2 == 1 {
			want = RoleTool
		}
		if turn.Role != want {
			return fmt.Errorf("llm: turn %d is %q, want %s: turns alternate from the model's", i, turn.Role, want)
		}
		switch turn.Role {
		case RoleModel:
			if len(turn.Calls) == 0 || len(turn.Results) > 0 {
				return fmt.Errorf("llm: turn %d: a model turn holds one or more calls and no results", i)
			}
			for _, c := range turn.Calls {
				if !declared[c.Name] {
					return fmt.Errorf("llm: turn %d calls %q, which isn't declared", i, c.Name)
				}
				if !isObject(c.Arguments) {
					return fmt.Errorf("llm: turn %d: the arguments of %s aren't a JSON object", i, c.Name)
				}
			}
			calls = turn.Calls
		case RoleTool:
			if len(turn.Results) != len(calls) || len(turn.Calls) > 0 {
				return fmt.Errorf("llm: turn %d: a tool turn answers each of the %d calls before it, and calls nothing", i, len(calls))
			}
			for j, res := range turn.Results {
				if res.Name != calls[j].Name || res.CallID != calls[j].ID {
					return fmt.Errorf("llm: turn %d: result %d answers %s %q, want %s %q", i, j, res.Name, res.CallID, calls[j].Name, calls[j].ID)
				}
				if !isObject(res.Content) {
					return fmt.Errorf("llm: turn %d: the result of %s isn't a JSON object", i, res.Name)
				}
			}
		}
	}
	return nil
}

// objectSchema checks a tool's parameters: a schema CheckSchema accepts, for a JSON object.
func objectSchema(b []byte) error {
	if _, err := CheckSchema(b); err != nil {
		return err
	}
	var top struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(b, &top); err != nil || top.Type != "object" {
		return errors.New("the parameters' schema must be for a JSON object")
	}
	return nil
}

func isObject(b []byte) bool {
	var m map[string]json.RawMessage
	return json.Unmarshal(b, &m) == nil && m != nil
}

// CheckCalls holds a model's calls to the request's tools: each names a declared tool, and its
// arguments fit that tool's schema as a model's output must fit its job's (Decode). A call that
// doesn't is ErrMalformedCall. It is a check on an answer, not a failed call: the answer is
// recorded like any other (ADR 0014), and the caller decides what a malformed call costs.
func CheckCalls(req Request, calls []ToolCall) error {
	tools := map[string]Tool{}
	for _, t := range req.Tools {
		tools[t.Name] = t
	}
	for i, c := range calls {
		t, ok := tools[c.Name]
		if !ok {
			return fmt.Errorf("%w: call %d names %q, which isn't declared", ErrMalformedCall, i, c.Name)
		}
		var args any
		if err := Decode(Schema{ID: "tool", Version: "v1", JSON: t.Parameters}, string(c.Arguments), &args); err != nil {
			return fmt.Errorf("%w: call %d to %s: %w", ErrMalformedCall, i, c.Name, err)
		}
	}
	return nil
}

// canonicalJSON re-encodes a JSON value with every object's keys sorted and no white space,
// numbers kept as written: the form the hash covers, so two encodings of one value hash alike.
func canonicalJSON(b []byte) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("data after the JSON value")
	}
	return json.Marshal(v)
}

// toolSHA is the SHA-256 of a tool's declaration in canonical JSON.
func toolSHA(t Tool) (string, error) {
	params, err := canonicalJSON(t.Parameters)
	if err != nil {
		return "", fmt.Errorf("llm: tool %s's parameters: %w", t.Name, err)
	}
	b, err := json.Marshal(struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	}{t.Name, t.Description, params})
	if err != nil {
		return "", err
	}
	return sha(b), nil
}

// turnSHA is the SHA-256 of a turn's content in canonical JSON: a model turn's calls (each with
// its arguments decoded and re-encoded with sorted keys, and its signature) or a tool turn's
// results.
func turnSHA(t Turn) (string, error) {
	type call struct {
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Signature string          `json:"signature"`
	}
	type result struct {
		CallID  string          `json:"call_id"`
		Name    string          `json:"name"`
		Content json.RawMessage `json:"content"`
		IsError bool            `json:"is_error"`
	}
	content := struct {
		Calls   []call   `json:"calls"`
		Results []result `json:"results"`
	}{Calls: []call{}, Results: []result{}}
	for _, c := range t.Calls {
		args, err := canonicalJSON(c.Arguments)
		if err != nil {
			return "", fmt.Errorf("llm: the arguments of %s: %w", c.Name, err)
		}
		content.Calls = append(content.Calls, call{c.ID, c.Name, args, base64.StdEncoding.EncodeToString(c.Signature)})
	}
	for _, r := range t.Results {
		body, err := canonicalJSON(r.Content)
		if err != nil {
			return "", fmt.Errorf("llm: the result of %s: %w", r.Name, err)
		}
		content.Results = append(content.Results, result{r.CallID, r.Name, body, r.IsError})
	}
	b, err := json.Marshal(content)
	if err != nil {
		return "", err
	}
	return sha(b), nil
}
