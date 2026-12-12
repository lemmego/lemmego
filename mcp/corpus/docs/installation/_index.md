---
title: Installation
type: docs
prev: docs/glossary
next: docs/quick-start/
weight: 12
sidebar:
  open: true
---

The installer puts the `lemmego` command on your PATH and checks for the tools
used during development. It offers to install any missing tool, and verifies
downloaded archives before using them.

## Prerequisites

You'll want to be comfortable with Go. Beyond that:

- **[Go 1.27 or newer](https://go.dev/dl/)** — required to run the application.
  If it is missing, the installer offers the latest stable Go release.
- **[Node.js](https://nodejs.org/en/download/package-manager)** — only if you
  are building a frontend with JavaScript or CSS. Lemmego bundles those with
  Vite, which runs on Node. A Go-templates-only project does not need it. If
  missing, the installer offers the latest stable Node.js release.
- **[Air](https://github.com/air-verse/air)** — watches your `.go` files and
  rebuilds and restarts your application when you save one, so you are not
  stopping and starting it by hand. Only needed for `lemmego dev`; if missing,
  the installer offers to install the latest release with `go install`.
- **[Templ](https://templ.guide/quick-start/installation)** — optional. A
  template language that compiles your templates into Go code, so a typo in a
  field name is a build error rather than a blank space on the page. Skip it
  unless you choose a Templ frontend.

## Installing the CLI

Install the CLI with one of these commands. If Go, Node.js or Air is missing,
the installer asks whether you want it to install the tool.

{{< tabs >}}
{{< tab name="Linux" >}}

```shell
curl -fsSL https://get.lemmego.org | sh
```

{{< /tab >}}
{{< tab name="macOS" >}}

```shell
curl -fsSL https://get.lemmego.org | sh
```

{{< /tab >}}
{{< tab name="Windows" >}}

```powershell
irm https://get.lemmego.org/ps1 | iex
```

{{< /tab >}}
{{< /tabs >}}

### Install from source

If you have Go installed, you can build the CLI yourself:

```shell
go install lemmego.org/cli/cmd@latest
```

{{< callout type="warning" >}}
This installs a binary called **`cmd`**, after the package's directory name.
Rename it to `lemmego` before using the rest of these docs:

```shell
mv "$(go env GOPATH)/bin/cmd" "$(go env GOPATH)/bin/lemmego"
```
{{< /callout >}}

Make sure `$GOPATH/bin` is in your `PATH`.

A binary installed this way reports its module version; one built from a
checkout reports `dev+<commit>`.

### Installer options

Both installers resolve the latest CLI release automatically and verify the
download checksum. These environment variables override their defaults:

| Variable | Effect |
|----------|--------|
| `LEMMEGO_VERSION` | Install a specific tag instead of the latest, e.g. `v0.3.10` |
| `LEMMEGO_INSTALL_DIR` | Install somewhere other than `~/.local/bin` (`%LOCALAPPDATA%\Programs\Lemmego\bin` on Windows) |
| `LEMMEGO_TOOLS_DIR` | Install Go, Node.js and Air somewhere other than `~/.local/share/lemmego` (`%LOCALAPPDATA%\Lemmego\tools` on Windows) |
| `LEMMEGO_INSTALL_MISSING_TOOLS` | Set to `1` to install all missing tools without prompting |

Accepted tools are installed under your user account, and their directories are
added to your user `PATH`. Start a new terminal after installation. Set
`LEMMEGO_INSTALL_MISSING_TOOLS=1` to install every missing tool without
prompts; Go is installed before Air, while declining Go skips Air.

```shell
# Pin a version, and install without sudo
curl -fsSL https://get.lemmego.org | \
  LEMMEGO_VERSION=v0.3.10 LEMMEGO_INSTALL_DIR="$HOME/.local/bin" sh
```

## Verify Installation

Run the following to confirm the CLI is installed:

```shell
lemmego --version
```

Expected output:

```
version [x.x.x]
```

## Upgrading the CLI

When a new release comes out, replace the CLI in place:

```shell
lemmego upgrade
```

It downloads the latest release, checks it against its published checksum,
and runs it once before swapping it in. Pass `--version v0.3.10` to install a
specific release. If `lemmego upgrade` is an unknown command, re-run the
installer above once to get a CLI that has it. See
[`lemmego upgrade`](/docs/cli/#lemmego-upgrade) for the options.

## Next steps

Now that the CLI is installed, proceed to the [Quick Start](/docs/quick-start/) guide to create your first project.
