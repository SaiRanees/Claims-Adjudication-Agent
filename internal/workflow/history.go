package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/temporalproto"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
)

// The committed histories the replay test reads (ADR 0023). They change only by an export
// run, from a clean tree, and are never edited, re-exported or deleted to make a replay
// pass (CLAUDE.md, rule 10).
const (
	// ExportHistoriesVar names the environment variable that turns an export run on. A test
	// that exports does nothing unless it is set, so an ordinary `dev test` never writes a
	// history.
	ExportHistoriesVar = "TEST_EXPORT_HISTORIES"
	// HistoryDir is where the histories live, from the repository's root.
	HistoryDir = "internal/workflow/testdata/histories"
	// HistoryIdentity is the Temporal identity of the clients and workers whose histories are
	// exported, in place of the SDK's default of process ID and host name.
	HistoryIdentity = "claims-test"
)

var (
	// ErrHistoryExists is an export of a history already committed: histories are never
	// re-exported.
	ErrHistoryExists = errors.New("the history is already exported, and histories are never re-exported (ADR 0023)")
	// ErrDirtyTree is an export run started on a tree with uncommitted changes.
	ErrDirtyTree = errors.New("histories are exported only from a clean tree (ADR 0023)")
	// ErrHistoryNotCompleted is an export of a workflow that hasn't completed.
	ErrHistoryNotCompleted = errors.New("only a completed workflow's history is exported")
	// ErrHistoryIdentifies is a history that names this machine or its user.
	ErrHistoryIdentifies = errors.New("the history names this machine or its user")
)

// HistoryExporter writes completed workflows' histories into Dir as JSON that
// client.HistoryFromJSON reads.
type HistoryExporter struct {
	Dir string
	// forbidden are strings no exported history may contain: the host name and the home
	// folder, in each spelling JSON may give them.
	forbidden []string
}

// NewHistoryExporter starts an export run from the repository at root. It returns nil and no
// error when ExportHistoriesVar isn't set: there is nothing to export. Otherwise it refuses a
// tree with uncommitted changes, and turns sticky execution off for the process: a worker's
// sticky task queue is named after the host, and its name is recorded in the history. It must
// run before any worker in the process starts.
func NewHistoryExporter(ctx context.Context, root string) (*HistoryExporter, error) {
	if os.Getenv(ExportHistoriesVar) == "" {
		return nil, nil
	}
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain")
	cmd.Dir = root
	status, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("checking the tree: %w", err)
	}
	if len(bytes.TrimSpace(status)) > 0 {
		return nil, fmt.Errorf("%w:\n%s", ErrDirtyTree, status)
	}
	worker.SetStickyWorkflowCacheSize(0) // no sticky queue, so no host name in the history
	e := &HistoryExporter{Dir: filepath.Join(root, filepath.FromSlash(HistoryDir))}
	if host, err := os.Hostname(); err == nil && host != "" {
		e.forbidden = append(e.forbidden, host)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		esc, _ := json.Marshal(home) // a Windows path's backslashes, as JSON escapes them
		e.forbidden = append(e.forbidden, home, filepath.ToSlash(home), strings.Trim(string(esc), `"`))
	}
	return e, nil
}

// Export writes the completed workflow's history (its latest run) as name.json and returns the
// file's path. It refuses a file that already exists, a workflow that hasn't completed, an
// identity other than HistoryIdentity, and a history that names this machine or its user.
func (e *HistoryExporter) Export(ctx context.Context, c client.Client, workflowID, name string) (string, error) {
	path := filepath.Join(e.Dir, name+".json")
	if _, err := os.Stat(path); err == nil {
		return "", fmt.Errorf("%s: %w", path, ErrHistoryExists)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	b, err := HistoryJSON(ctx, c, workflowID)
	if err != nil {
		return "", err
	}
	if err := checkIdentities(b, e.forbidden); err != nil {
		return "", fmt.Errorf("%s: %w", workflowID, err)
	}
	if err := os.MkdirAll(e.Dir, 0o750); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return "", err
	}
	return path, f.Close()
}

// HistoryJSON reads a completed workflow's whole history through the client and encodes it as
// client.HistoryFromJSON reads it, with a newline at the end.
func HistoryJSON(ctx context.Context, c client.Client, workflowID string) ([]byte, error) {
	it := c.GetWorkflowHistory(ctx, workflowID, "", false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	h := &historypb.History{}
	for it.HasNext() {
		ev, err := it.Next()
		if err != nil {
			return nil, fmt.Errorf("reading %s's history: %w", workflowID, err)
		}
		h.Events = append(h.Events, ev)
	}
	if n := len(h.Events); n == 0 || h.Events[n-1].GetEventType() != enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED {
		return nil, fmt.Errorf("%s: %w", workflowID, ErrHistoryNotCompleted)
	}
	b, err := temporalproto.CustomJSONMarshalOptions{Indent: "  "}.Marshal(h)
	if err != nil {
		return nil, fmt.Errorf("encoding %s's history: %w", workflowID, err)
	}
	return append(b, '\n'), nil
}

// checkIdentities refuses a history with an identity other than HistoryIdentity, or one that
// contains any forbidden string.
func checkIdentities(b []byte, forbidden []string) error {
	lower := strings.ToLower(string(b))
	for _, f := range forbidden {
		if strings.Contains(lower, strings.ToLower(f)) {
			return fmt.Errorf("%w: it contains the host name or the home folder", ErrHistoryIdentifies)
		}
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	var bad []string
	walkIdentities(v, func(id string) {
		if id != HistoryIdentity {
			bad = append(bad, id)
		}
	})
	if len(bad) > 0 {
		return fmt.Errorf("%w: %d identities other than %q", ErrHistoryIdentifies, len(bad), HistoryIdentity)
	}
	return nil
}

// walkIdentities calls f with every non-empty "identity" field in a decoded JSON value.
func walkIdentities(v any, f func(string)) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if s, ok := val.(string); ok && k == "identity" && s != "" {
				f(s)
				continue
			}
			walkIdentities(val, f)
		}
	case []any:
		for _, val := range x {
			walkIdentities(val, f)
		}
	}
}
