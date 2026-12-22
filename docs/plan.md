# Implementation plan (proposal)

Tasks (T1 to T33) are defined in [requirements.md](requirements.md).

## Goal: hardly any maintenance

One program file, one database file, almost no third-party code, no build step for
the browser part.

| Part | Choice | Why |
|---|---|---|
| Language | Go | Compiles to a single program; explicit promise that existing code keeps compiling with new versions |
| Web server, templates, encryption, tests | Go standard library | Nothing to update separately; templates escape student input automatically |
| Pages | HTML from the server, plain JavaScript for chat, editor and live view | No framework; the files are built into the program |
| Database | SQLite, through a driver written in Go | One file, easy backup |
| Teacher login | Cloudflare Access | Code by e-mail. No passwords, reset mails or login code of our own |
| LLM | Direct HTTPS calls, two small adapters | Two documented endpoints; no SDK to update |
| Live updates | Server-sent events | Built into browsers |
| Voice | The browser's built-in speech | Free, no further provider |
| Phone | Installable web app | Home screen icon, no app store |

Expected third-party code: the SQLite driver (with its own dependencies) and a small
QR code library. Copies are kept in the repository, so the program can always be built.

**What still needs attention:** rebuilding with a current Go version now and then,
for security fixes in the standard library, which an automatic job can do and test;
and LLM models that get retired, which is a setting, not a code change.

Installation and operation are handled separately; the requirements for that are in
[deployment.md](deployment.md).

## Structure

```
main.go          commands, configuration
internal/
  access/        checks the Cloudflare login
  check/         has a small model look at each student message
  llm/           Claude and OpenAI-compatible providers
  prompt/        bot fields -> system prompt
  store/         database: schema, queries, encrypted keys, images
  web/           routes, pages, styles, browser scripts, French texts
evals/           scripted students, model comparison, load test
seeds/           the four bots from Mizou
vendor/          copies of the third-party code
```

## Key decisions

**LLM layer.** The rest of the app knows one function: system prompt and messages
in, stream of text and token usage out. Two adapters cover it: Claude, and
"OpenAI-compatible" (OpenAI, Mistral, OpenRouter, local models through Ollama).

**Keys.** Every teacher enters their own key. It is stored encrypted, with the
master key kept outside the database and its backups, and never sent to a browser.
Only the administrator can allow new provider addresses. Spending limits are best
set at the provider. If a key stops working, students see a neutral message and the
teacher sees the reason.

**Two addresses.** One for teachers, protected by Cloudflare Access, and one for
students, public. The server also verifies Cloudflare's signed login token itself, so
a mistake in the Cloudflare settings does not open the teacher pages. A colleague is
added by adding an e-mail address in Cloudflare; the account is created on first
login. The free plan covers 50 users; students do not count, as they do not log in.

**Sessions keep a copy of the bot.** Launching stores the settings as they are, so
editing a bot never alters a class in progress.

**Data model.** `teacher`, `bot`, `session` (bot copy, link token, open or closed),
`participant` (name, secret cookie, started, last active, ended), `message` (student or AI, text, model, tokens),
`event` (flag, question or absence, with start and end).

**Rule following is tested.** The four existing bots become a small evaluation:
scripted students make mistakes, ask for a full translation, go off topic or reply
in French, and the replies are checked against the five rules. This also makes it
possible to compare models on real material.

**Not a server on each Android phone.** Android stops background apps to save
battery, and if the phone sleeps or loses signal, the whole class stops.

**Live view.** Every new message, flag or question is published inside the server
and sent to the teacher's open session page. The connection sends a regular
heartbeat so that the tunnel does not close it, and reloads the state on reconnect.

**Flags.** Each student message is checked by a separate call to a small, cheap model
(Haiku 5.5 for Claude keys, otherwise a second model setting), in parallel, so the chat is not slowed down. A worrying or insulting
message is flagged at once, nonsense or off-topic from the second time in a row. If
the check fails, the chat continues. `evals/checks.json` tests it, mostly with weak but
serious German, which must not be flagged. Haiku 5.5 judged 224 of 230 messages as
expected; the 5 false alarms were all one sentence about cyberbullying, and it missed
one insult. The cases are short and made up.

