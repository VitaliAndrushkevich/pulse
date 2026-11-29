package monitorsvc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/VitaliAndrushkevich/pulse/internal/hub"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
	"github.com/VitaliAndrushkevich/pulse/internal/tags"
)

type fakeTx struct {
	created   []db.CreateMonitorParams
	tagRows   []db.InsertMonitorTagParams
	deleted   int
	committed bool
	rolled    bool
	failAt    string
}

func (f *fakeTx) CreateMonitor(_ context.Context, p db.CreateMonitorParams) (db.Monitor, error) {
	if f.failAt == "create" {
		return db.Monitor{}, errors.New("boom")
	}
	f.created = append(f.created, p)
	return db.Monitor{ID: uuid.New(), Name: p.Name, Type: p.Type, Target: p.Target}, nil
}
func (f *fakeTx) DeleteMonitorTags(context.Context, uuid.UUID) error {
	if f.failAt == "tags" {
		return errors.New("boom")
	}
	f.deleted++
	return nil
}
func (f *fakeTx) InsertMonitorTag(_ context.Context, p db.InsertMonitorTagParams) error {
	f.tagRows = append(f.tagRows, p)
	return nil
}
func (f *fakeTx) Commit(context.Context) error {
	if f.failAt == "commit" {
		return errors.New("boom")
	}
	f.committed = true
	return nil
}
func (f *fakeTx) Rollback(context.Context) error { f.rolled = true; return nil }

type fakeStore struct {
	tx      *fakeTx
	beginEr error
}

func (s *fakeStore) Begin(context.Context) (Tx, error) {
	if s.beginEr != nil {
		return nil, s.beginEr
	}
	return s.tx, nil
}
func (s *fakeStore) ListTagsByMonitor(context.Context, uuid.UUID) ([]db.MonitorTag, error) {
	out := []db.MonitorTag{}
	for _, t := range s.tx.tagRows {
		out = append(out, db.MonitorTag{Key: t.Key, Value: t.Value})
	}
	return out, nil
}

func input() Input {
	return Input{
		Name: "lb http:80", Type: "http", Target: "http://x", IntervalSeconds: 60, TimeoutSeconds: 10,
		Status: "active", Settings: json.RawMessage(`{}`), RetentionDays: 30,
		Tags: []tags.TagRequest{{Key: "env", Value: "prod"}},
	}
}

func TestCreatePersistsMonitorAndTagsAtomically(t *testing.T) {
	tx := &fakeTx{}
	c := &Creator{Store: &fakeStore{tx: tx}}
	res, err := c.Create(context.Background(), input())
	if err != nil {
		t.Fatal(err)
	}
	if !tx.committed || len(tx.created) != 1 || len(tx.tagRows) != 1 {
		t.Fatalf("tx state: %+v", tx)
	}
	if tx.created[0].State != "unknown" || tx.created[0].HistoryRetentionDays != 30 {
		t.Fatalf("params: %+v", tx.created[0])
	}
	if len(res.Tags) != 1 || res.Tags[0].Key != "env" {
		t.Fatalf("tags: %+v", res.Tags)
	}
}

func TestCreateRollsBackAndReportsStage(t *testing.T) {
	for stage, want := range map[string]Stage{"create": StageCreate, "tags": StageTags, "commit": StageCommit} {
		tx := &fakeTx{failAt: stage}
		_, err := (&Creator{Store: &fakeStore{tx: tx}}).Create(context.Background(), input())
		var se *StageError
		if !errors.As(err, &se) || se.Stage != want {
			t.Fatalf("%s: err = %v", stage, err)
		}
		if tx.committed || !tx.rolled {
			t.Fatalf("%s: committed=%v rolled=%v", stage, tx.committed, tx.rolled)
		}
	}
	_, err := (&Creator{Store: &fakeStore{beginEr: errors.New("x")}}).Create(context.Background(), input())
	var se *StageError
	if !errors.As(err, &se) || se.Stage != StageBegin {
		t.Fatalf("begin: %v", err)
	}
}

func TestCreateBroadcastsTagsOnlyWhenTagged(t *testing.T) {
	var got []string
	c := &Creator{Store: &fakeStore{tx: &fakeTx{}}, Broadcast: func(m hub.Message) { got = append(got, "x") }}
	if _, err := c.Create(context.Background(), input()); err != nil {
		t.Fatal(err)
	}
	in := input()
	in.Tags = nil
	if _, err := c.Create(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("broadcasts = %d, want 1", len(got))
	}
}
