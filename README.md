<img src="assets/icon.svg" width="64" height="64" alt="">

# rahmen-chat

Role-play chatbots for language classes. A teacher describes a bot, starts a session
and shares a link; students join with a name and chat. Works with Claude and any
OpenAI-compatible provider.

The teacher follows the chats live and sees who needs help.

Status: usable, not yet tried with a real class.

## Try it

Needs Go (version in `go.mod`), nothing else.

```sh
./dev.sh import-bots seeds/bots.json dev@localhost   # once
./dev.sh                                             # http://localhost:8080
```

Enter an API key under "Réglages". Tests: `go test ./...`. The comparison of language
models costs money and is run by hand: `go run ./evals -h`.

On a phone, the teacher pages can be installed like an app: open them in the browser
and choose "Add to home screen".

## Documents

- [Requirements and tasks](docs/requirements.md)
- [Implementation plan](docs/plan.md)
- [Running it](docs/deployment.md)

## Licence

Copyright 2026 Christian Loitsch. Licensed under the [Apache License 2.0](LICENSE).

Not covered: the example bots in `seeds/`, whose texts and images come from a teacher's
Mizou account, and the libraries in `vendor/`, which have their own licences.
