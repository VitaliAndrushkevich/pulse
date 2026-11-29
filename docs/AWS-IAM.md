# AWS IAM setup for Pulse

Pulse needs AWS credentials for two optional integrations:

1. **SNS notification channel**: publishes alerts to one SNS topic.
2. **ALB/NLB discovery**: read-only listing of load balancers in chosen regions.

**Test connection** in Settings calls `sts:GetCallerIdentity`. That call needs
no IAM permission and cannot be denied by an IAM policy. A passing test proves
only that the key is valid and active. It does not prove SNS or discovery
permissions; use the channel **Test** and a discovery run for that.

Lambda and EventBridge heartbeats need **no AWS credentials in Pulse**. The
function or rule calls Pulse's public `/ping/{token}` URL. Keep that token
secret and rotate it from the heartbeat page if it leaks.

> **Principle: least privilege, per integration, per instance.** Give Pulse only
> the actions below, on the narrowest resource AWS allows, and assume the key
> will eventually leak.

## 1. Threat model

Pulse stores the key encrypted (see [section 6](#6-pulse-side-protections)). Assume
an attacker obtains the access key ID and secret anyway (database dump plus
`PULSE_SECRET_KEY`, a compromised Pulse host, a mistake in logs or backups).
With the policies in this document, the attacker can:

| Policy | What a leaked key can do | What it cannot do |
|--------|--------------------------|-------------------|
| SNS publish | Publish arbitrary messages to **that one topic**: spam or forge alerts, trigger subscribers (email, SMS, Lambda), run up cost. | Read or change the topic, subscriptions, or any other resource. |
| ALB/NLB discovery | List all load balancers, listeners and tags in the allowed regions. This discloses names, DNS names, ports, certificates' ARNs and tag values: reconnaissance. | Modify anything. Read targets, instances, or data. |
| `sts:GetCallerIdentity` | Learn the account ID and key owner ARN. | Nothing else. |

Residual risks to keep in mind:

- Subscribers of the SNS topic may act on messages (Lambda, HTTP endpoints).
  A forged message is only as harmless as its consumers. Do not subscribe
  anything privileged to this topic without validating the payload.
- Tag values and load balancer names can be sensitive. Do not put secrets in
  them.
- A long-term key does not expire. Mitigations are rotation, source-IP
  restriction, and detection ([sections 4 and 5](#4-hardening)).
- The IAM user must **not** have any permission that lets it change IAM
  (`iam:*`, `sts:AssumeRole` to powerful roles). The explicit-deny guard below
  enforces that even if someone attaches a policy by mistake.

## 2. Credential strategy

- **Outside AWS (the main path).** Pulse is usually hosted elsewhere to check
  reachability from outside your cloud. Use a dedicated IAM user with one
  long-term access key (`AKIA...`). Pulse accepts only long-term keys. The key ID must match `AKIA` plus 16
  characters; other prefixes (for example `AIDA`, `ABIA`) are rejected as an
  invalid format.
  Temporary credentials (`ASIA...`) and session tokens are not supported.
- **On AWS (EC2, ECS, EKS).** Prefer an instance or task role. Temporary
  credentials rotate automatically and nothing long-lived is stored. This is
  off by default; enable it explicitly with
  `PULSE_AWS_ALLOW_AMBIENT_CREDENTIALS=true` (only the exact value `true`
  enables it). Attach the same policies from
  section 3 to the role. Enable it only where the host's ambient credentials
  are meant for Pulse: any code that can run in the same container or host
  can use them as well.
- Do not use root credentials or an administrator user. Do not reuse a key that
  your CI or other applications also use.

## 3. Create the IAM user and policies

Rules for every setup:

- **One IAM user per Pulse instance**, named for it (for example `pulse-prod`).
- **No console access** (no login profile, no password, no MFA device needed).
- **No groups**; attach policies directly to the user so nothing is inherited
  by accident.
- **One customer-managed policy per integration**, so you can detach one
  without touching the other.
- **One access key** at a time (two only during rotation).
- If blast radius matters, create **separate IAM users and keys per
  integration** (for example `pulse-prod-sns` and `pulse-prod-discovery`) and
  save each as its own credential in Pulse (Settings, AWS credentials). A
  leaked discovery key then cannot publish, and vice versa.

Replace placeholders such as `111122223333`, `eu-west-1`, `pulse-alerts` and
the KMS key ID with your values.

### 3.1 Policy documents

**SNS publish (`PulseSnsPublish`)**

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "PublishToPulseTopicOnly",
      "Effect": "Allow",
      "Action": "sns:Publish",
      "Resource": "arn:aws:sns:eu-west-1:111122223333:pulse-alerts"
    }
  ]
}
```

Notes:

- Use the exact topic ARN. Never `Resource: "*"`.
- **FIFO topics:** the ARN ends with `.fifo` (for example
  `arn:aws:sns:eu-west-1:111122223333:pulse-alerts.fifo`). The permission is the
  same `sns:Publish`. Pulse sends a message group ID (default `pulse`, configurable
  per channel) and uses the delivery ID as the deduplication ID, so
  content-based deduplication is not required.
- Publishing needs no `sns:Subscribe`, `sns:CreateTopic` or `sns:GetTopicAttributes`.
- **Partition and account:** the stored key must belong to the same AWS partition
  as the topic ARN (`aws`, `aws-cn` or `aws-us-gov`). Pulse does not compare the
  ARN account with the key's account; a mismatch, or a topic in another account
  without a topic policy that allows this user, fails at publish time with a
  permanent (non-retried) authorization error.

**SNS topic encrypted with a customer-managed KMS key (`PulseSnsPublishKms`)**

If the topic uses a customer-managed key, the publisher also needs
`kms:GenerateDataKey*` and `kms:Decrypt` on that key. Restrict them to the
single key, and to use through SNS in your region with `kms:ViaService`.
AWS service principals (for example CloudWatch, EventBridge) and cross-account
publishers cannot use a topic encrypted with `alias/aws/sns` because its key
policy cannot be edited; use a customer-managed key for those cases.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "PublishToPulseTopicOnly",
      "Effect": "Allow",
      "Action": "sns:Publish",
      "Resource": "arn:aws:sns:eu-west-1:111122223333:pulse-alerts"
    },
    {
      "Sid": "UseTopicKeyViaSnsOnly",
      "Effect": "Allow",
      "Action": [
        "kms:GenerateDataKey*",
        "kms:Decrypt"
      ],
      "Resource": "arn:aws:kms:eu-west-1:111122223333:key/11111111-2222-3333-4444-555555555555",
      "Condition": {
        "StringEquals": {
          "kms:ViaService": "sns.eu-west-1.amazonaws.com"
        }
      }
    }
  ]
}
```

The **key policy** must also allow the account's IAM policies to take effect
(the default key policy delegates to IAM through the `arn:aws:iam::111122223333:root`
principal). Cross-account keys need an explicit grant in the key policy.

**ALB/NLB discovery (`PulseElbDiscovery`)**

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "ReadLoadBalancersInChosenRegions",
      "Effect": "Allow",
      "Action": [
        "elasticloadbalancing:DescribeLoadBalancers",
        "elasticloadbalancing:DescribeListeners",
        "elasticloadbalancing:DescribeTags",
        "elasticloadbalancing:DescribeTargetGroups"
      ],
      "Resource": "*",
      "Condition": {
        "StringEquals": {
          "aws:RequestedRegion": [
            "eu-west-1",
            "eu-central-1"
          ]
        }
      }
    }
  ]
}
```

Honest limitation: these `Describe*` actions do not support resource-level
permissions, so `Resource` **must** be `"*"`. The user can list every load
balancer in the allowed regions; you cannot limit it to specific ones. The
only practical scoping is by region (`aws:RequestedRegion`, as above) and by
caller IP (below). Only include regions you actually configure in Pulse.
Pulse's discovery uses the Elastic Load Balancing v2 API (ALB, NLB; gateway
load balancers are skipped). `DescribeTargetGroups` is only used to read the
health check path of a listener's target group (monitor template option
`use_target_group_health_path`); drop it if you turn that option off.
Classic Load Balancers use the separate `elasticloadbalancing` v1 API, which is
not covered. For several AWS accounts, see
[section 8](#8-discovery-across-accounts-with-assumerole).

### 3.2 Hardening

**Restrict to Pulse's egress IP (strongly recommended outside AWS).**
Pulse outside AWS typically has a static egress IP or NAT address. Use it
as a deny guard (`PulseGuard`), so a key stolen from Pulse is useless from any other
network:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "DenyUnlessFromPulseEgress",
      "Effect": "Deny",
      "Action": "*",
      "Resource": "*",
      "Condition": {
        "NotIpAddress": {
          "aws:SourceIp": [
            "203.0.113.10/32"
          ]
        },
        "Bool": {
          "aws:ViaAWSService": "false"
        }
      }
    },
    {
      "Sid": "DenyIamAndPrivilegeEscalation",
      "Effect": "Deny",
      "Action": [
        "iam:*",
        "organizations:*",
        "sts:AssumeRole",
        "sts:GetSessionToken"
      ],
      "Resource": "*"
    }
  ]
}
```

