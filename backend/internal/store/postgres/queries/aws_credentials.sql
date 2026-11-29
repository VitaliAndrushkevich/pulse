-- name: CreateAWSCredential :one
INSERT INTO aws_credentials (name, access_key_id_enc, secret_access_key_enc, access_key_id_hint)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: GetAWSCredential :one
SELECT * FROM aws_credentials WHERE id = $1;

-- name: ListAWSCredentials :many
SELECT * FROM aws_credentials ORDER BY lower(name), id LIMIT $1 OFFSET $2;

-- name: CountAWSCredentials :one
SELECT count(*) FROM aws_credentials;

-- name: UpdateAWSCredentialName :one
UPDATE aws_credentials SET name = $2, updated_at = now() WHERE id = $1 RETURNING *;

-- name: UpdateAWSCredentialPair :one
UPDATE aws_credentials
SET name = $2,
    access_key_id_enc = $3,
    secret_access_key_enc = $4,
    access_key_id_hint = $5,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: DeleteAWSCredential :one
DELETE FROM aws_credentials WHERE id = $1 RETURNING id, name;

-- name: ListAllAWSCredentialsForRotation :many
SELECT id, access_key_id_enc, secret_access_key_enc FROM aws_credentials ORDER BY id;

-- name: UpdateAWSCredentialCiphertexts :exec
UPDATE aws_credentials
SET access_key_id_enc = $2, secret_access_key_enc = $3
WHERE id = $1;
