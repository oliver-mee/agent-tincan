# Combined Orca deploy candidate

This branch uses `upstream/main` at `e71638d20cde9e94a9c77b7dbb35cf83c23499b1` as its base. The latest release at selection was `v0.36.0` (`4572846f3866b1279cbf58e51b449cea7844a581`); it predates the Go and dependency fixes in [upstream #304](https://github.com/mvanhorn/agent-tincan/pull/304) used by the passing vulnerability check on the pinned Orca PR. The exact reviewed PR head is retained in this branch's ancestry. See [PATCHES.md](PATCHES.md) for the carried changes.

## Build and install a candidate

From a clean checkout, build the normal binary and install it to an isolated directory:

```sh
make build
mkdir -p "$candidate_dir/bin"
install -m 0755 tincan "$candidate_dir/bin/tincan"
"$candidate_dir/bin/tincan" version
```

Use that absolute binary path for the test relay, the bot's stdio MCP command and any test bridge process. MCP is part of `tincan`; there is no separate package to install. Use a disposable profile and relay for candidate checks. Follow [the Orca adapter guide](docs/adapters/orca.md) for the webhook and exact-chat bridge modes. Keep native ACP event wakes disabled.
