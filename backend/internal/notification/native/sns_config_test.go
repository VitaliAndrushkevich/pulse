package native

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const (
	stdARN  = "arn:aws:sns:eu-west-1:123456789012:pulse-alerts"
	fifoARN = "arn:aws:sns:us-east-1:123456789012:pulse-alerts.fifo"
)

func snsRaw(arn, cred, group string) json.RawMessage {
	m := map[string]string{"topic_arn": arn, "aws_credential_id": cred}
	if group != "" {
		m["message_group_id"] = group
	}
	b, _ := json.Marshal(m)
	return b
}

func TestSNSIsType(t *testing.T) {
	t.Parallel()
	if !IsType("sns") {
		t.Fatal("sns must be a native type")
	}
}

func TestParseTopicARN(t *testing.T) {
	t.Parallel()
	cases := []struct {
		arn    string
		region string
		fifo   bool
		ok     bool
	}{
		{stdARN, "eu-west-1", false, true},
		{fifoARN, "us-east-1", true, true},
		{"arn:aws-cn:sns:cn-north-1:123456789012:t", "cn-north-1", false, true},
		{"arn:aws-us-gov:sns:us-gov-west-1:123456789012:t.fifo", "us-gov-west-1", true, true},
		{"", "", false, false},
		{"arn:aws:sqs:eu-west-1:123456789012:q", "", false, false},
		{"arn:aws:sns:eu-west-1:12345678901:t", "", false, false},
		{"arn:aws:sns:eu-west-1:123456789012:", "", false, false},
		{"arn:aws:sns:eu-west-1:123456789012:bad name", "", false, false},
		{"arn:aws:sns:eu-west-1:123456789012:t:sub", "", false, false},
		{"arn:aws:sns:eu-west-1:123456789012:t\n", "", false, false},
		{"arn:aws:sns:EU-west-1:123456789012:t", "", false, false},
		{"arn:aws:sns:eu-west-1:123456789012:" + strings.Repeat("a", 257), "", false, false},
		{"xarn:aws:sns:eu-west-1:123456789012:t", "", false, false},
	}
	for _, tc := range cases {
		region, fifo, err := ParseTopicARN(tc.arn)
		if (err == nil) != tc.ok {
			t.Fatalf("%q: ok=%v err=%v", tc.arn, tc.ok, err)
		}
		if tc.ok && (region != tc.region || fifo != tc.fifo) {
			t.Fatalf("%q: got %q %v", tc.arn, region, fifo)
		}
	}
}

func TestSNSValidate(t *testing.T) {
	t.Parallel()
	cred := uuid.NewString()
	ok := []json.RawMessage{
		snsRaw(stdARN, cred, ""),
		snsRaw(fifoARN, cred, ""),
		snsRaw(fifoARN, cred, "group-1"),
		json.RawMessage(`{"topic_arn":"` + stdARN + `","aws_credential_id":"` + cred + `","message_group_id":"","extra":{"a":1}}`),
	}
	for i, raw := range ok {
		if err := Validate("sns", raw); err != nil {
			t.Fatalf("valid case %d rejected: %v", i, err)
		}
	}
	bad := map[string]json.RawMessage{
		"missing arn":          json.RawMessage(`{"aws_credential_id":"` + cred + `"}`),
		"bad arn":              snsRaw("arn:aws:sns:nope", cred, ""),
		"missing credential":   json.RawMessage(`{"topic_arn":"` + stdARN + `"}`),
		"credential not uuid":  snsRaw(stdARN, "not-a-uuid", ""),
		"nil credential":       snsRaw(stdARN, uuid.Nil.String(), ""),
		"group on standard":    snsRaw(stdARN, cred, "pulse"),
		"group too long":       snsRaw(fifoARN, cred, strings.Repeat("a", 129)),
		"group with space":     snsRaw(fifoARN, cred, "a b"),
		"group non ascii":      snsRaw(fifoARN, cred, "gr\u00fcppe"),
		"arn wrong type":       json.RawMessage(`{"topic_arn":5,"aws_credential_id":"` + cred + `"}`),
		"credential wrong typ": json.RawMessage(`{"topic_arn":"` + stdARN + `","aws_credential_id":7}`),
		"null":                 json.RawMessage(`null`),
		"array":                json.RawMessage(`[]`),
	}
	for name, raw := range bad {
		if err := Validate("sns", raw); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

func TestSNSPrepareAllowlistsAndDefaults(t *testing.T) {
	t.Parallel()
	key := bytes.Repeat([]byte{1}, 32)
	cred := uuid.NewString()
	input := json.RawMessage(`{"topic_arn":"` + fifoARN + `","aws_credential_id":"` + cred + `","access_key":"x","bot_token":"y","extra":1}`)
	stored, err := Prepare("sns", input, nil, key)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(stored, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"topic_arn": fifoARN, "aws_credential_id": cred, "message_group_id": "pulse"}
	if len(got) != len(want) {
		t.Fatalf("unexpected fields persisted: %s", stored)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v want %v", k, got[k], v)
		}
	}
	std, err := Prepare("sns", snsRaw(stdARN, cred, ""), nil, key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(std), "message_group_id") {
		t.Fatalf("standard topic persisted a group id: %s", std)
	}
	// Previous config is irrelevant: there is no secret to preserve.
	if _, err := Prepare("sns", snsRaw(stdARN, cred, ""), json.RawMessage(`garbage`), key); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare("sns", json.RawMessage(`{}`), nil, key); err == nil {
		t.Fatal("empty config accepted")
	}
}

func TestSNSRedact(t *testing.T) {
	t.Parallel()
	cred := uuid.NewString()
	raw := json.RawMessage(`{"topic_arn":"` + fifoARN + `","aws_credential_id":"` + cred + `","message_group_id":"g","leak":"secret"}`)
	var got map[string]any
	if err := json.Unmarshal(Redact("sns", raw), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"topic_arn": fifoARN, "region": "us-east-1", "aws_credential_id": cred, "aws_credential_name": "", "message_group_id": "g"}
	if len(got) != len(want) {
		t.Fatalf("unexpected redacted fields: %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v want %v", k, got[k], v)
		}
	}
	std := Redact("sns", snsRaw(stdARN, cred, ""))
	if strings.Contains(string(std), "message_group_id") || strings.Contains(string(std), "_configured") {
		t.Fatalf("standard topic redaction wrong: %s", std)
	}
	for _, corrupt := range []string{`{`, `null`, `[]`, `{"topic_arn":"bad","aws_credential_id":"` + cred + `"}`, `{"topic_arn":"` + stdARN + `","aws_credential_id":"nope"}`} {
		if string(Redact("sns", json.RawMessage(corrupt))) != "{}" {
			t.Fatalf("corrupt config returned: %s", corrupt)
		}
	}
}

func TestSNSCredentialID(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	got, ok := CredentialID("sns", snsRaw(stdARN, id.String(), ""))
	if !ok || got != id {
		t.Fatalf("got %v %v", got, ok)
	}
	if _, ok := CredentialID("slack", snsRaw(stdARN, id.String(), "")); ok {
		t.Fatal("non-sns type returned a credential")
	}
	if _, ok := CredentialID("sns", json.RawMessage(`{"aws_credential_id":"x"}`)); ok {
		t.Fatal("invalid id accepted")
	}
}
