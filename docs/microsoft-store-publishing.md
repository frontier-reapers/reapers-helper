# Microsoft Store publishing

Stable version tags (`v*.*.*` without a hyphen) submit the Windows MSIX to the Microsoft Store after the GitHub Release succeeds. Tags containing a hyphen are not submitted. The Store still processes and certifies the submission; a successful workflow does not guarantee that an update is live. The existing GitHub Release is not rolled back if Store submission fails. Re-run the failed Store job after fixing its cause, checking Partner Center first for an existing submission.

## One-time setup

1. Ensure the free MSIX product is published and live in Partner Center. Its package identity and publisher must match the release workflow's `MSIX_IDENTITY_NAME` and `MSIX_PUBLISHER` settings. Store package versions must increase for each submission.
2. Follow [Microsoft's GitHub Actions publishing prerequisites](https://learn.microsoft.com/en-us/windows/apps/publish/msstore-dev-cli/github-actions): associate a Microsoft Entra application with the Partner Center account and grant it the documented Manager role. Create a client secret and record the tenant, seller and application IDs. Restrict access and rotate the secret according to your policies.
3. Create a GitHub Actions environment named `microsoft-store`. Add these environment secrets:
   - `PARTNER_CENTER_TENANT_ID`
   - `PARTNER_CENTER_SELLER_ID`
   - `PARTNER_CENTER_CLIENT_ID`
   - `PARTNER_CENTER_CLIENT_SECRET`
4. Add the environment variable `STORE_PRODUCT_ID` containing the app's Store product ID (not the package identity). Configure environment deployment restrictions to permit release tags. Optional required reviewers can provide an additional human approval gate.
5. Run the next stable release and check the Store submission and certification status in Partner Center. Never place the credentials in source control or workflow logs.

The workflow downloads Microsoft Store CLI v0.4.5 and verifies its pinned SHA-256 digest before execution. When upgrading it, independently verify the new release and update both the version and digest. Microsoft documents the [MSIX publish command](https://learn.microsoft.com/en-us/windows/apps/publish/msstore-dev-cli/commands) and the [GitHub Actions workflow](https://learn.microsoft.com/en-us/windows/apps/publish/msstore-dev-cli/github-actions); the documented GitHub Actions update flow currently supports free products.
