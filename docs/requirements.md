# Requirements and tasks

Source: a walk through the existing Mizou account on 2026-12-22, including one
test session joined as a fictional student. The goal is a functional clone. The
Mizou design is not a specification, but the result should look good.

## How the account is used

- One teacher of German in a French lycée (Seconde, Première).
- Four private bots, all role-play dialogues or interviews in German at level A2.
- 11 class sessions, about 120 student participations, up to 30 students per session.
- Instructions and rules are written in French; the conversation is in German.
- Every bot uses: title, instructions, level, AI name, avatar, welcome message,
  rules, voice, thumbnail, short description, subject.
- Many students never press "End session" (one bot: 69 joined, 41 finished). The
  teacher must be able to read a chat whether or not it was submitted.
- Rules are 500 to 1200 characters long; one bot exceeds Mizou's 1000-character limit.
- Not available to this account (paid): knowledge file, timer, grading rubrics.
- Automatic grading exists but is not used. **Out of scope.**

Rules that recur in the bots, and that the clone has to follow reliably:

1. Correct the student's sentence before replying.
2. Stay at A2: short, simple sentences, sometimes present tense only.
3. Ask one question at a time and do not suggest answers.
4. Translate single words on request, but **never whole sentences**.
5. Stay in character and work through the topics in the given order.

In the test session Mizou broke rule 4: it translated a full French sentence.

## Tasks

### P0: replaces what the account does today

- [x] **T1 Project base**: app skeleton, database and migrations, lint, tests, CI
- [ ] **T2 Teacher accounts**: login through Cloudflare Access with a code sent by
      e-mail; account created on first login. Each teacher sees only their own
      bots and sessions
- [ ] **T3 Bot editor**: create, edit, duplicate, delete (with confirmation).
      Fields as listed above, with much higher length limits
- [ ] **T4 Images**: upload avatar and thumbnail (JPEG, PNG)
- [ ] **T5 Bot list**: search, sort, session and student counts
- [x] **T6 LLM layer**: Claude plus any OpenAI-compatible provider; streaming;
      errors shown in plain language
- [x] **T33 Own API key per teacher**: provider, key and model in the settings, with
      a test button. Stored encrypted, never shown again, used for that teacher's
      bots only
- [x] **T7 Prompt builder**: turns the bot fields into a system prompt; covers the
      five recurring rules
- [ ] **T8 Preview chat**: test unsaved changes in the editor; reset
- [ ] **T9 Sessions**: launch from a bot, optionally overriding level, rules,
      student instructions and welcome message; rename, duplicate, close, reopen,
      delete. Later bot edits do not change a running session
- [ ] **T10 Invite**: unguessable link, copy button, QR code
- [ ] **T11 Student join**: no account, enter a name, start. Works on phones
- [ ] **T12 Student chat**: streaming replies, instructions panel, survives a page
      reload, "End session"
- [ ] **T13 Teacher view**: students in a session with status, duration and last
      activity; full transcript, also for chats still in progress
- [ ] **T25 Live view**: the session page updates by itself; open any chat and
      follow it as it is written. Students needing attention are listed first
- [ ] **T26 Flags**: messages that are nonsense, off topic, insulting or worrying
      (for example signs of distress) mark the student right away. Weak German
      must not be flagged. The teacher can dismiss a flag
- [ ] **T27 "I have a question" button**: the student calls the teacher, optionally
      with a short text; the teacher sees it in the live view and marks it as done.
      Can be switched off per session, for example for homework
- [ ] **T32 Left the page**: when the student's chat is no longer in the foreground,
      the live view shows it, and the transcript records when and for how long.
      An indicator, not a notification. The student pages do not mention it
- [ ] **T14 Read aloud**: play button on each AI message, German voice chosen per bot
- [ ] **T15 French interface** for teacher and students (Mizou showed the student
      pages in English), built so that other languages can be added
- [ ] **T16 Abuse and cost limits**: per-student message limit and rate limit,
      message length limit, session participant limit, token usage recorded
- [ ] **T17 Privacy**: names never sent to the LLM, deletion of a student or a
      session, automatic deletion after a configurable period. The join page says
      that the teacher can read the chat, also live
- [x] **T18 Move the four bots over** (all settings, instructions, images) and use
      them as test cases for T7. Old transcripts are not moved
- [ ] **T19 Operation**: single program, health check, backup command, and
      [deployment.md](deployment.md) kept correct. Installation itself is not part
      of this project
- [ ] **T29 Installable on the phone**: opens from the home screen like an app

### P1: useful, not essential

- [ ] **T20 Dictation**: microphone button for students
- [ ] **T21 AI assistance in the editor**: suggest instructions, rules, welcome
      message. Must keep the teacher's language and allow undo (Mizou replaced
      French text with English)
- [ ] **T22 Student feedback** when ending a session (reaction and comment)
- [ ] **T23 Share a bot with a colleague** by link, who gets their own copy
- [ ] **T24 Export** transcripts of a session (PDF or CSV)

### P2: later

- [ ] **T28 Teacher joins a chat**: the teacher writes into the chat, clearly marked
      as the teacher. The AI pauses until the teacher hands back
- [ ] **T30 Push notifications** for flags and questions while the app is closed
- [ ] **T31 Usage per teacher**: tokens and cost
- [ ] Knowledge file (PDF as background material)
- [ ] Timer per session
- [ ] AI-generated images (needs a second provider; Claude does not generate images)
- [ ] Learning objectives field, Google login, several schools or organisations

### Out of scope

Automatic grading and rubrics, public community library, AIcademy, payment plans,
LMS integration.

## Not verified

- Dictation and voice playback were seen but not tried.
- Whether students actually use voice is unknown.
- The effect of closing a session on students already chatting was not tested.
