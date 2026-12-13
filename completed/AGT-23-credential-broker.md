# AGT-23 — Generic encrypted secret vault and credential broker

**Status:** Completed\
**Dependencies:** completed AGT-02/03/10/11/13/14; independent of AGT-21\
**Shared contract:** [README](../tasks/README.md)

## Completion
Completed 2026-12-07.

### Implementation references
- `internal/workflow/broker/vault.go`: Implemented generic `SecretVault` with AES-256-GCM authenticated encryption, scoped AAD (`version|id|owner|project|storage_mode|key_version|secret_version`), `KeyRing` key rotation/versioning, strict fail-closed on missing keys or tampered ciphertext, write-only create/rotate/revoke (zeroing ciphertext on revoke), redacted `SecretMetadata`, and local connector offline enforcement (`ErrCodeStorageOffline`, zero hosted fallback).
- `internal/workflow/broker/broker.go`: Implemented generic `CredentialBroker` and `ProviderAdapter` interface (supporting multiple providers without core runtime changes), `ValidateCanonicalOrigin` (rejects non-HTTPS, userinfo URLs, paths/queries, SSRF loopback/metadata hosts), unexported vault decryption boundary (no `get_secret`), response/error canary scrubbing, and redacted audit trail.
- `internal/workflow/broker/broker_test.go`: Verified encryption, key/secret rotation, tamper detection, local offline fail-closed, cross-project/cross-actor/origin/target/operation denials, two distinct providers (`github`, `custom_ci`), canary non-leakage across metadata/receipts/errors/audit, and revocation.

### Verification
- `go test -race -count=1 -v ./internal/workflow/broker/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/broker`).
- `go test -race -count=1 ./internal/datastore/... ./internal/pluginoauth/...` — passed (existing OAuth/datastore behavior unaffected).

### Limitations
- Vault persistence is currently in-memory with AES-256-GCM ciphertext; production deployments should wire durable encrypted storage backends and HSM/KMS key provisioning before enabling hosted remote credentials.
