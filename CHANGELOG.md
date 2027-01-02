# Changelog

## Planned for 2.0

- WebDAV, so the pool can be mounted as a drive or used with rclone.

## Unreleased

### Added

- `GET /api/v1/stats` gives totals for your files and linked accounts, for dashboards and status bots. API keys need the new `stats:read` scope, which can't read, list or change any file, and a key limited to a folder can't have it.

## 0.3.1 (23 December 2026)

### Added

- **Make room when an account is nearly full**, on the Storage page: each hour, an account past 90% has its largest files moved to the account with the most room, until it's under 80%. No account is filled past 80% by it. It's off until you turn it on.
- The status page says when a newer version of Tributary is out, with a link to what's new. The server asks GitHub at most once a day, and the admin can turn that off in Server settings.
- Uploading a folder shows what it's doing while it gets ready: how many files it has found, which folder it's making, and that it's checking what's already there.
- **Get Google link** stays in the menu for encrypted, split and added files, dimmed, with the reason it can't be used.

### Upgrading

The database changes apply by themselves when the server starts. In `docker-compose.yml`, change both images to `ghcr.io/swayam5342/tributary-api:0.3.1` and `ghcr.io/swayam5342/tributary-web:0.3.1`, or download the file again, then run `docker compose pull` and `docker compose up -d`.

## 0.3.0 (22 December 2026)

### Added

- Alerts, from the account page: hear when an account can't be reached or is nearly full, when files go missing, change or are damaged, and when an API key is about to expire. They go to ntfy, Discord, a Telegram bot or any address that takes JSON, and each is sent once, and again only if it clears and comes back. The server refuses addresses on its own network, so `ALERT_ALLOWED_HOSTS` in `.env` lets the admin allow their own, such as a local ntfy.
- Alerts can also arrive as notifications on a phone or computer, from **Notify this device**. They go through the browser's own push service, encrypted so only that device can read them.
- API keys can be limited to one folder, which the key sees as its top level, and can expire after a number of days.
- API keys with the new `files:encryption` scope can turn a folder's encryption on or off.
- Tributary installs on a phone as an app. It opens without a connection, and on Android, files shared from other apps can be uploaded into a folder you choose.

### Changed

- Images are now on GitHub's container registry, as `ghcr.io/swayam5342/tributary-api` and `ghcr.io/swayam5342/tributary-web`. Docker Hub gets no new releases.

### Security

- Vite and klauspost/compress are updated past their security advisories.

### Fixed

- A split file's part number and count, read back from Drive after a lost database, are checked to fit before they're used.

### Upgrading

The database changes apply by themselves when the server starts. In `docker-compose.yml`, change both images to `ghcr.io/swayam5342/tributary-api:0.3.0` and `ghcr.io/swayam5342/tributary-web:0.3.0`, or download the file again, then run `docker compose pull` and `docker compose up -d`.

## 0.2.1 (6 December 2026)

### Security

- go-jose, which checks Google sign-in, is updated past its security advisories. The test tools are updated past theirs too, though they aren't in the images.

### Changed

- Tributary has a logo: water held in storage. It's in the app, the browser tab and the website. **Storage** in the menu now has a hard drive icon, so it doesn't look like the logo.

### Fixed

- After the admin turned Google links on, file menus could take up to 30 seconds to offer them. They now do straight away.
- Opening a menu or dialog logged a Content-Security-Policy error in the browser's console. It doesn't any more.

### Upgrading

Nothing in the database changes. Change the image versions in `docker-compose.yml` to `0.2.1`, or download the file again, then run `docker compose pull` and `docker compose up -d`.

## 0.2.0 (6 December 2026)

### Added

- Two-factor sign-in with an authenticator app, from the account page. It asks for a code after the password or Google, comes with ten recovery codes, and can be turned off for someone by the admin or with `tributary-cli reset-2fa`.
- Second copies: choose **Keep a copy in another account** from a file's or folder's menu, and Tributary keeps a checked copy in a different linked account. If the first account fails or loses the file, it's read from the copy, and removing an account keeps every file that has one. Copies use space in the other account. If the database is ever lost, a sync puts copies back with their files.
- Split files: with **Split large files** on in Server settings, a file too big for any one account is stored in parts across several, so the free space in all of them adds up. Files that fit in one account are never split. A split file has no thumbnail or Google link. **Keep a copy in another account** copies it part by part, each part somewhere other than its own account, so losing any one account loses nothing. Without a copy, removing an account it has a part in removes it from Tributary.
- Recovery after a lost database now brings back files added from Drive and second copies too, from small private tags Tributary keeps on them in Drive. Files added before this version are tagged on their account's next sync.

