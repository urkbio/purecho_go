# Purecho Go

A Go implementation of [Purecho](https://github.com/urkbio/purecho) that keeps the existing public URL layout, SQLite schema and JSON backup contract.

## Run locally

Requires Go 1.24 or newer for building. The executable itself does not need Go installed.

```powershell
go run .
```

Open `http://127.0.0.1:5000`. On a new database, the first administrator password is generated once and printed to the process log. Sign in and change it from **修改密码**.

If you lose the administrator password, stop the app, enter its deployment directory, and run the executable with `-reset-admin-password`. It prompts twice for a new password (input is hidden), updates the admin password in `data/blog.db`, and exits. In Windows PowerShell run `.\purecho-go-windows-amd64.exe -reset-admin-password`. On Linux run `./purecho-go-linux-amd64 -reset-admin-password`. If your data directory is elsewhere, pass the same `-data <directory>` option used by the normal app. Start the app normally afterward. Passwords must be at least 8 characters.

If the current working directory contains `templates/`, the app uses that directory for `.env`, templates, static files, and default `data/`; otherwise it uses the executable's directory. The first run creates `data/blog.db`, `data/backups/`, and a persistent `data/secret.key` in development mode. The database uses SQLite WAL mode. Keep the executable, `.env`, `templates/`, `static/`, and `data/` together when moving the app. The app listens on `0.0.0.0:5000` by default.

Set `LISTEN_ADDR=127.0.0.1:5001` in `.env` to change the listening address for both foreground and background runs. Use `0.0.0.0:5001` if clients connect directly from other machines. A process environment value overrides `.env`, and an explicit `-addr` overrides both. `SITE_URL` remains the public URL of the blog.

### Run in the background

The executable supports `start`, `status`, and `stop` commands on Windows and Linux:

```bash
./purecho-go-linux-amd64 start
./purecho-go-linux-amd64 status
./purecho-go-linux-amd64 stop
```

On Windows PowerShell, enter the deployment directory and use `.\purecho-go-windows-amd64.exe` with the same commands. For a local build, the deployment directory is `dist/windows-amd64/`. `start` launches the app in the background. The PID and local control information are stored in `data/purecho.pid`, and output is appended to `data/purecho.log`. `stop` asks the app to gracefully stop accepting requests and close SQLite; it waits for shutdown to finish. To use a different database directory, pass the same `-data <directory>` argument to all three commands. Additional server options such as `-addr :8080` can be passed after `start`.

Copy `.env.example` to `.env` and configure `SITE_TITLE`, `SITE_DESCRIPTION`, `SITE_URL`, `FAVICON_URL`, and `SECRET_KEY`. The process environment takes precedence over `.env`. `APP_ENV=production` (or legacy `FLASK_ENV=production`, or `FLASK_DEBUG=0`) enables production checks and requires a non-placeholder `SECRET_KEY`; development mode creates and reuses `data/secret.key` if no key is configured. Restart the app after changing settings.

Production mode uses secure cookies, so open the admin area over HTTPS. Changing or resetting the administrator password invalidates existing administrator sessions. Login rate limits use the address of the direct connection. When a reverse proxy makes every connection from the same address, clients share that rate limit.

The optional `templates/_local_head.html` file is inserted verbatim inside every page's `<head>`, matching the original custom-code feature. Add analytics snippets, ad tags, font links, or other trusted site markup there; the file is optional and is excluded from Go template parsing.

To reuse an existing Purecho SQLite database, stop the Python app and place a copy of `blog.db` at `data/blog.db` before the first Go start.

## Build deployment folders from Windows

```powershell
.\build-linux.ps1
```

This builds `dist/windows-amd64/` and `dist/linux-amd64/`. Each folder contains its executable, `.env.example`, `templates/`, `static/`, and an empty `data/` directory. Use `.\build-linux.ps1 -Arch arm64` to produce `dist/linux-arm64/` alongside the Windows package.

Copy the appropriate platform folder to the destination, enter it, and copy `.env.example` to `.env` before configuring the site. On Linux, give the executable permission to run with `chmod +x purecho-go-linux-amd64` (use the matching filename for ARM64). Copy your existing `data/` directory if you want to retain the database and session key. A package with an existing `.env` or nonempty `data/` is preserved. Use `.\build-linux.ps1 -OutputDir .\dist\release` to build into a separate directory.

## Paths retained

- `/`, `/?page=N`, and `/?q=...`
- `/post/<slug>`, `/page/<slug>`, `/tag/<name>`, and `/tags`
- `/feed.xml` and `/sitemap.xml`
- `/login`, `/logout`, `/change-password`, `/admin/...`, `/edit/<id>`, and `/delete/<id>`

SQLite and backups live under `data/`. Backup files use the same `version`, `exported_at`, `posts`, and `tags` structure as Purecho. Existing Purecho JSON exports can be imported from the admin page. Slugs use ASCII letters, digits, underscores, or hyphens. Imports preserve compatible slugs and assign an `import-…` slug to entries with incompatible ones.

## Code layout

- `internal/services/search`: title/body weighting, stable ordering, excerpts and highlighting
- `internal/services/markdown`: Markdown conversion and HTML sanitization
- `internal/services/data`: compatible JSON import/export and transactional restore
- `internal/store`: SQLite schema and queries
- `internal/web`: routes and Go HTML templates

## Verify

```powershell
go test ./...
```
