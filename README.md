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

The libraries in `vendor/` have their own licences. The pictures of the example bots
were drawn for this project, except the
[self-portrait by Albrecht Dürer](https://commons.wikimedia.org/wiki/File:D%C3%BCrer,_Albrecht_-_Self-Portrait_(Madrid)_-_1498.jpg)
from 1498, which is in the public domain.