### Fixed

- Long text and code files couldn't be scrolled in the viewer, and ran off the bottom of the screen. They now scroll, and long lines wrap.
- The list view showed only the first part's account for a split file. It now says how many parts it's in.

### API

- An upload's `piece_bytes` is also set when the file is split across accounts, not only in an encrypted folder. Send exactly that much next.

### Upgrading

The database changes by itself when the server starts. Change the image versions in `docker-compose.yml` to `0.2.0`, or download the file again, then run `docker compose pull` and `docker compose up -d`. Splitting is off until the admin turns it on in Server settings, and nothing is copied until someone asks for a copy.

## 0.1.3 (7 November 2026)

### Fixed

- Anything to or from Google that took over 30 seconds was cut off, which broke large downloads, zips and moves.

### Changed

- Uploads are now limited to 3 per account rather than 3 in total, so a slow account only holds up its own files. Up to 4 run at once over plain HTTP, and up to 12 behind a proxy with HTTP/2.
- Round robin passes over an account that already has 3 uploads going, while another has room.
- The Upload button's menu can now set the upload routing, and shows the routing you really have instead of always saying Most free space.

### Added

- An optional nginx service for HTTPS with HTTP/2, in the `https` Compose profile, with `make cert` for a local certificate.
- Encrypted folders: new files in a folder you choose are encrypted before they reach Google, and everything but thumbnails and Google links keeps working. Back up `ENCRYPTION_KEYS`, because these files can't be recovered without it.
- File checks: Tributary reads files back in the background and reports any that are damaged, changed or gone, on the Storage page and in a banner. It reads up to 200 MB every 6 hours by default, and the admin can change both or turn it off in Server settings.
- A Duplicates page that finds files with the same content by their hash.
- Text and code files now open in the viewer.
- Search takes Gmail-style filters, such as `type:image`, `size:>10mb`, `after:2026-01-31`, `owner:name`, `in:folder`, `is:starred` and `-word`, with menus for the common ones, and results sort properly however many there are.

## 0.1.2 (7 November 2026)

### Added

- Moving something to the trash now asks first, from the menu, the toolbar, the Delete key and the viewer, and says if a Google link will end.
- File icons take their colour from the kind of file, and the app has more life: tiles respond to the pointer, buttons to a press, and dialogs and pages animate in. All of it stops for anyone who asks for less motion.

### Fixed

- The memory test no longer fails at random on a busy machine.
- The website's home page works properly on phones and tablets.
- In the demo, the banner no longer sits over the Undo button.

## 0.1.1 (7 November 2026)

### Added

- Recent and Starred pages, with a star in each file's menu.
- Keyboard shortcuts: `/` to search, Delete to trash the selection, F2 to rename, and Ctrl+A to select everything.
- A banner when an account can't be reached or is nearly full, and a Reconnect button on broken accounts.
- Uploading a folder again now offers to skip files that are already there.
- Resumable uploads for API keys.
- A `backup` service in the Compose files, which copies the database once a day and keeps a week.
- The server has a version, shown on the status page and by `tributary-cli version`.
- Docker images for arm64 as well as amd64.

### Fixed

- Behind a reverse proxy, every visitor counted as the proxy, so they shared one login rate limit and the audit log showed the wrong address. Set `DEXTRO_TRUSTED_PROXIES` on the web service, or use the Compose file on the website, which does it for a proxy on the same machine.
- Pressing Escape in a dialog no longer clears your selection.
- The browser tab icon no longer shows the app's old logo.

### Upgrading

The database changes by itself when the server starts. If you use the Compose file from the website, download it again to get the `backup` service and the trusted proxy setting.

## 0.1.0 (6 November 2026)

The first published release: linked Google Drive accounts working as one pool, upload routing, resumable uploads, real folders in Drive, moves between accounts, public Google links, zip downloads, API keys and an admin CLI.
