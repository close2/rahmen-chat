# Running the app: requirements for the infrastructure

Status: **usable, not yet tried with a real class**. Teachers and students can use the
app. The login check has been tested with simulated Cloudflare tokens,
not yet with a real Cloudflare account.

How it is installed (container, service, virtual machine) is up to the
infrastructure. This document only states what the program needs.

## The program

- One Linux executable without further runtime dependencies.
- Every release from v0.2.0 on has `rahmen-chat-linux-x86_64.tar.gz` with the program
  and the `seeds` folder at the top level, next to this document and the licences.
  `SHA256SUMS` has its checksum. The newest one is always at
  `https://github.com/close2/rahmen-chat/releases/latest/download/rahmen-chat-linux-x86_64.tar.gz`
  (if the repository is private, a GitHub token with read access is needed).
- Building it yourself: `CGO_ENABLED=0 go build -trimpath .` (Go version: see
  `go.mod`); no internet access needed.
- `rahmen-chat version` shows the installed version.
- Runs as a normal, unprivileged user.
- Listens for plain HTTP on one address. HTTPS is provided by the Cloudflare Tunnel.
- Logs to standard output, without student names, chat text or API keys.
- Stops cleanly on SIGTERM and restarts without manual steps. Database changes
  after an update are applied on start.
- **Exactly one instance at a time.** Live updates are kept in memory and the
  database is a local file.
- Size: designed for a few classes at once; a small machine is enough.

## Configuration (environment variables)

| Variable | Meaning |
|---|---|
| `LISTEN_ADDR` | Address and port, for example `127.0.0.1:8080` |
| `DATA_DIR` | Folder for the database, which also holds the images |
| `TEACHER_HOST` | Host name for teachers, for example `teacher.example.org` |
| `STUDENT_HOST` | Host name for students, for example `chat.example.org` |
| `MASTER_KEY_FILE` | File with 32 random bytes in base64 (`openssl rand -base64 32`). Encrypts the teachers' API keys |
| `ACCESS_TEAM_DOMAIN` | Cloudflare team, for example `myteam.cloudflareaccess.com` |
| `ACCESS_AUD` | Audience tag of the Cloudflare Access application |
| `TZ` | Optional. Time zone of the times shown to teachers; default `Europe/Paris` |
| `ALLOWED_LLM_HOSTS` | Optional. LLM servers teachers may use besides Anthropic, for example `api.openai.com,api.mistral.ai`. For a model on the local network without HTTPS: `http://192.168.1.5:11434` |

The program refuses to start if a required value is missing. LLM keys are not
configured here; each teacher enters their own in the app.

## First start

An empty installation has no bots. The four example bots can be added once, for a
teacher's login address, with `rahmen-chat import-bots seeds/bots.json <e-mail>`
(same variables as the server, which may be running; the `seeds` folder is in the
archive). A second run adds them again. An update never changes or
removes bots: they are in the database. Another set of bots can be imported the same
way: a JSON file like `seeds/bots.json` with its pictures in a folder `images` beside it.

## Storage

- `DATA_DIR` must be persistent, on a local disk (not a network share), and readable
  only by the program's user. It is the only place the program writes to.
- `MASTER_KEY_FILE` must be outside `DATA_DIR`. Without it the stored API keys are
  unusable and teachers have to enter them again; all other data stays readable.

## Backup

- `rahmen-chat backup <file>` writes a consistent copy of the database, images
  included, while the program is running. The file must not exist yet. Do not copy the live database file directly.
- Back up `MASTER_KEY_FILE` separately from the data.
- Backups contain chats of minors: encrypt them and delete them after a fixed time.
  Data deleted in the app remains in older backups until then.

## Cloudflare

**Tunnel.** Both host names point to `LISTEN_ADDR`. The original `Host` header must
be passed on, because the program uses it to separate teachers from students.

**Access, for `TEACHER_HOST` only:**

- One self-hosted application covering the whole host name.
- Login method: one-time PIN by e-mail. Has to be added explicitly in new
  Cloudflare organisations.
- Policy: allow a list of e-mail addresses. New teachers are added here.
- Session length: suggested one week.

**`STUDENT_HOST` must not be protected by Access**: students have no login.

Caching must be off for both host names, except for static files. Responses are
streamed, so nothing in between may buffer them.

## Network

- Incoming: only from the tunnel. No open port to the internet is needed.
- Outgoing, HTTPS: `api.anthropic.com`, `ALLOWED_LLM_HOSTS` and `ACCESS_TEAM_DOMAIN` (to fetch the public
  keys that verify logins).

## Monitoring

`GET /healthz` returns 200 if the program runs and the database is usable. It works
with any host name and needs no login.

## Suggested hardening

Read-only file system except `DATA_DIR`, no extra privileges, a memory limit, and
automatic restart after a failure.

## Updates

A new release on GitHub is the signal to update; its notes say what to watch for.

1. Make a backup with `rahmen-chat backup`. The new program can do this too: `backup`
   does not change the database.
2. Replace the program and restart. Starting it, or `import-bots`, upgrades the
   database. Going back to an older version means restoring the backup.

The repository's weekly check looks for known security holes in Go and the libraries.
If it fails, a new release is needed.

## Making a release

Write `docs/releases/vX.Y.Z.md` and merge it to `main`. Then:

```sh
git switch main && git pull && git tag vX.Y.Z && git push origin vX.Y.Z
```

The `release` workflow tests, builds and publishes. It stays a draft until all files
are uploaded.
