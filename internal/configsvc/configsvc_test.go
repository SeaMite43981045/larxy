package configsvc

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/SeaMite43981045/larxy/internal/router"
	"github.com/SeaMite43981045/larxy/internal/store"
)

func newService(t *testing.T) *Service {
	t.Helper()

	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	empty, err := router.NewTable(nil, nil)
	if err != nil {
		t.Fatalf("empty table: %v", err)
	}

	return New(st, router.NewHolder(empty), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func paperInstance() store.InstanceRecord {
	return store.InstanceRecord{
		Name: "paper", Address: "127.0.0.1:25566", Enabled: true, Weight: 1, Forwarding: "none",
	}
}

func paperRoute(hosts ...string) store.RouteRecord {
	return store.RouteRecord{Name: "paper", Hosts: hosts, Instances: []string{"paper"}}
}

func TestSeedAndReload(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()

	seeded, err := svc.SeedFromFile(ctx, []store.InstanceRecord{paperInstance()},
		[]store.RouteRecord{paperRoute("mc.example.test")})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if !seeded {
		t.Fatal("an empty database should have been seeded")
	}
	if err := svc.Reload(ctx); err != nil {
		t.Fatalf("reload: %v", err)
	}

	table := svc.Table()
	if _, ok := table.Instance("paper"); !ok {
		t.Error("the seeded instance is not in the table")
	}
	route, ok := table.Match("mc.example.test")
	if !ok {
		t.Fatal("the seeded route does not match")
	}
	if route.Name != "paper" {
		t.Errorf("matched route %q", route.Name)
	}
}

func TestSeedOnlyFillsAnEmptyDatabase(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()

	if _, err := svc.SeedFromFile(ctx, []store.InstanceRecord{paperInstance()},
		[]store.RouteRecord{paperRoute("mc.example.test")}); err != nil {
		t.Fatalf("first seed: %v", err)
	}

	// A second seed must do nothing. Re-applying the file would silently undo
	// every edit made in the panel, which is the failure mode worth preventing.
	seeded, err := svc.SeedFromFile(ctx, []store.InstanceRecord{
		{Name: "from-file", Address: "127.0.0.1:1"},
	}, nil)
	if err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if seeded {
		t.Error("a non-empty database must not be re-seeded")
	}
	if err := svc.Reload(ctx); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if _, ok := svc.Table().Instance("from-file"); ok {
		t.Error("the second seed's instance reached the table")
	}
}

func TestWritesAreVisibleImmediately(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()

	if err := svc.UpsertInstance(ctx, paperInstance()); err != nil {
		t.Fatalf("upsert instance: %v", err)
	}
	if err := svc.UpsertRoute(ctx, paperRoute("mc.example.test")); err != nil {
		t.Fatalf("upsert route: %v", err)
	}
	if _, ok := svc.Table().Match("mc.example.test"); !ok {
		t.Fatal("the new route is not live")
	}

	// Disabling must take effect without a restart, because that is what an
	// operator expects from a switch in the panel.
	disabled := paperInstance()
	disabled.Enabled = false
	if err := svc.UpsertInstance(ctx, disabled); err != nil {
		t.Fatalf("disable instance: %v", err)
	}
	route, _ := svc.Table().Match("mc.example.test")
	if _, ok := svc.Table().Pick(route); ok {
		t.Error("a disabled instance was still selected")
	}

	// A route's hostnames can be changed in place.
	if err := svc.UpsertRoute(ctx, paperRoute("mc.example.test", "two.example.test")); err != nil {
		t.Fatalf("add host: %v", err)
	}
	if _, ok := svc.Table().Match("two.example.test"); !ok {
		t.Error("the added hostname is not live")
	}
	if err := svc.UpsertRoute(ctx, paperRoute("mc.example.test")); err != nil {
		t.Fatalf("remove host: %v", err)
	}
	if _, ok := svc.Table().Match("two.example.test"); ok {
		t.Error("the removed hostname is still live")
	}
}

func TestInvalidChangeIsRefusedAndChangesNothing(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()

	if err := svc.UpsertInstance(ctx, paperInstance()); err != nil {
		t.Fatalf("upsert instance: %v", err)
	}
	if err := svc.UpsertRoute(ctx, paperRoute("mc.example.test")); err != nil {
		t.Fatalf("upsert route: %v", err)
	}

	// An unknown forwarding mode is rejected by the router's validation, which
	// runs against the configuration the change would produce.
	bad := paperInstance()
	bad.Forwarding = "velocity-modern"
	err := svc.UpsertInstance(ctx, bad)
	if err == nil {
		t.Fatal("a bogus forwarding mode was accepted")
	}
	var invalid *ValidationError
	if !errors.As(err, &invalid) {
		t.Errorf("error is %T, want *ValidationError so the API can answer 400", err)
	}

	// The failed change must not have leaked into the running table.
	instance, ok := svc.Table().Instance("paper")
	if !ok {
		t.Fatal("the instance vanished")
	}
	if instance.Forwarding != router.ForwardNone {
		t.Errorf("forwarding = %q, want it unchanged", instance.Forwarding)
	}
	if _, ok := svc.Table().Match("mc.example.test"); !ok {
		t.Error("the route stopped working after a refused change")
	}
}

func TestRouteWithUnknownInstance(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()

	if err := svc.UpsertInstance(ctx, paperInstance()); err != nil {
		t.Fatalf("upsert instance: %v", err)
	}

	err := svc.UpsertRoute(ctx, store.RouteRecord{
		Name: "broken", Hosts: []string{"broken.example.test"}, Instances: []string{"nope"},
	})
	if err == nil {
		t.Fatal("a route pointing at a missing instance was accepted")
	}

	// The foreign key would refuse this too, but as an opaque database error. The
	// typed error is what lets the API answer 400 with the offending name.
	var unknown *store.UnknownInstanceError
	if !errors.As(err, &unknown) {
		t.Fatalf("error is %T, want *store.UnknownInstanceError", err)
	}
	if len(unknown.Missing) != 1 || unknown.Missing[0] != "nope" {
		t.Errorf("missing = %v, want [nope]", unknown.Missing)
	}

	// Nothing was written.
	if _, ok := svc.Table().ByName("broken"); ok {
		t.Error("the rejected route is live")
	}
}

func TestDeleteInstanceInUse(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()

	if err := svc.UpsertInstance(ctx, paperInstance()); err != nil {
		t.Fatalf("upsert instance: %v", err)
	}
	if err := svc.UpsertRoute(ctx, paperRoute("mc.example.test")); err != nil {
		t.Fatalf("upsert route: %v", err)
	}

	err := svc.DeleteInstance(ctx, "paper")
	var inUse *store.InUseError
	if !errors.As(err, &inUse) {
		t.Fatalf("error is %v, want *store.InUseError", err)
	}
	if len(inUse.Routes) != 1 || inUse.Routes[0] != "paper" {
		t.Errorf("blocking routes = %v, want [paper]", inUse.Routes)
	}
	if _, ok := svc.Table().Instance("paper"); !ok {
		t.Error("the instance was deleted despite being in use")
	}

	// Once the route is gone the delete succeeds, so the refusal is about the
	// reference and not about instances being undeletable.
	if err := svc.DeleteRoute(ctx, "paper"); err != nil {
		t.Fatalf("delete route: %v", err)
	}
	if err := svc.DeleteInstance(ctx, "paper"); err != nil {
		t.Fatalf("delete instance: %v", err)
	}
	if _, ok := svc.Table().Instance("paper"); ok {
		t.Error("the instance is still live")
	}
}

func TestDeleteMissingIsNotFound(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()

	if err := svc.DeleteInstance(ctx, "ghost"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("delete missing instance: %v, want ErrNotFound", err)
	}
	if err := svc.DeleteRoute(ctx, "ghost"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("delete missing route: %v, want ErrNotFound", err)
	}
}