`aws:SourceIp` caveats:

- It is the IP AWS sees. Behind a NAT, proxy or VPN, use that public address.
  If Pulse's egress IP changes, SNS and discovery calls fail with
  `AccessDenied` (Test connection keeps passing). Plan changes before IP rotations.
- It does not apply to requests that go through a VPC endpoint (those carry a
  private source address and need `aws:SourceVpc`/`aws:SourceVpce` instead).
- Do not rely on it alone. It is defence in depth next to rotation and
  detection.
- `sts:GetCallerIdentity` cannot be blocked by an explicit deny. Test
  connection still succeeds from any IP, so it cannot validate the IP guard.
  Verify the guard with a channel test or a discovery run.
- `aws:RequestedRegion` does not scope calls to global endpoints (IAM, STS).
- `aws:ViaAWSService: false` in the guard above only exempts calls AWS makes on
  your behalf (for example KMS called by SNS), which would otherwise carry an
  AWS service address.

The second statement is an explicit deny that holds even if someone later
attaches a broader policy to the user. For an organization, set a
**permissions boundary** on the user that contains only the allowed actions
(SNS publish and ELB describe). The effective permissions are the
intersection of the boundary and identity policies, so a mistaken
`AdministratorAccess` attachment still gives nothing more:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "sns:Publish",
        "kms:GenerateDataKey*",
        "kms:Decrypt",
        "elasticloadbalancing:DescribeLoadBalancers",
        "elasticloadbalancing:DescribeListeners",
        "elasticloadbalancing:DescribeTags"
      ],
      "Resource": "*"
    }
  ]
}
```

(The boundary can be broader than the identity policies because it only caps
them; the identity policies stay the narrow, resource-specific ones.)

### 3.3 Console steps

1. IAM, **Policies**, **Create policy**, JSON tab. Paste a policy from 3.1.
   Name it (`PulseSnsPublish`, `PulseElbDiscovery`, `PulseGuard`). Create it.
2. IAM, **Users**, **Create user**. Name `pulse-prod`. **Leave "Provide user
   access to the AWS Management Console" unchecked.**
3. On **Set permissions**, choose **Attach policies directly** (not a group).
   Select your Pulse policies. If you use a boundary, expand **Set permissions
   boundary** and select it.
4. Create the user. Open it, **Security credentials**, **Create access key**,
   use case **Application running outside AWS**. Copy the access key ID and
   secret. The secret is shown only once.
5. In Pulse: **Settings, AWS credentials, Add**. Enter a name, the key ID and
   the secret. Save. Click **Test connection**; it should show the account ID
   and the user ARN.
6. Close the AWS console key page. Do not store the secret anywhere else
   (password managers aside). If you downloaded the `.csv`, delete it.

### 3.4 AWS CLI steps

Use an administrator profile for setup, not the new user. Save the policy
documents above as files first (`sns-publish.json`, `elb-discovery.json`,
`guard.json`).

```bash
export ADMIN_PROFILE=admin
ACCOUNT_ID=$(aws sts get-caller-identity --profile "$ADMIN_PROFILE" --query Account --output text)

