# Heartbeat monitoring from AWS Lambda and EventBridge

Heartbeat (push) monitors are a dead-man's switch: your job calls Pulse when it
finishes, and Pulse raises an alert when the call does not arrive in time. This
guide shows how to wire that up from AWS Lambda, EventBridge Scheduler,
EventBridge rules and EventBridge API destinations.

Pulse needs **no AWS credentials** for this. AWS calls Pulse's public ping URL,
the same way a cron host would. For the credentials Pulse itself uses (SNS,
ALB/NLB discovery) see [AWS-IAM.md](AWS-IAM.md).

Conventions used below: `<PULSE_BASE_URL>` is your public Pulse URL (for example
`https://pulse.example.com`), `<HEARTBEAT_TOKEN>` is the ping token, and
`111122223333` is a placeholder AWS account ID. Every JSON or CLI block is an
**example**: adjust names, regions and ARNs before use.

## 1. Concept and when to use it

A heartbeat has an `expected_interval_seconds` and a `grace_seconds`. Each
success ping sets the next deadline to `now + interval + grace`. If the deadline
passes while the heartbeat is `up` and `active`, the evaluator sweep (1 second
tick by default) flips it to `down` and a missed-run event is recorded. See the
[API reference](API.md#heartbeats-push-monitoring) for the CRUD endpoints.

Use a heartbeat when Pulse cannot probe the thing, or when "it did not run" is
the failure you care about:

| Use a heartbeat | Use a normal monitor |
|-----------------|----------------------|
| Scheduled Lambda, nightly Batch job, Step Functions cron workflow | Public HTTP(S) endpoint, TCP port, DNS, TLS expiry |
| Backup, report, certificate renewal, data import | Load balancer or service that is reachable from Pulse |
| Anything behind a VPC with no inbound path from Pulse | Anything where you want latency and status-code history |

Behaviour that matters for AWS setups, all from the ping handler and the
evaluator:

- Routes: `GET` and `POST` on `/ping/{token}` (success) and
  `/ping/{token}/fail` (explicit failure). They are root-level, not under
  `/api/v1`, and need no `Authorization` header. The request body is ignored.
- Responses: `200` with the text `OK`; a minimal `404` (`not found`) for an
  unknown, malformed (shorter than 8 characters), or rotated token;
  `500` (`DB_ERROR`) if the write fails.
- A new heartbeat is in state `new` with no deadline. **It cannot go `down`
  until the first success ping arrives.** Send one ping after deployment (or
  invoke the job once) to arm it.
- `/fail` sets the state to `down` immediately, without moving the deadline or
  `last_success_at`. The next success ping returns it to `up`.
- A paused heartbeat still records pings, but the evaluator ignores it.
- Token format: 43 characters, base64url, no padding (256 random bits). Only a
  SHA-256 digest and an 8 character prefix are stored. The raw token is returned
  once, on create and on rotate-token.
- I found no application-level rate limit and no request body size limit in the
  Pulse code (the ping routes only add the standard recovery, logging and
  request-ID middleware). A reverse proxy or load balancer in front of Pulse may
  still enforce its own limits.

## 2. AWS Lambda

### Design rules

1. **Ping on success, at the very end of the handler**, after all work is done.
   Pinging earlier proves nothing.
2. **Call `/fail` from the error path** you catch, then re-raise (or return the
   error) so Lambda still records the failure and applies its normal retry
   behaviour.
3. **Use a short HTTP timeout (2 to 5 seconds) and never let a ping failure fail
   the function.** A Pulse outage or network blip must not turn a good run into
   a failed one. A missed ping is exactly what the heartbeat deadline is for.
4. **Never log the ping URL.** The token is a bearer secret (see
   [section 5](#5-security-notes)). Log only the status code or the exception
   class.
5. **Keep the token out of the code and the repo.** See the next section.
6. Set the heartbeat `grace_seconds` above the worst-case runtime plus cold
   start and retries (see [section 3](#3-scheduling-a-lambda-eventbridge-scheduler-and-rules)).

### Where to keep the token

| Option | Notes |
|--------|-------|
| SSM Parameter Store `SecureString` | Cheapest. The env var holds only the parameter **name**; the function reads and caches the value at cold start. |
| Secrets Manager secret | Same pattern; adds rotation tooling and a per-secret cost. |
| Lambda environment variable | Simplest. Anyone allowed to read the function configuration can read the value, so restrict `lambda:GetFunction*` and enable a customer managed KMS key for the function. Prefer the two options above for shared accounts. |

Minimal execution-role permissions for the Parameter Store option (example,
add to the function role next to the basic logging permissions):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "ReadPulseHeartbeatToken",
      "Effect": "Allow",
      "Action": "ssm:GetParameter",
      "Resource": "arn:aws:ssm:eu-west-1:111122223333:parameter/pulse/nightly-backup/token"
    },
    {
      "Sid": "DecryptWithCustomerManagedKey",
      "Effect": "Allow",
      "Action": "kms:Decrypt",
      "Resource": "arn:aws:kms:eu-west-1:111122223333:key/<KMS_KEY_ID>"
    }
  ]
}
```

Notes:

- `ssm:GetParameter` is the only SSM action the examples call. Do not grant
  `ssm:GetParameters*` or `ssm:GetParameterHistory` unless needed: each action is
  authorized separately and each can return the value.
- The `kms:Decrypt` statement applies only when the parameter is encrypted with
  a customer managed key. With the default `alias/aws/ssm` key, AWS documents
  that the key grants decrypt to all principals in the account, so no extra
  statement is needed (and no per-parameter isolation exists).
- For Secrets Manager use `secretsmanager:GetSecretValue` on the secret ARN. The
  ARN ends in a six character random suffix, so use
  `arn:aws:secretsmanager:eu-west-1:111122223333:secret:pulse/nightly-backup-*`.
  Add the same `kms:Decrypt` statement if the secret uses a customer managed key.

Create the parameter (example; type `SecureString`):

```bash
aws ssm put-parameter \
  --name /pulse/nightly-backup/token \
  --type SecureString \
  --value "<HEARTBEAT_TOKEN>"
```

Note that the value ends up in your shell history; prefer
`--cli-input-json file://...` from a file with restricted permissions.

### Network

A Lambda function **not** attached to a VPC reaches the internet directly. A
function attached to a VPC has no internet path by default: put it in private
subnets routed through a NAT gateway (or provide another egress route) so it can
reach `<PULSE_BASE_URL>`. The SSM or Secrets Manager call also needs egress or a
VPC interface endpoint for that service. If Pulse runs inside the same VPC or a
peered network, point `PULSE_URL` at its private address instead; the URL must
still match a TLS certificate your runtime trusts.

### Python (stdlib only)

Environment variables: `PULSE_BASE_URL` (for example `https://pulse.example.com`)
and `PULSE_TOKEN_PARAM` (the SSM parameter name). Runtime: Python 3.12 or newer
(`boto3` is included in the Lambda Python runtime).

```python
import os
import urllib.request

import boto3

_ssm = boto3.client("ssm")
_token = None  # cached across warm invocations


def _get_token():
    global _token
    if _token is None:
        resp = _ssm.get_parameter(Name=os.environ["PULSE_TOKEN_PARAM"], WithDecryption=True)
        _token = resp["Parameter"]["Value"]
    return _token


def ping(suffix=""):
    """Best effort. Never raises and never logs the URL."""
    try:
        url = f"{os.environ['PULSE_BASE_URL'].rstrip('/')}/ping/{_get_token()}{suffix}"
        req = urllib.request.Request(url, method="POST")
        with urllib.request.urlopen(req, timeout=3) as resp:  # seconds
            resp.read()
    except Exception as exc:  # includes HTTPError, URLError, timeouts, SSM errors
        # Log the type only: str(exc) or exc.url could contain the token.
        print(f"pulse ping failed: {type(exc).__name__}")


def do_work(event):
    ...  # your job


def handler(event, context):
    try:
        result = do_work(event)
    except Exception:
        ping("/fail")
        raise
    ping()  # success, after all work is done
    return result
```

`urllib` raises `HTTPError` for any non-2xx answer (a `404` for a wrong token
included), which the `except` branch swallows after logging the class name.

### Node.js 20+ (global `fetch`)

Environment variables: `PULSE_BASE_URL` and `PULSE_TOKEN_PARAM`. The Node.js 20
runtime includes AWS SDK v3. This is an ES module (`index.mjs`).

```javascript
import { SSMClient, GetParameterCommand } from "@aws-sdk/client-ssm";

const ssm = new SSMClient({});
let token; // cached across warm invocations

async function getToken() {
  if (!token) {
    const out = await ssm.send(
      new GetParameterCommand({ Name: process.env.PULSE_TOKEN_PARAM, WithDecryption: true }),
    );
    token = out.Parameter.Value;
  }
  return token;
}

// Best effort. Never throws and never logs the URL.
async function ping(suffix = "") {
  try {
    const base = process.env.PULSE_BASE_URL.replace(/\/+$/, "");
    const res = await fetch(`${base}/ping/${await getToken()}${suffix}`, {
      method: "POST",
      signal: AbortSignal.timeout(3000), // milliseconds
    });
    await res.arrayBuffer(); // drain the body so the socket is released
    if (!res.ok) console.log(`pulse ping returned HTTP ${res.status}`);
  } catch (err) {
    console.log(`pulse ping failed: ${err.name}`); // not err.message / err.cause
  }
}

async function doWork(event) {
  // your job
}

export const handler = async (event) => {
  let result;
  try {
    result = await doWork(event);
  } catch (err) {
    await ping("/fail");
    throw err;
  }
  await ping(); // success, after all work is done
  return result;
};
```

Always `await` the ping: the Node.js runtime may freeze the execution
environment as soon as the handler returns, which would drop an unfinished
request.

## 3. Scheduling a Lambda: EventBridge Scheduler and rules

Both EventBridge Scheduler (`rate(...)`, `cron(...)`, `at(...)`) and
scheduled EventBridge rules can invoke the Lambda above. The heartbeat must
mirror the schedule:

- `expected_interval_seconds` = the period between runs (`rate(1 hour)` is
  `3600`; a daily cron is `86400`).
- `grace_seconds` = everything that can legitimately delay the ping:
  the schedule's flexible time window (if you enabled one), cold start,
  worst-case runtime, and your retry budget. Pulse computes
  `last_success_at + interval + grace`, so a run that is a few minutes late
  still passes if grace covers it.
- Cron expressions are evaluated in UTC by scheduled rules; Scheduler lets you
  set a time zone. Pulse's heartbeat has no cron or time-zone concept (it only
  has interval and grace), so for a weekday-only or monthly schedule set the
  interval to the longest gap between runs (for example 3 days for a Monday to
  Friday job, so the weekend does not alert) and accept that this detects a
  miss only after that long.
- Create the heartbeat, deploy, then invoke the function once to arm it
  (state `new` to `up`).
- Sizing example: hourly job, typical runtime 40 s, timeout 5 min, 15 min of
  Scheduler flexible window: interval `3600`, grace `1500` or more.

Example Scheduler schedule (placeholders; the role must allow
`lambda:InvokeFunction` on the function and trust `scheduler.amazonaws.com`):

```bash
aws scheduler create-schedule \
  --name nightly-backup \
  --schedule-expression "cron(0 2 * * ? *)" \
  --schedule-expression-timezone "UTC" \
  --flexible-time-window '{"Mode":"OFF"}' \
  --target '{
    "Arn": "arn:aws:lambda:eu-west-1:111122223333:function:nightly-backup",
    "RoleArn": "arn:aws:iam::111122223333:role/scheduler-invoke-nightly-backup"
  }'
```

The matching heartbeat: interval `86400`, grace `3600`.

Async Lambda invocations are retried by Lambda on error by default. If your
handler sends `/fail` and re-raises, a successful retry then sends a success
ping, which returns the heartbeat to `up` (and a recovery notification fires).
If you do not want a transient first-attempt failure to alert, send `/fail` only
when the final attempt fails, or turn the retries down on the function.

## 4. EventBridge API destinations (no Lambda)

An EventBridge rule can call the Pulse ping URL directly, so a Batch job or a
Step Functions execution that finishes reports itself without any glue code.

### Requirements and exact behaviour

- The endpoint must be **HTTPS** and publicly reachable with a publicly trusted
  certificate; API destinations do not support mTLS or private networks that way,
  and requests must complete within 5 seconds
  ([AWS docs](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-api-destinations.html)).
  A Pulse instance on a private address or with a self-signed certificate cannot
  be called this way; use the Lambda approach in a VPC instead.
- Every API destination needs a **connection**, which carries an authorization
  type: Basic, API key, or OAuth. Pulse's ping endpoints do no header
  authentication (the token in the path is the credential, and the handler reads
  nothing but the path), so any value is accepted. The simplest valid choice is
  **API key** authorization with a dummy header: EventBridge then adds that
  header to each request and Pulse ignores it. Do not put the real token in the
  key value; it adds nothing and spreads the secret.
- The token lives in the API destination's **invocation endpoint URL**
  (`<PULSE_BASE_URL>/ping/<HEARTBEAT_TOKEN>`). That URL is stored in your AWS
  account, so anyone with `events:DescribeApiDestination` can read it. Treat that
  permission as read access to the token.
- One API destination per URL: create one for `/ping/<token>` and a second for
  `/ping/<token>/fail`, and one pair per heartbeat.
- Use `POST` (or `GET`; Pulse accepts both). With `POST` EventBridge sends the
  event JSON as the body, which Pulse ignores. To avoid sending job details to
  Pulse at all, give the target a constant `Input` of `{}` (or an input
  transformer).
- **Invocation rate limit:** set it low (for example `1` to `5` per second) for
  a ping that fires once per job. The setting is optional, its minimum is `1`,
  and AWS has documented a range of 1 to 300 per second. EventBridge queues
  events above the limit and may drop them if the backlog exceeds the retry
  window.
- Retries: EventBridge retries on `401`, `407`, `409`, `429` and `5xx`, and does
  not retry other `4xx`. Pulse answers a bad or rotated token with `404`, so that
  is not retried; it answers `500` on a database error, which is. A duplicate
  success or fail ping is harmless to the heartbeat state.
- IAM: the rule's target role needs `events:InvokeApiDestination` on the
  destination ARN (the destination ARN ends in `/<name>/<id>`, hence the `/*`).

### Resources (example CLI)

```bash
# 1. Connection with a dummy API key header (the header is ignored by Pulse).
aws events create-connection \
  --name pulse-heartbeat \
  --authorization-type API_KEY \
  --auth-parameters '{"ApiKeyAuthParameters":{"ApiKeyName":"X-Pulse-Unused","ApiKeyValue":"unused"}}'

# 2. The connection must be AUTHORIZED before you create destinations.
aws events describe-connection --name pulse-heartbeat --query ConnectionState

# 3. One API destination per URL.
aws events create-api-destination \
  --name pulse-nightly-backup-ping \
  --connection-arn arn:aws:events:eu-west-1:111122223333:connection/pulse-heartbeat/<CONNECTION_ID> \
  --invocation-endpoint "<PULSE_BASE_URL>/ping/<HEARTBEAT_TOKEN>" \
  --http-method POST \
  --invocation-rate-limit-per-second 2

aws events create-api-destination \
  --name pulse-nightly-backup-fail \
  --connection-arn arn:aws:events:eu-west-1:111122223333:connection/pulse-heartbeat/<CONNECTION_ID> \
  --invocation-endpoint "<PULSE_BASE_URL>/ping/<HEARTBEAT_TOKEN>/fail" \
  --http-method POST \
  --invocation-rate-limit-per-second 2
```

Prefer CloudFormation or Terraform with the token read from a parameter marked
secret over typing it into a shell. Creating a connection also creates a secret
in Secrets Manager on your behalf (AWS-managed, billed with the destination).

### IAM role for the rule target (example)

Trust policy (principal `events.amazonaws.com`):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Principal": { "Service": "events.amazonaws.com" },
      "Action": "sts:AssumeRole",
      "Condition": {
        "StringEquals": { "aws:SourceAccount": "111122223333" }
      }
    }
  ]
}
```

Permissions policy, scoped to exactly the two destinations:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": "events:InvokeApiDestination",
      "Resource": [
        "arn:aws:events:eu-west-1:111122223333:api-destination/pulse-nightly-backup-ping/*",
        "arn:aws:events:eu-west-1:111122223333:api-destination/pulse-nightly-backup-fail/*"
      ]
    }
  ]
}
```

