package mcpserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// globalReadErrorStore fails any candidate read that asks for the cross-project
// bucket, whether as a request's project or as one of its passive slices.
type globalReadErrorStore struct {
	*memory.Store
	err error
}

func (g globalReadErrorStore) Candidates(ctx context.Context, req memory.CandidateRequest) (*memory.CandidateSet, error) {
	if req.ProjectID == memory.GlobalProjectID {
		return nil, g.err
	}
	for _, p := range req.Passive {
		if p.Bucket == memory.GlobalProjectID {
			return nil, g.err
		}
	}
	return g.Store.Candidates(ctx, req)
}

func TestProjectResourcePropagatesAFailedGlobalRead(t *testing.T) {
	st, db := newPinStore(t)
	seedPinContext(t, db, 30, pinCtxRow{id: "the-global1", project: memory.GlobalProjectID, content: "a cross-project rule", importance: 0.1})
	boom := errors.New("candidates: the global read failed")
	text, err := ProjectResourceAt(context.Background(), globalReadErrorStore{Store: st, err: boom}, "vproj", pinCtxNow)
	if err == nil {
		t.Fatalf("ProjectResourceAt returned success for a failed global read. Got:\n%s", text)
	}
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want it to wrap %v", err, boom)
	}
}

func TestProjectContextToolPropagatesAFailedGlobalReadForAnUnknownProject(t *testing.T) {
	_, store, _ := newStoreWithDB(t)
	boom := errors.New("candidates: the global read failed")
	srv := New(globalReadErrorStore{Store: store, err: boom}, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	res := callTool(t, connectedClient(t, srv), "ghost_project_context", map[string]any{"project_id": "no-such-project"})
	out := resultText(res)
	if !res.IsError {
		t.Fatalf("ghost_project_context answered success for a failed global read: %q", out)
	}
	if !strings.Contains(out, boom.Error()) {
		t.Fatalf("tool error does not carry the read failure: %q", out)
	}
	if strings.Contains(out, "not registered") {
		t.Fatalf("tool error still claims the project is not registered: %q", out)
	}
}
