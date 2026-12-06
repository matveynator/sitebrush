<p align="center">
  <a href="https://sitebrush.com/">
    <img width="260" alt="SiteBrush Gopher" src="https://github.com/user-attachments/assets/4e0ed480-6aa6-4e27-9474-4bc71822bef0" />
  </a>
</p>

<h1 align="center">SiteBrush</h1>

<p align="center">
  <strong>Keep the website. Retire WordPress.</strong><br>
  Turn an existing website into editable static HTML without rebuilding its design.
</p>

<p align="center">
  <a href="https://sitebrush.com/#trial-form"><strong>Try your website</strong></a> ·
  <a href="https://demo.sitebrush.com/">Live demo</a> ·
  <a href="#installation">Install</a> ·
  <a href="https://sitebrush.com">Download</a>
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

<p align="center">
  <img src="https://img.shields.io/badge/output-static_HTML-22c55e" alt="Static HTML">
  <img src="https://img.shields.io/badge/deployment-one_binary-22c55e" alt="One binary">
  <img src="https://img.shields.io/badge/editing-right--click_or_long--press-22c55e" alt="Browser editing">
</p>

---

## What is SiteBrush?

A lot of websites still run WordPress simply because somebody occasionally needs to change a phone number, image, paragraph, menu item, or address.

SiteBrush takes a different approach. It imports the website you already have—preserving its pages, design, CSS, JavaScript, images, and other referenced assets—and serves visitors ordinary static files while letting you edit content directly in the browser.

**SiteBrush is not a WordPress clone. It is a WordPress backup and retirement tool.**

---

## Before and after

<table>
<tr>
<th width="50%">Before (Traditional CMS)</th>
<th width="50%">After SiteBrush</th>
</tr>
<tr>
<td>

```text
WordPress
├── PHP
├── database
├── plugins
├── themes
├── public login
└── admin backend
```

</td>
<td>

```text
Website
├── HTML
├── CSS
├── JavaScript
└── images
```

</td>
</tr>
</table>

**Same website. Same design. Still editable.**  
Nothing connected to the Internet is completely invulnerable, but a static public website exposes far fewer moving parts than a traditional dynamic CMS.

---

## Try it on your own website

You do not need to rebuild your site to see whether SiteBrush works for it:

* **[Try SiteBrush with your own website](https://sitebrush.com/#trial-form)** — creates a separate copy for testing without touching your live site.
* **[Open the Live demo](https://demo.sitebrush.com/)** — test inline browser editing right away.

---

## How it works

### 1. Import
Give SiteBrush an existing URL. It crawls the pages and automatically downloads all referenced CSS, JavaScript, images, and assets—turning your existing site into clean, editable static HTML without rebuilding it from scratch.

### 2. Edit
Open the website normally in any browser:
* **Desktop:** right-click an element
* **Phone or tablet:** long-press an element

Edit text, pictures, buttons, menus, page blocks, or raw HTML directly on the page.

---

## Why SiteBrush?

SiteBrush is built for websites that still need occasional updates without the overhead of a dynamic CMS behind every page request:

* **Keep your design** instead of rebuilding the website
* **Eliminate the attack surface** by removing public PHP, databases, plugins, and login forms
* **Edit directly on the page** with built-in revision history and rollback
* **Stage changes safely** before publishing them to visitors
* **Deploy effortlessly** as a single standalone binary with zero external dependencies
* **Migrate from anywhere** — WordPress, Joomla, Wix, Readymag, custom sites, or plain static HTML

---

## SiteBrush Templates

Static sites are fast and simple, but updating repeated elements across dozens of pages can be tedious.

Imagine a **200-page website** with the same footer address on every page. Mark that element once as a SiteBrush template:

```html
<div class="SiteBrush-Template FooterAddress">
    123 Main Street, New York, NY 10001
</div>
```

SiteBrush automatically detects matching elements across all other pages and links them together. From then on:

> **Edit once → update everywhere**

Templates work great for headers, footers, navigation menus, sidebars, contact details, tables, and shared `<style>` blocks. Every change is saved in **revisions**, so you can restore previous versions anytime.

---

## Best suited for

* Old WordPress websites that no longer need a heavy backend
* Business websites and landing pages
* Portfolios and agency client sites
* Documentation and knowledge bases
* Mostly static websites that still need simple browser editing

*SiteBrush is not trying to replace every CMS—it is for websites that no longer need one.*

---

## Installation

### Linux, macOS, FreeBSD, and OpenBSD
Open a root shell (`sudo -i` or `su`) and run:

```sh
curl -fsSL https://sitebrush.com/download/install.sh | sh
```

### Windows
Open **PowerShell as Administrator** and run:

```powershell
irm https://sitebrush.com/download/windows.ps1 | iex
```

> Looking for desktop GUI builds or manual binary downloads? Visit **[sitebrush.com](https://sitebrush.com)**.

---

## Start editing

After installation:

1. Point your domain (`DOMAIN.NAME`) to your server's IP address.
2. Open `http://DOMAIN.NAME` in your browser and create your administrator account.
3. Use **right-click** (desktop) or **long-press** (mobile) on any element to edit and save.

---

## Uninstall

The `-uninstall` flag cleanly removes the configured system service.

<details>
<summary><strong>Linux, macOS, FreeBSD, and OpenBSD</strong></summary>

```sh
sitebrush -uninstall
```

</details>

<details>
<summary><strong>Windows (PowerShell as Administrator)</strong></summary>

```powershell
& "\$env:ProgramFiles\sitebrush\sitebrush.exe" -uninstall
```

</details>
