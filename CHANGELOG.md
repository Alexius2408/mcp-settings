# Changelog

## 1.0.5

- New: uninstall.sh removes the settings app and every connector without leaving anything behind.
- The installer remembers which Termux packages and Shizuku files it added, so the uninstaller only removes those.

## 1.0.4

- Fix: buttons in the settings app that send notifications or use Shizuku did nothing (Android variables were missing).

## 1.0.3

- Fix: Tailscale Funnel hung while connecting (no DNS and blocked sockets on Android). It now connects in about a second.

## 1.0.2

- Fix: Tailscale Funnel still couldn't connect on Android. It now uses Tailscale's own Android support (network, DNS, certificates).

## 1.0.1

- Fix: Tailscale Funnel couldn't connect ("netlinkrib: permission denied"), because the GitHub build can't list the phone's network interfaces the normal way.
- The installer asks again when the settings password is wrong.

## 1.0.0

- First public version: settings app, login gate, Tailscale Funnel, installer, daily update check.
