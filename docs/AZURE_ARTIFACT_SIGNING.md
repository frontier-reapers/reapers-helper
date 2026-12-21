# Windows Code Signing with Azure Artifact Signing (Trusted Signing)

This guide covers setting up **Azure Artifact Signing** (formerly **Azure Trusted Signing**) to sign Windows release binaries for `frontier-reapers/reapers-helper` when a **US-based teammate** owns the Azure account and signs builds through GitHub Actions via **OIDC** (no shared Azure credentials or long-lived client secrets).

## Trade-offs & Scope to Agree On First

- **Individual vs. Organization account**:
  - A US-based (or Canada-based) teammate can enroll as an **Individual** developer with no business-history requirement.
  - With an Individual profile, Windows UAC and SmartScreen display **that teammate's legal personal name** (and city/state/US) as the Verified Publisher—not *Reapers Arsenal*.
  - Displaying an organization name requires a registered legal entity with 3+ years of verifiable business history.
- **Cost & control**:
  - The teammate's paid Azure subscription is billed **$9.99/month** for the **Basic** tier (includes 5,000 signatures/month; overages are billed per signature).
  - Because the teammate owns the Azure subscription and Microsoft Entra tenant, they retain full kill-switch control and can revoke GitHub Actions signing at any time.
- **Standalone `.exe` vs. `.msix` in `.github/workflows/release.yml`**:
  - **Microsoft Store submissions**: The Store re-signs the `.msix` package itself, so only `reapers-helper-windows-amd64.exe` needs Artifact Signing.
  - **Direct sideloaded `.msix`**: If you also sign `reapers-helper-windows-amd64.msix` with Artifact Signing for direct distribution outside the Store, `MSIX_PUBLISHER` in `AppxManifest.xml` must exactly match the signing certificate's `Subject` DN (the teammate's validated individual identity).

---

## Part 1: Azure Setup (US-Based Teammate)

### 1. Confirm Azure Subscription & Billing Profile

- Use a **paid** Azure subscription (free trials cannot provision Public Trust signing profiles) under a billing account with **Account Type = Individual**.
- Verify that the legal name and sold-to address on the Azure billing profile **exactly match** the teammate's government-issued US photo ID.

### 2. Register the Resource Provider & Create the Account

1. In the Azure Portal, open **Subscriptions → `<subscription>` → Resource providers**.
2. Search for `Microsoft.CodeSigning` and click **Register** (wait until status is `Registered`).
3. Search for **Artifact Signing Accounts** (or *Trusted Signing Accounts*) → **Create**.
4. Choose a Resource Group, an account name (for example `reapers-helper-signing`), a US region (such as **East US** or **West US 2**), and the **Basic** pricing tier.
5. Click **Review + create**.

### 3. Complete Individual Identity Validation

