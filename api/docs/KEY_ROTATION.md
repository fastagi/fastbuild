# Encryption Key Rotation

The API encrypts two kinds of secret before it stores them in PostgreSQL. Each has its own key.

| Area | Stored secret | Current key | Previous keys |
|---|---|---|---|
| MFA | TOTP secrets in `user_mfa_methods.secret_ciphertext` | `AUTH_MFA_ENCRYPTION_KEY` | `AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS` |
| Webhook | Endpoint signing secrets in `webhook_endpoints.secret_ciphertext` and `previous_secret_ciphertext` | `WEBHOOK_ENCRYPTION_KEY` | `WEBHOOK_PREVIOUS_ENCRYPTION_KEYS` |

- New secrets are always encrypted with the **current** key.
- A stored secret is decrypted only with the key it names. A secret written before key identifiers
  existed names no key, so every configured key is tried.
- A **previous** key only decrypts. The list is comma-separated and holds the keys that stored
  secrets still use, and a new key before it becomes current.

Changing a current key without listing the old one as previous makes every secret stored under the
old key unreadable until the old key is configured again. MFA verification for those users answers
`503 COMMON.SERVICE_UNAVAILABLE`. The webhook worker cannot sign for those endpoints: it stops the
batch, backs off, and retries, which also delays deliveries to other endpoints. Watch for the
`user.mfa_secret_decrypt_failed` and `webhook.secret_decrypt_failed` log events; both carry a
[`reason`](#secrets-that-cannot-be-decrypted). No data is lost while you still have the old key.

## Rotate a key

The steps are the same for both areas. The example rotates the MFA key; for webhooks use the
`WEBHOOK_` variables and `--area=webhook`.

1. **Generate a new key.** At least 32 characters, no commas.

   ```bash
   openssl rand -hex 32
   ```

2. **Make the new key readable everywhere.** List it as a previous key and deploy. The old key
   still encrypts. Set this for every process that runs the API image: HTTP replicas, `work`,
   `webhook:work`, and scheduled jobs.

   ```bash
   AUTH_MFA_ENCRYPTION_KEY=<old key>
   AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS=<new key>
   ```

   Wait until every process runs with this configuration. Do not skip this step in a rolling
   deployment; see [Rolling deployments](#rolling-deployments).

3. **Make the new key current and the old key previous**, and deploy again. Wait until every
   process that still encrypts with the old key has stopped.

   ```bash
   AUTH_MFA_ENCRYPTION_KEY=<new key>
   AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS=<old key>
   ```

4. **Re-encrypt the stored secrets**, with the same configuration as step 3.

   ```bash
   fastbuild keys:reencrypt --area=mfa
   ```

   ```text
   ✓ MFA: re-encrypted 1284 secret(s); 0 failed; 0 changed concurrently
   ```

5. **Run it again until nothing is left.** The old key is no longer needed only when the command
   exits `0` and reports `re-encrypted 0 secret(s); 0 failed; 0 changed concurrently`.

6. **Remove the old key** from `AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS` and deploy. Keep the old key
   in your secret store until you no longer keep database backups taken before step 5 finished: a
   restored backup still holds secrets encrypted with it.

### Rolling deployments

During a rolling deployment, old and new processes serve traffic side by side. An old process
**cannot read a ciphertext written with a key it does not have**: until it is replaced, it answers
`503` for MFA verification of that user and cannot deliver to that webhook endpoint.

The order above avoids this. In step 2 no process writes with the new key yet. In step 3 the
processes being replaced can already read it. Going straight from the old key to step 3 is safe
only when no old process runs beside a new one, for example with a single process that stops before
its replacement starts. Rolling step 3 back to step 2 is also safe: both configurations hold both
keys.

The first deployment of a release with key rings has the same limit, because earlier releases
cannot read the `fbk1.` format. Finish that upgrade on every process before you start a rotation or
run `keys:reencrypt`.

## The `keys:reencrypt` command

```bash
fastbuild keys:reencrypt [--area=all|mfa|webhook] [--batch=200] [--dry-run]
```

| Flag | Default | Meaning |
|---|---|---|
| `--area` | `all` | Which secrets to re-encrypt. With `all`, an area that is not configured is skipped and named in the output. |
| `--batch` | `200` | Rows read per database round trip, from 1 to 1000. |
| `--dry-run` | off | Count what would be re-encrypted and what cannot be decrypted. Writes nothing. |

The command is safe to run while the API serves traffic, to interrupt, and to repeat:

- It reads only secrets that are not on the current key, in primary-key order, one batch at a
  time. It holds no lock and opens no long transaction.
- It replaces each ciphertext with a compare-and-swap on the value it read. If a user re-enrolls,
  or an endpoint secret is rotated, deleted, or pruned in between, the row is left alone and
  counted as `changed concurrently`.
- A secret already on the current key is never read or rewritten, so a second run does nothing.
  After an interruption, run the command again; it continues with what is left.
- It changes the ciphertext only. A TOTP secret and a webhook signing secret keep their value, so
  users keep their authenticator entries and receivers keep verifying signatures. It does not
  touch `updated_at`, the endpoint `version`, or `secret_version`.
- A run that re-encrypted at least one secret writes one audit record per area with the counts,
  even when it was interrupted.
  Keys, key identifiers, and ciphertexts are never logged or audited.

| Output | Meaning | What to do |
|---|---|---|
| `re-encrypted N` | N secrets moved to the current key. | Nothing. |
| `N changed concurrently` | A writer changed N secrets while the command ran. | Run the command again. |
| `N failed`, exit code 1 | No configured key decrypts N secrets. | Do not remove any previous key. See below. |

### Secrets that cannot be decrypted

Each one is logged as `user.mfa_secret_reencrypt_failed` (with `mfa_method_id`) or
`webhook.secret_reencrypt_failed` (with `endpoint_id` and `column`), with a `reason`:

| `reason` | Cause |
|---|---|
| `unknown_key` | The secret names a key that is not configured. Add that key to the previous keys. |
| `authentication_failed` | A secret written before key identifiers existed needs a key that is not configured, or the stored value was modified. |
| `invalid_ciphertext` | The stored value is not a ciphertext. |

If the key is lost, the secret is lost. An affected user must have MFA reset and enroll again; an
affected webhook endpoint must have its signing secret rotated.

## Ciphertext format

```text
fbk1.<key id>.<base64(nonce || AES-256-GCM ciphertext || tag)>
```

- Each key string is hashed with SHA-256 into an AES-256 key. Every encryption uses a fresh random
  96-bit nonce.
- `<key id>` is 12 hex characters: a truncated HMAC-SHA-256 of a fixed label under the key. It
  names the key without revealing it, and is stored next to the ciphertext.
- `fbk1.<key id>` is authenticated as additional data. Changing it makes decryption fail.
- A value without the `fbk1.` prefix was written by a release before key rings:
  `base64(nonce || ciphertext || tag)`. It still decrypts, with any configured key, and
  `keys:reencrypt` converts it. No migration is needed.

Decryption fails closed. A ciphertext that names an unconfigured key, fails authentication, or is
malformed is never returned as plaintext. An HTTP request that needed it gets
`503 COMMON.SERVICE_UNAVAILABLE`, and a webhook delivery is not sent.

## Startup validation

The API refuses to start when a previous-key variable:

- is set while its current key is empty,
- holds an entry shorter than 32 characters or an empty entry (a stray comma),
- repeats the current key or another entry,
- holds more than 8 keys.

The error names the variable and the entry position, never a key.

## Limits

- A key with a comma cannot be listed as a previous key, so it cannot be rotated out this way.
  Surrounding spaces are trimmed from each previous key, but not from `WEBHOOK_ENCRYPTION_KEY`; a
  webhook key that starts or ends with a space has the same limit.
- Rotation protects against a leaked **key**. If a key and the database leaked together, the stored
  secrets themselves are exposed: re-encrypting does not help. Reset MFA for affected users and
  rotate webhook signing secrets.
- Session tokens, password hashes, API key hashes, recovery codes, and invitation tokens are stored
  as one-way hashes. They use no encryption key and need no rotation.
- `ASSET_TRANSFER_SIGNING_KEY` signs short-lived upload and download grants. It encrypts nothing at
  rest; changing it only invalidates grants that have not expired yet.
