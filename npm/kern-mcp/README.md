# @jayveer-prajapati/kern-mcp

NPX launcher for the `kern-mcp` stdio server of
[kern](https://github.com/JayveerPrajapati/kern) — local-first code context,
call-graph, blast-radius, and verification for coding agents.

## Usage

```sh
npx -y @jayveer-prajapati/kern-mcp
```

The launcher resolves `kern-mcp` in this order:

1. `KERN_MCP_BIN` environment override.
2. A cached release binary under `~/.kern/npm/<tag>/kern-<os>-<arch>/`.
3. `kern-mcp` on `PATH`.
4. Download and SHA256-verify the matching GitHub release archive for your
   platform, then cache and run it. When the release bundles `kern-accel` for
   the platform, it is extracted next to `kern-mcp` and discovered
   automatically.

Supported platforms: Windows (`x64`), macOS (`x64`, `arm64`), Linux (`x64`,
`arm64`). Requires Node.js 18+.

### MCP client configuration

```json
{
  "mcpServers": {
    "kern": {
      "command": "npx",
      "args": ["-y", "@jayveer-prajapati/kern-mcp"]
    }
  }
}
```

Pass `--root <path>` or set `KERN_MCP_ROOTS` to choose workspace roots. Set
`KERN_VERSION=v0.9.15` to pin a release tag or `KERN_CACHE_DIR` to relocate the
download cache.

## Alternatives

- Homebrew: `brew install JayveerPrajapati/tap/kern`
- Go: `go install github.com/JayveerPrajapati/kern/cmd/kern-mcp@latest`
- Releases: <https://github.com/JayveerPrajapati/kern/releases>

## License

MIT