1. Open the newly created Artifact Signing account → **Access control (IAM)** → **Add role assignment**.
2. Assign **yourself** the **Artifact Signing Identity Verifier** role (required before the portal allows submitting an identity validation).
3. Go to **Identity validations → New identity validation → Individual**.
4. Complete KYC via **Microsoft Entra Verified ID** (Microsoft Authenticator app + US Driver's License or Passport + biometric selfie check).
5. Wait for the validation status to become **Succeeded**.

### 4. Create a Public Trust Certificate Profile

1. Inside the Artifact Signing account, go to **Certificate profiles → Create**.
2. Select **Public Trust** and link the approved Identity Validation.
3. Record these three values:
   - **Endpoint URL** (matches the account region, e.g., `https://eus.codesigning.azure.net/` for East US or `https://wus2.codesigning.azure.net/` for West US 2)
   - **Signing Account Name**
   - **Certificate Profile Name**

### 5. Configure GitHub OIDC (Least Privilege, No Client Secrets)

1. Go to **Microsoft Entra ID → App registrations → New registration** and create an app (for example `reapers-helper-release-signer`).
2. Open the app → **Certificates & secrets → Federated credentials → Add credential**:
   - **Federated credential scenario**: `GitHub Actions deploying Azure resources`
   - **Organization**: `frontier-reapers`
   - **Repository**: `reapers-helper`
   - **Entity type**: `Environment`
   - **GitHub environment name**: `release`
   - *(Scoping to the `release` environment is tighter than a branch rule: only jobs running in that protected GitHub Environment can obtain signing tokens.)*
3. Return to the **Artifact Signing Account → Access control (IAM) → Add role assignment**:
   - Select the role **Artifact Signing Certificate Profile Signer** *(do not grant Contributor or Owner)*.
   - Assign it to the `reapers-helper-release-signer` Service Principal.

### 6. Hand Over Configuration Values

Share these six non-secret identifiers with the repository maintainers (no client secret is needed):

| Variable | Source |
| --- | --- |
| `AZURE_CLIENT_ID` | App Registration **Application (client) ID** |
| `AZURE_TENANT_ID` | App Registration **Directory (tenant) ID** |
| `AZURE_SUBSCRIPTION_ID` | Azure Subscription ID |
| `AZURE_SIGNING_ENDPOINT` | Regional Artifact Signing endpoint URL |
| `AZURE_SIGNING_ACCOUNT` | Artifact Signing Account name |
| `AZURE_SIGNING_PROFILE` | Public Trust Certificate Profile name |

---

## Part 2: GitHub Repository & Workflow Setup

### 1. Create a Protected `release` Environment

1. In GitHub, go to **Settings → Environments → New environment** and name it `release`.
2. Under **Deployment branches and tags**, restrict deployments to tags matching `v*.*.*`.
3. *(Optional, recommended)* Add **Required reviewers** (such as the US teammate and/or lead maintainers) so nothing is signed under the teammate's name without explicit approval.
4. Add the six `AZURE_*` values above as Environment variables (or secrets) on the `release` environment.

### 2. Wire Signing into `.github/workflows/release.yml`

When updating `.github/workflows/release.yml`:

- **Least privilege**: Keep `id-token: write` and `environment: release` scoped only to the Windows signing job (rather than granting OIDC permissions to the Linux/macOS build jobs).
- **SHA-pinned actions**: Pin `azure/login` and `azure/artifact-signing-action` (the v1/v2 successor to `azure/trusted-signing-action`) by full commit SHA to match the rest of `release.yml`.
- **Execution order**: Sign `dist/reapers-helper-windows-amd64.exe` **before** generating `reapers-helper-windows-amd64.exe.sha256` and **before** `Package Windows MSIX` copies the binary into `msix-stage`, so both the release checksums and the executable packaged inside the MSIX are signed.

Reference signing steps for a `windows-latest` job:

```yaml
    environment: release
    permissions:
      contents: read
      id-token: write
    steps:
      - name: Log in to Azure (OIDC)
        uses: azure/login@<pinned-commit-sha>
        with:
          client-id: ${{ vars.AZURE_CLIENT_ID }}
          tenant-id: ${{ vars.AZURE_TENANT_ID }}
          subscription-id: ${{ vars.AZURE_SUBSCRIPTION_ID }}

      - name: Sign Windows executable with Azure Artifact Signing
        uses: azure/artifact-signing-action@<pinned-commit-sha>
        with:
          endpoint: ${{ vars.AZURE_SIGNING_ENDPOINT }}
          signing-account-name: ${{ vars.AZURE_SIGNING_ACCOUNT }}
          certificate-profile-name: ${{ vars.AZURE_SIGNING_PROFILE }}
          files-folder: ${{ github.workspace }}/dist
          files-folder-filter: reapers-helper-windows-amd64.exe
          file-digest: SHA256
          timestamp-rfc3161: http://timestamp.acs.microsoft.com
          timestamp-digest: SHA256
```

---

## Verification & Revocation

### Verify a Signed Release Binary (Windows PowerShell)

```powershell
Get-AuthenticodeSignature .\reapers-helper-windows-amd64.exe | Format-List *
```

Confirm that:
- `Status` is `Valid`
- `SignerCertificate.Subject` matches the validated publisher identity
- `TimeStamperCertificate` is present (so the signature stays valid after the short-lived signing certificate expires)

### Revoking CI Access

If the teammate steps back or wants to halt automated signing immediately, they can remove the **Federated credential** on the `reapers-helper-release-signer` App Registration (or remove the **Artifact Signing Certificate Profile Signer** role assignment) in the Azure Portal. No repository changes are required to cut off access.
