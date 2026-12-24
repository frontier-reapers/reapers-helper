# Release, Signing and Recovery

## Trust chain

1. Tag `vX.Y.Z` triggers the release workflow. Build jobs run with `contents: read`.
2. The `publish` job runs in the protected GitHub environment **`release`**. Configure the environment (Settings → Environments → `release`): required reviewer (the maintainer; self-review is acceptable for a solo maintainer, the pause is the control), deployment branches/tags limited to `v*.*.*`, and secret `RELEASE_SIGNING_KEY`.
3. `SHA256SUMS.txt` is signed with an Ed25519 key → `SHA256SUMS.txt.sig` (raw 64 bytes). The matching public key is embedded in `internal/updater/release_key.go`. The updater refuses any release without a valid signature, then checks the binary SHA-256.
4. GitHub build-provenance attestations cover binaries, `SHA256SUMS.txt`, SBOMs and the CBOM (`gh attestation verify <file> --repo frontier-reapers/reapers-helper`).
5. Windows binaries are signed with Azure Artifact Signing ([AZURE_ARTIFACT_SIGNING.md](AZURE_ARTIFACT_SIGNING.md)). Store (MSIX) installs are updated by the Microsoft Store, not the self-updater.

Release assets include `reapers-helper.sbom-go.cdx.json`, `reapers-helper.sbom-frontend.cdx.json` (CycloneDX SBOMs) and `reapers-helper.cbom.cdx.json` (cryptographic BOM, hand-maintained in [`cbom.cdx.json`](cbom.cdx.json) and guarded by `cbom_test.go`).

## Signing identity

| Item | Value |
| --- | --- |
| Algorithm | Ed25519 |
| Public key (base64) | see `releasePublicKeyB64` in `internal/updater/release_key.go` |
| Private key | Only in the `release` environment secret `RELEASE_SIGNING_KEY` (PKCS#8 PEM). Keep one offline backup in the maintainer's password store. |
| Owner | Repository maintainer (`@scetrov`) |

### First-time setup
Generate a key, store the PEM as `RELEASE_SIGNING_KEY`, put the base64 public key in `release_key.go`:

```sh
openssl genpkey -algorithm ed25519 -out release-signing-key.pem
openssl pkey -in release-signing-key.pem -pubout -outform DER | tail -c 32 | base64
```

### Rotation (scheduled or after suspected exposure)
Installed clients only trust the key embedded in their own binary, so rotation needs an overlap:
1. Generate the new key. Release a version signed with the **old** key whose binary embeds the **new** public key.
2. After users have updated (check release download counts / ask the group), switch `RELEASE_SIGNING_KEY` to the new private key.
3. Delete the old private key everywhere. Record the date in `CHANGELOG.md`.

### Compromise or lost key
If the private key is lost but not exposed: ship an update signed with the old key if still possible; otherwise users must reinstall manually from a verified release. If exposed: revoke the `release` environment secret immediately, withdraw affected releases (below), publish a security advisory via `reapers-security`, and ask users to reinstall manually from a freshly signed release (self-update cannot be trusted for clients that hold the compromised key).

## Withdrawing a release
1. `gh release delete vX.Y.Z --cleanup-tag` (or mark it as a pre-release: the updater ignores drafts and pre-releases).
2. Publish the replacement with a higher version so clients move forward; the updater never downgrades.
3. Open a GitHub Security Advisory if users were affected; link it from the release notes and `CHANGELOG.md`.

## Release checklist

Record results in the release notes. "Unavailable" is an acceptable recorded answer; a friend smoke test is welcome but not a gate.

| Check | Windows | macOS | Linux |
| --- | --- | --- | --- |
| `go vet` and `go test -race` (CI) | | | |
| `govulncheck` clean or triaged | | | |
| Frontend bundle reproduced in CI | | | |
| Packaged build launches and signs in | | | |
| Scope upgrade prompt appears only after enabling presence | | | |
| Pause Sync and Pause Status behave independently | | | |
| Self-update from previous release applies (signature verified) | | | |
| Tampered `SHA256SUMS.txt` / missing `.sig` rejected | | | |
| Authenticode / notarization state recorded | | | n/a |

Also confirm: SBOMs and CBOM attached, `gh attestation verify` passes for one asset, the `release` environment approval was recorded.
