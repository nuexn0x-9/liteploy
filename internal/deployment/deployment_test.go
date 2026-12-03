package deployment

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/liteploy/liteploy/internal/storage"
)

func TestValidTransitions(t *testing.T) {
	transitions := []struct {
		from Status
		to   Status
		ok   bool
	}{
		{StatusQueued, StatusPreparing, true},
		{StatusPreparing, StatusBuilding, true},
		{StatusBuilding, StatusStarting, true},
		{StatusStarting, StatusHealthCheck, true},
		{StatusHealthCheck, StatusRouting, true},
		{StatusRouting, StatusSuccess, true},

		// Any active state can fail.
		{StatusQueued, StatusFailed, true},
		{StatusBuilding, StatusFailed, true},
		{StatusHealthCheck, StatusFailed, true},

		// Cancellation.
		{StatusBuilding, StatusCancelling, true},
		{StatusCancelling, StatusCancelled, true},

		// Invalid.
		{StatusSuccess, StatusFailed, false},
		{StatusFailed, StatusSuccess, false},
		{StatusQueued, StatusSuccess, false},
		{StatusBuilding, StatusRouting, false},
		{StatusSuccess, StatusPreparing, false},
	}

	for _, tc := range transitions {
		d := &Deployment{Status: tc.from}
		err := d.Transition(tc.to)
		if tc.ok && err != nil {
			t.Errorf("Transition(%s → %s): expected ok, got %v", tc.from, tc.to, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("Transition(%s → %s): expected error, got nil", tc.from, tc.to)
		}
	}
}

func TestDeploymentFail(t *testing.T) {
	d := &Deployment{Status: StatusBuilding}
	d.Start()
	d.Fail("build", "image build failed: exit code 1")

	if d.Status != StatusFailed {
		t.Errorf("Status = %q, want failed", d.Status)
	}
	if d.Error == "" {
		t.Error("Error should be set after Fail()")
	}
	if d.FinishedAt == nil {
		t.Error("FinishedAt should be set after Fail()")
	}
}

func TestDeploymentSucceed(t *testing.T) {
	d := &Deployment{Status: StatusRouting}
	d.Start()
	time.Sleep(10 * time.Millisecond)
	d.Succeed()

	if d.Status != StatusSuccess {
		t.Errorf("Status = %q, want success", d.Status)
	}
	if d.FinishedAt == nil {
		t.Error("FinishedAt should be set after Succeed()")
	}
	if d.Duration <= 0 {
		t.Errorf("Duration should be > 0, got %f", d.Duration)
	}
}

func TestIsTerminal(t *testing.T) {
	terminal := []Status{StatusSuccess, StatusFailed, StatusCancelled}
	nonTerminal := []Status{StatusQueued, StatusPreparing, StatusBuilding, StatusStarting, StatusHealthCheck, StatusRouting, StatusCancelling}

	for _, s := range terminal {
		if !s.IsTerminal() {
			t.Errorf("%s should be terminal", s)
		}
	}
	for _, s := range nonTerminal {
		if s.IsTerminal() {
			t.Errorf("%s should not be terminal", s)
		}
	}
}

func TestService_MultiAppDeploymentIDsNeverCollideAndSurviveReload(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Seed legacy colliding deployments on disk (both app-001 and app-002 have "0001").
	_ = store.WriteJSON(filepath.Join("applications", "app-001", "deployments", "0001", "meta.json"), &Deployment{
		ID:        "0001",
		AppID:     "app-001",
		Status:    StatusSuccess,
		ImageID:   "img-app-1",
		CreatedAt: time.Now().UTC().Add(-2 * time.Minute),
	})
	_ = store.WriteJSON(filepath.Join("applications", "app-002", "deployments", "0001", "meta.json"), &Deployment{
		ID:        "0001",
		AppID:     "app-002",
		Status:    StatusSuccess,
		ImageID:   "img-app-2",
		CreatedAt: time.Now().UTC().Add(-1 * time.Minute),
	})

	svc, err := NewService(store, nil, nil, 1)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(2 * time.Second)

	// Both legacy deployments must remain visible for their own apps.
	if got := svc.ListByApp("app-001"); len(got) != 1 || got[0].ID != "0001" {
		t.Fatalf("app-001 ListByApp = %+v, want 1 deployment #0001", got)
	}
	if got := svc.ListByApp("app-002"); len(got) != 1 || got[0].ID != "0001" {
		t.Fatalf("app-002 ListByApp = %+v, want 1 deployment #0001", got)
	}

	// Redeploying app-001 must NEVER reuse "0001".
	dep1, err := svc.Enqueue(context.Background(), "app-001", "manual")
	if err != nil {
		t.Fatalf("Enqueue app-001: %v", err)
	}
	if dep1.ID != "0002" {
		t.Fatalf("redeploy app-001 ID = %q, want 0002", dep1.ID)
	}

	// Deploying app-002 must get "0003" (globally unique).
	dep2, err := svc.Enqueue(context.Background(), "app-002", "manual")
	if err != nil {
		t.Fatalf("Enqueue app-002: %v", err)
	}
	if dep2.ID != "0003" {
		t.Fatalf("redeploy app-002 ID = %q, want 0003", dep2.ID)
	}

	// Rollback on app-001 to "0001" must pick app-001's image ("img-app-1"), not app-002's.
	time.Sleep(50 * time.Millisecond) // allow no-op worker to complete dep1/dep2
	rb, err := svc.EnqueueRollback(context.Background(), "app-001", "0001", "admin")
	if err != nil {
		t.Fatalf("EnqueueRollback app-001: %v", err)
	}
	if rb.RollbackTo != "img-app-1" {
		t.Fatalf("RollbackTo = %q, want img-app-1", rb.RollbackTo)
	}
	if rb.ID != "0004" {
		t.Fatalf("rollback ID = %q, want 0004", rb.ID)
	}
}

func TestService_ClearFailedDoesNotResetDeploymentSequence(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	_ = store.WriteJSON(filepath.Join("applications", "app-001", "deployments", "0001", "meta.json"), &Deployment{
		ID:        "0001",
		AppID:     "app-001",
		Status:    StatusFailed,
		CreatedAt: time.Now().UTC(),
	})

	svc, err := NewService(store, nil, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(2 * time.Second)

	if cleared := svc.ClearFailedDeployments("app-001"); cleared != 1 {
		t.Fatalf("cleared = %d, want 1", cleared)
	}

	// Reload from disk after clearing failed deployment; sequence must remain monotonic.
	svc2, err := NewService(store, nil, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Shutdown(2 * time.Second)

	dep, err := svc2.Enqueue(context.Background(), "app-001", "manual")
	if err != nil {
		t.Fatalf("Enqueue after clear: %v", err)
	}
	if dep.ID != "0002" {
		t.Fatalf("deployment ID after clear = %q, want 0002 (must not reuse 0001)", dep.ID)
	}
}