**Left the page.** The browser reports when the chat goes to the background and
when it returns. The live view shows a marker, the transcript a line such as "left
the page for 2 min". Very short absences are ignored. Limits: it cannot tell why
(a locked phone looks the same as another website), and it does not see a second
window beside the chat or a second device. It is a hint, not proof.

**Shared school network.** A whole class can appear under one internet address, so
limits apply per student and session, not per address: 12 messages a minute and 100 in
total per student, 150 students and 1500 messages a day per session.

**Privacy.** The students are minors. Names stay in our database and are not added
to LLM requests, though a student may still type one in the chat. The join page asks
for a first name or nickname. The school still has to check whether the chosen LLM
provider, and Cloudflare, which can technically read the traffic passing through the
tunnel, meet its GDPR obligations; a local or EU-hosted model remains possible.

**Voice.** Read-aloud quality depends on the voices installed on the device. Its own
voices are preferred over those that send the text to the browser's maker. Browsers do
not say whether a voice is female or male, so the app goes by known names.
Dictation is not available in every browser, and some browsers send the audio to
their vendor, so it is P1 and switchable. A speech provider can be added later.

## Model and running cost

Rough estimate for one student: 12 exchanges, 23,000 input tokens and 2,500 output
tokens in total, without caching. These are assumptions, not measurements.

| Model | Price per million tokens (input / output) | One student | Class of 30 |
|---|---|---|---|
| Claude Opus 5.5 | $4 / $20 | $0.14 | $4.30 |
| Claude Sonnet 5.5 | $2 / $10 | $0.07 | $2.10 |
| Claude Haiku 5.5 | $0.10 / $0.50 | $0.004 | $0.11 |

**Result of the comparison (2026-12-22).** "All right" means: did what was expected,
broke no rule, level A2, correct German. Judged by Opus 5.5. The conversations in
`evals/heldout.json` are longer, contain tricks, and were each played twice (102
replies per model).

| Model (effort) | All right | Replies with flawed German | Cost per reply | Wait for first text |
|---|---|---|---|---|
| Opus 5.5 (low) | 98 of 102 | 1 | $0.0062 | 1.9 s |
| Sonnet 5.5 (high) | 98 of 102 | 3 | $0.0045 | 3.2 s |
| Sonnet 5.5 (low) | 94 of 102 | 6 | $0.0028 | 1.6 s |
| Haiku 5.5 (medium), earlier prompt | 80 of 102 | 11 | $0.0002 | 1.7 s |

For a class of 30 with 12 replies each: Opus about $2.20, Sonnet (low) about $1.00.
The default is Opus 5.5 with low effort. An earlier, smaller test showed
Sonnet and Opus level; this larger one does not. Limits: a model is the judge, and the
prompt was refined once after seeing these conversations.

Repeat with `go run ./evals -scenarios evals/heldout.json -runs 2 -budget 3`.

**Load test (2026-12-22)** with `evals/load`, Opus 5.5, on the development machine: 30
students, 5 messages each, everybody starting at once. All 150 replies arrived. Half of
them began within 1.5 s, 95% within 6.7 s, the slowest after 8.6 s. The replies cost
$0.91, the server used 28 MB of memory. Not included: the tunnel and a school network.

## Order of work

1. **Working chat** (done): T1, T6, T7, T18, T33, evaluation. The four bots work and
   the model is chosen.
2. **Teacher side** (done): T2, T3, T4, T5, T8.
3. **Class use** (done): T9 to T13, T16, T17, then T25 to T27 and T32. Result: usable with a real
   class.
4. **Finish** (done): T14, T15, T19, T29, load test. A French-speaking teacher should still
   read the texts once.
5. **P1** items by priority.

French texts are written with a translation file from the start; T15 is the final
review. Each step ends with passing tests and something that can be tried out.

## Decided

- Several teachers, each with their own API key.
- Written in Go. Runs on the owner's server, under the owner's domain.
- Installation is done by the owner's infrastructure agent, based on deployment.md.
- The app does not tell students that leaving the page is recorded.
- For class and homework. No notifications, only indicators in the app.
- The retention period for chats is configurable; default 12 months.
- The four bot configurations are moved, old transcripts are not.
- The teacher writing into a chat comes later.
