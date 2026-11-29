package handlers

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/VitaliAndrushkevich/pulse/internal/notification"
)

const (
	snsTestARN  = "arn:aws:sns:eu-west-1:123456789012:pulse-alerts"
	snsTestFIFO = "arn:aws:sns:us-east-1:123456789012:pulse-alerts.fifo"
)

func snsRequestBody(name, arn string, cred uuid.UUID, extra map[string]interface{}) map[string]interface{} {
	cfg := map[string]interface{}{"topic_arn": arn, "aws_credential_id": cred.String()}
	for k, v := range extra {
		cfg[k] = v
	}
	return map[string]interface{}{"name": name, "type": "sns", "config": cfg}
}

func TestSNSChannelCreateReadRedactionAndColumn(t *testing.T) {
	_, f, router := channelTestHandler(t)
	cred := uuid.New()
	f.creds[cred] = "prod-aws"
	body := snsRequestBody("Alerts", snsTestFIFO, cred, map[string]interface{}{"leak": "do-not-store", "access_key": "nope"})
	raw := channelTestRequest(t, router, "POST", "/api/v1/notifications/channels", body, 201)
	var ch channelResponse
	if err := json.Unmarshal(raw, &ch); err != nil {
		t.Fatal(err)
	}
	var cfg map[string]interface{}
	if err := json.Unmarshal(ch.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{"topic_arn": snsTestFIFO, "region": "us-east-1", "aws_credential_id": cred.String(), "aws_credential_name": "prod-aws", "message_group_id": "pulse"}
	if len(cfg) != len(want) {
		t.Fatalf("unexpected read config: %v", cfg)
	}
	for k, v := range want {
		if cfg[k] != v {
			t.Fatalf("%s = %v want %v", k, cfg[k], v)
		}
	}
	stored := f.channels[ch.ID]
	if !stored.AwsCredentialID.Valid || uuid.UUID(stored.AwsCredentialID.Bytes) != cred {
		t.Fatal("aws_credential_id column not written")
	}
	if strings.Contains(string(stored.Config), "do-not-store") || strings.Contains(string(stored.Config), "nope") {
		t.Fatalf("unknown fields persisted: %s", stored.Config)
	}
	// GET returns the same redacted shape, including the credential name.
	got := channelTestRequest(t, router, "GET", "/api/v1/notifications/channels/"+ch.ID.String(), nil, 200)
	if !strings.Contains(string(got), `"aws_credential_name":"prod-aws"`) {
		t.Fatalf("name missing on GET: %s", got)
	}
}

func TestSNSChannelCredentialMustExist(t *testing.T) {
	_, f, router := channelTestHandler(t)
	body := snsRequestBody("Alerts", snsTestARN, uuid.New(), nil)
	raw := channelTestRequest(t, router, "POST", "/api/v1/notifications/channels", body, 400)
	if !strings.Contains(string(raw), "VALIDATION_ERROR") || !strings.Contains(string(raw), "aws_credential_id not found") {
		t.Fatalf("unexpected body: %s", raw)
	}
	if f.writes != 0 {
		t.Fatal("channel written for unknown credential")
	}
	channelTestRequest(t, router, "POST", "/api/v1/notifications/channels/test", body, 400)
}

func TestSNSChannelUpdateUnknownChannelIs404BeforeCredentialCheck(t *testing.T) {
	_, f, router := channelTestHandler(t)
	body := snsRequestBody("Alerts", snsTestARN, uuid.New(), nil)
	raw := channelTestRequest(t, router, "PUT", "/api/v1/notifications/channels/"+uuid.New().String(), body, 404)
	if !strings.Contains(string(raw), "NOT_FOUND") {
		t.Fatalf("unexpected body: %s", raw)
	}
	if f.writes != 0 {
		t.Fatal("channel written for unknown channel")
	}
}

func TestSNSChannelForeignKeyViolationIs400(t *testing.T) {
	_, f, router := channelTestHandler(t)
	cred := uuid.New()
	f.creds[cred] = "gone-soon"
	f.writeErr = &pgconn.PgError{Code: "23503", Message: "insert violates foreign key constraint"}
	raw := channelTestRequest(t, router, "POST", "/api/v1/notifications/channels", snsRequestBody("A", snsTestARN, cred, nil), 400)
	if !strings.Contains(string(raw), "VALIDATION_ERROR") || strings.Contains(string(raw), "foreign key") {
		t.Fatalf("unexpected body: %s", raw)
	}
}

func TestSNSChannelValidationErrors(t *testing.T) {
	_, f, router := channelTestHandler(t)
	cred := uuid.New()
	f.creds[cred] = "c"
	bodies := []map[string]interface{}{
		snsRequestBody("A", "arn:aws:sns:nope", cred, nil),
		snsRequestBody("A", snsTestARN, cred, map[string]interface{}{"message_group_id": "g"}),
		snsRequestBody("A", snsTestFIFO, cred, map[string]interface{}{"message_group_id": "has space"}),
		{"name": "A", "type": "sns", "config": map[string]interface{}{"topic_arn": snsTestARN}},
		{"name": "A", "type": "sns", "config": map[string]interface{}{"topic_arn": snsTestARN, "aws_credential_id": "not-a-uuid"}},
	}
	for i, b := range bodies {
		raw := channelTestRequest(t, router, "POST", "/api/v1/notifications/channels", b, 400)
		if !strings.Contains(string(raw), "VALIDATION_ERROR") {
			t.Fatalf("case %d: %s", i, raw)
		}
	}
	if f.writes != 0 {
		t.Fatal("invalid sns channel persisted")
	}
}

func TestSNSChannelUpdateRoundTripAndTypeSwitchClearsColumn(t *testing.T) {
	_, f, router := channelTestHandler(t)
	cred := uuid.New()
	f.creds[cred] = "prod-aws"
	raw := channelTestRequest(t, router, "POST", "/api/v1/notifications/channels", snsRequestBody("A", snsTestARN, cred, nil), 201)
	var edit map[string]interface{}
	if err := json.Unmarshal(raw, &edit); err != nil {
		t.Fatal(err)
	}
	id := edit["id"].(string)
	// The UI sends the redacted read config back on edit; extra read-only fields are ignored.
	edit["name"] = "Renamed"
	raw = channelTestRequest(t, router, "PUT", "/api/v1/notifications/channels/"+id, edit, 200)
	if !strings.Contains(string(raw), "Renamed") || !strings.Contains(string(raw), `"region":"eu-west-1"`) {
		t.Fatalf("unexpected body: %s", raw)
	}
	chID := uuid.MustParse(id)
	if strings.Contains(string(f.channels[chID].Config), "region") || strings.Contains(string(f.channels[chID].Config), "aws_credential_name") {
		t.Fatalf("read-only fields persisted: %s", f.channels[chID].Config)
	}
	if !f.channels[chID].AwsCredentialID.Valid {
		t.Fatal("column lost on update")
	}
	// Unknown credential on update is rejected without changing the row.
	edit["config"].(map[string]interface{})["aws_credential_id"] = uuid.NewString()
	channelTestRequest(t, router, "PUT", "/api/v1/notifications/channels/"+id, edit, 400)
	if uuid.UUID(f.channels[chID].AwsCredentialID.Bytes) != cred {
		t.Fatal("rejected update changed the row")
	}
	// Switching to another type clears the credential reference.
	other := map[string]interface{}{"name": "Mail", "type": "email", "config": map[string]interface{}{"recipients": []string{"a@example.com"}}}
	channelTestRequest(t, router, "PUT", "/api/v1/notifications/channels/"+id, other, 200)
	if f.channels[chID].AwsCredentialID.Valid {
		t.Fatal("non-sns channel kept an aws credential reference")
	}
}

func TestNonSNSChannelsNeverWriteCredentialColumn(t *testing.T) {
	_, f, router := channelTestHandler(t)
	raw := channelTestRequest(t, router, "POST", "/api/v1/notifications/channels", channelTestWebhook("https://example.com", "token"), 201)
	var ch channelResponse
	_ = json.Unmarshal(raw, &ch)
	if f.channels[ch.ID].AwsCredentialID.Valid {
		t.Fatal("webhook channel has an aws credential reference")
	}
}

func TestSNSChannelDraftTestUsesInjectedDeliverer(t *testing.T) {
	h, f, router := channelTestHandler(t)
	cred := uuid.New()
	f.creds[cred] = "c"
	var mu sync.Mutex
	var kinds []string
	var deadline bool
	h.SetNativeDeliverFn(func(ctx context.Context, kind string, raw json.RawMessage, _ []byte, _ notification.TemplateData, _ uuid.UUID) error {
		mu.Lock()
		defer mu.Unlock()
		kinds = append(kinds, kind)
		_, deadline = ctx.Deadline()
		if !strings.Contains(string(raw), snsTestARN) {
			t.Error("deliverer got wrong config")
		}
		return nil
	})
	raw := channelTestRequest(t, router, "POST", "/api/v1/notifications/channels/test", snsRequestBody("A", snsTestARN, cred, nil), 200)
	if !strings.Contains(string(raw), `"success":true`) || len(kinds) != 1 || kinds[0] != "sns" || !deadline {
		t.Fatalf("draft test failed: %s kinds=%v deadline=%v", raw, kinds, deadline)
	}
	if f.writes != 0 {
		t.Fatal("draft test persisted a channel")
	}
	// The shared 4-slot limit applies to sns too.
	for i := 0; i < cap(h.testSlots); i++ {
		h.testSlots <- struct{}{}
	}
	channelTestRequest(t, router, "POST", "/api/v1/notifications/channels/test", snsRequestBody("A", snsTestARN, cred, nil), 429)
}
