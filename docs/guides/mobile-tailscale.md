# Mobile Access, QR Pairing & Tailscale

[Back to English README](../../README.en.md) · [Getting Started](getting-started.md)

## Local SVG QR Pairing (Zero External Services)

1. Open **Settings → Connected browsers** on an already-paired desktop browser.
2. Click **연결 코드 발급** (issue a pairing code). The Gateway issues a 10-minute single-use code (`POST /auth/pair-code`) and renders a pure local SVG QR code in your browser — no external image APIs or CDNs.
3. Select the address your phone can reach (Tailscale HTTPS URL, custom External URL, or Local URL) and scan with your phone camera.
4. The browser strips `#pair=<code>` from the URL immediately via `history.replaceState` and completes pairing automatically.

## Tailscale HTTPS Setup

- Localhost (`http://localhost:24242`) is strictly bound to loopback and requires browser pairing.
- When Tailscale is configured in `access.json`, the Gateway serves HTTPS over your tailnet and verifies the peer owner via Tailscale identity.
- Mobile network switches (`online`, `pageshow`, `visibilitychange`) automatically wake and reconcile the SSE stream without stacking duplicate error toasts.

## Mobile Ergonomics

- Closing any workspace tool (Files, Git, Terminal) on mobile returns straight to the conversation.
- Buttons, tabs and list rows take a touch in 44×44 px, and these areas do not overlap. Text fields and selects are 32 px high, and a link inside text is as high as its line.
- **Settings → Notifications** lets you receive completion and approval notifications on your phone.