### Rule patterns

AWS Batch job result. Batch publishes `Batch Job State Change` events from source
`aws.batch`, with the state in `detail.status`. Narrow by queue or job name so you
only match the job this heartbeat tracks.

Success rule, target `pulse-nightly-backup-ping`:

```json
{
  "source": ["aws.batch"],
  "detail-type": ["Batch Job State Change"],
  "detail": {
    "status": ["SUCCEEDED"],
    "jobName": [{ "prefix": "nightly-backup" }]
  }
}
```

Failure rule, target `pulse-nightly-backup-fail`:

```json
{
  "source": ["aws.batch"],
  "detail-type": ["Batch Job State Change"],
  "detail": {
    "status": ["FAILED"],
    "jobName": [{ "prefix": "nightly-backup" }]
  }
}
```

Step Functions (standard workflows only; express workflows do not emit these
events). The event is `Step Functions Execution Status Change` from source
`aws.states`; `detail.status` is one of `RUNNING`, `SUCCEEDED`, `FAILED`,
`TIMED_OUT`, `ABORTED`, `PENDING_REDRIVE`.

```json
{
  "source": ["aws.states"],
  "detail-type": ["Step Functions Execution Status Change"],
  "detail": {
    "status": ["SUCCEEDED"],
    "stateMachineArn": ["arn:aws:states:eu-west-1:111122223333:stateMachine:nightly-etl"]
  }
}
```

