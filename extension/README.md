# MZInbox Browser Extension (Chrome / Edge / Brave)

Official Manifest V3 extension for any self-hosted **MZInbox** server, built with the same dark/light glass design system as the web UI and zero build dependencies.

## Features

- **1-click Temp Mail & Autofill**: Focus any email input on a webpage and click the inline **MZInbox** pill (or right-click → *Fill with new MZInbox temp email*) to generate and insert a fresh disposable address on your domain.
- **Real-time Auto-OTP (`/wait` long-poll)**: Immediately listens for incoming verification codes via `/api/inbox/{address}/wait`. When an OTP arrives, MZInbox fires a desktop notification, shows a badge, and displays a Shadow-DOM floating pill with **Auto-fill OTP** (works on both single inputs and 4–8 box OTP grids).
- **Private Hub in Popup**: Paste a Personal API key (from `/account#keys`) in Settings to browse and search your connected Gmail, Outlook, MZPanel, and IMAP mailboxes by Group right from the toolbar popup.
- **Zero-build & Privacy-first**: Connects directly to *your* MZInbox server URL (`https://mail.example.com`). No telemetry, no third-party servers.

## Install locally (Load Unpacked)

1. Open `chrome://extensions` (Chrome/Brave) or `edge://extensions` (Edge).
2. Enable **Developer mode** (top right).
3. Click **Load unpacked** and select this `extension/` folder.
4. Click the MZInbox toolbar icon → **Settings** → enter your MZInbox server URL (and optional Personal API key) → **Test & Save**.

## Package `.zip` for Chrome Web Store / Releases

```bash
./scripts/pack-extension.sh
```

This creates `dist/mzinbox-extension-<version>.zip` ready to upload or attach to a GitHub Release.
