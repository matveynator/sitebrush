<p align="center">
  <a href="https://sitebrush.com/">
    <img width="260" alt="SiteBrush Gopher" src="https://github.com/user-attachments/assets/4e0ed480-6aa6-4e27-9474-4bc71822bef0" />
  </a>
</p>

<h1 align="center">SiteBrush</h1>

<p align="center">
  <strong>Keep your website. Retire WordPress.</strong><br>
  Turn any existing website into fast, editable static HTML—without touching its design.
</p>

<p align="center">
  <a href="#install-in-30-seconds"><strong>Install on your server</strong></a> ·
  <a href="https://sitebrush.com/#trial-form">Test on your site</a> ·
  <a href="https://demo.sitebrush.com/">Live demo</a> ·
  <a href="https://sitebrush.com">Desktop apps</a>
</p>

<p align="center">
  <a href="https://pkg.go.dev/github.com/matveynator/sitebrush/v2">
    <img src="https://pkg.go.dev/badge/github.com/matveynator/sitebrush/v2.svg" alt="Go Reference">
  </a>
  <a href="https://github.com/matveynator/sitebrush/actions/workflows/security.yml">
    <img src="https://github.com/matveynator/sitebrush/actions/workflows/security.yml/badge.svg?branch=main" alt="Security">
  </a>
  <a href="https://app.codecov.io/gh/matveynator/sitebrush">
    <img src="https://codecov.io/gh/matveynator/sitebrush/graph/badge.svg" alt="Code coverage">
  </a>
  <a href="https://github.com/matveynator/sitebrush/blob/main/LICENSE">
    <img src="https://img.shields.io/github/license/matveynator/sitebrush?color=brightgreen" alt="BSD-2-Clause License">
  </a>
  <a href="https://github.com/matveynator/sitebrush/actions/workflows/release.yml">
    <img src="https://github.com/matveynator/sitebrush/actions/workflows/release.yml/badge.svg?branch=main" alt="Stable Release">
  </a>
</p>



---

## Why SiteBrush?

Most websites stay on WordPress only because someone occasionally needs to update a phone number, photo, or paragraph. SiteBrush replaces PHP, databases, and plugins with a single Go binary that serves fast static files—while letting you edit content directly in the browser.

## Before vs. After

<table>
<tr>
<th width="50%">Before (WordPress / Legacy CMS)</th>
<th width="50%">After SiteBrush</th>
</tr>
<tr>
<td>

```text
Legacy Stack
├── PHP runtime & FPM workers
├── MySQL / MariaDB database
├── 20+ third-party plugins
├── Public /wp-admin attack surface
└── Constant security patches
```

</td>
<td>

```text
One Binary
├── Pure static HTML, CSS, JS & images
├── Built-in automatic HTTPS (ACME)
├── Inline browser & AI (MCP) editing
├── Instant revisions & ZIP backups
└── Nothing to hack at 3 AM
```

</td>
</tr>
</table>

## Install in 30 seconds

**Linux, macOS, FreeBSD, OpenBSD** (as root):
```sh
curl https://sitebrush.com/install.sh | sh
```

**Windows** (PowerShell as Administrator):
```powershell
irm https://sitebrush.com/windows.ps1 | iex
```

### Quick start
1. Point your domain (`DOMAIN.NAME`) to your server IP.
2. Open `http://DOMAIN.NAME` in your browser to create your admin account.
3. **Right-click** (desktop) or **long-press** (mobile) any element to edit and save.

---

## Features

* **One-click import** — Copy any existing website (WordPress, Wix, HTML) into clean static files.
* **Live editing** — Right-click (or long-press) any element on the page to edit it.
* **Synced templates** — Add `class="SiteBrush-Template"` to update headers or footers across all pages at once.
* **Safe publishing** — Freeze the live site while editing drafts, roll back revisions, and backup as ZIP.
* **AI editing (MCP)** — Connect Claude, ChatGPT, or Cursor via `https://your-domain.com/?mcp`.

> Best for company sites, portfolios, docs, and legacy WordPress blogs.

---

## Uninstall

* **Linux, macOS, FreeBSD, OpenBSD** (as root): `sitebrush -uninstall`
* **Windows (Admin PowerShell):** `& "$env:ProgramFiles\sitebrush\sitebrush.exe" -uninstall`