# 1. Customer-managed policies, one per integration
aws iam create-policy --profile "$ADMIN_PROFILE" \
  --policy-name PulseSnsPublish --policy-document file://sns-publish.json
aws iam create-policy --profile "$ADMIN_PROFILE" \
  --policy-name PulseElbDiscovery --policy-document file://elb-discovery.json
aws iam create-policy --profile "$ADMIN_PROFILE" \
  --policy-name PulseGuard --policy-document file://guard.json

# 2. User: no login profile is created by default; do not run create-login-profile
aws iam create-user --profile "$ADMIN_PROFILE" --user-name pulse-prod \
  --tags Key=app,Value=pulse

# 3. Attach directly to the user (no groups)
for p in PulseSnsPublish PulseElbDiscovery PulseGuard; do
  aws iam attach-user-policy --profile "$ADMIN_PROFILE" --user-name pulse-prod \
    --policy-arn "arn:aws:iam::${ACCOUNT_ID}:policy/${p}"
done

# Optional: permissions boundary
# aws iam put-user-permissions-boundary --profile "$ADMIN_PROFILE" --user-name pulse-prod \
#   --permissions-boundary "arn:aws:iam::${ACCOUNT_ID}:policy/PulseBoundary"

# 4. One access key. The secret is printed once; paste it into Pulse right away.
aws iam create-access-key --profile "$ADMIN_PROFILE" --user-name pulse-prod
```

Do not redirect the output of `create-access-key` into shell history, CI logs
or a file you keep. Verify the result:

```bash
aws iam list-attached-user-policies --user-name pulse-prod --profile "$ADMIN_PROFILE"
aws iam list-access-keys --user-name pulse-prod --profile "$ADMIN_PROFILE"
aws iam get-login-profile --user-name pulse-prod --profile "$ADMIN_PROFILE"   # must return NoSuchEntity
```

Then paste the key into Pulse and run **Test connection**.

## 4. Hardening checklist

- [ ] Dedicated user per Pulse instance; no console password; no groups.
- [ ] Policies scoped as in 3.1 (single topic ARN, regions listed).
- [ ] `aws:SourceIp` guard with the egress IP (outside AWS).
- [ ] Explicit deny for IAM actions, or a permissions boundary.
- [ ] Only one active access key outside rotation windows.
- [ ] Topic is not publicly publishable (check the topic policy has no
      `Principal: "*"` for `sns:Publish`), and subscribers validate messages.
- [ ] CloudTrail enabled and alerting ([section 5](#5-rotation-and-misuse-detection)).
- [ ] The Pulse admin role is limited to people who may manage the credential.

## 5. Rotation and misuse detection

### 5.1 Rotation (every 90 days, or at once on suspicion)

Rotate without downtime by overlapping two keys:

1. Create the second key. Console: user, **Security credentials**, **Create
   access key**. CLI: `aws iam create-access-key --user-name pulse-prod`. A
   user can hold at most two keys.
2. In Pulse, edit the credential (Settings, AWS credentials, Edit) and enter
   the new key ID and secret. Leave both empty to keep the old pair.
3. Click **Test connection**. Send a test SNS notification and run a discovery.
4. Deactivate the old key (do not delete yet):
   `aws iam update-access-key --user-name pulse-prod --access-key-id AKIAOLD... --status Inactive`
5. Wait a window (for example 7 days). Watch for failures
   (`AWS_AUTH_FAILED` in Pulse, or `InvalidClientTokenId` in CloudTrail from
   other users of the old key; that means something else was using it).
6. Delete the old key:
   `aws iam delete-access-key --user-name pulse-prod --access-key-id AKIAOLD...`

Check key age and last use at any time:

```bash
aws iam list-access-keys --user-name pulse-prod
aws iam get-access-key-last-used --access-key-id AKIA...
aws iam generate-credential-report && aws iam get-credential-report
```

If a leak is suspected: deactivate the key **first**, investigate second, then
create a new one.

### 5.2 Detecting misuse

- **CloudTrail.** `sts:GetCallerIdentity` and `elasticloadbalancing:Describe*`
  are management events. `sns:Publish` and `sns:PublishBatch` are data events
  (resource type `AWS::SNS::Topic`) and are not logged unless you configure
  data event selectors on the trail
  ([docs](https://docs.aws.amazon.com/awscloudtrail/latest/userguide/logging-data-events-with-cloudtrail.html)).
  Search by user name or access key ID, and look at `sourceIPAddress`.
  `aws cloudtrail lookup-events` returns management events only; for `Publish`
  use CloudTrail Lake or Athena over the trail's data events:

  ```bash
  aws cloudtrail lookup-events \
    --lookup-attributes AttributeKey=Username,AttributeValue=pulse-prod \
    --max-results 50
  ```

  Anything from an IP other than Pulse's egress, any `AccessDenied`, or any
  action other than the three families above is suspicious.
- **IAM last used.** The credential report and `get-access-key-last-used` show
  service and region of last use. An unexpected service or region is a red
  flag. A key unused for weeks should be deleted.
- **IAM Access Analyzer unused access** analysis reports unused permissions
  and old unused keys (paid feature). Use it to trim the policies.
- **Alarm idea.** Send CloudTrail to CloudWatch Logs and create a metric
  filter, then an alarm to an operator topic (not the Pulse topic):

  ```text
  { ($.userIdentity.userName = "pulse-prod") && ($.sourceIPAddress != "203.0.113.10") }
  ```

  Add a second filter on `$.errorCode = "AccessDenied*"` for the same user.
  Also consider an EventBridge rule on `CreateAccessKey`/`AttachUserPolicy`
  events for this user.

## 6. Pulse-side protections

- The access key ID and secret are encrypted at rest with **AES-256-GCM**
  using `PULSE_SECRET_KEY`.
- The secret is **never returned by the API** and never shown again after
  saving. Edit forms leave it blank; leaving it blank keeps the stored value.
- Managing AWS credentials is **admin-only** and needs an admin browser
  session. API tokens cannot manage AWS keys (every `/api/v1/aws-credentials`
  route returns `403 FORBIDDEN` for them).
- `make rotate-key` re-encrypts stored secrets, including AWS credentials,
  in a transaction. Stop every Pulse writer before running it, as described in
  [NOTIFICATIONS.md](NOTIFICATIONS.md).
  This rotates **Pulse's encryption key**, not the AWS key; rotate the AWS key
  with section 5.
- Back up `PULSE_SECRET_KEY` **separately** from database backups (a database
  backup alone should not be enough to decrypt anything; losing the key makes
  stored credentials unreadable).
- **If the Pulse database or `PULSE_SECRET_KEY` leaks:** revoke in AWS first
  (deactivate or delete the access key), then rotate `PULSE_SECRET_KEY`, create a
  new key and update Pulse. Treat a leak of the database *without* the secret
  key as lower risk, but still rotate.
- Use HTTPS to reach Pulse, and do not paste secrets in chat, tickets or
  shell history.

## 7. Troubleshooting

| Symptom | Likely cause | Fix |
|---------|--------------|-----|
| `AWS_AUTH_FAILED` on save or Test connection | Wrong or mistyped key ID/secret, key deactivated or deleted, a `ASIA` temporary key, clock skew over about 5 minutes | Check `aws iam list-access-keys`; re-paste; verify key status is Active and starts with `AKIA`; sync host time (NTP). |
| `AWS_UNREACHABLE` | Pulse cannot reach AWS endpoints (DNS, firewall, proxy) | Allow outbound HTTPS to `sts.*.amazonaws.com`, `sns.*`, `elasticloadbalancing.*`. |
| `AccessDenied` / `AuthorizationError` on SNS Publish | Policy lacks `sns:Publish` on that exact ARN, ARN typo (region, account, name), `.fifo` suffix missing, topic policy denies, or an explicit deny (guard or boundary) | Compare the ARN character by character with `aws sns list-topics`; use IAM policy simulator; read the CloudTrail `errorMessage`. |
| `AccessDenied` on discovery (`DescribeLoadBalancers`) | Region not in `aws:RequestedRegion`, or action missing | Add the region to the list or remove it from Pulse. |
| Discovery returns nothing | Region mismatch between Pulse setting and where the load balancers live; wrong account | Check selected regions; verify the account ID shown by Test connection. |
| Region mismatch, `InvalidParameter` / topic not found | Topic ARN region differs from the region Pulse calls | Use the region embedded in the topic ARN; keep the policy ARN, the topic and the Pulse channel in the same region. |
| `KMSAccessDeniedException` / `KMS.AccessDeniedException` on publish | Topic uses a customer-managed key; user lacks `kms:GenerateDataKey`/`kms:Decrypt`, `kms:ViaService` region mismatch, key policy does not delegate to IAM, or key is disabled | Use `PulseSnsPublishKms`; confirm the key ARN and region; check the key policy and key state. Topics on `alias/aws/sns` cannot be used by service principals or other accounts. |
| `AccessDenied` on SNS or discovery calls (Test connection still passes) only from some hosts | `aws:SourceIp` mismatch: egress IP changed, NAT or proxy in front, or a request via a VPC endpoint | Look at `sourceIPAddress` in CloudTrail; update the guard; for VPC endpoints use `aws:SourceVpce`. |
| Works for a while, then `AWS_AUTH_FAILED` | Key deactivated by rotation or by a security team (for example automatic quarantine after exposure) | Create a new key; check emails from AWS Support about exposed keys. |
| Test connection passes but SNS or discovery fails | Expected: `GetCallerIdentity` needs no permission | Debug the specific policy using the rows above. |
| Ambient credentials not used | `PULSE_AWS_ALLOW_AMBIENT_CREDENTIALS` is not `true`, or no role attached to the host | Set it only on AWS compute with an attached role. |

Useful tools: the [IAM policy simulator](https://policysim.aws.amazon.com/),
`aws sts get-caller-identity`, and the `errorMessage` field in CloudTrail
events, which names the denied action and often the policy type.

## 8. Discovery across accounts with AssumeRole

A discovery source can assume an IAM role instead of using the stored key
directly. Pulse then needs only `sts:AssumeRole` on the exact role ARNs in its
own ("hub") account, and each target ("spoke") account owns a read-only role that
trusts the hub principal. No long-lived key is created in the spoke accounts.

How Pulse behaves: it uses the stored access key to call `sts:AssumeRole` with the
role ARN, the optional external id, session name `pulse-discovery` and a 15 minute
session, caches the temporary credentials and renews them automatically. It never
falls back to the ambient credential chain. The external id is encrypted at rest,
write-only in the API and never returned or logged.

**Hub user policy (`PulseAssumeDiscoveryRoles`)** attached to the Pulse IAM user
next to (or instead of) `PulseElbDiscovery`. List exact role ARNs, no wildcards:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "AssumeDiscoveryRolesOnly",
      "Effect": "Allow",
      "Action": "sts:AssumeRole",
      "Resource": [
        "arn:aws:iam::444455556666:role/PulseDiscovery",
        "arn:aws:iam::777788889999:role/PulseDiscovery"
      ]
    }
  ]
}
```

**Spoke role.** Attach the same read-only actions as `PulseElbDiscovery`
(section 3.1) as the role's permissions policy, and use this trust policy. The
`sts:ExternalId` condition protects against the confused deputy problem: pick a
long random value per spoke account, and enter it as the source's external id.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Principal": { "AWS": "arn:aws:iam::111122223333:user/pulse-prod" },
      "Action": "sts:AssumeRole",
      "Condition": {
        "StringEquals": { "sts:ExternalId": "<long random value>" }
      }
    }
  ]
}
```

Notes:

- Trust the specific IAM user, not the whole hub account root.
- Keep the role's maximum session duration at 1 hour or more; Pulse requests 15
  minutes.
- Create one discovery source per spoke account (or per role) so each has its own
  role ARN and external id.
- Rotating the external id: change it in the spoke trust policy and in Pulse
  (the field is write-only; leaving it empty on edit keeps the old value).
- `make rotate-key` re-encrypts stored external ids together with the other
  secrets.
- Test with the source's **Test connection**: the returned account id must be the
  spoke account. `AWS_AUTH_FAILED` here usually means a trust policy, external id
  or hub `sts:AssumeRole` mismatch.
