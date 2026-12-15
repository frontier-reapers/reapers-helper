# Accessibility Statement

## Commitment

The `frontier-reapers` maintainers are committed to making **Reapers Helper** accessible and usable for all EVE Frontier pilots and contributors, including people with visual, motor, auditory, or cognitive disabilities.

We target [WCAG 2.1 Level AA](https://www.w3.org/TR/WCAG21/) guidance for the desktop WebView interface and project documentation. No formal third-party conformance audit has been completed yet; improvements are tracked openly alongside regular development.

## Supported & Target Environments

Reapers Helper uses native operating system WebViews via Wails v2 rather than a bundled browser:

- **Windows**: Microsoft Edge WebView2
- **macOS**: Apple WKWebView
- **Linux**: WebKitGTK (`webkit2gtk-4.1` / `webkit2gtk-4.0`)

Our UI design focuses on:

- Semantic HTML landmarks (`header`, `main`, `section`), headings, and explicitly associated form `<label>` elements.
- Keyboard-navigable controls with visible `:focus-visible` outlines.
- Live region announcements (`role="alert"` and `role="status" aria-live="polite"`) for authentication, background sync, fitting, and SITREP feedback.
- High-contrast foreground/background pairings (`#fafae5` on `#111518` and `#1b2126`).

## Known Limitations

- **3D Ship Fit Preview (`<canvas>` / Three.js)**: The on-demand 3D Ship Fit Preview modal currently relies on pointer/mouse drag and wheel controls for camera orbit and zoom. It does not yet provide keyboard camera controls or a structured text-only hull layout summary inside the modal.
- **Cross-platform assistive technology coverage**: Screen reader behavior (NVDA, JAWS, VoiceOver, Orca) varies across host OS WebView versions and has not been exhaustively tested across every platform combination.

## Reporting an Accessibility Barrier

If you encounter an accessibility barrier in the desktop UI, keyboard navigation, screen reader output, contrast/zoom behavior, or documentation, please open an issue using the dedicated Accessibility template:

- [Report an accessibility barrier](https://github.com/frontier-reapers/reapers-helper/issues/new?template=accessibility.yml)

Issues filed with this template are automatically tagged with the `accessibility` label so maintainers can triage and prioritize fixes.

## Contributor Expectations

When modifying the desktop UI (`frontend/dist/`) or documentation (`README.md`, `docs/`):

1. Use semantic HTML elements and keep form inputs paired with visible `<label>` text or `aria-label` attributes.
2. Ensure all interactive elements are reachable by keyboard (`Tab` / `Shift+Tab`, `Enter` / `Space`, `Escape` to close modals) with clear `:focus-visible` styling.
3. Announce dynamic errors and status updates with appropriate `role="alert"` or `role="status"` / `aria-live="polite"` attributes rather than relying on color changes alone.
4. Provide meaningful `alt` text for informational images and mark purely decorative icons with `alt=""`.
5. Keep text contrast readable at default and zoomed window sizes.
