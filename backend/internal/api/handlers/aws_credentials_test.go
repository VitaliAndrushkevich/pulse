package handlers

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds/awsfake"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

var (
	awsTestKeyID  = awsfake.KeyID("AKIA", "MNOP")
	awsTestSecret = awsfake.Secret("Test")
)

type fakeAWSStore struct {
	mu      sync.Mutex
	rows    map[uuid.UUID]db.AwsCredential
	createE error
	updateE error
	deleteE error
}

func newFakeAWSStore() *fakeAWSStore { return &fakeAWSStore{rows: map[uuid.UUID]db.AwsCredential{}} }

func (f *fakeAWSStore) CreateAWSCredential(_ context.Context, a db.CreateAWSCredentialParams) (db.AwsCredential, error) {
	if f.createE != nil {
		return db.AwsCredential{}, f.createE
	}
	r := db.AwsCredential{ID: uuid.New(), Name: a.Name, AccessKeyIDEnc: a.AccessKeyIDEnc, SecretAccessKeyEnc: a.SecretAccessKeyEnc, AccessKeyIDHint: a.AccessKeyIDHint, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	f.rows[r.ID] = r
	return r, nil
}
func (f *fakeAWSStore) GetAWSCredential(_ context.Context, id uuid.UUID) (db.AwsCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[id]
	if !ok {
		return r, pgx.ErrNoRows
	}
	return r, nil
}
func (f *fakeAWSStore) ListAWSCredentials(context.Context, db.ListAWSCredentialsParams) ([]db.AwsCredential, error) {
	out := []db.AwsCredential{}
	for _, r := range f.rows {
		out = append(out, r)
	}
	return out, nil
}
func (f *fakeAWSStore) CountAWSCredentials(context.Context) (int64, error) {
	return int64(len(f.rows)), nil
}
func (f *fakeAWSStore) UpdateAWSCredentialName(_ context.Context, a db.UpdateAWSCredentialNameParams) (db.AwsCredential, error) {
	if f.updateE != nil {
		return db.AwsCredential{}, f.updateE
	}
	r, ok := f.rows[a.ID]
	if !ok {
		return r, pgx.ErrNoRows
	}
	r.Name = a.Name
	f.rows[a.ID] = r
	return r, nil
}
func (f *fakeAWSStore) UpdateAWSCredentialPair(_ context.Context, a db.UpdateAWSCredentialPairParams) (db.AwsCredential, error) {
	r, ok := f.rows[a.ID]
	if !ok {
		return r, pgx.ErrNoRows
	}
	r.Name, r.AccessKeyIDEnc, r.SecretAccessKeyEnc, r.AccessKeyIDHint = a.Name, a.AccessKeyIDEnc, a.SecretAccessKeyEnc, a.AccessKeyIDHint
	f.rows[a.ID] = r
	return r, nil
}
func (f *fakeAWSStore) DeleteAWSCredential(_ context.Context, id uuid.UUID) (db.DeleteAWSCredentialRow, error) {
	if f.deleteE != nil {
		return db.DeleteAWSCredentialRow{}, f.deleteE
	}
	r, ok := f.rows[id]
	if !ok {
		return db.DeleteAWSCredentialRow{}, pgx.ErrNoRows
	}
	delete(f.rows, id)
	return db.DeleteAWSCredentialRow{ID: r.ID, Name: r.Name}, nil
}

func awsTestRouter(store *fakeAWSStore) (*gin.Engine, *AWSCredentialHandler) {
	gin.SetMode(gin.TestMode)
	h := NewAWSCredentialHandler(store, bytes.Repeat([]byte{7}, 32))
	r := gin.New()
	h.Register(r.Group("/api/v1"))
	return r, h
}

func awsDo(r http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

func createBody(name string) string {
	return `{"name":"` + name + `","access_key_id":"` + awsTestKeyID + `","secret_access_key":"` + awsTestSecret + `"}`
}

func TestAWSCredentialCreateNeverEchoesSecrets(t *testing.T) {
	logs := captureLogs(t)
	store := newFakeAWSStore()
	r, _ := awsTestRouter(store)
	w := awsDo(r, "POST", "/api/v1/aws-credentials", createBody("  prod  "))
	if w.Code != 201 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	for _, leak := range []string{awsTestKeyID, awsTestSecret} {
		if strings.Contains(w.Body.String(), leak) || strings.Contains(logs.String(), leak) {
			t.Fatal("secret material leaked")
		}
	}
	if !strings.Contains(w.Body.String(), `"access_key_id_hint":"AKIA...MNOP"`) || !strings.Contains(w.Body.String(), `"secret_configured":true`) || !strings.Contains(w.Body.String(), `"name":"prod"`) {
		t.Fatalf("unexpected body %s", w.Body)
	}
	for _, row := range store.rows {
		if bytes.Contains(row.AccessKeyIDEnc, []byte(awsTestKeyID)) || bytes.Contains(row.SecretAccessKeyEnc, []byte(awsTestSecret)) {
			t.Fatal("stored plaintext")
		}
	}
	if !strings.Contains(logs.String(), "aws credential created") {
		t.Fatal("missing audit log")
	}
	// GET and list never leak either.
	for _, p := range []string{"/api/v1/aws-credentials", "/api/v1/aws-credentials/" + func() string {
		for id := range store.rows {
			return id.String()
		}
		return ""
	}()} {
		g := awsDo(r, "GET", p, "")
		if g.Code != 200 || strings.Contains(g.Body.String(), awsTestKeyID) || strings.Contains(g.Body.String(), awsTestSecret) || strings.Contains(g.Body.String(), "_enc") {
			t.Fatalf("bad GET %s: %s", p, g.Body)
		}
	}
}

func TestAWSCredentialValidation(t *testing.T) {
	r, _ := awsTestRouter(newFakeAWSStore())
	long := strings.Repeat("a", 101)
	cases := map[string]string{
		"missing name":    `{"access_key_id":"` + awsTestKeyID + `","secret_access_key":"` + awsTestSecret + `"}`,
		"blank name":      createBody("   "),
		"long name":       createBody(long),
		"redacted name":   createBody("[REDACTED]"),
		"missing key":     `{"name":"a","secret_access_key":"` + awsTestSecret + `"}`,
		"missing secret":  `{"name":"a","access_key_id":"` + awsTestKeyID + `"}`,
		"asia key":        `{"name":"a","access_key_id":"` + awsfake.KeyID("ASIA", "0001") + `","secret_access_key":"` + awsTestSecret + `"}`,
		"bad key":         `{"name":"a","access_key_id":"AKIAshort","secret_access_key":"` + awsTestSecret + `"}`,
		"bad secret":      `{"name":"a","access_key_id":"` + awsTestKeyID + `","secret_access_key":"short"}`,
		"redacted secret": `{"name":"a","access_key_id":"` + awsTestKeyID + `","secret_access_key":"[REDACTED]"}`,
		"unknown field":   `{"name":"a","access_key_id":"` + awsTestKeyID + `","secret_access_key":"` + awsTestSecret + `","x":1}`,
		"not json":        `nope`,
	}
	for name, body := range cases {
		w := awsDo(r, "POST", "/api/v1/aws-credentials", body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "VALIDATION_ERROR") {
			t.Errorf("%s: got %d %s", name, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), awsTestSecret) {
			t.Errorf("%s: echoed secret", name)
		}
	}
	w := awsDo(r, "POST", "/api/v1/aws-credentials", `{"name":"a","access_key_id":"`+awsfake.KeyID("ASIA", "0001")+`","secret_access_key":"`+awsTestSecret+`"}`)
	if !strings.Contains(w.Body.String(), "temporary (ASIA)") {
		t.Fatalf("ASIA message unclear: %s", w.Body)
	}
}

func TestAWSCredentialBodyLimit(t *testing.T) {
	r, _ := awsTestRouter(newFakeAWSStore())
	w := awsDo(r, "POST", "/api/v1/aws-credentials", `{"name":"`+strings.Repeat("a", 10000)+`"}`)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d", w.Code)
	}
}

func TestAWSCredentialNameConflict(t *testing.T) {
	store := newFakeAWSStore()
	store.createE = &pgconn.PgError{Code: "23505", Message: "dup " + awsTestSecret}
	r, _ := awsTestRouter(store)
	w := awsDo(r, "POST", "/api/v1/aws-credentials", createBody("a"))
	if w.Code != 409 || !strings.Contains(w.Body.String(), "NAME_CONFLICT") || strings.Contains(w.Body.String(), awsTestSecret) {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestAWSCredentialUpdateSemantics(t *testing.T) {
	store := newFakeAWSStore()
	r, _ := awsTestRouter(store)
	w := awsDo(r, "POST", "/api/v1/aws-credentials", createBody("a"))
	var id uuid.UUID
	var oldIDEnc, oldSecEnc []byte
	for k, v := range store.rows {
		id, oldIDEnc, oldSecEnc = k, v.AccessKeyIDEnc, v.SecretAccessKeyEnc
	}
	_ = w
	path := "/api/v1/aws-credentials/" + id.String()

	// Name only keeps ciphertext.
	if w := awsDo(r, "PUT", path, `{"name":"renamed"}`); w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if !bytes.Equal(store.rows[id].AccessKeyIDEnc, oldIDEnc) || !bytes.Equal(store.rows[id].SecretAccessKeyEnc, oldSecEnc) {
		t.Fatal("ciphertext changed on name-only update")
	}
	// Half a pair is rejected.
	for _, body := range []string{`{"name":"x","access_key_id":"` + awsTestKeyID + `"}`, `{"name":"x","secret_access_key":"` + awsTestSecret + `"}`} {
		if w := awsDo(r, "PUT", path, body); w.Code != 400 || !strings.Contains(w.Body.String(), "VALIDATION_ERROR") {
			t.Fatalf("half pair accepted: %d %s", w.Code, w.Body)
		}
	}
	// Name is required.
	if w := awsDo(r, "PUT", path, `{}`); w.Code != 400 {
		t.Fatalf("got %d", w.Code)
	}
	// Full pair replaces ciphertext and hint.
	newKey := awsfake.KeyID("AKIA", "1234")
	if w := awsDo(r, "PUT", path, `{"name":"x","access_key_id":"`+newKey+`","secret_access_key":"`+awsTestSecret+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "AKIA...1234") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if bytes.Equal(store.rows[id].AccessKeyIDEnc, oldIDEnc) {
		t.Fatal("ciphertext not replaced")
	}
	if w := awsDo(r, "PUT", "/api/v1/aws-credentials/"+uuid.NewString(), `{"name":"x"}`); w.Code != 404 {
		t.Fatalf("got %d", w.Code)
	}
	if w := awsDo(r, "PUT", "/api/v1/aws-credentials/bad", `{"name":"x"}`); w.Code != 400 {
		t.Fatalf("got %d", w.Code)
	}
}

func TestAWSCredentialDelete(t *testing.T) {
	store := newFakeAWSStore()
	r, _ := awsTestRouter(store)
	awsDo(r, "POST", "/api/v1/aws-credentials", createBody("a"))
	var id uuid.UUID
	for k := range store.rows {
		id = k
	}
	store.deleteE = &pgconn.PgError{Code: "23503"}
	if w := awsDo(r, "DELETE", "/api/v1/aws-credentials/"+id.String(), ""); w.Code != 409 || !strings.Contains(w.Body.String(), "CREDENTIAL_IN_USE") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	store.deleteE = nil
	if w := awsDo(r, "DELETE", "/api/v1/aws-credentials/"+id.String(), ""); w.Code != 204 {
		t.Fatalf("got %d", w.Code)
	}
	if w := awsDo(r, "DELETE", "/api/v1/aws-credentials/"+id.String(), ""); w.Code != 404 {
		t.Fatalf("got %d", w.Code)
	}
}

type fakeAPIError struct{ code string }

func (e fakeAPIError) Error() string                 { return "sdk text " + awsTestSecret }
func (e fakeAPIError) ErrorCode() string             { return e.code }
func (e fakeAPIError) ErrorMessage() string          { return "msg" }
func (e fakeAPIError) ErrorFault() smithy.ErrorFault { return smithy.FaultClient }

func TestAWSCredentialTest(t *testing.T) {
	logs := captureLogs(t)
	store := newFakeAWSStore()
	r, h := awsTestRouter(store)
	awsDo(r, "POST", "/api/v1/aws-credentials", createBody("a"))
	var id uuid.UUID
	for k := range store.rows {
		id = k
	}
	path := "/api/v1/aws-credentials/" + id.String() + "/test"

	h.SetIdentityFunc(func(ctx context.Context, cfg aws.Config) (AWSIdentity, error) {
		c, err := cfg.Credentials.Retrieve(ctx)
		if err != nil || c.AccessKeyID != awsTestKeyID || c.SecretAccessKey != awsTestSecret {
			t.Error("wrong credentials passed to STS")
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing deadline")
		}
		return AWSIdentity{AccountID: "123456789012", ARN: "arn:aws:iam::123456789012:user/pulse"}, nil
	})
	w := awsDo(r, "POST", path, "")
	if w.Code != 200 || w.Body.String() != `{"account_id":"123456789012","arn":"arn:aws:iam::123456789012:user/pulse"}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}

	h.SetIdentityFunc(func(context.Context, aws.Config) (AWSIdentity, error) {
		return AWSIdentity{}, fakeAPIError{"InvalidClientTokenId"}
	})
	if w := awsDo(r, "POST", path, ""); w.Code != 422 || !strings.Contains(w.Body.String(), "AWS_AUTH_FAILED") || strings.Contains(w.Body.String(), "sdk text") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	h.SetIdentityFunc(func(context.Context, aws.Config) (AWSIdentity, error) {
		return AWSIdentity{}, errors.New("dial tcp: " + awsTestSecret)
	})
	if w := awsDo(r, "POST", path, ""); w.Code != 502 || !strings.Contains(w.Body.String(), "AWS_UNREACHABLE") || strings.Contains(w.Body.String(), awsTestSecret) {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if w := awsDo(r, "POST", "/api/v1/aws-credentials/"+uuid.NewString()+"/test", ""); w.Code != 404 {
		t.Fatalf("got %d", w.Code)
	}
	for _, leak := range []string{awsTestKeyID, awsTestSecret} {
		if strings.Contains(logs.String(), leak) {
			t.Fatal("log leak")
		}
	}
}

func TestAWSCredentialTestBusy(t *testing.T) {
	store := newFakeAWSStore()
	r, h := awsTestRouter(store)
	awsDo(r, "POST", "/api/v1/aws-credentials", createBody("a"))
	var id uuid.UUID
	for k := range store.rows {
		id = k
	}
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	h.SetIdentityFunc(func(context.Context, aws.Config) (AWSIdentity, error) {
		started <- struct{}{}
		<-release
		return AWSIdentity{}, nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); awsDo(r, "POST", "/api/v1/aws-credentials/"+id.String()+"/test", "") }()
	}
	for i := 0; i < 4; i++ {
		<-started
	}
	w := awsDo(r, "POST", "/api/v1/aws-credentials/"+id.String()+"/test", "")
	if w.Code != 429 || !strings.Contains(w.Body.String(), "TEST_BUSY") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	close(release)
	wg.Wait()
}

func TestAWSCredentialDeleteLogsNameFromSingleQuery(t *testing.T) {
	store := newFakeAWSStore()
	r, _ := awsTestRouter(store)
	awsDo(r, "POST", "/api/v1/aws-credentials", createBody("prod-key"))
	var id uuid.UUID
	for k := range store.rows {
		id = k
	}
	logs := captureLogs(t)
	if w := awsDo(r, "DELETE", "/api/v1/aws-credentials/"+id.String(), ""); w.Code != 204 {
		t.Fatalf("got %d", w.Code)
	}
	if !strings.Contains(logs.String(), "prod-key") {
		t.Fatalf("audit log missing name: %s", logs)
	}
}

func TestAWSCredentialRejectsTrailingJSON(t *testing.T) {
	r, _ := awsTestRouter(newFakeAWSStore())
	for _, body := range []string{createBody("a") + `{}`, createBody("a") + ` garbage`} {
		w := awsDo(r, "POST", "/api/v1/aws-credentials", body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "VALIDATION_ERROR") || !strings.Contains(w.Body.String(), "invalid request body") {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
	}
	if w := awsDo(r, "POST", "/api/v1/aws-credentials", createBody("a")+"\n  "); w.Code != 201 {
		t.Fatalf("trailing whitespace should be accepted, got %d %s", w.Code, w.Body)
	}
}