For the failure rule use `"status": ["FAILED", "TIMED_OUT", "ABORTED"]` and the
`/fail` destination. Events are delivered best effort and may arrive out of
order, so a late `SUCCEEDED` after a `FAILED` of an earlier execution simply
moves the heartbeat back to `up`.

### Target, retry policy and dead-letter queue (example)

Rule target with a constant body, a bounded retry policy and an SQS DLQ:

```bash
aws events put-targets \
  --rule nightly-backup-succeeded \
  --targets '[{
    "Id": "pulse-ping",
    "Arn": "arn:aws:events:eu-west-1:111122223333:api-destination/pulse-nightly-backup-ping/<DESTINATION_ID>",
    "RoleArn": "arn:aws:iam::111122223333:role/eventbridge-invoke-pulse-heartbeat",
    "Input": "{}",
    "RetryPolicy": { "MaximumRetryAttempts": 5, "MaximumEventAgeInSeconds": 3600 },
    "DeadLetterConfig": { "Arn": "arn:aws:sqs:eu-west-1:111122223333:pulse-heartbeat-dlq" }
  }]'
```

Retry policy: a ping that is hours late is worthless, so cap the event age
(here 1 hour) instead of using the 24 hour default. The DLQ queue policy must
allow `events.amazonaws.com` to `sqs:SendMessage`, ideally restricted with
`aws:SourceArn` to the rule ARN. Alarm on `ApproximateNumberOfMessagesVisible`
of the DLQ: messages there mean Pulse was unreachable or rejecting calls, and
the heartbeat will go `down` on its own if the deadline passes.

