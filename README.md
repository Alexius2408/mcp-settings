<div align="center">

<div align="center">
  <span style="font-size: 2.7em; font-weight: bold;">MCP Settings</span>
</div>
<br>
<a href="https://github.com/Alexius2408/mcp-settings/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/Alexius2408/mcp-settings"></a>
<img alt="Android" src="https://img.shields.io/badge/Android-Termux-3DDC84?logo=android&logoColor=white">

---

### Run your own Claude connectors on your Android phone.

<br/>

The settings app and the installer for the Android MCPs: Claude connectors that run in Termux on your phone. No PC, no server, free.

<sub>Built with the help of [Claude Code](https://claude.com/claude-code).</sub>

</div>

---

## The connectors

| Connector | What Claude can do |
| :-- | :-- |
| [Phone MCP](https://github.com/Alexius2408/phone-mcp) | See your phone's specs, battery, storage and apps, set timers and alarms, change brightness, volume … |
| [Untis MCP](https://github.com/Alexius2408/untis-mcp) | Read your WebUntis timetable, changes, exams and homework |
| [Phone Terminal MCP](https://github.com/Alexius2408/phone-terminal-mcp) | Run Termux commands on your phone (you allow each one) |

## Install

Open [Termux](https://f-droid.org/packages/com.termux/) and run:

```
curl -fsSL https://raw.githubusercontent.com/Alexius2408/mcp-settings/main/install.sh | bash
```

It asks which connectors you want and then guides you through everything step by step. You just press Enter when a step is done.

You need:
- An Android phone with 64-bit ARM (almost every phone from the last years)
- Termux, Termux:API and Termux:Boot (all from F-Droid or all from GitHub, don't mix them)
- A free [Tailscale](https://tailscale.com) account (the installer shows you how)

## Uninstall

Open Termux and run:

```
curl -fsSL https://raw.githubusercontent.com/Alexius2408/mcp-settings/main/uninstall.sh | bash
```

It removes the settings app **and every connector** you installed with it step by step, the same way it was installed: services, programs, settings, logins and logs. At the end it shows you how to remove the connector in Claude and the machine in Tailscale.

## Why I built this

I wanted Claude to know things about my day, like my timetable or what my phone can do. But I didn't want to rent a server or leave my PC running all day. My phone is on anyway, so why not run the connectors there?

After building a few of them for myself, I made them public so you can use them too.

## How it works

1. **The connector runs in Termux.** Every connector is a small program that only listens on your phone.
2. **A login page protects it.** Claude has to log in with a password you choose. Without it, nobody gets in.
3. **Tailscale Funnel puts the login page online.** It gives your connector an https address like `https://phone-mcp.your-tailnet.ts.net`, so Claude can reach it from the cloud.
4. **You add the address in Claude.** Settings → Connectors → Add custom connector.

> **Adding it in Claude:** leave everything else (advanced settings, OAuth client ID/secret, headers) empty, just as it is. After the password, tap **Authorize**. If it doesn't connect, tap **Connect** again – a new address often needs a moment, so 5 to 10 tries are normal. If it still doesn't work after that, something is broken: check the connector's **Logs** tab in the settings app.

## The settings app

A small website that only your phone can open (`http://127.0.0.1:8765/`). There you can:

- start, stop and restart every connector
- change what each connector is allowed to do
- change how long Claude stays logged in (default 3 years) and the login password
- read the logs
- install updates

It checks for new versions once a day and shows a notification when there is one. If an update doesn't start, the old version comes back by itself.

## Updates

The settings app shows a notification when there is a new version. Tap **Install**, or use **System → Install updates** in the settings app. Your settings stay.

## Disclaimer

This is an independent project and is **not affiliated with Anthropic, Tailscale or Untis GmbH**.

The login page is [mcp-auth-proxy](https://github.com/sigbit/mcp-auth-proxy) (MIT) and the online part uses [Tailscale](https://github.com/tailscale/tailscale) (BSD-3-Clause). See [THIRD_PARTY.md](THIRD_PARTY.md).

## License

[CC BY-NC-SA 4.0](LICENSE) © 2026 Alexius2408

You can use, change and share it for free, as long as you don't make money with it and share your changes under the same license.
