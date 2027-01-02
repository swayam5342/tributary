<div align="center">

<img src="web/public/tributary-icon.svg" width="88" height="88" alt="Tributary">

# Tributary

**Many Drive accounts, one pool.**

`Tributary` is a self-hosted file manager, written in **Go** with a **React** web app, that turns several Google Drive accounts into **one pool of storage**. Link your accounts, then upload, organize, preview and share files from one place. Files **stay in your own Drive accounts**, streamed through the server and never stored on it.

[![Go](https://img.shields.io/badge/Go-1.27-4cb3f0?style=flat-square&logo=go&logoColor=white&labelColor=0d3a55)](go.mod)
[![Docker](https://img.shields.io/badge/run%20with-Docker%20Compose-4cb3f0?style=flat-square&logo=docker&logoColor=white&labelColor=0d3a55)](#getting-started)
[![Postgres](https://img.shields.io/badge/storage-PostgreSQL-4cb3f0?style=flat-square&logo=postgresql&logoColor=white&labelColor=0d3a55)](#how-it-works)
[![Images](https://img.shields.io/badge/images-ghcr.io-4cb3f0?style=flat-square&logo=github&logoColor=white&labelColor=0d3a55)](https://github.com/swayam5342/tributary/pkgs/container/tributary-api)
[![License](https://img.shields.io/badge/licence-MIT-4cb3f0?style=flat-square&logo=opensourceinitiative&logoColor=white&labelColor=0d3a55)](LICENSE)

[**Website**](https://tributary.swayam.li) &nbsp;&middot;&nbsp; [Try the demo](https://tributary.swayam.li/demo) &nbsp;&middot;&nbsp; [Self-hosting guide](https://tributary.swayam.li/self-host) &nbsp;&middot;&nbsp; [API guide](https://tributary.swayam.li/api-guide) &nbsp;&middot;&nbsp; [Changelog](CHANGELOG.md)

</div>

<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/media/files-light.webp">
  <img alt="The Tributary file browser, showing a folder of old maps of the Ganga, with the storage pool in the sidebar" src="docs/media/files-dark.webp">
</picture>

<br>

## Table of Contents

| | |
| :--- | :--- |
| **Overview** | [See It in Action](#see-it-in-action) &middot; [What It Does](#what-it-does) &middot; [Screenshots](#screenshots) &middot; [How It Works](#how-it-works) |
| **Setup** | [Getting Started](#getting-started) &middot; [Settings](#settings) &middot; [Docker Images](#docker-images) |
| **Operate** | [Admin Commands](#admin-commands) &middot; [Changing the Look](#changing-the-look) |
| **Reference** | [Security](#security) &middot; [Good to Know](#good-to-know) &middot; [Licence](#licence) |
| **Testing** | [Development](#development) |

<br>

## See It in Action

![A tour of Tributary: viewing a photo, uploading files, dragging a file into a folder, making a Google link, moving files between accounts, and switching to the light theme](docs/media/demo.gif)

[Watch this as a full-quality video](docs/media/demo.mp4).

<br>

## What It Does

| Feature | What it means |
| :--- | :--- |
| **One pool from many accounts** | Uploads go to the account you pick, or follow your routing: most free space, round robin or a priority order. An account that can't be reached is skipped. |
| **Real folders** | Folders appear in every linked account, inside a Drive folder named `dextro`. |
| **Large uploads that survive problems** | Files go up in pieces, so an upload can pause, resume and recover from a lost connection. Upload a whole folder, or drag one onto the page. |
| **File management** | Sort, search, star, see what's recent, drag onto folders, and trash with Undo. Shortcuts: search (`/`), trash (Delete), rename (F2), select all (Ctrl+A). |
| **Search like Gmail** | Filter with `type:image`, `size:>10mb`, `after:2026-01-31`, `owner:work`, `in:folder`, `is:starred` and `-word`, or from a menu, and sort the results. |
| **Encrypted folders** | New files in a folder you choose are encrypted before they reach Google, so only your server can read them. |
| **File checks** | Hear when a file goes missing or changes in Drive, and optionally read files back on a schedule to confirm they're intact. |
| **Find duplicates** | Files with the same content, by hash, and how much space you'd get back. |
| **Preview** | Images, video, PDFs, text and code open in the viewer. |
| **Zip downloads** | A folder or a selection as one zip. |
| **Second copies** | Keep a checked copy of chosen files or folders in another linked account, so losing one account doesn't lose them. |
| **Moving between accounts** | Rebalance accounts, or empty one before unlinking it. Each file is copied and checked before the old copy is removed. |
| **Google links** | Share one file with a public link (view, comment or edit) with an optional expiry. Off until the admin turns them on. |
| **Add from Drive** | Bring in files you already have in Drive, using Google's picker. |
| **Accounts for other people** | One admin creates users, each with their own files and linked accounts. |
| **API keys** | Scripts can upload and read files with a scoped key, including resumable uploads for large files. A key can be limited to one folder and can expire, and a stats-only key reads totals without reaching any file. |
| **Warnings when it matters** | A banner says when an account can't be reached or is nearly full, and Reconnect repairs it. |
| **Alerts** | Hear when an account breaks or fills up, files go missing or change, or a key is about to expire: through ntfy, Discord, Telegram, any address that takes JSON, or notifications on your phone or computer. |
| **Install on your phone** | Add it to the home screen as an app. It opens without a connection, and on Android, files shared from other apps can go straight into a folder. |
| **Daily database backups** | The Compose files copy the database into a `backups` folder and keep a week. |
| **Storage at a glance** | How much photos, videos and documents take up across the pool. |
| **Themes** | Light and dark; follows your device, or choose one. |
| **Admin commands** | Manage users and settings from the command line. |

<br>

## Screenshots

<table>
  <tr>
    <td width="50%"><img alt="Three accounts on the Storage page showing how full each one is, with the upload routing below" src="docs/media/storage.webp"><br><b>Your pool.</b> See how full each account is, and follow files moving between them.</td>
    <td width="50%"><img alt="The upload panel showing three files going up, each with its own progress" src="docs/media/uploading.webp"><br><b>Uploads.</b> Pause, resume, and pick up after a lost connection.</td>
  </tr>
  <tr>
    <td><img alt="An old map open in the viewer, with its details alongside" src="docs/media/viewer.webp"><br><b>Preview.</b> Images, video and PDFs open in the app.</td>
    <td><img alt="The Google link dialog, with roles for viewer, commenter and editor, and a choice of expiry" src="docs/media/link.webp"><br><b>Google links.</b> Choose what people can do, and when the link ends.</td>
  </tr>
  <tr>
    <td><img alt="Files in a list, with their size, the account each is stored in, and the date added" src="docs/media/list.webp"><br><b>List view.</b> Sort by name, date or size, and see which account holds each file.</td>
    <td align="center"><img alt="The file browser on a phone" src="docs/media/phone.webp" width="240"><br><b>On your phone.</b> The whole app works on a small screen.</td>
  </tr>
  <tr>
    <td><img alt="The Alerts section of the account page, sending to ntfy and to notifications on two devices" src="docs/media/alerts.webp"><br><b>Alerts.</b> Hear when an account breaks or fills up, or a file goes missing.</td>
    <td align="center"><img alt="Three files shared from another app on a phone, with a choice of folder to upload them to" src="docs/media/share.webp" width="240"><br><b>Share to it.</b> On Android, send files from other apps straight into a folder.</td>
  </tr>
</table>

These show a demo with made-up accounts and [public domain maps](docs/media/CREDITS.md).

<br>

## How It Works

| Part | What it does |
| :--- | :--- |
| **Go server** | The API, the background jobs and the database migrations. |
| **Node web server** | Serves the React app and forwards API requests to the Go server. |
| **PostgreSQL** | Keeps accounts, folders, file records and the audit log. |

File contents pass through the Go server as a stream on their way to and from Drive. They're never saved on the server, and memory use doesn't grow with file size. Your server's bandwidth is the limit, and a move between accounts uses it twice, once in and once out. Add from Drive and the sync move no file contents, and Google serves files opened through a Google link, so that traffic never reaches your server either.

> [!NOTE]
> Tributary uses the `drive.file` scope, so it can only see files it created or that you chose in the picker. Anything else in your Drive stays invisible to it.

<br>

## Getting Started

You need Docker, `make`, and a Google Cloud project.

**1. Set up Google**

In the [Google Cloud console](https://console.cloud.google.com/):

| | Step |
| :---: | :--- |
| 1 | Enable the **Google Drive API**. |
| 2 | Configure the OAuth consent screen, and add the `drive.file` scope. |
| 3 | Create an **OAuth client ID** of type "Web application", with the two redirect URIs below. |

```
http://127.0.0.1:3000/api/v1/auth/google/callback
http://127.0.0.1:3000/api/v1/storage/google/callback
```

> [!WARNING]
> While the consent screen is in "Testing" status, every account you link has to be added as a test user, and its token expires after 7 days.

> [!TIP]
> **For Add from Drive**, also enable the **Google Picker API** and create an API key limited to that API. Its allowed sites must include your app's address and `https://docs.google.com/*`.

**2. Configure**

```sh
make env
```

This creates `.env` with random secrets. Then add your Google values to it:

```sh
GOOGLE_CLIENT_ID=your-client-id
GOOGLE_CLIENT_SECRET=your-client-secret
GOOGLE_PICKER_API_KEY=your-key   # optional, turns on Add from Drive
```

> [!IMPORTANT]
> **Back up `ENCRYPTION_KEYS`.** It encrypts your stored Google tokens. Without it, every linked account has to be connected again.

**3. Start**

```sh
make up
```

Open <http://127.0.0.1:3000>. The first account you create becomes the admin, and sign-up closes after that. Then open **Storage** and link a Google Drive account.

`make up` stays in the foreground. To stop the stack and keep its data, press Ctrl+C or run `make down`.

<br>

## Settings

Docker Compose reads these from `.env`:

| Setting | Required | What it does |
| :--- | :--- | :--- |
| `POSTGRES_PASSWORD` | Yes | The database password. `make env` sets it. |
| `ENCRYPTION_KEYS` | Yes | Encrypts stored Google tokens, as comma-separated `id:base64` entries of 32 random bytes. `make env` sets it. |
| `ENCRYPTION_KEY_ID` | With several keys | Which key new values use. |
| `PUBLIC_URL` | No | The address browsers use. Defaults to `http://127.0.0.1:3000`. Requests that change data are refused from anywhere else. |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | To link accounts | Set both or neither. Without them, Google sign-in and Drive are off. |
| `GOOGLE_PICKER_API_KEY` | No | Turns on Add from Drive. |
| `ALERT_ALLOWED_HOSTS` | No | Host names, addresses or ranges on your own network that alerts may be sent to, such as your own ntfy. Everything else local is refused. |

To rotate the encryption key, add a new key after a comma and point `ENCRYPTION_KEY_ID` at it. Keep the old key listed, because existing values still need it. The admin can change the upload limit and turn Google links on or off in **Server settings**.

### Running on a Real Address

| Topic | What to do |
| :--- | :--- |
| **Encrypted files** | Choose **Encrypt new files** from a folder's menu. Only your server can read them, and everything but thumbnails and Google links keeps working. |
| **More uploads at once** | Run over HTTPS, because browsers only use HTTP/2 there: 12 uploads can run instead of 4, up to 3 per account. `make cert` makes a local certificate, and `COMPOSE_PROFILES=https` with `PUBLIC_URL=https://127.0.0.1` in `.env` adds nginx in front. Add the new address to Google's redirect URIs too. |
| **Sign-in cookies** | Session cookies are always `Secure`. Chrome accepts them on `http://127.0.0.1`, but any other address needs HTTPS, or sign-in won't stick. If you change `PUBLIC_URL`, update the redirect URIs in Google to match. |

> [!WARNING]
> Encrypted files can't be recovered without `ENCRYPTION_KEYS`. Back it up somewhere safe.

<br>

## Admin Commands

There's one admin. `make admin` runs these on the server:

```sh
make admin cmd="help"
```

| Command | What it does |
| :--- | :--- |
| `status` | How the server, accounts and background jobs are doing. |
| `sync` | Match Tributary to every linked account now. |
| `users` | List every user. |
| `create-user <email>` | Add a user and print a temporary password. |
| `delete-user <email> --yes` | Delete a user. Leave off `--yes` to see what that does. |
| `reset-password <email>` | Print a temporary password, for someone locked out, the admin included. |
| `reset-2fa <email>` | Turn off two-factor sign-in, for someone who lost their phone and recovery codes. |
| `transfer-admin <email>` | Hand the admin role to someone else. |
| `links [on\|off]` | Show or set whether people can make Google links. |
| `upload-limit [GiB]` | Show or set the largest upload. |

<details open>
<summary><b>Examples</b> (<code>make admin</code>)</summary>

```sh
make admin cmd="create-user someone@example.org"
make admin cmd="links on"
```

</details>

> [!TIP]
> Without `make`, run `docker compose exec api /tributary-cli <command>`. In Git Bash, put `MSYS_NO_PATHCONV=1` in front of it.

These show accounts and counts, never what anyone stores, and changes appear in the audit log. In the app, **Server status** shows the same health information and has a **Run now** button for each background job, and the **Audit log** records sign-ins, settings changes, links and permanent deletes.

<br>

## Changing the Look

Every colour in the app is a named token in one file, [`web/src/theme.css`](web/src/theme.css), with a value for each theme:

```css
:root,
[data-theme="dark"] {
  --background: #000;
  --card: #111;
  --foreground: #fff;
  --water: #4cb3f0; /* storage levels */
}

[data-theme="light"] {
  --background: #fff;
  --card: #f3f3f3;
  --foreground: #0a0a0a;
  --water: #0a6fb0;
}
```

Change a value there and it changes everywhere. The tokens are grouped by purpose: surfaces, text, the main button, lines, danger, storage levels, and shadows.

| | To add a new token |
| :---: | :--- |
| 1 | Add it to both themes in `theme.css`. |
| 2 | Map it in the `@theme inline` block in `web/src/index.css`, for example `--color-brand: var(--brand);`. |
| 3 | Use it as a class, such as `bg-brand` or `text-brand`. |

Components should use token names only, never a colour value. Keep text at a contrast of at least 4.5:1 against its background in both themes.

<br>

## Security

| Area | How it's handled |
| :--- | :--- |
| **Files are private** | The only public access Tributary ever creates is a Google link a person chose to make, on one file, and only if the admin has turned links on. Every link is listed on one page, audited, and ended when its file goes to the trash. |
| **Google tokens** | Encrypted at rest with AES-256-GCM. The server refuses to start with placeholder secrets. |
| **Sessions and API keys** | `HttpOnly`, `Secure` cookies stored hashed; API keys stored hashed. Keys can't delete anything permanently or touch links. |
| **Two-factor sign-in** | Optional codes from an authenticator app, for password and Google sign-in alike, with one-time recovery codes. The secret is encrypted like Google tokens, and guesses are limited per account. |
| **Uploaded content** | Served with a sandbox policy. Only images, video and PDFs display in the browser; everything else downloads. |
| **Data access** | Every query that loads user data is scoped to that user. |
| **Alerts** | Alert addresses and notification endpoints are checked after DNS resolution when the server connects, so they can't reach your own network unless you allow it. Notifications only go to known push services, encrypted for the device. |

> [!IMPORTANT]
> To report a security problem, please see [SECURITY.md](SECURITY.md).

<br>

## Docker Images

Ready-built images are on GitHub's container registry as [`ghcr.io/swayam5342/tributary-api`](https://github.com/swayam5342/tributary/pkgs/container/tributary-api) and [`ghcr.io/swayam5342/tributary-web`](https://github.com/swayam5342/tributary/pkgs/container/tributary-web), for amd64 and arm64. A workflow builds them when a release is tagged. Releases up to 0.2.1 are also on Docker Hub, which gets no new ones. [`website/public/docker-compose.yml`](website/public/docker-compose.yml) runs them without building anything, and the [self-hosting guide](https://tributary.swayam.li/self-host) walks through it.

<br>

## Good to Know

| Topic | Detail |
| :--- | :--- |
| **The name** | Tributary used to be called dextro. That's why the folder in your Drive, the database and the `DEXTRO_` settings still use the old name: changing them would lose track of data that's already there. |
| **Encrypted files need your key** | They stay in Drive if you stop using Tributary, but can't be read without `ENCRYPTION_KEYS`. Their names stay visible in Drive. |
| **A file lives whole in one account** | Free space adds up across accounts, but the largest file you can upload is limited by the account with the most room. The admin can turn on splitting in Server settings, which stores a file too big for any one account in parts across several. A split file needs every account it's in unless you keep a copy of it, which is made part by part, and has no thumbnail or Google link. Ask for a second copy of what you can't lose. |
| **After a lost database** | Link your accounts again and a sync brings back files, folders, files added from Drive and second copies, from small private tags Tributary keeps on them in Drive. A copy whose file can't be found in any linked account waits a day, then comes back as a file of its own. The trash, stars, links and settings live only in the database. |
| **Manual Drive changes** | Mostly aren't copied back. Deletions are noticed, but renames and moves aren't. |
| **The trash is Tributary's own** | It doesn't appear in Drive, and it only empties when you tell it to. |
| **Link expiry needs the server running** | Google has no expiry for public links, so Tributary removes them itself. If the server is off at that moment, the link keeps working until it's back. |
| **Removing an account or user** | Leaves their files in Drive; Tributary only forgets them. Deleting a user also leaves any Google links they made working. |
| **Moves are one at a time** | Each file costs several Google requests, so moving thousands of small files takes hours. They run in the background, so you can close the browser. |
| **Zips take time for many files** | Google takes about a second to start sending each one. |

<br>

## Licence

Tributary is released under the [MIT licence](LICENSE).

<br>

## Development

Requirements: Go 1.27, Node 22 and pnpm.

| Command | What it does |
| :--- | :--- |
| `make tools` | Install the pinned Go tools into `bin/`. The first `sqlc` build is slow on Windows. |
| `make generate` | Regenerate code from the SQL queries and `api/openapi.yaml`. |
| `make check-generated` | Fail if generated code is out of date. |
| `make build` | Build the frontend and the Go server. |
| `make lint` | Run golangci-lint, oxlint and the TypeScript compiler. |
| `make test` | Run the Go and web server tests. Docker must be running. |
| `make run` | Run the Go server locally. |
| `make dev-web` | Run the Vite dev server, proxying the API to `localhost:8080`. |
| `make migration name=add_users` | Create a database migration. |

<details>
<summary><b>Where things are</b></summary>

```
api/openapi.yaml     The API contract. Change this first, then run make generate.
cmd/server           Starts the server. Wiring only.
cmd/cli              The admin's command line, tributary-cli. Wiring only.
internal/cli         The admin commands
internal/files       Files, folders, the trash, uploads, zips, moves, links and sync
internal/storage     Linked accounts and the storage pool
internal/provider    What storage has to provide, and the Google Drive adapter
internal/auth        Sign-in, sessions, users and API keys
internal/jobs        Background work
internal/db          Migrations and SQL queries
web/src              The React app, organized by feature
web/server           The production web server
```

Each backend feature has a `handler.go` for HTTP, a `service.go` for rules and a `store.go` for the database.

</details>

```sh
make lint
make test
```