Instead of a constant `Input`, an input transformer can reshape the event; since
Pulse ignores the body, `{}` is the safest choice.

## 5. Security notes

- **The ping token is a bearer secret in the URL.** Anyone who has it can mark
  the heartbeat `up` (hiding an outage) or `down` (raising a false alert). It
  grants nothing else: no read or admin access.
- **Rotate** with `POST /api/v1/heartbeats/{id}/rotate-token` (or the heartbeat
  page). The old URL then returns `404` immediately. Update every copy: the SSM
  parameter or secret, and both API destination endpoints. Rotate after any
  suspected leak and when someone with access leaves.
- **Restrict who can read it.** Limit `ssm:GetParameter`,
  `secretsmanager:GetSecretValue`, `lambda:GetFunctionConfiguration` and
  `events:DescribeApiDestination` / `events:ListApiDestinations` to the people
  and roles that need them.
- **Logs.** Do not log request URLs in your function. Pulse's access log
  redacts the token segment (`/ping/[REDACTED]/fail`) and any `token=` query
  parameter, and its error log lines use the 8 character token prefix only.
  A reverse proxy, ALB or CloudFront access log in front of Pulse records the
  full path, so restrict access to those logs or filter them.
- **CloudTrail.** Management events record `CreateApiDestination` and
  `UpdateApiDestination` requests; the request parameters include the
  invocation endpoint, so the token can end up in CloudTrail and in anything
  that reads it. Limit access to the trail, or create the destination from a
  pipeline whose logs are protected.
