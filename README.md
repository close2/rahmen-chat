<img src="assets/icon.svg" width="64" height="64" alt="">

# rahmen-chat

Role-play chatbots for language classes. A teacher describes a bot, starts a session
and shares a link; students join with a name and chat. Works with Claude and any
OpenAI-compatible provider.

Status: in development. The four example bots can be tried locally; there is no
login and there are no student sessions yet.

## Try it

Needs Go (version in `go.mod`), nothing else.

```sh
./dev.sh import-bots seeds/bots.json dev@localhost   # once
./dev.sh                                             # http://localhost:8080
```

Enter an API key under "Réglages". Tests: `go test ./...`. The comparison of language
models costs money and is run by hand: `go run ./evals -h`.

## Documents

- [Requirements and tasks](docs/requirements.md)
- [Implementation plan](docs/plan.md)
- [Running it](docs/deployment.md)
