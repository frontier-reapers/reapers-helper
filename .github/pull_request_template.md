## Summary
<!-- Describe what this PR changes and why. -->

- 

## Related Issue
<!-- Link any related issues (e.g., Closes #123) or write N/A. -->

- N/A

## Type of Change
<!-- Mark all that apply with [x]. -->

- [ ] Bug fix
- [ ] New feature
- [ ] Refactor / maintenance
- [ ] Accessibility improvement
- [ ] Documentation
- [ ] Build / CI

## Verification
<!-- Describe the tests and checks you ran to verify your changes. -->

- [ ] `go test -race ./...`
- [ ] `go vet ./...`
- [ ] `pre-commit run --all-files`
- [ ] Manual UI / accessibility verification (for frontend changes)

## Checklist

- [ ] Changes preserve read-only GhostProtocol (`observe`) scope unless explicitly approved
- [ ] No OAuth tokens, secrets, or credentials are written to disk or logs
- [ ] UI or documentation changes keep semantic HTML, keyboard focus, and descriptive alt text
- [ ] Tests and/or documentation are updated where appropriate
- [ ] Commits are signed and use Conventional Commits (`feat:`, `fix:`, `docs:`, `chore:`)
