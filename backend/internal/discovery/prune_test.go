package discovery

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

func seedRow(st *memStore, src Source, listener, state string, lastSeen time.Time, monitor bool, hash bool) uuid.UUID {
	r := db.DiscoveredResource{
		ID: uuid.New(), SourceID: src.ID, Region: "eu-west-1", ListenerArn: listener, State: state, LastSeenAt: lastSeen,
		Tags: []byte(`{}`),
	}
	if monitor {
		r.MonitorID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
	}
	if hash {
		h := "h"
		r.ManagedHash = &h
	}
	st.res[r.ID] = r
	return r.ID
}

func TestPruneRemovesOnlyStaleUnmanagedVanished(t *testing.T) {
	st := newMemStore()
	src := testSource(t, "manual", 10)
	old := time.Now().Add(-VanishedRetention - time.Hour)
	recent := time.Now().Add(-VanishedRetention + time.Hour)

	stale := seedRow(st, src, "l-stale", "vanished", old, false, false)
	recentRow := seedRow(st, src, "l-recent", "vanished", recent, false, false)
	withHash := seedRow(st, src, "l-hash", "vanished", old, false, true)
	withMon := seedRow(st, src, "l-mon", "vanished", old, true, false)
	ignored := seedRow(st, src, "l-ign", "ignored", old, false, false)
	fresh := seedRow(st, src, "l-new", "new", recent, false, false)
	otherSrc := testSource(t, "manual", 10)
	other := seedRow(st, otherSrc, "l-other", "vanished", old, false, false)

	sum := run(t, st, &memCreator{store: st}, src, okRegion("eu-west-1"), okRegion("us-east-1"))
	if sum.Pruned != 1 {
		t.Fatalf("Pruned = %d, want 1", sum.Pruned)
	}
	if _, ok := st.res[stale]; ok {
		t.Fatal("stale vanished row not pruned")
	}
	for name, id := range map[string]uuid.UUID{"recent": recentRow, "hash": withHash, "monitor": withMon, "ignored": ignored, "new": fresh, "other source": other} {
		if _, ok := st.res[id]; !ok {
			t.Fatalf("%s row must be kept", name)
		}
	}
}

func TestPruneSkippedWhenAnyRegionFailed(t *testing.T) {
	st := newMemStore()
	src := testSource(t, "manual", 10)
	id := seedRow(st, src, "l-stale", "vanished", time.Now().Add(-VanishedRetention-time.Hour), false, false)

	sum := run(t, st, &memCreator{store: st}, src, okRegion("eu-west-1"), RegionResult{Region: "us-east-1", Err: "boom"})
	if sum.Pruned != 0 {
		t.Fatalf("Pruned = %d, want 0", sum.Pruned)
	}
	if _, ok := st.res[id]; !ok {
		t.Fatal("partial scan must not prune")
	}
}

func TestPruneSkippedWhenConfiguredRegionMissing(t *testing.T) {
	st := newMemStore()
	src := testSource(t, "manual", 10)
	id := seedRow(st, src, "l-stale", "vanished", time.Now().Add(-VanishedRetention-time.Hour), false, false)

	run(t, st, &memCreator{store: st}, src, okRegion("eu-west-1"))
	if _, ok := st.res[id]; !ok {
		t.Fatal("scan missing a configured region must not prune")
	}
}
