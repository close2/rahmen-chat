# Running the app: requirements for the infrastructure

Status: **planned**. The program does not exist yet. Names below are the agreed
target and will be kept up to date as it is built.

How it is installed (container, service, virtual machine) is up to the
infrastructure. This document only states what the program needs.

## The program

- One Linux executable without further runtime dependencies. Built from this
  repository with `go build`; no internet access needed for the build.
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
| `DATA_DIR` | Folder for database and uploaded images |
| `TEACHER_HOST` | Host name for teachers, for example `teacher.example.org` |
| `STUDENT_HOST` | Host name for students, for example `chat.example.org` |
| `MASTER_KEY_FILE` | File with 32 random bytes, base64. Encrypts the teachers' API keys |
| `ACCESS_TEAM_DOMAIN` | Cloudflare team, for example `myteam.cloudflareaccess.com` |
| `ACCESS_AUD` | Audience tag of the Cloudflare Access application |
| `ADMIN_EMAIL` | E-mail address of the administrator |
| `ALLOWED_LLM_HOSTS` | LLM servers that teachers may use, for example `api.anthropic.com,api.openai.com` |

The program refuses to start if a required value is missing. LLM keys are not
configured here; each teacher enters their own in the app.

## Storage

- `DATA_DIR` must be persistent, on a local disk (not a network share), and readable
  only by the program's user. It is the only place the program writes to.
- `MASTER_KEY_FILE` must be outside `DATA_DIR`. Without it the stored API keys are
  unusable and teachers have to enter them again; all other data stays readable.

## Backup

- `rahmen-chat backup <file>` writes a consistent copy of database and images while
  the program is running. Do not copy the live database file directly.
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
- Outgoing, HTTPS: `ALLOWED_LLM_HOSTS` and `ACCESS_TEAM_DOMAIN` (to fetch the public
  keys that verify logins).

## Monitoring

`GET /healthz` returns 200 if the program runs and the database is usable. It works
with any host name and needs no login.

## Suggested hardening

Read-only file system except `DATA_DIR`, no extra privileges, a memory limit, and
automatic restart after a failure.

## Updates

Replace the program and restart. Make a backup first; going back to an older version
after a database change means restoring that backup.