- **Transport.** Always use `https://`. A token sent over plain HTTP is exposed.
- **Pulse outage.** None of these integrations alert you when Pulse itself is
  down, because the alert comes from Pulse. Keep the receiver independent of the
  things it watches and watch Pulse separately.

## 6. Troubleshooting

| Symptom | Likely cause | What to check |
|---------|--------------|---------------|
| Ping returns `404 not found` | Wrong, truncated, or rotated token; extra characters or a newline from a secret | Compare the token length (43 characters); trim whitespace when reading the secret; confirm the token was not rotated |
| Lambda ping times out (VPC function) | No egress from the private subnet | NAT gateway route, security group outbound rules, network ACLs, DNS resolution |
| Lambda ping works locally but not in Lambda | Function timeout shorter than the ping, or the ping is not awaited (Node.js) | Await the ping; keep the HTTP timeout well below the function timeout |
| Function fails when Pulse is down | Ping error not caught | Wrap the ping so it never raises; use a short timeout |
| Heartbeat stays `new` | No success ping received yet | Invoke the job once; a `new` heartbeat has no deadline and never goes `down` |
| Heartbeat flaps `down` right after a run | Grace smaller than runtime plus schedule window | Increase `grace_seconds`; align `expected_interval_seconds` with the schedule |
| Heartbeat `down` but the job succeeded | Ping sent before work finished, or a `/fail` from an earlier retry | Send success only at the end; check the history endpoint for `fail` events |
| `AccessDeniedException` on the parameter | Missing `ssm:GetParameter` or `kms:Decrypt`, or wrong region/ARN | Execution role policy and the parameter ARN; key policy of a customer managed key |
| API destination never fires | Rule pattern does not match, or the rule is disabled | Test the pattern against a sample event; check the rule's `TriggeredRules` and `FailedInvocations` metrics |
| `FailedInvocations` on the rule, DLQ fills | Target role lacks `events:InvokeApiDestination`, or the destination ARN differs from the role resource | Role policy resource (`.../api-destination/<name>/*`) |
| DLQ messages with a `4xx` after delivery attempts | Wrong token in the destination, or an old rotated token | Update the destination endpoint with `update-api-destination` |
| API destination creation fails or the destination is inactive | Connection not yet `AUTHORIZED` | Wait for the connection state, then retry |
| Requests time out from EventBridge | Pulse answers slower than 5 seconds, or is unreachable from the internet | Public DNS, TLS certificate chain, firewall; Pulse database latency |
| TLS error | Self-signed or private CA certificate | API destinations need a publicly trusted certificate; in Lambda install the CA or use a trusted certificate |
| Success ping lands but no alert on a miss | No notification binding | Add a `heartbeat_missed` binding; see [NOTIFICATIONS.md](NOTIFICATIONS.md) |

Quick manual test from any shell (example; this really changes the heartbeat
state, so use a test heartbeat or expect an `up` transition):

```bash
curl -fsS -m 5 -X POST "<PULSE_BASE_URL>/ping/<HEARTBEAT_TOKEN>"
```

## Sources

- [API destinations as targets in Amazon EventBridge](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-api-destinations.html)
- [Create an API destination](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-api-destination-create.html)
- [CreateApiDestination API reference](https://docs.aws.amazon.com/eventbridge/latest/APIReference/API_CreateApiDestination.html)
- [CreateConnection API reference](https://docs.aws.amazon.com/eventbridge/latest/APIReference/API_CreateConnection.html)
- [Connection authorization methods](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-target-connection-auth.html)
- [HTTP targets: API Gateway and API destinations](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-target-http.html)
- [AWS Batch job state change events](https://docs.aws.amazon.com/batch/latest/userguide/batch_job_events.html)
- [Step Functions events in EventBridge](https://docs.aws.amazon.com/step-functions/latest/dg/eventbridge-integration.html)
- [Parameter Store access and IAM](https://docs.aws.amazon.com/systems-manager/latest/userguide/sysman-paramstore-access.html)
